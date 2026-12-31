package kick

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadySignal(t *testing.T) {
	for input, want := range map[string]bool{
		"ready\n": true, "ready\nignored\n": true, "ready 1025\n": false, "ready\r\n": false,
		"READY\n": false, "debug\nready\n": false, "\n": false, strings.Repeat("x", 500): false,
	} {
		s := &readySignal{reply: make(chan bool, 1)}
		for i := range input {
			if n, e := s.Write([]byte(input[i : i+1])); n != 1 || e != nil {
				t.Fatal("writer")
			}
		}
		if len(s.reply) != 1 || <-s.reply != want || s.n > len(readyLine) {
			t.Error("wrong child status", len(input))
		}
	}
}

func fixture(t *testing.T, body string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "example")
	if e := os.WriteFile(f, []byte("#!/bin/sh\n"+body+"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	return f
}

const waitForInput = "dd bs=1 count=1 of=/dev/null 2>/dev/null || exit 9\n"
const waiting = waitForInput + "echo ready\nexec cat >/dev/null\n"

func TestRelayLifetime(t *testing.T) {
	t.Setenv("SESSION_SHOULD_NOT_ESCAPE", "private")
	exe := fixture(t, "[ -z \"$SESSION_SHOULD_NOT_ESCAPE\" ] || exit 20\n[ \"$1\" = '--vetra-kick-relay' ] || exit 10\n"+waiting)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	r, e := startRelay(ctx, exe, t.TempDir(), time.Second)
	if e != nil || r.peer.pid < 2 || filepath.Base(r.peer.socket) != "relay.sock" {
		t.Fatal(e)
	}
	r.close()
	r.close()
	select {
	case <-r.done:
	default:
		t.Fatal("child still running")
	}
	for _, body := range []string{"exit 2", waitForInput + "echo 'ready 65536'\nexec cat >/dev/null", waitForInput + "exec cat >/dev/null"} {
		if a, err := startRelay(ctx, fixture(t, body), t.TempDir(), 150*time.Millisecond); a != nil || err != ErrRelay {
			t.Error("allowed malformed relay")
		}
	}
}

// A TLS failure is more informative than a later unreachable entry. Only the
// preflight may retry. Losing a ready relay must close the original session.
func TestSetupAttempts(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	for _, tc := range []struct {
		name, behavior string
		want           error
		attempts, runs int
	}{
		{"unavailable", "exit 2", ErrRelay, 3, 0},
		{"all entries stalled", "exit 5", ErrRelay, 5, 0},
		{"one stalled then TLS", "if test \"$n\" -eq 1; then exit 5; fi\nexit 3", ErrRoute, 4, 0},
		{"only TLS", "exit 3", ErrRoute, 3, 0},
		{"fifth ready", "if test \"$n\" -lt 5; then exit 5; fi\necho ready\nexec cat >/dev/null", nil, 5, 1},
		{"first route failed", "if test \"$n\" -eq 1; then exit 3; fi\nexit 2", ErrRoute, 3, 0},
		{"second ready", "if test \"$n\" -lt 2; then exit 2; fi\necho ready\nexec cat >/dev/null", nil, 2, 1},
		{"lost after start", "echo ready\nsleep .2\nexit 2", ErrLost, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			agent := filepath.Join(dir, "agent")
			count := filepath.Join(dir, "count")
			script := "#!/bin/sh\nset -eu\n" + waitForInput +
				"file=${0%/*}/count\n" +
				"echo trial >> \"$file\"\nn=$(wc -l < \"$file\")\n" + tc.behavior + "\n"
			if err := os.WriteFile(agent, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			runs := 0
			current := 1
			retry := func(n int) {
				if n != current+1 || runs != 0 {
					t.Fatal("unexpected progress after relay launch or out of sequence")
				}
				current = n
			}
			err := withProfile(root, func(home string) error {
				r, err := connect(ctx, agent, home, retry)
				if err != nil {
					return err
				}
				defer r.close()
				runs++
				if tc.want == ErrLost {
					select {
					case <-r.done:
						return ErrLost
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return nil
			})
			if current != tc.attempts {
				t.Fatal("wrong number of attempts shown")
			}
			actual, readErr := os.ReadFile(count)
			if readErr != nil || strings.Count(string(actual), "trial\n") != tc.attempts || runs != tc.runs || err != tc.want {
				t.Fatalf("unexpected attempts, started=%d err=%v read=%v", runs, err, readErr)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
				t.Fatal("temporary session remained")
			}
		})
	}
}

// The second setup can finish while the first is stalled. Neither one sees
// browser data until the losing process has been stopped.
// Only the setup timer is capped. The selected relay inherits cancellation
// from the owner, not a short-lived startup context.
func TestCandidateSetupLimits(t *testing.T) {
	for _, budget := range []time.Duration{setupBudget, 2 * time.Second} {
		var n atomic.Int32
		ctx, cancel := context.WithCancel(t.Context())
		spawn := func(life context.Context, exe, dir string, limit time.Duration) (*relay, error) {
			if limit <= 0 || limit > budget || limit > candidateBudget {
				t.Error("attempt exceeded setup budget")
			}
			if _, timed := life.Deadline(); timed {
				t.Error("setup timer leaks into active stream")
			}
			if n.Add(1) == 1 {
				return nil, ErrRoute
			}
			return fakeChild(life, "winner", nil), nil
		}
		r, err := choose(ctx, "fixture", t.TempDir(), nil, spawn, candidateDelay, budget)
		if err != nil || r == nil || n.Load() != 2 {
			cancel()
			t.Fatal("no retry after failed preflight", err)
		}
		cancel()
		select {
		case <-r.done:
		case <-time.After(time.Second):
			t.Error("owner cancellation left a child behind")
		}
		r.close()
	}
}

func TestSlowCandidateDoesNotBlockBrowser(t *testing.T) {
	parent := t.TempDir()
	first := make(chan string, 1)
	reaped := make(chan struct{})
	winnerDone := make(chan struct{}, 1)
	var started atomic.Int32
	start := func(ctx context.Context, exe, home string, limit time.Duration) (*relay, error) {
		if filepath.Dir(home) != parent || limit <= 0 || limit > 2*time.Second {
			t.Error("bad candidate scope")
		}
		st, err := os.Stat(home)
		if err != nil || st.Mode().Perm() != 0700 {
			t.Error("candidate directory not private")
		}
		switch started.Add(1) {
		case 1:
			first <- home
			<-ctx.Done()
			close(reaped)
			return nil, ErrRelay
		case 2:
			if <-first == home {
				t.Error("candidates shared a workspace")
			}
			return fakeChild(ctx, "winner", winnerDone), nil
		default:
			t.Error("unbounded candidates")
			return nil, ErrRelay
		}
	}
	r, e := choose(t.Context(), "fixture", parent, nil, start, 35*time.Millisecond, 2*time.Second)
	if e != nil || r.peer.socket != "winner" || started.Load() != 2 {
		t.Fatal("failed to choose a ready candidate", e)
	}
	defer r.close()
	select {
	case <-reaped:
	default:
		t.Fatal("other entry still active")
	}
	select {
	case <-r.done:
		t.Fatal("stopped the chosen connection")
	default:
	}
	r.close()
	select {
	case <-winnerDone:
	case <-time.After(time.Second):
		t.Fatal("winner leaked")
	}
}

func TestSimultaneousReadyReturnsOneChild(t *testing.T) {
	started := make(chan struct{})
	var live atomic.Int32
	stopped := make(chan struct{}, 2)
	spawn := func(ctx context.Context, exe, home string, left time.Duration) (*relay, error) {
		n := live.Add(1)
		if n == 2 {
			close(started)
		}
		select {
		case <-started:
		case <-ctx.Done():
			return nil, ErrRelay
		}
		return fakeChild(ctx, home, stopped), nil
	}
	r, e := choose(t.Context(), "fixture", t.TempDir(), nil, spawn, 10*time.Millisecond, time.Second)
	if e != nil || r == nil {
		t.Fatal(e)
	}
	defer r.close()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("losing child alive")
	}
	if live.Load() != 2 {
		t.Fatal("unexpected startup count")
	}
	select {
	case <-r.done:
		t.Fatal("both children stopped")
	default:
	}
	r.close()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("chosen child alive")
	}
}

func TestCandidateBudgetAndCancellation(t *testing.T) {
	for _, early := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		var total, running atomic.Int32
		spawn := func(ctx context.Context, exe, home string, left time.Duration) (*relay, error) {
			running.Add(1)
			defer running.Add(-1)
			if total.Add(1) == 2 && early {
				cancel()
			}
			<-ctx.Done()
			return nil, ErrRelay
		}
		r, e := choose(ctx, "fixture", t.TempDir(), nil, spawn, 15*time.Millisecond, 230*time.Millisecond)
		cancel()
		if e != ErrRelay || r != nil || total.Load() != 2 || running.Load() != 0 {
			t.Fatal("cancellation did not retire both candidates")
		}
	}
}
