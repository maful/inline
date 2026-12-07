package process

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/maful/inline/internal/procfile"
)

func TestSupervisorCapturesOutputAndExit(t *testing.T) {
	supervisor := newSupervisor([]procfile.Process{
		{Name: "one", Command: "printf 'stdout line\\n'; printf 'stderr line\\n' >&2"},
	}, "/bin/sh", false)
	supervisor.StartAll()
	t.Cleanup(supervisor.StopAll)

	deadline := time.After(3 * time.Second)
	var lines []string
	for {
		select {
		case event := <-supervisor.Events():
			if event.State == Running && event.PID <= 0 {
				t.Fatalf("running event PID = %d, want a positive PID", event.PID)
			}
			if event.Line != "" {
				lines = append(lines, event.Line)
			}
			if event.State == Failed {
				t.Fatalf("process failed: %v", event.Err)
			}
			if event.State == Exited {
				output := strings.Join(lines, "\n")
				if !strings.Contains(output, "stdout line") || !strings.Contains(output, "stderr line") {
					t.Fatalf("captured output = %q", output)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for process to exit")
		}
	}
}

func TestSupervisorRunsCommandsInDir(t *testing.T) {
	dir := t.TempDir()
	want, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}
	supervisor := newSupervisor([]procfile.Process{{Name: "where", Command: "pwd -P; printf '%s\\n' \"$PWD\""}}, "/bin/sh", false)
	supervisor.dir = dir
	supervisor.StartAll()
	t.Cleanup(supervisor.StopAll)

	deadline := time.After(3 * time.Second)
	var lines []string
	for {
		select {
		case event := <-supervisor.Events():
			if event.Line != "" {
				lines = append(lines, event.Line)
			}
			if event.State == Failed {
				t.Fatalf("process failed: %v", event.Err)
			}
			if event.State == Exited {
				if len(lines) < 2 {
					t.Fatalf("output = %q, want physical directory and $PWD", lines)
				}
				if lines[0] != want {
					t.Fatalf("pwd -P = %q, want %q", lines[0], want)
				}
				// Shells may canonicalize $PWD, so compare resolved paths.
				gotPWD, err := filepath.EvalSymlinks(lines[1])
				if err != nil || gotPWD != want {
					t.Fatalf("$PWD = %q, want it to resolve to %q", lines[1], want)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for process to exit")
		}
	}
}

func TestSupervisorSetsPort(t *testing.T) {
	t.Setenv("PORT", "9999")
	tests := []struct {
		name string
		port int
		want string
	}{
		{name: "assigned port replaces inherited", port: 5200, want: "5200"},
		{name: "no port keeps inherited", port: 0, want: "9999"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			supervisor := newSupervisor([]procfile.Process{{Name: "port", Command: `printf '%s\n' "$PORT"`, Port: test.port}}, "/bin/sh", false)
			supervisor.StartAll()
			t.Cleanup(supervisor.StopAll)

			deadline := time.After(3 * time.Second)
			var lines []string
			for {
				select {
				case event := <-supervisor.Events():
					if event.Line != "" {
						lines = append(lines, event.Line)
					}
					if event.State == Failed {
						t.Fatalf("process failed: %v", event.Err)
					}
					if event.State == Exited {
						if len(lines) != 1 || lines[0] != test.want {
							t.Fatalf("$PORT output = %q, want %q", lines, test.want)
						}
						return
					}
				case <-deadline:
					t.Fatal("timed out waiting for process to exit")
				}
			}
		})
	}
}

func TestReadOutputLinesTruncatesAndContinues(t *testing.T) {
	input := strings.Repeat("a", MaxOutputLineBytes+1024) + "\nafter\r\npartial"
	var lines []string
	if err := readOutputLines(strings.NewReader(input), func(line string) {
		lines = append(lines, line)
	}); err != nil {
		t.Fatalf("read output: %v", err)
	}

	if len(lines) != 3 {
		t.Fatalf("captured %d lines, want 3", len(lines))
	}
	if len(lines[0]) != MaxOutputLineBytes || !strings.HasSuffix(lines[0], truncationMarker) {
		t.Fatalf("truncated line length/suffix = %d/%q", len(lines[0]), lines[0][len(lines[0])-len(truncationMarker):])
	}
	if lines[1] != "after" || lines[2] != "partial" {
		t.Fatalf("lines after oversized output = %q, want [after partial]", lines[1:])
	}
}

func TestSupervisorDrainsOutputAfterOversizedLine(t *testing.T) {
	supervisor := newSupervisor([]procfile.Process{{
		Name:    "large",
		Command: `awk 'BEGIN { for (i = 0; i < 1048576; i++) printf "a"; printf "\nafter\n" }'`,
	}}, "/bin/sh", false)
	supervisor.StartAll()
	t.Cleanup(supervisor.StopAll)

	deadline := time.After(5 * time.Second)
	var lines []string
	for {
		select {
		case event := <-supervisor.Events():
			if event.Line != "" {
				lines = append(lines, event.Line)
			}
			if event.State == Failed {
				t.Fatalf("process failed: %v", event.Err)
			}
			if event.State == Exited {
				if len(lines) != 2 {
					t.Fatalf("captured %d lines, want 2", len(lines))
				}
				if len(lines[0]) != MaxOutputLineBytes || lines[1] != "after" {
					t.Fatalf("captured line lengths/content = %d/%q", len(lines[0]), lines[1:])
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for process to drain oversized output and exit")
		}
	}
}

func TestEventQueueHasBoundedPayloadCapacity(t *testing.T) {
	supervisor := newSupervisor(nil, "/bin/sh", false)
	if got := cap(supervisor.events); got != eventBufferSize {
		t.Fatalf("event queue capacity = %d, want %d", got, eventBufferSize)
	}
	if got := cap(supervisor.events) * MaxOutputLineBytes; got != 16*1024*1024 {
		t.Fatalf("maximum queued line payload = %d, want 16 MiB", got)
	}
}

func TestOutputDoesNotBlockWhenEventQueueIsFull(t *testing.T) {
	supervisor := newSupervisor(nil, "/bin/sh", false)
	for range cap(supervisor.events) {
		supervisor.events <- Event{State: Running}
	}

	done := make(chan bool, 1)
	go func() {
		done <- supervisor.sendOutputLine(Event{Line: "overflow"})
	}()
	select {
	case sent := <-done:
		if sent {
			t.Fatal("output was accepted by a full event queue")
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("sending output blocked on a full event queue")
	}
}

func TestStopAllTerminatesProcessGroup(t *testing.T) {
	supervisor := newSupervisor([]procfile.Process{{Name: "long", Command: "sleep 30"}}, "/bin/sh", false)
	supervisor.StartAll()

	deadline := time.After(3 * time.Second)
	for {
		select {
		case event := <-supervisor.Events():
			if event.State == Running {
				pgid, err := syscall.Getpgid(event.PID)
				if err != nil {
					t.Fatalf("Getpgid(%d): %v", event.PID, err)
				}
				if pgid != event.PID {
					t.Fatalf("process group = %d, want session leader PID %d", pgid, event.PID)
				}
				started := time.Now()
				supervisor.StopAll()
				if elapsed := time.Since(started); elapsed > 3*time.Second {
					t.Fatalf("StopAll() took %s", elapsed)
				}
				if supervisor.anyRunning() {
					t.Fatal("process is still running after StopAll()")
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for process to start")
		}
	}
}

func TestRestartReplacesSelectedProcess(t *testing.T) {
	supervisor := newSupervisor([]procfile.Process{
		{Name: "long", Command: "trap 'exit 0' TERM; while :; do sleep 1; done"},
		{Name: "other", Command: "trap 'exit 0' TERM; while :; do sleep 1; done"},
	}, "/bin/sh", false)
	supervisor.StartAll()
	t.Cleanup(supervisor.StopAll)

	first := waitForProcessEvent(t, supervisor.Events(), func(event Event) bool {
		return event.Index == 0 && event.State == Running
	})
	if first.Generation != 1 {
		t.Fatalf("first generation = %d, want 1", first.Generation)
	}
	other := waitForProcessEvent(t, supervisor.Events(), func(event Event) bool {
		return event.Index == 1 && event.State == Running
	})

	started := time.Now()
	supervisor.Restart(0)
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("Restart() took %s", elapsed)
	}

	var sawStopping, sawStarting bool
	second := waitForProcessEvent(t, supervisor.Events(), func(event Event) bool {
		if event.Index != 0 {
			return false
		}
		if event.State == Failed {
			t.Fatalf("restart emitted failed state: %v", event.Err)
		}
		switch event.State {
		case Stopping:
			sawStopping = true
		case Starting:
			sawStarting = true
			if event.Line != "inline: restarting…" {
				t.Fatalf("restart line = %q", event.Line)
			}
		}
		return event.State == Running && event.Generation == 2
	})

	if !sawStopping || !sawStarting {
		t.Fatalf("restart states: stopping=%t, starting=%t", sawStopping, sawStarting)
	}
	if second.PID == first.PID {
		t.Fatalf("restarted PID = %d, want a PID different from %d", second.PID, first.PID)
	}
	if err := syscall.Kill(-first.PID, 0); err != syscall.ESRCH {
		t.Fatalf("old process group still exists: kill(-%d, 0) = %v", first.PID, err)
	}
	otherItem := &supervisor.processes[1]
	otherItem.mu.Lock()
	otherPID := 0
	if otherItem.command != nil && otherItem.command.Process != nil {
		otherPID = otherItem.command.Process.Pid
	}
	otherGeneration := otherItem.generation
	otherState := otherItem.state
	otherItem.mu.Unlock()
	if otherState != Running || otherPID != other.PID || otherGeneration != 1 {
		t.Fatalf("other process changed: state=%q, pid=%d, generation=%d", otherState, otherPID, otherGeneration)
	}
}

func TestSupervisorStoresLifecycleState(t *testing.T) {
	const loop = "trap 'exit 0' TERM; while :; do sleep 1; done"
	supervisor := newSupervisor([]procfile.Process{
		{Name: "long", Command: loop},
		{Name: "clean", Command: "exit 0"},
		{Name: "broken", Command: "exit 3"},
	}, "/bin/sh", false)

	for index := range supervisor.processes {
		assertStoredState(t, supervisor, index, notStarted, 0)
	}

	supervisor.StartAll()
	t.Cleanup(supervisor.StopAll)
	pending := map[int]State{0: Running, 1: Exited, 2: Failed}
	waitForProcessEvent(t, supervisor.Events(), func(event Event) bool {
		if pending[event.Index] == event.State {
			delete(pending, event.Index)
		}
		return len(pending) == 0
	})
	assertStoredState(t, supervisor, 0, Running, 1)
	assertStoredState(t, supervisor, 1, Exited, 1)
	assertStoredState(t, supervisor, 2, Failed, 1)

	supervisor.Restart(0)
	assertStoredState(t, supervisor, 0, Running, 2)

	supervisor.StopAll()
	assertStoredState(t, supervisor, 0, Exited, 2)
}

func TestSupervisorStoresFailedStateWhenStartFails(t *testing.T) {
	supervisor := newSupervisor(
		[]procfile.Process{{Name: "missing", Command: "true"}},
		filepath.Join(t.TempDir(), "no-such-shell"),
		false,
	)
	supervisor.StartAll()
	t.Cleanup(supervisor.StopAll)

	failed := waitForProcessEvent(t, supervisor.Events(), func(event Event) bool {
		return event.State == Failed
	})
	if failed.Err == nil {
		t.Fatal("failed start event has no error")
	}
	assertStoredState(t, supervisor, 0, Failed, 1)
}

func TestStartAllLeavesLiveProcessAlone(t *testing.T) {
	supervisor := newSupervisor([]procfile.Process{
		{Name: "long", Command: "trap 'exit 0' TERM; while :; do sleep 1; done"},
	}, "/bin/sh", false)
	supervisor.StartAll()
	t.Cleanup(supervisor.StopAll)
	running := waitForProcessEvent(t, supervisor.Events(), func(event Event) bool {
		return event.State == Running
	})

	supervisor.StartAll()

	assertStoredState(t, supervisor, 0, Running, 1)
	item := &supervisor.processes[0]
	item.mu.Lock()
	pid := item.command.Process.Pid
	item.mu.Unlock()
	if pid != running.PID {
		t.Fatalf("stored pid after second StartAll = %d, want the original %d", pid, running.PID)
	}
	select {
	case event := <-supervisor.Events():
		t.Fatalf("second StartAll emitted %+v, want no event", event)
	case <-time.After(100 * time.Millisecond):
	}
}

// assertStoredState checks the supervisor's own record, including the
// invariant that command and done exist exactly while a process is live.
func assertStoredState(t *testing.T, supervisor *Supervisor, index int, want State, wantGeneration uint64) {
	t.Helper()
	item := &supervisor.processes[index]
	item.mu.Lock()
	state := item.state
	generation := item.generation
	hasCommand := item.command != nil
	hasDone := item.done != nil
	item.mu.Unlock()

	if state != want || generation != wantGeneration {
		t.Fatalf("process %d: state=%q generation=%d, want %q generation %d", index, state, generation, want, wantGeneration)
	}
	live := want == Starting || want.alive()
	if hasCommand != live || hasDone != live {
		t.Fatalf("process %d in state %q: command set=%t, done set=%t, want both %t", index, state, hasCommand, hasDone, live)
	}
}

func TestRestartDuringRestartIsDropped(t *testing.T) {
	supervisor := newSupervisor([]procfile.Process{
		{Name: "slow-stop", Command: "trap 'sleep 0.3; exit 0' TERM; echo ready; while :; do sleep 1; done"},
	}, "/bin/sh", false)
	supervisor.StartAll()
	t.Cleanup(supervisor.StopAll)
	// Wait for the trap to be installed so the stop takes its full 0.3s.
	waitForProcessEvent(t, supervisor.Events(), func(event Event) bool {
		return event.Generation == 1 && event.Line == "ready"
	})

	first := make(chan struct{})
	go func() {
		defer close(first)
		supervisor.Restart(0)
	}()
	waitForProcessEvent(t, supervisor.Events(), func(event Event) bool {
		return event.State == Stopping
	})

	started := time.Now()
	supervisor.Restart(0)
	supervisor.Restart(0)
	if elapsed := time.Since(started); elapsed > 100*time.Millisecond {
		t.Fatalf("restarts during a restart took %s, want an immediate return", elapsed)
	}

	<-first
	assertStoredState(t, supervisor, 0, Running, 2)
	restartLines := 0
	for drained := false; !drained; {
		select {
		case event := <-supervisor.Events():
			if event.State == Failed {
				t.Fatalf("restart emitted failed state: %v", event.Err)
			}
			if event.Line == "inline: restarting…" {
				restartLines++
			}
		case <-time.After(100 * time.Millisecond):
			drained = true
		}
	}
	if restartLines != 1 {
		t.Fatalf("restart lines = %d, want 1", restartLines)
	}
	assertStoredState(t, supervisor, 0, Running, 2)
}

func TestStopAllReturnsWhenRestartIsBlockedOnFullEventQueue(t *testing.T) {
	supervisor := newSupervisor([]procfile.Process{{Name: "chatty", Command: "yes"}}, "/bin/sh", false)
	supervisor.StartAll()

	// Nothing reads Events(), as after the UI has quit, so output fills it.
	deadline := time.Now().Add(3 * time.Second)
	for len(supervisor.events) < cap(supervisor.events) {
		if time.Now().After(deadline) {
			t.Fatal("event queue did not fill")
		}
		time.Sleep(5 * time.Millisecond)
	}
	item := &supervisor.processes[0]
	item.mu.Lock()
	pid := item.command.Process.Pid
	item.mu.Unlock()
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })

	// The restart holds the lifecycle lock while it reports Stopping.
	go supervisor.Restart(0)
	for {
		item.mu.Lock()
		state := item.state
		item.mu.Unlock()
		if state == Stopping {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("restart did not begin stopping the process")
		}
		time.Sleep(5 * time.Millisecond)
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		supervisor.StopAll()
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("StopAll hung behind a restart blocked on the full event queue")
	}

	deadline = time.Now().Add(2 * time.Second)
	for syscall.Kill(-pid, 0) != syscall.ESRCH {
		if time.Now().After(deadline) {
			t.Fatalf("process group %d is still running after StopAll", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStopAllAbortsStartBlockedOnFullEventQueue(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "spawned")
	supervisor := newSupervisor([]procfile.Process{{Name: "late", Command: "touch " + marker + "; sleep 5"}}, "/bin/sh", false)
	for range cap(supervisor.events) {
		supervisor.events <- Event{Line: "backlog"}
	}

	started := make(chan struct{})
	go func() {
		defer close(started)
		supervisor.StartAll()
	}()
	item := &supervisor.processes[0]
	deadline := time.Now().Add(3 * time.Second)
	for {
		item.mu.Lock()
		state := item.state
		item.mu.Unlock()
		if state == Starting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("start did not reach Starting")
		}
		time.Sleep(5 * time.Millisecond)
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		supervisor.StopAll()
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("StopAll hung behind a start blocked on the full event queue")
	}
	<-started

	assertStoredState(t, supervisor, 0, Failed, 1)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("command was spawned after shutdown began: stat = %v", err)
	}
}

func TestRestartStartsExitedProcess(t *testing.T) {
	supervisor := newSupervisor([]procfile.Process{{Name: "short", Command: "printf 'done\\n'"}}, "/bin/sh", false)
	supervisor.StartAll()
	t.Cleanup(supervisor.StopAll)

	waitForProcessEvent(t, supervisor.Events(), func(event Event) bool {
		return event.State == Exited && event.Generation == 1
	})
	supervisor.Restart(0)

	restarted := waitForProcessEvent(t, supervisor.Events(), func(event Event) bool {
		return event.State == Running && event.Generation == 2
	})
	if restarted.PID <= 0 {
		t.Fatalf("restarted PID = %d, want a positive PID", restarted.PID)
	}
}

func TestNewSupervisorUsesInteractiveUserShell(t *testing.T) {
	t.Setenv("SHELL", "/bin/zsh")

	supervisor := NewSupervisor([]procfile.Process{{Name: "alias", Command: "wngrok localhost:4242"}}, "/srv/app")
	command := supervisor.buildCommand(procfile.Process{Command: "wngrok localhost:4242"})
	if command.Dir != "/srv/app" {
		t.Fatalf("command dir = %q, want /srv/app", command.Dir)
	}
	if command.Path != "/bin/zsh" {
		t.Fatalf("command path = %q, want /bin/zsh", command.Path)
	}
	want := []string{"/bin/zsh", "-ic", "wngrok localhost:4242"}
	if strings.Join(command.Args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("command args = %q, want %q", command.Args, want)
	}
}

func TestInteractiveZshLoadsAliases(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh is not installed")
	}

	dotdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dotdir, ".zshrc"), []byte("alias wngrok='printf alias-loaded'\n"), 0o600); err != nil {
		t.Fatalf("write .zshrc: %v", err)
	}
	t.Setenv("ZDOTDIR", dotdir)

	supervisor := newSupervisor([]procfile.Process{{Name: "alias", Command: "wngrok"}}, zsh, true)
	supervisor.StartAll()
	t.Cleanup(supervisor.StopAll)

	deadline := time.After(3 * time.Second)
	var output strings.Builder
	for {
		select {
		case event := <-supervisor.Events():
			output.WriteString(event.Line)
			if event.State == Failed {
				t.Fatalf("aliased process failed: %v; output: %s", event.Err, output.String())
			}
			if event.State == Exited {
				if !strings.Contains(output.String(), "alias-loaded") {
					t.Fatalf("output = %q, want alias-loaded", output.String())
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for aliased process")
		}
	}
}

func waitForProcessEvent(t *testing.T, events <-chan Event, matches func(Event) bool) Event {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event := <-events:
			if matches(event) {
				return event
			}
		case <-timer.C:
			t.Fatal("timed out waiting for process event")
		}
	}
}
