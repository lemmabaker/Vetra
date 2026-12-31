package local

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"vetra/internal/core"
)

// No request can choose a file, an address or a port. The privileged helper
// never accepts a browser connection or parses any TLS data. It reserves a
// single listen socket and leases it to the authenticated panel. The existing
// control socket pins the UID, PID and start time for this operation.
const kickLeaseCommand = "kick-listener"
const kickAddress = "127.0.0.1:443"

var errKickLease = errors.New("локальный маршрут Kick недоступен")

type KickPort struct {
	mu      sync.Mutex
	current *reservation
}
type reservation struct {
	socket   *net.TCPListener
	owner    *net.UnixConn
	released chan struct{}
}

func (p *KickPort) Reserve() (func(), error) {
	return p.reserve(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 443})
}

func (p *KickPort) reserve(addr *net.TCPAddr) (func(), error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.current != nil {
		return nil, errKickLease
	}
	l, err := net.ListenTCP("tcp4", addr)
	if err != nil {
		return nil, err
	}
	r := &reservation{socket: l}
	p.current = r
	return sync.OnceFunc(func() {
		p.mu.Lock()
		if p.current == r {
			p.current = nil
		}
		owner, ack := r.owner, r.released
		p.mu.Unlock()
		_ = l.Close()
		// Revocation signals the panel before another network profile binds.
		// A stalled panel must never block teardown of the packet engine.
		if owner != nil {
			_ = owner.CloseWrite()
			select {
			case <-ack:
			case <-time.After(650 * time.Millisecond):
				_ = owner.Close()
			}
		}
	}), nil
}

func (p *KickPort) offer(ctx context.Context, c *net.UnixConn) {
	p.mu.Lock()
	r := p.current
	if r == nil || r.owner != nil || ctx.Err() != nil {
		p.mu.Unlock()
		return
	}
	f, err := r.socket.File()
	if err != nil {
		p.mu.Unlock()
		return
	}
	ack := make(chan struct{})
	r.owner, r.released = c, ack
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		r.owner = nil
		close(ack)
		p.mu.Unlock()
	}()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	n, _, err := c.WriteMsgUnix([]byte{1}, unix.UnixRights(int(f.Fd())), nil)
	_ = f.Close()
	if n != 1 || err != nil {
		return
	}
	_ = c.SetDeadline(time.Time{})
	var end [1]byte
	_, _ = c.Read(end[:])
}

// The receiver checks the peer and the exact descriptor type and address.
// Closing either end of the control channel also releases the listener.
type KickLease struct {
	Listener *net.TCPListener
	Done     <-chan struct{}
	Close    func()
}

func OpenKick(ctx context.Context) (*KickLease, error) {
	return openKick(ctx, core.Socket, 0, kickAddress)
}
func openKick(ctx context.Context, path string, uid int, expected string) (*KickLease, error) {
	dial := net.Dialer{Timeout: time.Second}
	raw, err := dial.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, errKickLease
	}
	conn := raw.(*net.UnixConn)
	owned := false
	defer func() {
		if !owned {
			_ = conn.Close()
		}
	}()
	if validate(conn, uid) != nil || conn.SetDeadline(time.Now().Add(2*time.Second)) != nil {
		return nil, errKickLease
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if json.NewEncoder(conn).Encode(core.Request{Op: kickLeaseCommand}) != nil {
		return nil, errKickLease
	}
	var payload [2]byte
	control := make([]byte, unix.CmsgSpace(4))
	// Darwin has no MSG_CMSG_CLOEXEC. Prevent a concurrent child from
	// inheriting the listener between recvmsg and close-on-exec.
	syscall.ForkLock.RLock()
	n, m, flags, _, readErr := conn.ReadMsgUnix(payload[:], control)
	if m < 0 || m > len(control) {
		m = 0
		readErr = errKickLease
	}
	entries, parseErr := unix.ParseSocketControlMessage(control[:m])
	var files []*os.File
	for i := range entries {
		rights, e := unix.ParseUnixRights(&entries[i])
		if e != nil {
			parseErr = e
			continue
		}
		for _, fd := range rights {
			syscall.CloseOnExec(fd)
			files = append(files, os.NewFile(uintptr(fd), "kick"))
		}
	}
	syscall.ForkLock.RUnlock()
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()
	if readErr != nil || parseErr != nil || len(entries) != 1 || len(files) != 1 || flags&(unix.MSG_CTRUNC|unix.MSG_TRUNC) != 0 || n != 1 || payload[0] != 1 || ctx.Err() != nil {
		return nil, errKickLease
	}
	listener, err := net.FileListener(files[0])
	if err != nil {
		return nil, errKickLease
	}
	tcp, ok := listener.(*net.TCPListener)
	if !ok || listener.Addr().String() != expected || conn.SetDeadline(time.Time{}) != nil {
		_ = listener.Close()
		return nil, errKickLease
	}
	done := make(chan struct{})
	release := sync.OnceFunc(func() {
		_ = tcp.Close()
		_ = conn.Close()
		close(done)
	})
	owned = true
	go func() {
		defer release()
		interrupt := context.AfterFunc(ctx, release)
		defer interrupt()
		var end [1]byte
		_, _ = conn.Read(end[:])
	}()
	return &KickLease{Listener: tcp, Done: done, Close: release}, nil
}
