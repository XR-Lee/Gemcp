package sshcloud

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
)

// newHostRun returns a workload whose scripts run on this machine through the
// local overlay, the same way Reconcile sends them over SSH.
func newHostRun(t *testing.T, command string) (Conn, remoteWorkload) {
	t.Helper()
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("host process tests need /proc")
	}
	conn, _, err := LocalDial(context.Background(), Target{Host: "127.0.0.1"}, Credential{Method: "password", Password: localProcessPassword}, "")
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	spec := remoteWorkload{AssignmentID: id, Command: command, WorkingDir: t.TempDir(), RemoteDir: "/var/tmp/gemcp/" + id}
	t.Cleanup(func() {
		if err := stopHostProcess(context.Background(), conn, spec, "", 0); err != nil {
			t.Errorf("stop leftover host process: %v", err)
		}
		cleanupHostProcess(context.Background(), conn, spec)
	})
	return conn, spec
}

func mustStart(t *testing.T, conn Conn, spec remoteWorkload) string {
	t.Helper()
	pid, err := startHostProcess(context.Background(), conn, spec)
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func hostStatus(t *testing.T, conn Conn, spec remoteWorkload) remoteState {
	t.Helper()
	state, err := inspectHostProcess(context.Background(), conn, spec, "")
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if condition() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func processAlive(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	_, fields, _ := strings.Cut(string(stat), ") ")
	return !strings.HasPrefix(fields, "Z")
}

func TestHostStartAdoptsTheExistingPID(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	conn, spec := newHostRun(t, "echo started >> "+shellQuote(marker)+"; sleep 67")
	want := mustStart(t, conn, spec)
	eventually(t, "the workload to start", func() bool { _, err := os.Stat(marker); return err == nil })
	if pid := mustStart(t, conn, spec); pid != want {
		t.Fatalf("second start = %s, want the running pid %s", pid, want)
	}

	// The process is found even when its working directory is gone, where a
	// fresh start would report exit 127.
	if err := os.RemoveAll(spec.WorkingDir); err != nil {
		t.Fatal(err)
	}
	if pid := mustStart(t, conn, spec); pid != want {
		t.Fatalf("start after the cwd was removed = %s, want %s", pid, want)
	}
	if body, _ := os.ReadFile(marker); strings.Count(string(body), "started") != 1 {
		t.Fatalf("the workload was started more than once: %q", body)
	}
}

// Two start commands can be in flight at once: one whose SSH reply was lost, and
// the one that the next tick sends.
func TestConcurrentHostStartsLaunchOnce(t *testing.T) {
	for range 5 {
		conn, spec := newHostRun(t, "true")
		if err := os.MkdirAll(spec.RemoteDir+"/outputs", 0o700); err != nil {
			t.Fatal(err)
		}
		// Every shell waits until all of them run. Without that they rarely
		// reach the claim together, and an unsafe one would go unnoticed.
		gate := t.TempDir()
		script := "cd " + shellQuote(gate) + "; : >$$; while [ ! -e open ]; do :; done" + hostStartScript(spec)
		pids := make([]string, 8)
		var wait sync.WaitGroup
		for i := range pids {
			wait.Go(func() {
				output, _ := conn.Run(t.Context(), "sh -lc "+shellQuote(script), maxCommandOutput)
				pids[i] = parseHostPID(output)
			})
		}
		eventually(t, "the start commands to line up", func() bool {
			waiting, _ := os.ReadDir(gate)
			return len(waiting) == len(pids)
		})
		if err := os.WriteFile(filepath.Join(gate, "open"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		wait.Wait()
		want := mustStart(t, conn, spec)
		for _, pid := range pids {
			if pid != "" && pid != want {
				t.Fatalf("the workload was launched more than once: %q", append(pids, want))
			}
		}
	}
}

func TestHostStartDoesNotRepeatAFinishedRun(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	conn, spec := newHostRun(t, "echo started >> "+shellQuote(marker)+"; sh -c 'exit 3'")
	pid := mustStart(t, conn, spec)
	eventually(t, "the workload to finish", func() bool { return !hostStatus(t, conn, spec).Running })
	if again := mustStart(t, conn, spec); again != pid {
		t.Fatalf("second start = %s, want the finished pid %s", again, pid)
	}
	if body, _ := os.ReadFile(marker); strings.Count(string(body), "started") != 1 {
		t.Fatalf("a finished workload was started again: %q", body)
	}
	if state := hostStatus(t, conn, spec); state.Running || state.ExitCode == nil || *state.ExitCode != 3 {
		t.Fatalf("status = %+v", state)
	}
}

func TestHostStartInAMissingDirectoryLeavesNothingBehind(t *testing.T) {
	conn, spec := newHostRun(t, "true")
	spec.WorkingDir = "/var/tmp/gemcp/does-not-exist"
	_, err := startHostProcess(context.Background(), conn, spec)
	if !permanentStartFailure(err) {
		t.Fatalf("missing working directory error = %v", err)
	}
	if _, err := os.Stat(spec.RemoteDir + "/pid"); !os.IsNotExist(err) {
		t.Fatalf("a start that never launched left a pid file: %v", err)
	}
}

func TestHostStopEndsTheWholeProcessGroup(t *testing.T) {
	child := filepath.Join(t.TempDir(), "child")
	conn, spec := newHostRun(t, `sh -c 'trap "" TERM; echo $$ > `+child+`; while :; do sleep 1; done'`)
	wrapper, err := strconv.Atoi(mustStart(t, conn, spec))
	if err != nil {
		t.Fatal(err)
	}
	childPID := 0
	eventually(t, "the child process", func() bool {
		body, _ := os.ReadFile(child)
		childPID, _ = strconv.Atoi(strings.TrimSpace(string(body)))
		return childPID != 0
	})

	// An earlier stop whose connection dropped after TERM leaves this behind:
	// the wrapper is gone, its child ignored the signal.
	if err := syscall.Kill(wrapper, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the wrapper to die", func() bool { return !processAlive(wrapper) })
	if state := hostStatus(t, conn, spec); !state.Running {
		t.Fatalf("a run with a live child was reported as stopped: %+v", state)
	}
	if err := stopHostProcess(context.Background(), conn, spec, strconv.Itoa(wrapper), 1); err != nil {
		t.Fatal(err)
	}
	if processAlive(childPID) {
		t.Fatal("stop reported success while the child was still running")
	}
	if state := hostStatus(t, conn, spec); state.Running || state.ExitCode != nil {
		t.Fatalf("a killed run has no exit status to report: %+v", state)
	}
}

func TestHostStopKeepsALateStartFromLaunching(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	conn, spec := newHostRun(t, "echo started >> "+shellQuote(marker))
	ctx := context.Background()
	lateStart := func() {
		t.Helper()
		output, err := conn.Run(ctx, "sh -lc "+shellQuote(hostStartScript(spec)), maxCommandOutput)
		if err != nil || parseHostPID(output) != "" {
			t.Fatalf("late start = %q err=%v", output, err)
		}
	}
	if err := os.MkdirAll(spec.RemoteDir+"/outputs", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := stopHostProcess(ctx, conn, spec, "", 0); err != nil {
		t.Fatal(err)
	}
	lateStart()
	cleanupHostProcess(ctx, conn, spec)
	lateStart()
	if _, err := os.Stat(spec.RemoteDir); !os.IsNotExist(err) {
		t.Fatalf("a late start recreated the run directory: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("the workload was launched after its stop was confirmed")
	}
}

func TestHostStopIgnoresAReusedPID(t *testing.T) {
	conn, spec := newHostRun(t, "true")
	stranger := exec.Command("sleep", "67")
	stranger.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := stranger.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stranger.Process.Kill(); _ = stranger.Wait() })
	pid := strconv.Itoa(stranger.Process.Pid)

	// After a host restart the recorded pid can belong to another process. Only
	// the start time tells them apart, and it is counted in 10 ms ticks.
	time.Sleep(50 * time.Millisecond)
	mustStart(t, conn, spec)
	eventually(t, "the workload to finish", func() bool { return !hostStatus(t, conn, spec).Running })
	for name, body := range map[string]string{"pid": pid, "exit": ""} {
		if err := os.WriteFile(filepath.Join(spec.RemoteDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if state := hostStatus(t, conn, spec); state.Running {
		t.Fatal("a process that is not the workload was reported as running")
	}
	if err := stopHostProcess(context.Background(), conn, spec, pid, 1); err != nil {
		t.Fatal(err)
	}
	if !processAlive(stranger.Process.Pid) {
		t.Fatal("stop killed a process that is not the workload")
	}
	if err := os.WriteFile(filepath.Join(spec.RemoteDir, "pid"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestHostStatusWithoutAVerdictIsAnError(t *testing.T) {
	for _, output := range []string{"", "gemcp-host-status", "Welcome to the cluster\nSTOPPED"} {
		if state, err := parseHostStatus(output); err == nil {
			t.Fatalf("parseHostStatus(%q) = %+v, want an error", output, state)
		}
	}
	state, err := parseHostStatus("gemcp-host-status\nSTOPPED unknown")
	if err != nil || state.Running || state.ExitCode != nil {
		t.Fatalf("missing exit status = %+v err=%v", state, err)
	}
	if pid := parseHostPID("gemcp-host-start\nPID "); pid != "" {
		t.Fatalf("empty pid = %q", pid)
	}
}

func TestEvidenceIsStorableInPostgres(t *testing.T) {
	// `tail -c` can cut a character in half, and a log may hold NUL bytes.
	got := truncateLog("\x88█ 50%\x00 done")
	if got != "�█ 50% done" {
		t.Fatalf("truncateLog() = %q", got)
	}
	long := truncateLog(strings.Repeat("█", maxLogTailBytes))
	if len(long) > maxLogTailBytes || strings.Trim(long, "█") != "" {
		t.Fatalf("truncated log has %d bytes and starts with %q", len(long), long[:4])
	}
	if got := parseMetricsJSON(`{"note":"a\u0000b"}`); len(got) != 0 {
		t.Fatalf("metrics with NUL = %#v", got)
	}
}
