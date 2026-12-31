// Package kick relays opaque browser TLS for two fixed hostnames. The
// local listener never issues a certificate or writes a TLS response.
package kick

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
	"vetra/internal/local"
)

const maxStreams = 24

var (
	ErrRelay   = errors.New("Nym недоступна")
	ErrRoute   = errors.New("Проверка TLS через Nym не прошла")
	ErrNoReply = errors.New("Kick не ответил вовремя")
	ErrLost    = errors.New("Связь с Nym прервалась")
	ErrLaunch  = errors.New("Не удалось запустить модуль Kick")
	ErrCleanup = errors.New("Не удалось очистить временные файлы Nym")
	ErrLease   = errors.New("Локальный маршрут Kick недоступен")
	errHello   = errors.New("stop after ClientHello")
)

type Status struct {
	Attempt int
	Online  bool
	Err     error
}

func allowed(host string) bool { return host == "kick.com" || host == "web.kick.com" }

// Use the standard TLS parser as a bounded read-only decoder. Stop inside
// GetConfigForClient, before any keys or certificates are selected. Preserve
// all bytes, including over-read bytes and fragmented TLS records.
type helloReader struct {
	net.Conn
	prefix []byte
}

func (r *helloReader) Read(p []byte) (int, error) {
	remaining := 65536 - len(r.prefix)
	if remaining <= 0 {
		return 0, errHello
	}
	n, err := r.Conn.Read(p[:min(len(p), remaining)])
	if n > 0 {
		r.prefix = append(r.prefix, p[:n]...)
	}
	return n, err
}
func (*helloReader) Write([]byte) (int, error) { return 0, errHello }

func readHello(ctx context.Context, c net.Conn) (string, []byte) {
	r := &helloReader{Conn: c}
	var host string
	inspector := tls.Server(r, &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if allowed(hello.ServerName) {
				host = hello.ServerName
			}
			return nil, errHello
		},
	})
	if c.SetReadDeadline(time.Now().Add(6*time.Second)) != nil {
		return "", nil
	}
	_ = inspector.HandshakeContext(ctx)
	if host == "" || ctx.Err() != nil || c.SetReadDeadline(time.Time{}) != nil {
		return "", nil
	}
	return host, r.prefix
}

// The child creates a Unix socket in its own mode-0700 directory. Verify
// its PID and UID before forwarding a single byte of the original TLS stream.
type relayPeer struct {
	socket string
	pid    int
}

func (p relayPeer) dial(ctx context.Context) (net.Conn, error) {
	if p.pid < 2 || !filepath.IsAbs(p.socket) || ctx.Err() != nil {
		return nil, ErrRelay
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	c, err := d.DialContext(ctx, "unix", p.socket)
	if err != nil {
		return nil, ErrRelay
	}
	if !local.SameUserProcess(c.(*net.UnixConn), p.pid) || ctx.Err() != nil {
		_ = c.Close()
		return nil, ErrRelay
	}
	return c, nil
}

type streamReader struct {
	c     net.Conn
	group *generation
}

func (s streamReader) Read(b []byte) (int, error) {
	n, err := s.c.Read(b)
	if n > 0 {
		s.group.touch()
	}
	return n, err
}

// A browser can abandon its first connection while Nym is starting. Don't
// forward a stale ClientHello or open another stream for a closed tab.
// MSG_PEEK leaves any subsequent TLS bytes untouched for the actual tunnel.
func clientPresent(c *net.TCPConn) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	ok := false
	err = raw.Control(func(fd uintptr) {
		var one [1]byte
		n, _, e := unix.Recvfrom(int(fd), one[:], unix.MSG_DONTWAIT|unix.MSG_PEEK)
		ok = n > 0 || e == unix.EAGAIN || e == unix.EWOULDBLOCK || e == unix.EINTR
	})
	return err == nil && ok
}

func (p *pool) forward(browser *net.TCPConn) {
	defer browser.Close()
	stop := context.AfterFunc(p.ctx, func() { _ = browser.Close() })
	defer stop()
	peer, ok := browser.RemoteAddr().(*net.TCPAddr)
	if !ok || !peer.IP.IsLoopback() {
		return
	}
	host, prefix := readHello(p.ctx, browser)
	if host == "" {
		return
	}
	g := p.acquire()
	if g == nil {
		return
	}
	defer g.release()
	if !clientPresent(browser) {
		return
	}
	upstream, err := g.peer.dial(g.ctx)
	if err != nil {
		return
	}
	defer upstream.Close()
	closeBoth := func() {
		_ = browser.Close()
		_ = upstream.Close()
	}
	stopRelay := context.AfterFunc(g.ctx, closeBoth)
	defer stopRelay()
	if g.ctx.Err() != nil {
		return
	}
	if n, err := upstream.Write(prefix); err != nil || n != len(prefix) {
		return
	}
	g.touch()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(upstream, streamReader{browser, g})
		closeBoth()
	}()
	_, _ = io.Copy(browser, streamReader{upstream, g})
	closeBoth()
	<-done
}
