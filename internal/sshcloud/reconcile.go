package sshcloud

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/XR-Lee/Gemcp/ent"
	"github.com/XR-Lee/Gemcp/ent/budgetentry"
	"github.com/XR-Lee/Gemcp/ent/cloudsshassignment"
	"github.com/XR-Lee/Gemcp/ent/cloudsshnode"
	"github.com/XR-Lee/Gemcp/internal/executioncmd"
	"golang.org/x/crypto/ssh"
)

const (
	// assignmentPending is the Experiment provider status from dispatch until
	// the first start command is about to be sent. While it holds, no process
	// can exist on the host. After it, only the host can confirm that.
	assignmentPending = "assignment_pending"
	startRequested    = "start_requested"

	provisionTimeout = "provision_timeout"

	// hostCommandTimeout bounds the commands of one tick, so a host that stops
	// answering fails the tick instead of blocking the scheduler.
	hostCommandTimeout = time.Minute
	// hostLostAfter bounds how long an unconfirmed stop keeps its concurrency
	// slot. A released instance, or one whose host key changed, never confirms.
	hostLostAfter = 30 * time.Minute
)

// cloudRun is one Attempt on one host with the rows that describe it.
type cloudRun struct {
	assignment *ent.CloudSSHAssignment
	attempt    *ent.Attempt
	experiment *ent.Experiment
	node       *ent.CloudSSHNode
}

func (r cloudRun) spec() remoteWorkload { return workloadSpec(r.assignment, r.experiment, r.node) }

func (r cloudRun) pid() string {
	if r.assignment.ContainerID == nil {
		return ""
	}
	return *r.assignment.ContainerID
}

// latestRun loads the newest assignment of an Experiment. It reports false when
// the Experiment has never been dispatched to Cloud SSH.
func latestRun(ctx context.Context, client *ent.Client, experimentID int) (cloudRun, bool, error) {
	assignment, err := client.CloudSSHAssignment.Query().Where(cloudsshassignment.ExperimentIDEQ(experimentID)).
		Order(ent.Desc(cloudsshassignment.FieldCreatedAt), ent.Desc(cloudsshassignment.FieldID)).
		WithAttempt().WithExperiment().WithNode().First(ctx)
	if ent.IsNotFound(err) {
		return cloudRun{}, false, nil
	}
	if err != nil {
		return cloudRun{}, false, err
	}
	run := cloudRun{assignment: assignment}
	if run.experiment, err = assignment.Edges.ExperimentOrErr(); err != nil {
		return cloudRun{}, false, err
	}
	if run.attempt, err = assignment.Edges.AttemptOrErr(); err != nil {
		return cloudRun{}, false, err
	}
	if run.node, err = assignment.Edges.NodeOrErr(); err != nil {
		return cloudRun{}, false, err
	}
	return run, true, nil
}

// updateRun changes the rows of a run in one transaction and reports whether it
// committed. It reads the rows again first: the SSH work since seen was loaded
// can take a minute, and meanwhile an Owner may have cancelled the run or another
// reconciler may have settled it. A run that moved on is left alone, which is not
// an error. apply uses the rows it is given, which belong to the transaction, and
// never talks to the host.
func (s *Service) updateRun(ctx context.Context, seen cloudRun, apply func(*ent.Tx, cloudRun) error) (bool, error) {
	tx, err := s.client.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	run, found, err := latestRun(ctx, tx.Client(), seen.experiment.ID)
	if err != nil {
		return false, err
	}
	if !found || run.assignment.ID != seen.assignment.ID || !experimentActive(run.experiment) ||
		assignmentTerminal(run.assignment.State) != assignmentTerminal(seen.assignment.State) {
		return false, nil
	}
	if err := apply(tx, run); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) Reconcile(ctx context.Context, experimentID int, now time.Time) (bool, error) {
	if !s.Enabled() {
		return false, nil
	}
	run, found, err := latestRun(ctx, s.client, experimentID)
	if err != nil {
		return true, err
	}
	if !found {
		return false, nil
	}
	assignment, experiment := run.assignment, run.experiment
	if !experimentActive(experiment) {
		return true, nil
	}
	if assignmentTerminal(assignment.State) {
		// The run ended but its Experiment was never told. Left like this it
		// would hold its concurrency slot until someone edits the database.
		_, err := s.updateRun(ctx, run, func(tx *ent.Tx, run cloudRun) error {
			return s.settleExperiment(ctx, tx, run, true, now)
		})
		return true, err
	}
	stopRequested := experiment.DesiredState == "cancelled" || assignment.StopRequestedAt != nil
	if assignment.State == cloudsshassignment.StateStarting && assignment.ContainerID == nil {
		// No pid is recorded yet, so cancel does not need to wait out the
		// provisioning deadline.
		expired := assignment.HardDeadlineAt != nil && !now.Before(*assignment.HardDeadlineAt)
		if !stopRequested && !expired {
			return true, s.recordStartError(ctx, assignment, s.provision(ctx, run, now))
		}
		reason := provisionTimeout
		if stopRequested {
			reason = stopReason(experiment, assignment, now)
		}
		if experiment.ProviderStatus != nil && *experiment.ProviderStatus == assignmentPending {
			_, err := s.settleRun(ctx, run, nil, reason, nil, now)
			return true, err
		}
		// A start command was sent and its answer was lost. The process may
		// exist, so the host has to confirm the stop.
		return true, s.recordStartError(ctx, assignment, s.stopAndCollect(ctx, run, reason, now))
	}
	if assignment.State == cloudsshassignment.StateRunning && assignment.DeadlineAt != nil && !now.Before(*assignment.DeadlineAt) &&
		experiment.TimeoutExtendedAt == nil && experiment.TimeoutExtensionSeconds > 0 {
		return true, s.extendTimeout(ctx, run, now)
	}
	if stopRequested || assignment.State == cloudsshassignment.StateStopping || shouldTimeout(assignment, experiment, now) {
		return true, s.recordStartError(ctx, assignment, s.stopAndCollect(ctx, run, stopReason(experiment, assignment, now), now))
	}
	return true, s.recordStartError(ctx, assignment, s.observe(ctx, run, now))
}

func (s *Service) extendTimeout(ctx context.Context, seen cloudRun, now time.Time) error {
	_, err := s.updateRun(ctx, seen, func(tx *ent.Tx, run cloudRun) error {
		assignment, experiment := run.assignment, run.experiment
		if experiment.TimeoutExtendedAt != nil {
			return nil
		}
		deadline := assignment.DeadlineAt.Add(time.Duration(experiment.TimeoutExtensionSeconds) * time.Second)
		hardDeadline := deadline.Add(time.Duration(experiment.TerminationGraceSeconds)*time.Second + 30*time.Second)
		if _, err := assignment.Update().SetDeadlineAt(deadline).SetHardDeadlineAt(hardDeadline).Save(ctx); err != nil {
			return err
		}
		if _, err := experiment.Update().SetDeadlineAt(deadline).SetTimeoutExtendedAt(now).Save(ctx); err != nil {
			return err
		}
		_, err := tx.AuditEvent.Create().SetTenantID(experiment.TenantID).SetActorType("system").SetActorID(s.config.InstanceID).
			SetAction("experiment.timeout_extended").SetTargetType("experiment").SetTargetID(experiment.PublicID.String()).
			SetMetadata(map[string]any{"deadline_at": deadline, "extension_seconds": experiment.TimeoutExtensionSeconds, "backend": Backend}).Save(ctx)
		return err
	})
	return err
}

func (s *Service) provision(ctx context.Context, seen cloudRun, now time.Time) error {
	node := seen.node
	credential, err := DecryptCredential(s.box, node.CredentialCiphertext)
	if err != nil {
		return err
	}
	conn, fingerprint, err := s.openNode(ctx, Target{Host: node.SSHHost, Port: node.SSHPort, User: node.SSHUser}, credential, node.HostKeyFingerprint)
	if err == ErrHostKeyChanged {
		_, _ = node.Update().SetStatus(cloudsshnode.StatusHostKeyChanged).Save(ctx)
		return ErrHostKeyChanged
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	if fingerprint != "" && node.HostKeyFingerprint == "" {
		_, _ = node.Update().SetHostKeyFingerprint(fingerprint).Save(ctx)
	}
	// Recorded before the command leaves: from here on a cancel or a timeout
	// has to ask the host whether a process exists.
	if _, err := seen.experiment.Update().SetProviderStatus(startRequested).Save(ctx); err != nil {
		return err
	}
	spec := seen.spec()
	startCtx, cancel := context.WithTimeout(ctx, s.config.ProvisionTimeout)
	defer cancel()
	pid, err := startHostProcess(startCtx, conn, spec)
	if permanentStartFailure(err) {
		// A start script that already exited 127 (cd failed, command missing)
		// will not succeed on a later tick.
		settled, err := s.failUnstarted(ctx, seen, err, now)
		if settled {
			cleanupHostProcess(ctx, conn, spec)
		}
		return err
	}
	if err != nil {
		// The command may have run even though its answer was lost. The run
		// directory stays, and the next start command adopts the pid in it.
		return err
	}
	_, err = s.updateRun(ctx, seen, func(tx *ent.Tx, run cloudRun) error {
		assignment, experiment := run.assignment, run.experiment
		deadline := now.Add(time.Duration(experiment.MaxRuntimeSeconds) * time.Second)
		hardDeadline := deadline.Add(time.Duration(experiment.TimeoutExtensionSeconds+experiment.TerminationGraceSeconds)*time.Second + 30*time.Second)
		if _, err := assignment.Update().SetState(cloudsshassignment.StateRunning).SetContainerID(pid).
			SetStartedAt(now).SetLastHeartbeatAt(now).SetDeadlineAt(deadline).SetHardDeadlineAt(hardDeadline).ClearLastError().Save(ctx); err != nil {
			return err
		}
		if _, err := run.attempt.Update().SetState("running").SetStartedAt(now).SetLastHeartbeatAt(now).Save(ctx); err != nil {
			return err
		}
		update := experiment.Update().SetStartedAt(now).SetDeadlineAt(deadline).SetProviderStatus("running")
		if experiment.DesiredState != "cancelled" {
			update.SetState("running")
		}
		if _, err := update.Save(ctx); err != nil {
			return err
		}
		_, err := tx.AuditEvent.Create().SetTenantID(experiment.TenantID).SetActorType("system").SetActorID(s.config.InstanceID).
			SetAction("ssh_cloud.workload_started").SetTargetType("cloud_ssh_assignment").SetTargetID(assignment.PublicID.String()).
			SetMetadata(map[string]any{"experiment_id": experiment.PublicID.String(), "pid": pid}).Save(ctx)
		return err
	})
	return err
}

func (s *Service) observe(ctx context.Context, run cloudRun, now time.Time) error {
	conn, err := s.dialNode(ctx, run.node)
	if err != nil {
		return err
	}
	defer conn.Close()
	hostCtx, cancel := context.WithTimeout(ctx, hostCommandTimeout)
	defer cancel()
	state, err := inspectHostProcess(hostCtx, conn, run.spec(), run.pid())
	if err != nil {
		return err
	}
	evidence, err := collectEvidence(hostCtx, conn, run.spec())
	if err != nil {
		return err
	}
	if state.Running {
		return s.projectLiveObservation(ctx, run, evidence, now)
	}
	return s.finalizeRemote(ctx, conn, run, state.ExitCode, "completed", evidence, now)
}

// stopAndCollect settles a run once the host has confirmed that its processes
// are gone and has handed over the evidence. Until then the process may still
// be using the host, so any failure keeps the run for another attempt.
func (s *Service) stopAndCollect(ctx context.Context, run cloudRun, reason string, now time.Time) error {
	conn, err := s.dialNode(ctx, run.node)
	if err != nil {
		return s.retryStop(ctx, run, reason, err, now)
	}
	defer conn.Close()
	spec, pid := run.spec(), run.pid()
	hostCtx, cancel := context.WithTimeout(ctx, time.Duration(spec.GraceSeconds)*time.Second+hostCommandTimeout)
	defer cancel()
	if err := stopHostProcess(hostCtx, conn, spec, pid, spec.GraceSeconds); err != nil {
		return s.retryStop(ctx, run, reason, err, now)
	}
	var exitCode *int
	if pid != "" {
		state, err := inspectHostProcess(hostCtx, conn, spec, pid)
		if err == nil && state.Running {
			err = errors.New("host process is still running after the stop")
		}
		if err != nil {
			return s.retryStop(ctx, run, reason, err, now)
		}
		killed := 137
		exitCode = &killed
		if state.ExitCode != nil {
			exitCode = state.ExitCode
		}
	}
	evidence, err := collectEvidence(hostCtx, conn, spec)
	if err != nil {
		return s.retryStop(ctx, run, reason, err, now)
	}
	return s.finalizeRemote(ctx, conn, run, exitCode, reason, evidence, now)
}

// retryStop keeps a run whose stop is not confirmed, so that the next tick
// tries again. After hostLostAfter it gives up: the assignment becomes lost, and
// both the assignment and the Experiment say that the process may still run.
func (s *Service) retryStop(ctx context.Context, seen cloudRun, reason string, cause error, now time.Time) error {
	message := storableText(strings.TrimSpace(cause.Error()))
	_, err := s.updateRun(ctx, seen, func(tx *ent.Tx, run cloudRun) error {
		assignment := run.assignment
		// The clock starts at the first failed stop, not at an emergency
		// request that the control plane may have slept through.
		retrying := assignment.State == cloudsshassignment.StateStopping && assignment.StopRequestedAt != nil
		if retrying && !now.Before(assignment.StopRequestedAt.Add(hostLostAfter)) {
			var err error
			run.assignment, err = assignment.Update().SetState(cloudsshassignment.StateLost).SetFinishedAt(now).SetStopReason(reason).
				SetFailureCode("stop_unconfirmed").SetLastError(message).
				SetFailureReason(fmt.Sprintf("Gemcp could not confirm within %d minutes that the host process stopped, so it may still be running: %s", int(hostLostAfter.Minutes()), message)).Save(ctx)
			if err != nil {
				return err
			}
			return s.settleExperiment(ctx, tx, run, false, now)
		}
		update := assignment.Update().SetState(cloudsshassignment.StateStopping).SetStopReason(reason).SetLastError(message)
		if !retrying {
			update.SetStopRequestedAt(now)
		}
		if _, err := update.Save(ctx); err != nil {
			return err
		}
		_, err := run.experiment.Update().SetState("cancelling").Save(ctx)
		return err
	})
	return err
}

func (s *Service) projectLiveObservation(ctx context.Context, seen cloudRun, evidence *runEvidence, now time.Time) error {
	_, err := s.updateRun(ctx, seen, func(_ *ent.Tx, run cloudRun) error {
		logTail, metrics := evidence.logTail, mergeMetrics(run.assignment.Metrics, evidence.metrics)
		if _, err := run.assignment.Update().SetState(cloudsshassignment.StateRunning).SetLastHeartbeatAt(now).
			SetLogTail(logTail).SetMetrics(metrics).ClearLastError().Save(ctx); err != nil {
			return err
		}
		if _, err := run.attempt.Update().SetState("running").SetLastHeartbeatAt(now).SetLogTail(logTail).SetMetrics(metrics).Save(ctx); err != nil {
			return err
		}
		update := run.experiment.Update().SetProviderStatus("running").SetLogTail(logTail).SetMetrics(metrics)
		if run.experiment.DesiredState != "cancelled" {
			update.SetState("running")
		}
		_, err := update.Save(ctx)
		return err
	})
	return err
}

// finalizeRemote commits the outcome and the evidence of a run, and only then
// deletes them from the host. When the commit fails, or the control plane stops
// before it, the run directory is intact and a later tick finalizes again.
func (s *Service) finalizeRemote(ctx context.Context, conn Conn, run cloudRun, exitCode *int, reason string, evidence *runEvidence, now time.Time) error {
	settled, err := s.settleRun(ctx, run, exitCode, reason, evidence, now)
	if settled {
		cleanupHostProcess(ctx, conn, run.spec())
	}
	return err
}

// settleRun ends a run in one transaction and reports whether it committed.
// evidence is nil when the run never reached the host.
func (s *Service) settleRun(ctx context.Context, seen cloudRun, exitCode *int, reason string, evidence *runEvidence, now time.Time) (bool, error) {
	return s.updateRun(ctx, seen, func(tx *ent.Tx, run cloudRun) error {
		state, failureCode, failureReason := sshCloudResult(run.experiment, exitCode, reason)
		update := run.assignment.Update().SetState(state).SetFinishedAt(now).SetNillableExitCode(exitCode).ClearLastError()
		if evidence != nil {
			logTail := evidence.logTail
			if logTail == "" && run.assignment.LogTail != nil {
				logTail = *run.assignment.LogTail
			}
			update.SetLastHeartbeatAt(now).SetLogTail(logTail).SetMetrics(mergeMetrics(run.assignment.Metrics, evidence.metrics))
		}
		if failureCode != "" {
			update.SetFailureCode(failureCode).SetFailureReason(failureReason)
		}
		var err error
		if run.assignment, err = update.Save(ctx); err != nil {
			return err
		}
		return s.settleExperiment(ctx, tx, run, false, now)
	})
}

// failUnstarted ends an assignment whose start command exited before a
// process existed. Retrying until HardDeadlineAt cannot create a missing
// directory or a missing binary, and it holds the node for the whole
// provisioning window. It reports whether it committed.
func (s *Service) failUnstarted(ctx context.Context, seen cloudRun, cause error, now time.Time) (bool, error) {
	reason := storableText(strings.TrimSpace(cause.Error()))
	return s.updateRun(ctx, seen, func(tx *ent.Tx, run cloudRun) error {
		update := run.assignment.Update().SetState(cloudsshassignment.StateFailed).SetFinishedAt(now).
			SetFailureCode("start_failed").SetFailureReason(reason).SetLastError(reason)
		if exitCode, ok := startExitCode(cause); ok {
			update.SetExitCode(exitCode)
		}
		var err error
		if run.assignment, err = update.Save(ctx); err != nil {
			return err
		}
		return s.settleExperiment(ctx, tx, run, false, now)
	})
}

// settleExperiment projects a terminal assignment onto its Attempt and
// Experiment. The assignment row is the only input, so the same code ends a run
// and recovers one whose Experiment was left behind.
func (s *Service) settleExperiment(ctx context.Context, tx *ent.Tx, run cloudRun, recovered bool, now time.Time) error {
	assignment, attempt, experiment := run.assignment, run.attempt, run.experiment
	finishedAt := now
	if assignment.FinishedAt != nil {
		finishedAt = *assignment.FinishedAt
	}
	failureCode, failureReason := textOf(assignment.FailureCode), textOf(assignment.FailureReason)
	metrics := mergeMetrics(nil, assignment.Metrics)
	attemptUpdate := attempt.Update().SetState("failed").SetFinishedAt(finishedAt).SetEstimatedCostMilli(0).SetMetrics(metrics).
		SetNillableStartedAt(assignment.StartedAt).SetNillableLastHeartbeatAt(assignment.LastHeartbeatAt).
		SetNillableExitCode(assignment.ExitCode).SetNillableLogTail(assignment.LogTail)

	finalState := string(assignment.State)
	infrastructure := assignment.State == cloudsshassignment.StateLost || failureCode == provisionTimeout || failureCode == "ssh_unreachable"
	switch {
	case infrastructure && experiment.DesiredState == "cancelled":
		finalState = "cancelled"
		cancelCode, cancelReason := cancellationResult(experiment, textOf(assignment.StopReason))
		failureCode, failureReason = cancelCode, cancelReason+"; "+failureReason
		attemptUpdate.SetState("cancelled")
	case infrastructure:
		finalState = "provider_error"
		attemptUpdate.SetRetryReason(failureCode)
	case assignment.State == cloudsshassignment.StateSucceeded, assignment.State == cloudsshassignment.StateCancelled:
		attemptUpdate.SetState(finalState)
	}
	if failureCode != "" {
		attemptUpdate.SetFailureCode(failureCode).SetFailureReason(failureReason)
	}
	if _, err := attemptUpdate.Save(ctx); err != nil {
		return err
	}

	audit := tx.AuditEvent.Create().SetTenantID(experiment.TenantID).SetActorType("system").SetActorID(s.config.InstanceID).
		SetTargetType("experiment").SetTargetID(experiment.PublicID.String())
	metadata := map[string]any{"attempt_id": attempt.PublicID.String(), "assignment_id": assignment.PublicID.String(), "backend": Backend}
	if recovered {
		metadata["recovered"] = true
	}
	// Only a run that is known to be off the host may start again. A lost or
	// unreachable one could still be running there.
	if finalState == "provider_error" && failureCode == provisionTimeout && attempt.Number < s.config.MaxAttempts {
		retryAt := now.Add(time.Duration(attempt.Number*30) * time.Second)
		if _, err := experiment.Update().SetState("queued").SetNextAttemptAt(retryAt).
			ClearProviderResourceID().ClearProviderStatus().ClearLeaseOwner().ClearLeaseExpiresAt().Save(ctx); err != nil {
			return err
		}
		metadata["attempt_number"], metadata["retry_at"], metadata["reason"] = attempt.Number, retryAt, failureCode
		_, err := audit.SetAction("experiment.retry_scheduled").SetMetadata(metadata).Save(ctx)
		return err
	}

	experimentUpdate := experiment.Update().SetState(finalState).SetFinishedAt(finishedAt).SetNillableExitCode(assignment.ExitCode).
		SetNillableStartedAt(assignment.StartedAt).SetNillableLogTail(assignment.LogTail).SetMetrics(metrics).SetEstimatedCostMilli(0).
		SetBudgetFinalizedAt(now).SetProviderStatus("finished").ClearLeaseOwner().ClearLeaseExpiresAt()
	metadata["state"] = finalState
	if assignment.ExitCode != nil {
		metadata["exit_code"] = *assignment.ExitCode
	}
	if failureCode != "" {
		experimentUpdate.SetFailureCode(failureCode).SetFailureReason(failureReason)
		metadata["failure_code"] = failureCode
	} else {
		// An emergency stop writes its code before the run ends. A run that had
		// already succeeded must not keep it.
		experimentUpdate.ClearFailureCode().ClearFailureReason()
	}
	if _, err := experimentUpdate.Save(ctx); err != nil {
		return err
	}
	if err := releaseReservation(ctx, tx.Client(), experiment); err != nil {
		return err
	}
	_, err := audit.SetAction("experiment.finalized").SetMetadata(metadata).Save(ctx)
	return err
}

// recordStartError shows why the last tick made no progress. The run stays
// active, so the next tick tries again. A run that another reconciler settled in
// the meantime does not get the error.
func (s *Service) recordStartError(ctx context.Context, assignment *ent.CloudSSHAssignment, cause error) error {
	if cause == nil {
		return nil
	}
	_, err := s.client.CloudSSHAssignment.Update().
		Where(cloudsshassignment.IDEQ(assignment.ID), cloudsshassignment.FinishedAtIsNil()).
		SetLastError(storableText(strings.TrimSpace(cause.Error()))).Save(ctx)
	return err
}

// permanentStartFailure reports a start command that exited 127 before it
// had a pid. The host wrapper uses that status when cd fails or the shell
// cannot find a command. Dial and timeout errors stay retryable until the
// provisioning deadline.
func permanentStartFailure(err error) bool {
	_, ok := startExitCode(err)
	return ok
}

func startExitCode(err error) (int, bool) {
	if err == nil {
		return 0, false
	}
	if exitStatus(err) == 127 || strings.Contains(err.Error(), "exit status 127") {
		return 127, true
	}
	return 0, false
}

func exitStatus(err error) int {
	if err == nil {
		return 0
	}
	var execErr *exec.ExitError
	if errors.As(err, &execErr) {
		return execErr.ExitCode()
	}
	var sshErr *ssh.ExitError
	if errors.As(err, &sshErr) {
		return sshErr.ExitStatus()
	}
	return 0
}

func (s *Service) dialNode(ctx context.Context, node *ent.CloudSSHNode) (Conn, error) {
	credential, err := DecryptCredential(s.box, node.CredentialCiphertext)
	if err != nil {
		return nil, err
	}
	conn, _, err := s.openNode(ctx, Target{Host: node.SSHHost, Port: node.SSHPort, User: node.SSHUser}, credential, node.HostKeyFingerprint)
	if err == ErrHostKeyChanged {
		_, _ = node.Update().SetStatus(cloudsshnode.StatusHostKeyChanged).Save(ctx)
	}
	return conn, err
}

func workloadSpec(assignment *ent.CloudSSHAssignment, experiment *ent.Experiment, node *ent.CloudSSHNode) remoteWorkload {
	image := snapshotString(experiment.EnvironmentSnapshot, "image_uuid")
	cpuLimit := snapshotInt(experiment.ResourceSnapshot, "cpu_to")
	if cpuLimit <= 0 {
		cpuLimit = defaultCPULimit
	}
	memoryGB := snapshotInt(experiment.ResourceSnapshot, "memory_to_gb")
	if memoryGB <= 0 {
		memoryGB = defaultMemoryGB
	}
	command := experiment.Command
	argv := append([]string(nil), experiment.Argv...)
	if experiment.ExecutionMode == executioncmd.ModeArgv {
		command = ""
	} else {
		argv = nil
	}
	return remoteWorkload{
		AssignmentID: assignment.PublicID.String(), Image: image, ExecutionMode: string(experiment.ExecutionMode),
		Command: command, Argv: argv, WorkingDir: snapshotString(experiment.EnvironmentSnapshot, "working_directory"),
		GPUUUID: inventoryGPUUUID(node.Inventory), CPULimit: cpuLimit,
		MemoryLimitBytes: int64(memoryGB) << 30, RemoteDir: assignment.RemoteDir, GraceSeconds: experiment.TerminationGraceSeconds,
		Network: inventoryDockerNetwork(node.Inventory), DatasetEnv: snapshotDatasetEnv(experiment.EnvironmentSnapshot),
	}
}

func shouldTimeout(assignment *ent.CloudSSHAssignment, experiment *ent.Experiment, now time.Time) bool {
	if assignment.State != cloudsshassignment.StateRunning || assignment.DeadlineAt == nil {
		return false
	}
	if now.Before(*assignment.DeadlineAt) {
		return false
	}
	return experiment.TimeoutExtendedAt != nil || experiment.TimeoutExtensionSeconds == 0
}

func stopReason(experiment *ent.Experiment, assignment *ent.CloudSSHAssignment, now time.Time) string {
	if experiment.FailureCode != nil && *experiment.FailureCode == "emergency_stop" {
		return "emergency"
	}
	if experiment.DesiredState == "cancelled" || (assignment.StopReason != nil && *assignment.StopReason == "emergency") {
		if assignment.StopReason != nil && *assignment.StopReason == "emergency" {
			return "emergency"
		}
		return "cancelled"
	}
	if assignment.DeadlineAt != nil && !now.Before(*assignment.DeadlineAt) {
		return "timeout"
	}
	if assignment.StopReason != nil {
		return *assignment.StopReason
	}
	return "cancelled"
}

// sshCloudResult maps how a run ended to the assignment state, failure code, and
// failure reason. exitCode is nil when the host has no exit status for it.
func sshCloudResult(experiment *ent.Experiment, exitCode *int, reason string) (cloudsshassignment.State, string, string) {
	if experiment.DesiredState == "cancelled" || reason == "cancelled" || reason == "emergency" {
		code, message := cancellationResult(experiment, reason)
		return cloudsshassignment.StateCancelled, code, message
	}
	switch reason {
	case "timeout":
		return cloudsshassignment.StateTimedOut, "runtime_timeout", "experiment exceeded its extended runtime deadline"
	case provisionTimeout:
		return cloudsshassignment.StateFailed, provisionTimeout, "Cloud SSH workload did not start before the provisioning deadline"
	case "oom":
		return cloudsshassignment.StateFailed, "oom", "the workload was terminated after exhausting GPU or host memory"
	}
	if exitCode == nil {
		return cloudsshassignment.StateFailed, "command_failed", "experiment command ended without recording an exit status: it was killed, the host restarted, or the command itself ended the shell (exit, exec, set -e)"
	}
	if *exitCode == 0 {
		return cloudsshassignment.StateSucceeded, "", ""
	}
	return cloudsshassignment.StateFailed, "command_failed", fmt.Sprintf("experiment command exited with code %d", *exitCode)
}

func cancellationResult(experiment *ent.Experiment, reason string) (string, string) {
	if reason == "emergency" || (experiment.FailureCode != nil && *experiment.FailureCode == "emergency_stop") {
		return "emergency_stop", "experiment was stopped by the Owner emergency action"
	}
	return "cancelled", "experiment was cancelled by an authorized request"
}

// experimentActive reports whether an Experiment occupies a concurrency slot.
// These are the states the scheduler counts. Reconcile must act on all of them:
// one that it skipped would keep its slot forever.
func experimentActive(experiment *ent.Experiment) bool {
	switch experiment.State {
	case "provisioning", "running", "cancelling", "collecting":
		return true
	default:
		return false
	}
}

func assignmentTerminal(state cloudsshassignment.State) bool {
	switch state {
	case cloudsshassignment.StateSucceeded, cloudsshassignment.StateFailed, cloudsshassignment.StateCancelled, cloudsshassignment.StateTimedOut, cloudsshassignment.StateLost:
		return true
	default:
		return false
	}
}

func releaseReservation(ctx context.Context, client *ent.Client, experiment *ent.Experiment) error {
	if experiment.ReservedCostMilli == 0 {
		return nil
	}
	period := ""
	reservation, err := client.BudgetEntry.Query().Where(budgetentry.ExperimentIDEQ(experiment.ID), budgetentry.KindEQ("reservation")).
		Order(ent.Desc(budgetentry.FieldID)).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	if err == nil {
		period = reservation.Period
	}
	_, err = client.BudgetEntry.Create().SetTenantID(experiment.TenantID).SetProjectID(experiment.ProjectID).SetExperimentID(experiment.ID).
		SetPeriod(period).SetKind("release").SetAmountMilli(-experiment.ReservedCostMilli).
		SetDescription("Cloud SSH reservation release").Save(ctx)
	return err
}

func textOf(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func snapshotInt(snapshot map[string]any, key string) int {
	return anyInt(snapshot[key])
}
