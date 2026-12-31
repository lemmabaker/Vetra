// Package local uses an authenticated Unix socket for all panel/daemon IPC.
package local

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"time"
	"vetra/internal/core"
)

func validate(conn *net.UnixConn, uid int) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	user := -1
	var e error
	if err = raw.Control(func(fd uintptr) { user, e = peerUID(int(fd)) }); err != nil {
		return err
	}
	if e != nil {
		return e
	}
	if user != uid {
		return errors.New("owner mismatch")
	}
	return nil
}
func CallAt(path string, server int, r core.Request, timeout time.Duration) (core.Response, error) {
	var reply core.Response
	conn, err := net.DialTimeout("unix", path, min(timeout, time.Second))
	if err != nil {
		return reply, err
	}
	defer conn.Close()
	if err = validate(conn.(*net.UnixConn), server); err != nil {
		return reply, err
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if err = json.NewEncoder(conn).Encode(r); err != nil {
		return reply, err
	}
	err = json.NewDecoder(io.LimitReader(conn, 512*1024)).Decode(&reply)
	return reply, err
}
func Call(r core.Request) (core.Response, error) {
	timeout := 18 * time.Second
	if r.Op == "status" {
		timeout = 1500 * time.Millisecond
	}
	return CallAt(core.Socket, 0, r, timeout)
}
func Listen(path string, owner int) (*net.UnixListener, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("unsafe socket path")
		}
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil, errors.New("already running")
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err == nil && os.Geteuid() != owner {
		err = os.Chown(path, owner, -1)
	}
	if err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}

type Handler func(context.Context, core.Request) core.Response

// The OS supplies both credentials. Even another process running as the same
// user may not change routing, reset settings, or read the domain lists.
// The CLI can still display whether a session is up and which version it is.
func panelClient(conn *net.UnixConn, panel Panel) bool {
	return hasPID(conn, panel.PID) && panel.Alive()
}

// SameUserProcess verifies both ends of a private child link using kernel
// credentials. A socket file or a guessed process ID alone is insufficient.
func SameUserProcess(conn *net.UnixConn, pid int) bool {
	return validate(conn, os.Geteuid()) == nil && hasPID(conn, pid)
}

func hasPID(conn *net.UnixConn, want int) bool {
	raw, err := conn.SyscallConn()
	if err != nil || want < 2 {
		return false
	}
	var pid int
	var e error
	err = raw.Control(func(fd uintptr) { pid, e = peerPID(int(fd)) })
	return err == nil && e == nil && pid == want
}

func Serve(ctx context.Context, l *net.UnixListener, owner int, panel Panel, handle Handler) error {
	return ServeWithKick(ctx, l, owner, panel, handle, nil)
}

func ServeWithKick(ctx context.Context, l *net.UnixListener, owner int, panel Panel, handle Handler, port *KickPort) error {
	if panel.PID < 2 || panel.Started <= 0 {
		return errors.New("invalid panel process")
	}
	go func() { <-ctx.Done(); l.Close() }()
	limit := make(chan struct{}, 12)
	for {
		conn, err := l.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case limit <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		go func() {
			defer func() { <-limit }()
			defer conn.Close()
			if validate(conn, owner) != nil {
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			line, err := bufio.NewReader(io.LimitReader(conn, core.MaxRequest+1)).ReadBytes('\n')
			if err != nil || len(line) > core.MaxRequest {
				return
			}
			dec := json.NewDecoder(bytes.NewReader(line))
			dec.DisallowUnknownFields()
			var r core.Request
			if dec.Decode(&r) != nil || dec.Decode(new(any)) != io.EOF {
				return
			}
			private := panel.UID == owner && panelClient(conn, panel)
			if !private && (r.Op != "status" || r.Config != nil) {
				return
			}
			if r.Op == kickLeaseCommand {
				if private && r.Config == nil && port != nil {
					port.offer(ctx, conn)
				}
				return
			}
			job, cancel := context.WithTimeout(ctx, 16*time.Second)
			defer cancel()
			reply := handle(job, r)
			if !private {
				s := reply.State
				reply = core.Response{State: core.State{Installed: s.Installed, Phase: s.Phase, Version: s.Version}}
			}
			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			_ = json.NewEncoder(conn).Encode(reply)
		}()
	}
}
