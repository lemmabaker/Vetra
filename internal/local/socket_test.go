package local

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"vetra/internal/core"
)

func testPath(t *testing.T) string {
	// Darwin limits sockaddr_un.sun_path to 104 bytes. The parent of the test
	// path must remain private even for long TMPDIRs.
	dir, err := os.MkdirTemp("/tmp", "vt-socket-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "c.sock")
}
func TestAuthenticatedSocket(t *testing.T) {
	path := testPath(t)
	uid := os.Geteuid()
	listener, err := Listen(path, uid)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	stat, _ := os.Lstat(path)
	if stat.Mode().Perm() != 0600 || stat.Mode()&os.ModeSocket == 0 {
		t.Fatal("socket permissions", stat.Mode())
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, listener, uid, CurrentPanel(), func(ctx context.Context, r core.Request) core.Response {
			calls.Add(1)
			return core.Response{State: core.EmptyState(), Error: r.Op}
		})
	}()
	if _, err := Listen(path, uid); err == nil {
		t.Fatal("double listen")
	}
	if _, err = CallAt(path, uid+1, core.Request{Op: "wrong-server"}, time.Second); err == nil {
		t.Fatal("unverified server")
	}
	for _, msg := range []string{`{"op":"status","unknown":true}`, `{"op":"status"} {"op":"end"}`, `{"op":"` + strings.Repeat("x", core.MaxRequest) + `"}`, `{`} {
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		_, _ = fmt.Fprintln(conn, msg)
		_ = conn.(*net.UnixConn).CloseWrite()
		if n, _ := conn.Read(make([]byte, 64)); n > 0 {
			t.Fatal("unexpected response to bad request")
		}
		_ = conn.Close()
	}
	var wg sync.WaitGroup
	for i := range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 10 {
				op := fmt.Sprintf("%d-%d", i, j)
				reply, err := CallAt(path, uid, core.Request{Op: op}, 2*time.Second)
				if err != nil || reply.Error != op || reply.State.Version != core.Version {
					t.Error(op, reply.Error, err)
				}
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 50 {
		t.Fatal(calls.Load())
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("socket did not stop")
	}
}
func TestRejectMismatchedOwner(t *testing.T) {
	path := testPath(t)
	uid := os.Geteuid()
	l, err := Listen(path, uid)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	counter := atomic.Int32{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = Serve(ctx, l, uid+1, CurrentPanel(), func(context.Context, core.Request) core.Response { counter.Add(1); return core.Response{} })
	}()
	if _, err := CallAt(path, uid, core.Request{Op: "status"}, time.Second); err == nil || counter.Load() != 0 {
		t.Fatal("untrusted client accepted")
	}
	cancel()
	<-done
}
func TestSafetyOfSocketPath(t *testing.T) {
	path := testPath(t)
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(path, os.Geteuid()); err == nil {
		t.Fatal("removed a non-socket")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "original" {
		t.Fatal(err)
	}
}

func TestSessionBoundToPanelProcess(t *testing.T) {
	path := testPath(t)
	uid := os.Geteuid()
	l, err := Listen(path, uid)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, l, uid, Panel{PID: os.Getpid(), UID: uid, Started: CurrentPanel().Started + 1}, func(_ context.Context, r core.Request) core.Response {
			calls.Add(1)
			s := core.EmptyState()
			s.Installed = true
			s.Phase = "active"
			s.Config.Include = []string{"example.org"}
			s.Config.TwitchHD = true
			s.Config.Twitch2K = true
			s.TwitchAPIRoute = "hd"
			s.Network = "local-only"
			s.YouTubeRoute = "video-ready"
			s.TwitchRoute = "hd"
			s.Add("sensitive")
			return core.Response{State: s, Error: "private detail"}
		})
	}()
	cfg := core.Defaults()
	for _, req := range []core.Request{{Op: "configure", Config: &cfg}, {Op: "check"}, {Op: "search"}, {Op: "enable"}, {Op: "stop"}, {Op: "end"}, {Op: "purge"}, {Op: "status", Config: &cfg}} {
		if _, err := CallAt(path, uid, req, time.Second); err == nil {
			t.Fatalf("unrelated caller accepted: %s", req.Op)
		}
	}
	reply, err := CallAt(path, uid, core.Request{Op: "status"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s := reply.State
	if calls.Load() != 1 || !s.Installed || s.Phase != "active" || s.Version != core.Version || len(s.Events) != 0 || s.Network != "" || s.Config.TwitchHD || s.Config.Twitch2K || s.TwitchAPIRoute != "" || len(s.Config.Include) > 0 || s.TwitchRoute != "" || s.YouTubeRoute != "" || reply.Error != "" {
		t.Fatal("wrong public summary")
	}
	cancel()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}
