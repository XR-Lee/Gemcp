package sshcloud

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XR-Lee/Gemcp/ent"
	"github.com/XR-Lee/Gemcp/ent/auditevent"
	"github.com/XR-Lee/Gemcp/ent/cloudsshassignment"
	"github.com/google/uuid"
)

// recoveryFixture is one Cloud SSH run and a host that answers from a script.
type recoveryFixture struct {
	t            *testing.T
	client       *ent.Client
	service      *Service
	host         *watchedConn
	dialErr      error
	dials        int
	experimentID int
	assignmentID int
}

// watchedConn runs a hook before a command reaches the host.
type watchedConn struct {
	scriptedConn
	onCommand func(command string)
}

func (c *watchedConn) Run(ctx context.Context, command string, maximum int) (string, error) {
	if c.onCommand != nil {
		c.onCommand(command)
	}
	return c.scriptedConn.Run(ctx, command, maximum)
}

func (c *watchedConn) count(text string) int {
	total := 0
	for _, command := range c.runs {
		if strings.Contains(command, text) {
			total++
		}
	}
	return total
}

func newRecoveryFixture(t *testing.T, started bool) *recoveryFixture {
	t.Helper()
	service, client, tenant, project := newServiceFixture(t)
	f := &recoveryFixture{t: t, client: client, service: service, host: &watchedConn{}}
	f.host.script = map[string]scriptedResult{
		"gemcp-host-status":    {output: "gemcp-host-status\nSTOPPED 0"},
		"gemcp-host-logs":      {output: "gemcp-host-logs\nepoch 9 loss=0.02"},
		"outputs/metrics.json": {output: `{"accuracy":0.97}`},
	}
	var experiment *ent.Experiment
	var assignment *ent.CloudSSHAssignment
	if started {
		experiment, assignment = seedRunningCloudSSH(t, service, client, tenant, project)
	} else {
		experiment, assignment = seedStartingCloudSSH(t, service, client, tenant, project, time.Now().UTC().Add(9*time.Minute))
	}
	f.experimentID, f.assignmentID = experiment.ID, assignment.ID
	service.WithDial(func(context.Context, Target, Credential, string) (Conn, string, error) {
		f.dials++
		if f.dialErr != nil {
			return nil, "", f.dialErr
		}
		return f.host, "SHA256:fixed-fingerprint", nil
	})
	return f
}

func (f *recoveryFixture) tick(now time.Time) {
	f.t.Helper()
	if handled, err := f.service.Reconcile(context.Background(), f.experimentID, now); err != nil || !handled {
		f.t.Fatalf("Reconcile() handled=%t err=%v", handled, err)
	}
}

func (f *recoveryFixture) rows() (*ent.Experiment, *ent.CloudSSHAssignment, *ent.Attempt) {
	f.t.Helper()
	ctx := context.Background()
	experiment, err := f.client.Experiment.Get(ctx, f.experimentID)
	if err != nil {
		f.t.Fatal(err)
	}
	assignment, err := f.client.CloudSSHAssignment.Get(ctx, f.assignmentID)
	if err != nil {
		f.t.Fatal(err)
	}
	attempt, err := f.client.Attempt.Get(ctx, assignment.AttemptID)
	if err != nil {
		f.t.Fatal(err)
	}
	return experiment, assignment, attempt
}

func (f *recoveryFixture) states() string {
	f.t.Helper()
	experiment, assignment, attempt := f.rows()
	return fmt.Sprintf("experiment=%s assignment=%s attempt=%s", experiment.State, assignment.State, attempt.State)
}

func (f *recoveryFixture) wantStates(experiment, assignment, attempt string) {
	f.t.Helper()
	if got, want := f.states(), fmt.Sprintf("experiment=%s assignment=%s attempt=%s", experiment, assignment, attempt); got != want {
		f.t.Fatalf("states: %s, want %s", got, want)
	}
}

func (f *recoveryFixture) updateExperiment(apply func(*ent.ExperimentUpdateOne)) {
	f.t.Helper()
	update := f.client.Experiment.UpdateOneID(f.experimentID)
	apply(update)
	if _, err := update.Save(context.Background()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *recoveryFixture) updateAssignment(apply func(*ent.CloudSSHAssignmentUpdateOne)) {
	f.t.Helper()
	update := f.client.CloudSSHAssignment.UpdateOneID(f.assignmentID)
	apply(update)
	if _, err := update.Save(context.Background()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *recoveryFixture) cancel() {
	f.t.Helper()
	f.updateExperiment(func(u *ent.ExperimentUpdateOne) { u.SetDesiredState("cancelled").SetState("cancelling") })
}

func (f *recoveryFixture) auditCount(action string) int {
	f.t.Helper()
	count, err := f.client.AuditEvent.Query().Where(auditevent.ActionEQ(action)).Count(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	return count
}

func TestFinalizationCommitsBeforeDeletingRemoteEvidence(t *testing.T) {
	f := newRecoveryFixture(t, true)
	deleted := false
	f.host.onCommand = func(command string) {
		if !strings.Contains(command, "rm -rf") {
			return
		}
		deleted = true
		f.wantStates("succeeded", "succeeded", "succeeded")
		experiment, _, _ := f.rows()
		if experiment.ExitCode == nil || *experiment.ExitCode != 0 || experiment.LogTail == nil || *experiment.LogTail != "epoch 9 loss=0.02" ||
			experiment.Metrics["accuracy"] != 0.97 || experiment.BudgetFinalizedAt == nil {
			t.Errorf("run directory deleted before its evidence was committed: exit=%v log=%v metrics=%v", experiment.ExitCode, experiment.LogTail, experiment.Metrics)
		}
	}
	f.tick(time.Now().UTC())
	if !deleted {
		t.Fatalf("run directory was not deleted: %q", f.host.runs)
	}
}

// A control plane that dies while finalizing is the same as a write that fails:
// nothing after it happens. Every write is tried as the failing one.
func TestInterruptedFinalizationKeepsTheEvidenceAndRetries(t *testing.T) {
	for failing := 1; failing <= 4; failing++ {
		t.Run(fmt.Sprintf("write%d", failing), func(t *testing.T) {
			f := newRecoveryFixture(t, true)
			writes, armed := 0, true
			f.client.Use(func(next ent.Mutator) ent.Mutator {
				return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
					if writes++; armed && writes == failing {
						return nil, errors.New("database went away")
					}
					return next.Mutate(ctx, mutation)
				})
			})
			f.tick(time.Now().UTC())
			f.wantStates("running", "running", "running")
			if f.host.count("rm -rf") != 0 {
				t.Fatal("the run directory was deleted although nothing was committed")
			}
			if _, assignment, _ := f.rows(); assignment.LastError == nil || !strings.Contains(*assignment.LastError, "database went away") {
				t.Fatalf("last error = %v", assignment.LastError)
			}

			armed = false
			f.tick(time.Now().UTC())
			f.wantStates("succeeded", "succeeded", "succeeded")
			experiment, assignment, _ := f.rows()
			if *experiment.ExitCode != 0 || *experiment.LogTail != "epoch 9 loss=0.02" || assignment.LastError != nil {
				t.Fatalf("exit=%d log=%q last error=%v", *experiment.ExitCode, *experiment.LogTail, assignment.LastError)
			}
			if f.host.count("rm -rf") != 1 || f.auditCount("experiment.finalized") != 1 {
				t.Fatalf("deletes=%d finalized events=%d", f.host.count("rm -rf"), f.auditCount("experiment.finalized"))
			}
		})
	}
}

func TestUnreadableEvidenceDoesNotEndTheRun(t *testing.T) {
	for marker, broken := range map[string]scriptedResult{
		"gemcp-host-logs":      {err: errors.New("connection reset by peer")},
		"outputs/metrics.json": {err: errors.New("connection reset by peer")},
		"gemcp-host-status":    {output: "gemcp-host-status"},
	} {
		t.Run(strings.ReplaceAll(marker, "/", "-"), func(t *testing.T) {
			f := newRecoveryFixture(t, true)
			working := f.host.script[marker]
			f.host.script[marker] = broken
			f.tick(time.Now().UTC())
			f.wantStates("running", "running", "running")
			if f.host.count("rm -rf") != 0 {
				t.Fatal("the run directory was deleted without its evidence")
			}
			f.host.script[marker] = working
			f.tick(time.Now().UTC())
			f.wantStates("succeeded", "succeeded", "succeeded")
		})
	}
}

// Another control plane can settle the run while this one still reads from the
// host. What this one has read is then dropped, so it must not delete the source.
func TestRunSettledElsewhereKeepsItsOutcomeAndDirectory(t *testing.T) {
	for name, metrics := range map[string]scriptedResult{
		"evidence read":   {output: `{"accuracy":0.97}`},
		"connection lost": {err: errors.New("connection reset by peer")},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRecoveryFixture(t, true)
			f.host.script["outputs/metrics.json"] = metrics
			f.host.onCommand = func(command string) {
				if strings.Contains(command, "outputs/metrics.json") {
					f.updateAssignment(func(u *ent.CloudSSHAssignmentUpdateOne) { u.SetState("lost").SetFinishedAt(time.Now().UTC()) })
					f.updateExperiment(func(u *ent.ExperimentUpdateOne) { u.SetState("cancelled") })
				}
			}
			f.tick(time.Now().UTC())
			f.wantStates("cancelled", "lost", "running")
			if f.host.count("rm -rf") != 0 {
				t.Fatal("deleted a run directory whose evidence was not committed")
			}
			if _, assignment, _ := f.rows(); assignment.LastError != nil {
				t.Fatalf("a settled run got the error %q", *assignment.LastError)
			}
		})
	}
}

func TestEvidenceOfAnOldAttemptDoesNotEndTheNextOne(t *testing.T) {
	f := newRecoveryFixture(t, true)
	ctx := context.Background()
	next := 0
	f.host.onCommand = func(command string) {
		if !strings.Contains(command, "outputs/metrics.json") {
			return
		}
		experiment, assignment, _ := f.rows()
		f.updateAssignment(func(u *ent.CloudSSHAssignmentUpdateOne) { u.SetState("failed").SetFinishedAt(time.Now().UTC()) })
		attempt := f.client.Attempt.Create().SetTenantID(experiment.TenantID).SetProjectID(experiment.ProjectID).
			SetExperimentID(experiment.ID).SetNumber(2).SaveX(ctx)
		next = f.client.CloudSSHAssignment.Create().SetTenantID(experiment.TenantID).SetProjectID(experiment.ProjectID).
			SetExperimentID(experiment.ID).SetAttemptID(attempt.ID).SetNodeID(assignment.NodeID).
			SetRemoteDir("/var/tmp/gemcp/22222222-2222-2222-2222-222222222222").SetOutputRef("experiments/x/outputs").SaveX(ctx).ID
		f.updateExperiment(func(u *ent.ExperimentUpdateOne) { u.SetState("provisioning") })
	}
	f.tick(time.Now().UTC())
	f.wantStates("provisioning", "failed", "running")
	if assignment := f.client.CloudSSHAssignment.GetX(ctx, next); assignment.State != cloudsshassignment.StateStarting || assignment.ExitCode != nil {
		t.Fatalf("the next attempt got the outcome of the previous one: %s", assignment.State)
	}
	if f.host.count("rm -rf") != 0 {
		t.Fatal("deleted a run directory whose evidence was not committed")
	}
}

func TestMissingExitStatusIsNotReportedAsExitCode(t *testing.T) {
	f := newRecoveryFixture(t, true)
	f.updateAssignment(func(u *ent.CloudSSHAssignmentUpdateOne) { u.SetLogTail("epoch 8 loss=0.03") })
	f.host.script = map[string]scriptedResult{
		"gemcp-host-status": {output: "gemcp-host-status\nSTOPPED unknown"},
		"gemcp-host-logs":   {output: "gemcp-host-logs"},
	}
	f.tick(time.Now().UTC())
	f.wantStates("failed", "failed", "failed")
	experiment, _, attempt := f.rows()
	if experiment.ExitCode != nil || attempt.ExitCode != nil {
		t.Fatalf("invented an exit code: experiment=%v attempt=%v", experiment.ExitCode, attempt.ExitCode)
	}
	if *experiment.FailureCode != "command_failed" || !strings.Contains(*experiment.FailureReason, "without recording an exit status") {
		t.Fatalf("failure = %s: %s", *experiment.FailureCode, *experiment.FailureReason)
	}
	if *experiment.LogTail != "epoch 8 loss=0.03" {
		t.Fatalf("the last known log was replaced with %q", *experiment.LogTail)
	}
}

func TestHalfTerminalRunIsSettledFromItsAssignment(t *testing.T) {
	finishedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	for name, test := range map[string]struct {
		assignment func(*ent.CloudSSHAssignmentUpdateOne)
		cancelled  bool
		finalized  bool
		noRetries  bool
		experiment string
		attempt    string
		code       string
	}{
		"succeeded": {
			assignment: func(u *ent.CloudSSHAssignmentUpdateOne) {
				u.SetState("succeeded").SetExitCode(0).SetLogTail("epoch 9 loss=0.02").SetMetrics(map[string]any{"accuracy": 0.97})
			},
			experiment: "succeeded", attempt: "succeeded",
		},
		"succeeded before a cancel": {
			assignment: func(u *ent.CloudSSHAssignmentUpdateOne) { u.SetState("succeeded").SetExitCode(0) },
			cancelled:  true, experiment: "succeeded", attempt: "succeeded",
		},
		"succeeded and finalized without a final state": {
			assignment: func(u *ent.CloudSSHAssignmentUpdateOne) { u.SetState("succeeded").SetExitCode(0) },
			finalized:  true, experiment: "succeeded", attempt: "succeeded",
		},
		"never started": {
			assignment: func(u *ent.CloudSSHAssignmentUpdateOne) {
				u.SetState("failed").SetExitCode(127).SetFailureCode("start_failed").SetFailureReason("cd: can't cd to /missing")
			},
			experiment: "failed", attempt: "failed", code: "start_failed",
		},
		"command failed": {
			assignment: func(u *ent.CloudSSHAssignmentUpdateOne) {
				u.SetState("failed").SetExitCode(3).SetFailureCode("command_failed").SetFailureReason("experiment command exited with code 3")
			},
			experiment: "failed", attempt: "failed", code: "command_failed",
		},
		"timed out": {
			assignment: func(u *ent.CloudSSHAssignmentUpdateOne) {
				u.SetState("timed_out").SetFailureCode("runtime_timeout").SetFailureReason("experiment exceeded its extended runtime deadline")
			},
			experiment: "timed_out", attempt: "failed", code: "runtime_timeout",
		},
		"cancelled": {
			assignment: func(u *ent.CloudSSHAssignmentUpdateOne) {
				u.SetState("cancelled").SetFailureCode("cancelled").SetFailureReason("experiment was cancelled by an authorized request")
			},
			cancelled: true, experiment: "cancelled", attempt: "cancelled", code: "cancelled",
		},
		"provisioning timed out": {
			assignment: func(u *ent.CloudSSHAssignmentUpdateOne) {
				u.SetState("failed").SetFailureCode("provision_timeout").SetFailureReason("did not start")
			},
			experiment: "queued", attempt: "failed",
		},
		"provisioning timed out on the last attempt": {
			assignment: func(u *ent.CloudSSHAssignmentUpdateOne) {
				u.SetState("failed").SetFailureCode("provision_timeout").SetFailureReason("did not start")
			},
			noRetries: true, experiment: "provider_error", attempt: "failed", code: "provision_timeout",
		},
		"unreachable while cancelling": {
			assignment: func(u *ent.CloudSSHAssignmentUpdateOne) {
				u.SetState("failed").SetFailureCode("ssh_unreachable").SetFailureReason("connection refused")
			},
			cancelled: true, experiment: "cancelled", attempt: "cancelled", code: "cancelled",
		},
		"unreachable at the deadline": {
			assignment: func(u *ent.CloudSSHAssignmentUpdateOne) {
				u.SetState("failed").SetFailureCode("ssh_unreachable").SetFailureReason("connection refused")
			},
			experiment: "provider_error", attempt: "failed", code: "ssh_unreachable",
		},
	} {
		t.Run(strings.ReplaceAll(name, " ", "-"), func(t *testing.T) {
			f := newRecoveryFixture(t, true)
			f.updateAssignment(func(u *ent.CloudSSHAssignmentUpdateOne) {
				test.assignment(u.SetFinishedAt(finishedAt))
			})
			if test.cancelled {
				f.cancel()
			}
			if test.finalized {
				f.updateExperiment(func(u *ent.ExperimentUpdateOne) { u.SetBudgetFinalizedAt(finishedAt) })
			}
			if test.noRetries {
				f.service.config.MaxAttempts = 1
			}
			_, before, _ := f.rows()
			now := time.Now().UTC()
			f.tick(now)
			f.wantStates(test.experiment, string(before.State), test.attempt)
			if f.dials != 0 {
				t.Fatal("recovery contacted the host although the assignment holds the evidence")
			}
			experiment, _, attempt := f.rows()
			if attempt.FinishedAt == nil || !attempt.FinishedAt.Equal(finishedAt) {
				t.Fatalf("attempt finished at %v, want %v", attempt.FinishedAt, finishedAt)
			}
			if test.experiment == "queued" {
				if experiment.BudgetFinalizedAt != nil || !experiment.NextAttemptAt.After(now) || f.auditCount("experiment.retry_scheduled") != 1 {
					t.Fatalf("retry = finalized %v next %v", experiment.BudgetFinalizedAt, experiment.NextAttemptAt)
				}
			} else if experiment.BudgetFinalizedAt == nil || !experiment.FinishedAt.Equal(finishedAt) || textOf(experiment.FailureCode) != test.code || f.auditCount("experiment.finalized") != 1 {
				t.Fatalf("experiment = finalized %v finished %v code %q", experiment.BudgetFinalizedAt, experiment.FinishedAt, textOf(experiment.FailureCode))
			}
			if fmt.Sprint(experiment.ExitCode == nil) != fmt.Sprint(before.ExitCode == nil) || textOf(experiment.LogTail) != textOf(before.LogTail) ||
				len(experiment.Metrics) != len(before.Metrics) {
				t.Fatalf("evidence was not carried over: exit=%v log=%q metrics=%v", experiment.ExitCode, textOf(experiment.LogTail), experiment.Metrics)
			}

			f.tick(now.Add(time.Second))
			if again, _, _ := f.rows(); !again.UpdatedAt.Equal(experiment.UpdatedAt) {
				t.Fatal("a settled run was written again")
			}
		})
	}
}

func TestCancelRetriesTheStopUntilTheHostAnswers(t *testing.T) {
	f := newRecoveryFixture(t, true)
	f.cancel()
	now := time.Now().UTC()
	f.dialErr = errors.New("connect Cloud SSH host: i/o timeout")
	for i := range 3 {
		f.tick(now.Add(time.Duration(i) * 5 * time.Second))
		f.wantStates("cancelling", "stopping", "running")
	}
	experiment, assignment, _ := f.rows()
	if experiment.FinishedAt != nil || experiment.BudgetFinalizedAt != nil || assignment.StopRequestedAt == nil || !strings.Contains(textOf(assignment.LastError), "i/o timeout") {
		t.Fatalf("finished=%v stop requested=%v last error=%q", experiment.FinishedAt, assignment.StopRequestedAt, textOf(assignment.LastError))
	}

	f.dialErr = nil
	f.host.script["gemcp-host-stop"] = scriptedResult{output: "gemcp-host-stop", err: errors.New("Process exited with status 1: process group 4242 is still running after SIGKILL")}
	f.tick(now.Add(20 * time.Second))
	f.wantStates("cancelling", "stopping", "running")
	delete(f.host.script, "gemcp-host-stop")
	f.host.script["gemcp-host-status"] = scriptedResult{output: "gemcp-host-status\nRUNNING 4242"}
	f.tick(now.Add(25 * time.Second))
	f.wantStates("cancelling", "stopping", "running")
	if f.host.count("rm -rf") != 0 {
		t.Fatal("the run directory was deleted while the process was still running")
	}

	f.host.script["gemcp-host-status"] = scriptedResult{output: "gemcp-host-status\nSTOPPED unknown"}
	f.tick(now.Add(30 * time.Second))
	f.wantStates("cancelled", "cancelled", "cancelled")
	experiment, assignment, _ = f.rows()
	if textOf(experiment.FailureCode) != "cancelled" || *experiment.ExitCode != 137 || assignment.LastError != nil {
		t.Fatalf("code=%q exit=%d last error=%v", textOf(experiment.FailureCode), *experiment.ExitCode, assignment.LastError)
	}
	if f.host.count("rm -rf") != 1 {
		t.Fatalf("deletes = %d", f.host.count("rm -rf"))
	}
}

func TestTimeoutWithAnUnreachableHostDoesNotStartTheRunAgain(t *testing.T) {
	f := newRecoveryFixture(t, true)
	now := time.Now().UTC()
	f.updateAssignment(func(u *ent.CloudSSHAssignmentUpdateOne) { u.SetDeadlineAt(now.Add(-time.Second)) })
	f.updateExperiment(func(u *ent.ExperimentUpdateOne) { u.SetTimeoutExtendedAt(now.Add(-time.Minute)) })
	f.dialErr = errors.New("connect Cloud SSH host: connection refused")
	f.tick(now)
	f.wantStates("cancelling", "stopping", "running")

	f.dialErr = nil
	f.host.script["gemcp-host-status"] = scriptedResult{output: "gemcp-host-status\nSTOPPED unknown"}
	f.tick(now.Add(5 * time.Second))
	f.wantStates("timed_out", "timed_out", "failed")
	if experiment, _, _ := f.rows(); textOf(experiment.FailureCode) != "runtime_timeout" {
		t.Fatalf("failure code = %q", textOf(experiment.FailureCode))
	}
}

func TestUnconfirmedStopReleasesTheSlotAsLost(t *testing.T) {
	for name, test := range map[string]struct {
		cancelled        bool
		experiment, code string
		attempt          string
	}{
		"cancel":  {cancelled: true, experiment: "cancelled", code: "cancelled", attempt: "cancelled"},
		"timeout": {experiment: "provider_error", code: "stop_unconfirmed", attempt: "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRecoveryFixture(t, true)
			now := time.Now().UTC()
			if test.cancelled {
				f.cancel()
			} else {
				f.updateAssignment(func(u *ent.CloudSSHAssignmentUpdateOne) { u.SetDeadlineAt(now) })
				f.updateExperiment(func(u *ent.ExperimentUpdateOne) { u.SetTimeoutExtendedAt(now) })
			}
			f.dialErr = ErrHostKeyChanged
			f.tick(now)
			f.tick(now.Add(hostLostAfter - time.Second))
			f.wantStates("cancelling", "stopping", "running")
			f.tick(now.Add(hostLostAfter))
			f.wantStates(test.experiment, "lost", test.attempt)
			experiment, assignment, _ := f.rows()
			if textOf(experiment.FailureCode) != test.code || textOf(assignment.FailureCode) != "stop_unconfirmed" {
				t.Fatalf("codes = %q / %q", textOf(experiment.FailureCode), textOf(assignment.FailureCode))
			}
			if !strings.Contains(textOf(experiment.FailureReason), "may still be running") || experiment.BudgetFinalizedAt == nil {
				t.Fatalf("experiment does not say that the process may still run: %q", textOf(experiment.FailureReason))
			}
		})
	}
}

func TestEmergencyStopRequestedLongAgoIsStillRetried(t *testing.T) {
	f := newRecoveryFixture(t, true)
	now := time.Now().UTC()
	f.updateAssignment(func(u *ent.CloudSSHAssignmentUpdateOne) {
		u.SetStopRequestedAt(now.Add(-2 * time.Hour)).SetStopReason("emergency")
	})
	f.updateExperiment(func(u *ent.ExperimentUpdateOne) {
		u.SetDesiredState("cancelled").SetState("cancelling").SetFailureCode("emergency_stop").SetFailureReason("Owner requested emergency shutdown")
	})
	f.dialErr = errors.New("connect Cloud SSH host: network is unreachable")
	f.tick(now)
	f.wantStates("cancelling", "stopping", "running")
	f.dialErr = nil
	f.host.script["gemcp-host-status"] = scriptedResult{output: "gemcp-host-status\nSTOPPED 143"}
	f.tick(now.Add(5 * time.Second))
	f.wantStates("cancelled", "cancelled", "cancelled")
	if experiment, _, _ := f.rows(); textOf(experiment.FailureCode) != "emergency_stop" || *experiment.ExitCode != 143 {
		t.Fatalf("code=%q exit=%d", textOf(experiment.FailureCode), *experiment.ExitCode)
	}
}

func TestUnstartedRunNeedsAStopOnlyAfterAStartWasSent(t *testing.T) {
	for _, reason := range []string{"cancel", "deadline"} {
		for _, status := range []string{assignmentPending, startRequested} {
			t.Run(reason+"-"+status, func(t *testing.T) {
				f := newRecoveryFixture(t, false)
				f.updateExperiment(func(u *ent.ExperimentUpdateOne) { u.SetProviderStatus(status) })
				now, final, assignment, attempt := time.Now().UTC(), "cancelled", "cancelled", "cancelled"
				if reason == "cancel" {
					f.cancel()
				} else {
					now, final, assignment, attempt = now.Add(10*time.Minute), "queued", "failed", "failed"
				}
				f.dialErr = errors.New("connect Cloud SSH host: connection refused")
				f.tick(now)
				if status == assignmentPending {
					if f.dials != 0 {
						t.Fatal("asked an unreachable host about a process that cannot exist")
					}
				} else {
					f.wantStates("cancelling", "stopping", "starting")
					f.dialErr = nil
					f.tick(now.Add(5 * time.Second))
					if f.host.count("gemcp-host-stop") != 1 {
						t.Fatalf("the stop was not confirmed on the host: %q", f.host.runs)
					}
				}
				f.wantStates(final, assignment, attempt)
				if experiment, _, _ := f.rows(); experiment.ExitCode != nil {
					t.Fatalf("a run without a process has exit code %d", *experiment.ExitCode)
				}
			})
		}
	}
}

func TestFailedStartKeepsTheRunDirectory(t *testing.T) {
	f := newRecoveryFixture(t, false)
	f.updateExperiment(func(u *ent.ExperimentUpdateOne) { u.SetProviderStatus(assignmentPending) })
	f.host.onCommand = func(command string) {
		if strings.Contains(command, "gemcp-host-start") {
			if experiment, _, _ := f.rows(); textOf(experiment.ProviderStatus) != startRequested {
				t.Errorf("start command sent with provider status %q", textOf(experiment.ProviderStatus))
			}
		}
	}
	f.host.script["gemcp-host-start"] = scriptedResult{err: errors.New("start host process: connection reset by peer")}
	f.tick(time.Now().UTC())
	f.wantStates("provisioning", "starting", "starting")
	if f.host.count("rm -rf") != 0 {
		t.Fatal("the run directory was deleted although the workload may have started")
	}

	f.host.script["gemcp-host-start"] = scriptedResult{err: errors.New("exit status 127: cd: can't cd to /missing")}
	f.host.onCommand = func(command string) {
		if strings.Contains(command, "rm -rf") {
			f.wantStates("failed", "failed", "failed")
		}
	}
	f.tick(time.Now().UTC())
	if f.host.count("rm -rf") != 1 {
		t.Fatalf("deletes after a permanent start failure = %d", f.host.count("rm -rf"))
	}
}

func TestCancelDuringAnObservationIsNotOverwritten(t *testing.T) {
	f := newRecoveryFixture(t, true)
	f.host.script["gemcp-host-status"] = scriptedResult{output: "gemcp-host-status\nRUNNING 4242"}
	f.host.onCommand = func(command string) {
		if strings.Contains(command, "outputs/metrics.json") {
			f.cancel()
		}
	}
	f.tick(time.Now().UTC())
	f.wantStates("cancelling", "running", "running")
	if experiment, _, _ := f.rows(); textOf(experiment.LogTail) != "epoch 9 loss=0.02" {
		t.Fatalf("live log = %q", textOf(experiment.LogTail))
	}
}

// The workload runs for real here: the start succeeds on the host, but its pid
// never reaches the database.
func TestReconcileAdoptsAProcessThatWasNeverRecorded(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("host process tests need /proc")
	}
	service, client, tenant, project := newServiceFixture(t)
	service.config.LocalProcessEnabled = true
	ctx, now := context.Background(), time.Now().UTC()
	seed, seeded := seedStartingCloudSSH(t, service, client, tenant, project, now.Add(9*time.Minute))
	if _, err := client.CloudSSHNode.Update().SetHostKeyFingerprint(localProcessFingerprint).Save(ctx); err != nil {
		t.Fatal(err)
	}
	marker, release := filepath.Join(t.TempDir(), "started"), filepath.Join(t.TempDir(), "release")
	experiment, err := client.Experiment.Create().SetTenantID(tenant.ID).SetProjectID(project.ID).
		SetEnvironmentID(seed.EnvironmentID).SetResourceProfileID(seed.ResourceProfileID).SetCommitSha(HostCommit).
		SetCommand("echo started >> " + shellQuote(marker) + "; while [ ! -e " + shellQuote(release) + " ]; do sleep 0.05; done; " +
			`echo '{"accuracy":0.97}' > "$GEMCP_OUTPUT_DIR/metrics.json"; echo done`).
		SetState("provisioning").SetProviderStatus(assignmentPending).SetMaxRuntimeSeconds(60).SetTimeoutExtensionSeconds(0).
		SetTerminationGraceSeconds(1).SetReservedCostMilli(0).SetOutputPath("managed://experiments/y/outputs").
		SetEnvironmentSnapshot(map[string]any{"backend": Backend, "image_uuid": HostImage, "working_directory": t.TempDir()}).
		SetResourceSnapshot(map[string]any{"backend": Backend}).SetRepositorySnapshot(map[string]any{"source": "host"}).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := client.Attempt.Create().SetTenantID(tenant.ID).SetProjectID(project.ID).SetExperimentID(experiment.ID).SetNumber(1).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	assignment, err := client.CloudSSHAssignment.Create().SetPublicID(id).SetTenantID(tenant.ID).SetProjectID(project.ID).
		SetExperimentID(experiment.ID).SetAttemptID(attempt.ID).SetNodeID(seeded.NodeID).SetRemoteDir("/var/tmp/gemcp/" + id.String()).
		SetOutputRef("experiments/y/outputs").SetHardDeadlineAt(now.Add(9 * time.Minute)).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f := &recoveryFixture{t: t, client: client, service: service, experimentID: experiment.ID, assignmentID: assignment.ID}
	t.Cleanup(func() {
		spec := remoteWorkload{AssignmentID: id.String(), RemoteDir: assignment.RemoteDir}
		if err := stopHostProcess(ctx, &localConn{}, spec, "", 0); err != nil {
			t.Errorf("stop leftover host process: %v", err)
		}
		cleanupHostProcess(ctx, &localConn{}, spec)
	})

	broken := true
	client.CloudSSHAssignment.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			if state, ok := mutation.Field(cloudsshassignment.FieldState); broken && ok && state == cloudsshassignment.StateRunning {
				return nil, errors.New("database went away")
			}
			return next.Mutate(ctx, mutation)
		})
	})
	f.tick(now)
	f.wantStates("provisioning", "starting", "starting")
	broken = false
	f.tick(now)
	f.wantStates("running", "running", "running")
	if body, _ := os.ReadFile(marker); strings.Count(string(body), "started") != 1 {
		t.Fatalf("the workload was started more than once: %q", body)
	}

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the run to be finalized", func() bool {
		f.tick(time.Now().UTC())
		current, _, _ := f.rows()
		return current.State == "succeeded"
	})
	final, _, _ := f.rows()
	if *final.ExitCode != 0 || textOf(final.LogTail) != "done" || final.Metrics["accuracy"] != 0.97 {
		t.Fatalf("exit=%d log=%q metrics=%v", *final.ExitCode, textOf(final.LogTail), final.Metrics)
	}
	if _, err := os.Stat(assignment.RemoteDir); !os.IsNotExist(err) {
		t.Fatalf("run directory after finalization: %v", err)
	}
}
