package kick

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const AgentFlag = "--vetra-kick-relay"

// Private status from the child. No TLS connection to Kick has been made yet.
var errEntryTimeout = errors.New("Nym entry timeout")

// The child never runs the GUI, update check, Keychain or any privileged task.
// An interactive invocation or a privileged parent must not start a relay.
func Agent() int {
	if !Available || os.Geteuid() == 0 || os.Getuid() != os.Geteuid() || len(os.Args) != 2 || os.Args[1] != AgentFlag {
		return 64
	}
	stat, err := os.Stdin.Stat()
	if err != nil || stat.Mode()&os.ModeNamedPipe == 0 {
		return 64
	}
	var hello [1]byte
	if _, e := io.ReadFull(os.Stdin, hello[:]); e != nil || hello[0] != byte(current) {
		return 64
	}
	nativeStart(byte(current))
	return 1
}

type readySignal struct {
	buf   string
	sent  bool
	reply chan int
}

// Stop parsing after the first short line. No errors, addresses or other
// untrusted output from the SDK are stored in the visible application.
func (s *readySignal) Write(b []byte) (int, error) {
	if s.sent {
		return len(b), nil
	}
	n := 0
	for _, v := range b {
		if v == '\n' || len(s.buf) >= 11 {
			if strings.HasPrefix(s.buf, "ready ") && v == '\n' {
				p := s.buf[6:]
				if port, err := strconv.Atoi(p); err == nil && port > 1024 && port < 65536 && strconv.Itoa(port) == p {
					n = port
				}
			}
			s.sent = true
			s.reply <- n
			break
		}
		s.buf += string(v)
	}
	return len(b), nil
}

type relay struct {
	port   int
	cancel context.CancelFunc
	done   chan struct{}
	exit   int // read only after done closes
}

func (r *relay) close() {
	r.cancel()
	<-r.done
}

// Keep environment credentials, inherited proxies and debug output paths out
// of the unprivileged relay. The application never launches a browser.
func privateEnv(home, temp string) []string {
	return []string{"HOME=" + home, "TMPDIR=" + temp, "PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=C"}
}

// An inherited pipe ties the relay lifetime to this instance of Vetra. It
// closes on a crash as well as a normal quit. The process also has a kill
// deadline for unresponsive network libraries.
func startRelay(ctx context.Context, exe, home string, limit time.Duration) (*relay, error) {
	life, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(life, exe, AgentFlag)
	cmd.Env = privateEnv(home, home)
	cmd.Dir = home
	input, e := cmd.StdinPipe()
	if e != nil {
		cancel()
		return nil, ErrRelay
	}
	sig := &readySignal{reply: make(chan int, 1)}
	cmd.Stdout = sig
	cmd.Cancel = input.Close
	cmd.WaitDelay = 2 * time.Second
	if cmd.Start() != nil {
		cancel()
		input.Close()
		return nil, ErrRelay
	}
	r := &relay{cancel: cancel, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		if cmd.ProcessState != nil {
			r.exit = cmd.ProcessState.ExitCode()
		}
		close(r.done)
	}()
	if _, e = input.Write([]byte{byte(current)}); e != nil {
		r.close()
		return nil, ErrRelay
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	case <-r.done:
	case port := <-sig.reply:
		if port != 0 && ctx.Err() == nil {
			select {
			case <-r.done:
			default:
				r.port = port
				return r, nil
			}
		}
	}
	r.close()
	switch r.exit {
	case 3:
		return nil, ErrRoute
	case 5:
		return nil, errEntryTimeout
	}
	return nil, ErrRelay
}

func withProfile(parent string, run func(string) error) error {
	dir, err := os.MkdirTemp(parent, "vetra-kick-")
	if err != nil {
		return ErrLaunch
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		_ = os.Remove(dir)
		return ErrLaunch
	}
	result := run(dir)
	for i := 0; i < 5; i++ {
		st, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			return result
		}
		if err != nil || !os.SameFile(info, st) {
			return ErrCleanup
		}
		if os.RemoveAll(dir) == nil {
			return result
		}
		time.Sleep(100 * time.Millisecond)
	}
	return ErrCleanup
}

// Only a live, validated ClientHello can reach setup. A browser can time
// out after about 30s. Leave room for its end-to-end TLS handshake.
const setupBudget = 24 * time.Second

type trial func(context.Context, string, string, time.Duration) (*relay, error)
type candidate struct {
	id    int
	child *relay
	err   error
}

func connect(ctx context.Context, exe, home string, retry func(int)) (*relay, error) {
	return choose(ctx, exe, home, retry, startRelay, 5*time.Second, setupBudget)
}

// Start one candidate and give it a head start. If setup is slow, allow one
// more isolated candidate. Only the chosen child can ever see browser bytes.
// Replacing an unreachable entry never replays requests or web responses.
func choose(ctx context.Context, exe, home string, retry func(int), start trial, headStart, budget time.Duration) (*relay, error) {
	deadline := time.Now().Add(budget)
	stagger := time.NewTimer(headStart)
	expiry := time.NewTimer(budget)
	defer stagger.Stop()
	defer expiry.Stop()
	results := make(chan candidate, 2)
	pending := make(map[int]context.CancelFunc)
	defer func() {
		for _, cancel := range pending {
			cancel()
		}
		for range len(pending) {
			if other := <-results; other.child != nil {
				other.child.close()
			}
		}
	}()
	reachedRoute := false
	limit, width, tried := 3, 1, 0
	for ctx.Err() == nil {
		for len(pending) < width && tried < limit && ctx.Err() == nil {
			left := time.Until(deadline)
			if left < min(5*time.Second, budget/4) {
				break
			}
			tried++
			if tried > 1 && retry != nil {
				retry(tried)
			}
			id := tried
			dir, err := os.MkdirTemp(home, "entry-")
			if err != nil {
				return nil, ErrLaunch
			}
			life, cancel := context.WithCancel(ctx)
			pending[id] = cancel
			go func() {
				r, e := start(life, exe, dir, left)
				results <- candidate{id, r, e}
			}()
		}
		if len(pending) == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ErrRelay
		case <-expiry.C:
			if reachedRoute {
				return nil, ErrRoute
			}
			return nil, ErrRelay
		case <-stagger.C:
			width = 2
		case result := <-results:
			cancel := pending[result.id]
			delete(pending, result.id)
			if r := result.child; r != nil {
				if ctx.Err() != nil || time.Until(deadline) <= 0 {
					cancel()
					r.close()
					return nil, ErrRelay
				}
				// Keep the selected context alive until the session actually
				// ends. Drain and reap all losing children before returning.
				closeChild := r.cancel
				r.cancel = func() { cancel(); closeChild() }
				return r, nil
			}
			cancel()
			if result.err == errEntryTimeout && limit < 5 {
				limit++
			}
			reachedRoute = reachedRoute || result.err == ErrRoute
		}
	}
	if reachedRoute {
		return nil, ErrRoute
	}
	return nil, ErrRelay
}
