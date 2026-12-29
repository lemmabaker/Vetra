package telegram

import (
	"context"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"time"
)

// Telegram's published ranges, https://core.telegram.org/resources/cidr.txt.
// Only reviewed numeric destinations are forwarded. No dynamic lists, DNS
// resolution on behalf of a SOCKS client, UDP associations or reverse binds.
var networks = [...]netip.Prefix{
	netip.MustParsePrefix("91.108.56.0/22"),
	netip.MustParsePrefix("91.108.4.0/22"),
	netip.MustParsePrefix("91.108.8.0/22"),
	netip.MustParsePrefix("91.108.16.0/22"),
	netip.MustParsePrefix("91.108.12.0/22"),
	netip.MustParsePrefix("149.154.160.0/20"),
	netip.MustParsePrefix("91.105.192.0/23"),
	netip.MustParsePrefix("91.108.20.0/22"),
	netip.MustParsePrefix("185.76.151.0/24"),
	netip.MustParsePrefix("2001:b28:f23d::/48"),
	netip.MustParsePrefix("2001:b28:f23f::/48"),
	netip.MustParsePrefix("2001:67c:4e8::/48"),
	netip.MustParsePrefix("2001:b28:f23c::/48"),
	netip.MustParsePrefix("2a0a:f280::/32"),
}

func allowed(ip netip.Addr, port uint16) bool {
	if !ip.IsValid() || ip.Zone() != "" || (port != 443 && port != 80 && port != 5222) {
		return false
	}
	for _, prefix := range networks {
		if prefix.Contains(ip.Unmap()) {
			return true
		}
	}
	return false
}

func readField(r io.Reader) ([]byte, error) {
	var count [1]byte
	if _, e := io.ReadFull(r, count[:]); e != nil || count[0] == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	field := make([]byte, int(count[0]))
	_, e := io.ReadFull(r, field)
	return field, e
}

func authenticate(conn net.Conn, secret string) bool {
	var h [1]byte
	if _, err := io.ReadFull(conn, h[:]); err != nil || h[0] != 5 {
		return false
	}
	methods, err := readField(conn)
	if err != nil {
		return false
	}
	found := false
	for _, m := range methods {
		if m == 2 {
			found = true
		}
	}
	if !found {
		_, _ = conn.Write([]byte{5, 255})
		return false
	}
	if _, err = conn.Write([]byte{5, 2}); err != nil {
		return false
	}
	if _, err = io.ReadFull(conn, h[:]); err != nil || h[0] != 1 {
		return false
	}
	name, err := readField(conn)
	if err != nil {
		return false
	}
	pass, err := readField(conn)
	if err != nil {
		return false
	}
	defer clear(pass)
	if string(name) != LocalUser || subtle.ConstantTimeCompare(pass, []byte(secret)) != 1 {
		_, _ = conn.Write([]byte{1, 1})
		return false
	}
	_, err = conn.Write([]byte{1, 0})
	return err == nil
}

func respond(c net.Conn, code byte) error {
	_, err := c.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
	return err
}
func destination(r io.Reader) (netip.AddrPort, byte) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil || head[0] != 5 || head[2] != 0 {
		return netip.AddrPort{}, 1
	}
	if head[1] != 1 {
		return netip.AddrPort{}, 7
	}
	var ip netip.Addr
	switch head[3] {
	case 1, 4:
		buf := make([]byte, 4)
		if head[3] == 4 {
			buf = make([]byte, 16)
		}
		if _, err := io.ReadFull(r, buf); err != nil {
			return netip.AddrPort{}, 1
		}
		ip, _ = netip.AddrFromSlice(buf)
	case 3:
		// Some clients use ATYP=domain for a decimal IP address.
		name, e := readField(r)
		if e != nil {
			return netip.AddrPort{}, 1
		}
		ip, _ = netip.ParseAddr(string(name))
	default:
		return netip.AddrPort{}, 8
	}
	var b [2]byte
	if _, e := io.ReadFull(r, b[:]); e != nil {
		return netip.AddrPort{}, 1
	}
	port := binary.BigEndian.Uint16(b[:])
	if !allowed(ip, port) {
		return netip.AddrPort{}, 2
	}
	return netip.AddrPortFrom(ip.Unmap(), port), 0
}

type forwarder interface {
	DialContext(context.Context, string, string) (net.Conn, error)
}

func tunnel(ctx context.Context, conn net.Conn, secret string, client forwarder, connected func()) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if conn.SetDeadline(time.Now().Add(12*time.Second)) != nil || !authenticate(conn, secret) {
		return
	}
	addr, result := destination(conn)
	if result != 0 {
		_ = respond(conn, result)
		return
	}
	dialCtx, cancel := context.WithTimeout(ctx, 9*time.Second)
	remote, err := client.DialContext(dialCtx, "tcp", addr.String())
	cancel()
	if err != nil {
		code := byte(5)
		if errors.Is(err, context.DeadlineExceeded) {
			code = 6
		}
		_ = respond(conn, code)
		return
	}
	defer remote.Close()
	if respond(conn, 0) != nil || conn.SetDeadline(time.Time{}) != nil {
		return
	}
	connected()
	// Terminate both halves when either peer goes away, including on sleep,
	// disconnect, and loss of the SSH transport. Never fall back to a direct dial.
	done := make(chan struct{})
	go func() { _, _ = io.Copy(remote, conn); close(done) }()
	other := make(chan struct{})
	go func() { _, _ = io.Copy(conn, remote); close(other) }()
	select {
	case <-ctx.Done():
	case <-done:
	case <-other:
	}
}
