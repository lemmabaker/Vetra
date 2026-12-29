package delivery

import (
	"context"
	"encoding/binary"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"vetra/internal/core"
)

func mediaQuestion(host string, ip string) []byte {
	b := []byte{'Q', 0, 0, 0, 18}
	b = append(b, netip.MustParseAddr(ip).AsSlice()...)
	return append(b, host...)
}

func TestMediaPortScope(t *testing.T) {
	opts := For(core.Defaults())
	req := mediaQuestion(goodEdge, "142.251.110.11")
	q, ok := parseMedia(req, opts)
	if !ok || q.host != goodEdge || q.id != 18 || q.remote.String() != "142.251.110.11" {
		t.Fatal("request not preserved")
	}
	for i := range 10 {
		if _, ok := parseMedia(req[:i], opts); ok {
			t.Fatal("short message", i)
		}
	}
	for _, host := range []string{"www.youtube.com", hintEdge, goodEdge + ".invalid", "notgooglevideo.com", goodEdge + "\x00", strings.Repeat("x", 115)} {
		if _, ok := parseMedia(mediaQuestion(host, "142.251.110.11"), opts); ok {
			t.Fatal("out of scope", host)
		}
	}
	for _, ip := range []string{"0.0.0.0", "10.0.0.1", "127.0.0.1", "169.254.169.254", "192.0.2.3", "198.18.0.1", "224.0.0.1", "255.255.255.255"} {
		if _, ok := parseMedia(mediaQuestion(goodEdge, ip), opts); ok {
			t.Fatal("invalid destination", ip)
		}
	}
	for _, o := range []Options{{}, {YouTube: true, Include: []string{goodEdge}}, {YouTube: true, Exclude: []string{"googlevideo.com"}}} {
		if _, ok := parseMedia(req, o); ok {
			t.Fatal("user choice ignored")
		}
	}
	for _, i := range []int{0, 4} {
		b := slices.Clone(req)
		b[i] = 0
		if _, ok := parseMedia(b, opts); ok {
			t.Fatal("bad header", i)
		}
	}
}

func TestMediaSelectionBudgetAndCancellation(t *testing.T) {
	var n atomic.Int32
	q := mediaQuery{7, netip.MustParseAddr("142.251.110.11"), goodEdge}
	attempt := func(ctx context.Context, w mediaQuery) uint16 {
		if w != q {
			t.Error("wrong peer")
		}
		n.Add(1)
		return 443
	}
	if p := chooseMediaPort(t.Context(), q, attempt, time.Millisecond); p != 0 || n.Load() != mediaAttempts {
		t.Fatal("bad port or budget", p, n.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	n.Store(0)
	if p := chooseMediaPort(ctx, q, attempt, time.Millisecond); p != 0 || n.Load() != 0 {
		t.Fatal("work after stop")
	}
	stopped := make(chan struct{}, 1)
	first := func(ctx context.Context, _ mediaQuery) uint16 {
		if n.Add(1) == 1 {
			<-ctx.Done()
			stopped <- struct{}{}
			return 0
		}
		return 55001
	}
	if p := chooseMediaPort(t.Context(), q, first, time.Millisecond); p != 55001 {
		t.Fatal("lost verified result", p)
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("old attempts still running")
	}
}

func TestPrivateMediaChannel(t *testing.T) {
	fds, e := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
	if e != nil {
		t.Fatal(e)
	}
	worker, engine := mediaPeer(uintptr(fds[0])), mediaPeer(uintptr(fds[1]))
	if worker == nil || engine == nil {
		t.Fatal("cannot initialize private media sockets")
	}
	defer worker.Close()
	defer engine.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); serveMedia(ctx, worker, For(core.Defaults()), nil) }()
	if e = engine.SetDeadline(time.Now().Add(time.Second)); e != nil {
		t.Fatal(e)
	}
	buf := make([]byte, 128)
	if n, e := engine.Read(buf); e != nil || !slices.Equal(buf[:n], []byte{'V', 'M', 1}) {
		t.Fatal("handshake", e)
	}
	if _, e := engine.Write(mediaQuestion(goodEdge, "127.0.0.1")); e != nil {
		t.Fatal(e)
	}
	n, e := engine.Read(buf)
	if e != nil || n != 7 || buf[0] != 'R' || binary.BigEndian.Uint32(buf[1:5]) != 18 || binary.BigEndian.Uint16(buf[5:7]) != 0 {
		t.Fatal("unsafe fallback", e)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
}
