package sshcloud

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/XR-Lee/Gemcp/internal/executioncmd"
)

func startHostProcess(ctx context.Context, conn Conn, spec remoteWorkload) (string, error) {
	if err := validateHostSpec(spec); err != nil {
		return "", err
	}
	outputDir := spec.RemoteDir + "/outputs"
	// Only this command creates the run directory. A start script that reaches
	// the host after the run was settled finds no directory and launches nothing.
	if _, err := conn.Run(ctx, "umask 077; mkdir -p "+shellQuote(outputDir), 4<<10); err != nil {
		return "", fmt.Errorf("create observer output directory: %w", err)
	}
	output, err := conn.Run(ctx, "sh -lc "+shellQuote(hostStartScript(spec)), 8<<10)
	if err != nil {
		return "", fmt.Errorf("start host process: %w", err)
	}
	pid := parseHostPID(output)
	if pid == "" {
		return "", fmt.Errorf("host process started without a pid")
	}
	return pid, nil
}

func inspectHostProcess(ctx context.Context, conn Conn, spec remoteWorkload, pid string) (remoteState, error) {
	output, err := conn.Run(ctx, "sh -lc "+shellQuote(hostStatusScript(spec, pid)), maxCommandOutput)
	if err != nil {
		return remoteState{}, err
	}
	return parseHostStatus(output)
}

func logsHostProcess(ctx context.Context, conn Conn, spec remoteWorkload) (string, error) {
	output, err := conn.Run(ctx, "sh -lc "+shellQuote("echo gemcp-host-logs; tail -c "+strconv.Itoa(maxLogTailBytes)+" "+shellQuote(spec.RemoteDir+"/log")+" 2>/dev/null || true"), maxLogTailBytes+64)
	if err != nil {
		return "", err
	}
	return trimHostMarker(output, "gemcp-host-logs"), nil
}

// stopHostProcess returns nil only when no process of the run is left on the
// host. Any error means the workload may still be running.
func stopHostProcess(ctx context.Context, conn Conn, spec remoteWorkload, pid string, graceSeconds int) error {
	if graceSeconds < 0 || graceSeconds > 3600 {
		graceSeconds = 5
	}
	_, err := conn.Run(ctx, "sh -lc "+shellQuote(hostStopScript(spec, pid, graceSeconds)), 8<<10)
	return err
}

// cleanupHostProcess deletes the run directory, which holds the only copy of
// the exit status and final log until they are committed. Call it only after
// that commit. A settled run is never reconciled again, so the removal outlives
// a cancelled ctx, and a failure is logged instead of retried.
func cleanupHostProcess(ctx context.Context, conn Conn, spec remoteWorkload) {
	if !strings.HasPrefix(spec.RemoteDir, "/var/tmp/gemcp/") {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if _, err := conn.Run(ctx, "rm -rf "+shellQuote(spec.RemoteDir), 4<<10); err != nil {
		slog.Warn("Cloud SSH run directory was not removed", "assignment_id", spec.AssignmentID, "directory", spec.RemoteDir, "error", err)
	}
}

func validateHostSpec(spec remoteWorkload) error {
	if _, err := executioncmd.Validate(executioncmd.Spec{Mode: spec.ExecutionMode, Command: spec.Command, Argv: spec.Argv}); err != nil {
		return fmt.Errorf("workload execution specification is invalid: %w", err)
	}
	if len(strings.ReplaceAll(spec.AssignmentID, "-", "")) < 16 || !strings.HasPrefix(spec.RemoteDir, "/var/tmp/gemcp/") || strings.ContainsAny(spec.RemoteDir, ",\x00") {
		return fmt.Errorf("host observer specification is invalid")
	}
	if spec.WorkingDir != "" && (!strings.HasPrefix(spec.WorkingDir, "/") || strings.ContainsAny(spec.WorkingDir, "\x00")) {
		return fmt.Errorf("working directory must be an absolute path")
	}
	for _, env := range spec.DatasetEnv {
		if _, ok := sanitizeDatasetEnv(env.Name, env.Value); !ok {
			return fmt.Errorf("dataset environment variable is invalid")
		}
	}
	return nil
}

// hostStartScript launches the workload at most once per run directory. It
// claims the pid file before the launch, so a start command that is sent again,
// after a lost SSH reply or a failed database write, reports the recorded pid
// instead of starting a second process.
func hostStartScript(spec remoteWorkload) string {
	cwd := spec.WorkingDir
	command := hostCommand(spec)
	// The nested `sh -lc` does not inherit `dir`; pin the exit file to the
	// assignment directory or the wrapper writes /exit and fails after a
	// successful command.
	inner := command + "; echo $? > " + shellQuote(spec.RemoteDir+"/exit")
	quotedInner := shellQuote(inner)
	return `
echo gemcp-host-start
dir=` + shellQuote(spec.RemoteDir) + `
pid=$(tr -d ' \n' < "$dir/pid" 2>/dev/null || true)
if [ -z "$pid" ]; then
  umask 077
  if [ -n ` + shellQuote(cwd) + ` ]; then
    cd ` + shellQuote(cwd) + ` || exit 127
  else
    cd "${HOME:-/}" || exit 127
  fi
  export GEMCP_OUTPUT_DIR="$dir/outputs"
` + hostDatasetExports(spec) + `  if (set -C; : >"$dir/pid") 2>/dev/null; then
    if command -v setsid >/dev/null 2>&1; then
      setsid sh -lc ` + quotedInner + ` </dev/null >"$dir/log" 2>&1 &
    else
      nohup sh -lc ` + quotedInner + ` </dev/null >"$dir/log" 2>&1 &
    fi
    pid=$!
    printf '%s\n' "$pid" >"$dir/pid"
    sed 's/^.*) //' "/proc/$pid/stat" 2>/dev/null | cut -d ' ' -f 20 >"$dir/born"
  fi
fi
printf 'PID %s\n' "$pid"
`
}

// hostLivenessScript reads the pid of the run in $dir and defines alive, which
// succeeds while any process of the run is left. The wrapper shell can die
// before the command it started, so its whole process group counts. Zombies do
// not, because a container without an init that reaps keeps them forever. A pid
// whose start time differs from the recorded one was reused after a restart and
// belongs to somebody else. Hosts without /proc or awk fall back to kill -0.
func hostLivenessScript(pid string) string {
	return `pid=$(tr -d ' \n' < "$dir/pid" 2>/dev/null || true)
if [ -z "$pid" ]; then
  pid=` + shellQuote(pid) + `
fi
alive() {
  [ -n "$pid" ] || return 1
  verdict=$(cat /proc/[0-9]*/stat 2>/dev/null | awk -v pid="$pid" -v born="$(cat "$dir/born" 2>/dev/null)" '
    { id = $1; sub(/^.*\) /, "") }
    id == pid && born != "" && $20 != born { reused = 1 }
    (id == pid || $3 == pid) && $1 != "Z" && $1 != "X" { found = 1 }
    END { if (NR) print ((found && !reused) ? "yes" : "no") }' 2>/dev/null)
  case $verdict in
    yes) return 0 ;;
    no) return 1 ;;
  esac
  kill -0 -"$pid" 2>/dev/null || kill -0 "$pid" 2>/dev/null
}
`
}

func hostStatusScript(spec remoteWorkload, pid string) string {
	return `
echo gemcp-host-status
dir=` + shellQuote(spec.RemoteDir) + `
` + hostLivenessScript(pid) + `if [ ! -s "$dir/exit" ] && alive; then
  printf 'RUNNING %s\n' "$pid"
else
  code=$(tr -d ' \n' < "$dir/exit" 2>/dev/null || true)
  printf 'STOPPED %s\n' "${code:-unknown}"
fi
`
}

// hostStopScript exits non-zero while a process of the run survives. It takes
// the pid file first when nothing has: a start command that is still on its way
// then cannot launch the workload after this script reported that it is gone.
func hostStopScript(spec remoteWorkload, pid string, graceSeconds int) string {
	return `
echo gemcp-host-stop
dir=` + shellQuote(spec.RemoteDir) + `
(set -C; : >"$dir/pid") 2>/dev/null || [ -s "$dir/pid" ] || sleep 1
` + hostLivenessScript(pid) + `if alive; then
  kill -TERM -"$pid" 2>/dev/null || kill -TERM "$pid" 2>/dev/null || true
  i=0
  while [ "$i" -lt ` + strconv.Itoa(graceSeconds) + ` ] && kill -0 "$pid" 2>/dev/null; do
    sleep 1
    i=$((i+1))
  done
  kill -KILL -"$pid" 2>/dev/null || kill -KILL "$pid" 2>/dev/null || true
  i=0
  while alive; do
    if [ "$i" -ge 5 ]; then
      echo "process group $pid is still running after SIGKILL" >&2
      exit 1
    fi
    sleep 1
    i=$((i+1))
  done
fi
exit 0
`
}

func hostCommand(spec remoteWorkload) string {
	if spec.ExecutionMode == executioncmd.ModeArgv {
		return joinQuoted(spec.Argv)
	}
	return spec.Command
}

func hostDatasetExports(spec remoteWorkload) string {
	if len(spec.DatasetEnv) == 0 {
		return ""
	}
	var builder strings.Builder
	for _, env := range spec.DatasetEnv {
		builder.WriteString("export " + env.Name + "=" + shellQuote(env.Value) + "\n")
	}
	return builder.String()
}

func parseHostPID(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(line, "PID "); ok {
			pid := strings.TrimSpace(after)
			if _, err := strconv.ParseUint(pid, 10, 31); err != nil {
				return ""
			}
			return pid
		}
	}
	return ""
}

// parseHostStatus returns an error when the output holds no verdict. The caller
// has to ask again: an exit status the host never reported must not end a run.
func parseHostStatus(raw string) (remoteState, error) {
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "RUNNING":
			return remoteState{Running: true}, nil
		case "STOPPED":
			var result remoteState
			if code, err := strconv.Atoi(fields[1]); err == nil {
				result.ExitCode = &code
			}
			return result, nil
		}
	}
	return remoteState{}, errors.New("host process status could not be read")
}

func trimHostMarker(raw, marker string) string {
	lines := strings.Split(raw, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == marker {
			return strings.Join(lines[i+1:], "\n")
		}
	}
	return raw
}
