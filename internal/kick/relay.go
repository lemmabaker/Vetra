package kick

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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
// of both processes. Only the relay uses a disposable home. Changing HOME
// for a signed macOS browser breaks its lookup of the login keychain.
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

func isolated(ctx context.Context, root, exe, app, start string, retry func(int), started func()) error {
	if !validStart(start) {
		return ErrChannel
	}
	userHome, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(userHome) {
		return ErrLaunch
	}
	return withProfile(root, func(dir string) error {
		home := filepath.Join(dir, "relay")
		profile := filepath.Join(dir, "browser")
		temp := filepath.Join(dir, "temp")
		if os.Mkdir(home, 0700) != nil || os.Mkdir(profile, 0700) != nil || os.Mkdir(temp, 0700) != nil {
			return ErrLaunch
		}
		var r *relay
		var err error
		var reachedRoute bool
		// Only retry setup. If Kick denies a request, never retry with another exit.
		deadline := time.Now().Add(55 * time.Second)
		// At most three normal attempts. Replace at most two timed-out
		// gateway handshakes within the original time budget. These do
		// not result in any additional probes to the two target hosts.
		limit := 3
		for attempt := 1; attempt <= limit && ctx.Err() == nil; attempt++ {
			remaining := time.Until(deadline)
			if remaining < 10*time.Second {
				break
			}
			if attempt > 1 && retry != nil {
				retry(attempt)
			}
			r, err = startRelay(ctx, exe, home, min(remaining, 31*time.Second))
			if err == nil {
				break
			}
			if err == errEntryTimeout && limit < 5 {
				limit++
			}
			reachedRoute = reachedRoute || err == ErrRoute
		}
		if r == nil {
			if reachedRoute {
				return ErrRoute
			}
			return ErrRelay
		}
		defer r.close()
		flags := args(r.port, profile, start, current)
		if flags == nil {
			return ErrLaunch
		}
		life, cancel := context.WithCancel(ctx)
		defer cancel()
		cmd := exec.CommandContext(life, app, flags...)
		cmd.Env = privateEnv(userHome, temp)
		cmd.Dir = temp
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = 2 * time.Second
		if cmd.Start() != nil {
			return ErrLaunch
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		started()
		select {
		case e := <-done:
			if e != nil && ctx.Err() == nil {
				return ErrLaunch
			}
		case <-r.done:
			cancel()
			<-done
			if ctx.Err() == nil {
				if r.exit == 4 {
					return ErrNoReply
				}
				return ErrLost
			}
		}
		return nil
	})
}
