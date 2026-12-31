package local

import (
	"context"
	"fmt"
	"net"
	"os"
	"testing"
	"time"
	"vetra/internal/core"
)

func leaseService(t *testing.T, p *KickPort, identity Panel) (string, context.CancelFunc) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	path := testPath(t)
	l, err := Listen(path, os.Geteuid())
	if err != nil {
		stop()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- ServeWithKick(ctx, l, os.Geteuid(), identity, func(ctx context.Context, r core.Request) core.Response { return core.Response{Error: r.Op} }, p)
	}()
	t.Cleanup(func() {
		stop()
		select {
		case e := <-done:
			if e != nil {
				t.Error(e)
			}
		case <-time.After(2 * time.Second):
			t.Error("service stalled")
		}
	})
	return path, stop
}

func TestKickListenerLifecycle(t *testing.T) {
	p := &KickPort{}
	path, stop := leaseService(t, p, CurrentPanel())
	uid := os.Geteuid()
	ctx := t.Context()
	if lease, err := openKick(ctx, path, uid, kickAddress); err == nil || lease != nil {
		t.Fatal("lease without active reservation")
	}
	release, err := p.reserve(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	addr := p.current.socket.Addr().(*net.TCPAddr)
	if _, err := p.reserve(addr); err == nil {
		t.Fatal("second reservation")
	}
	if _, err := openKick(ctx, path, uid+1, addr.String()); err == nil {
		t.Fatal("wrong owner")
	}
	other, _ := leaseService(t, p, Panel{PID: os.Getpid(), UID: uid, Started: CurrentPanel().Started + 1})
	if _, err := openKick(ctx, other, uid, addr.String()); err == nil {
		t.Fatal("recycled PID accepted")
	}
	if _, err := openKick(ctx, path, uid, "127.0.0.1:0"); err == nil {
		t.Fatal("wrong endpoint accepted")
	}
	take := func(ctx context.Context) *KickLease {
		timer := time.Now().Add(2 * time.Second)
		for {
			l, e := openKick(ctx, path, uid, addr.String())
			if e == nil {
				return l
			}
			if time.Now().After(timer) {
				t.Fatal(e)
			}
			time.Sleep(time.Millisecond * 5)
		}
	}
	lease := take(ctx)
	defer lease.Close()
	if _, err := openKick(ctx, path, uid, addr.String()); err == nil {
		t.Fatal("parallel lease")
	}
	// Normal control RPCs stay available during a lease.
	if r, err := CallAt(path, uid, core.Request{Op: "status"}, time.Second); err != nil || r.Error != "status" {
		t.Fatal("control blocked", err)
	}
	client, err := net.DialTimeout("tcp4", addr.String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = lease.Listener.SetDeadline(time.Now().Add(time.Second))
	accepted, err := lease.Listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	_ = accepted.Close()
	checkClosed := func(l *KickLease) {
		select {
		case <-l.Done:
		case <-time.After(2 * time.Second):
			t.Fatal("lease not revoked")
		}
		if c, err := l.Listener.AcceptTCP(); err == nil {
			c.Close()
			t.Fatal("listener survived")
		}
	}
	release()
	checkClosed(lease)
	lease.Close()
	if _, e := openKick(ctx, path, uid, addr.String()); e == nil {
		t.Fatal("stale reservation")
	}
	release2, e := p.reserve(addr)
	if e != nil {
		t.Fatal("endpoint did not return to service", e)
	}
	defer release2()
	renew, drop := context.WithCancel(ctx)
	l := take(renew)
	drop()
	checkClosed(l)
	last := take(ctx)
	stop()
	checkClosed(last)
}

func TestKickBusyLeavesOwnerAlone(t *testing.T) {
	host, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	p := &KickPort{}
	if _, e := p.reserve(host.Addr().(*net.TCPAddr)); e == nil || p.current != nil {
		t.Fatal("occupied port")
	}
	client, e := net.DialTimeout("tcp4", host.Addr().String(), time.Second)
	if e != nil {
		t.Fatal("unrelated listener disturbed")
	}
	client.Close()
}

func TestKickLeaseRequestsRejectArguments(t *testing.T) {
	p := &KickPort{}
	path, _ := leaseService(t, p, CurrentPanel())
	defer func() {
		if p.current != nil {
			t.Fatal("unexpected reservation")
		}
	}()
	for _, msg := range []string{"{\"op\":\"kick-listener\",\"config\":{}}", "{\"op\":\"kick-listener\",\"port\":22}"} {
		c, e := net.DialTimeout("unix", path, time.Second)
		if e != nil {
			t.Fatal(e)
		}
		_ = c.SetDeadline(time.Now().Add(time.Second))
		_, _ = fmt.Fprintln(c, msg)
		var data [1]byte
		if n, _ := c.Read(data[:]); n != 0 {
			t.Error("bad request answered")
		}
		c.Close()
	}
}
