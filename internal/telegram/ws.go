package telegram

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/gorilla/websocket"
)

// Telegram endpoints from Flowseal/tg-ws-proxy. Never download a proxy list.
// Changing the IP used for TCP does not change the WSS hostname or TLS checks.
var dcAddresses = map[int]string{
	1: "149.154.175.50", 2: "149.154.167.51", 3: "149.154.175.100",
	4: "149.154.167.91", 5: "149.154.171.5", 203: "91.105.192.100",
}

const webEdge = "149.154.167.220"

type mtConn interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}

type mtDial func(context.Context, mtTarget) (mtConn, string, error)

var errUnavailable = errors.New("Telegram transport unavailable")

func dialTelegramIP(ctx context.Context, ip netip.Addr) (net.Conn, error) {
	if !allowed(ip, 443) {
		return nil, errUnavailable
	}
	d := net.Dialer{Timeout: 2500 * time.Millisecond}
	return d.DialContext(ctx, "tcp", net.JoinHostPort(ip.Unmap().String(), "443"))
}

type webRoute struct {
	name string
	pin  string
}

func (t mtTarget) routes() []webRoute {
	id := t.id()
	if id < 1 || id > 5 {
		return nil
	}
	base := "kws" + strconv.Itoa(id)
	var out []webRoute
	for _, suffix := range []string{"-1", ""} {
		if t.dc > 0 && suffix == "-1" {
			continue
		}
		name := base + suffix + ".web.telegram.org"
		if id == 2 || id == 4 {
			out = append(out, webRoute{name, webEdge})
		}
		out = append(out, webRoute{name, ""})
	}
	return out
}

func (r webRoute) connect(ctx context.Context, _, _ string) (net.Conn, error) {
	if r.pin != "" {
		return dialTelegramIP(ctx, netip.MustParseAddr(r.pin))
	}
	// Resolve only the fixed Telegram hostname. Pass a checked numeric IP to
	// DialContext, so a second lookup cannot redirect us to a LAN endpoint.
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", r.name+".")
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if ctx.Err() != nil {
			break
		}
		if c, err := dialTelegramIP(ctx, ip); err == nil {
			return c, nil
		}
	}
	return nil, errUnavailable
}

func (r webRoute) open(ctx context.Context) (mtConn, error) {
	d := websocket.Dialer{
		NetDialContext:   r.connect,
		TLSClientConfig:  &tls.Config{ServerName: r.name, MinVersion: tls.VersionTLS12},
		Subprotocols:     []string{"binary"},
		HandshakeTimeout: 2500 * time.Millisecond,
	}
	return openBinaryWS(ctx, &d, "wss://"+r.name+"/apiws")
}

func openBinaryWS(ctx context.Context, d *websocket.Dialer, address string) (mtConn, error) {
	c, _, err := d.DialContext(ctx, address, nil)
	if err != nil {
		return nil, err
	}
	if c.Subprotocol() != "binary" {
		c.Close()
		return nil, errUnavailable
	}
	c.SetReadLimit(16 << 20)
	return &wsStream{Conn: c}, nil
}

// A fallback is allowed only before sending a transport header or any client
// bytes. Never replay requests after a failure or tunnel through another user.
func dialMT(ctx context.Context, t mtTarget) (mtConn, string, error) {
	addr, ok := dcAddresses[t.id()]
	if !ok {
		return nil, "", errUnavailable
	}
	webCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, route := range t.routes() {
		if webCtx.Err() != nil {
			break
		}
		if conn, err := route.open(webCtx); err == nil {
			return conn, "wss", nil
		}
	}
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	conn, err := dialTelegramIP(ctx, netip.MustParseAddr(addr))
	if err != nil {
		return nil, "", err
	}
	return conn, "tcp", nil
}

// The Telegram binary WebSocket transport is a byte stream. Message boundaries
// do not need to coincide with MTProto packets. Never buffer a full message.
type wsStream struct {
	*websocket.Conn
	current io.Reader
}

func (s *wsStream) Read(p []byte) (int, error) {
	for {
		if s.current == nil {
			kind, r, err := s.NextReader()
			if err != nil {
				return 0, err
			}
			if kind != websocket.BinaryMessage {
				return 0, errUnavailable
			}
			s.current = r
		}
		n, err := s.current.Read(p)
		if err == io.EOF {
			s.current = nil
			if n == 0 {
				continue
			}
			err = nil
		}
		return n, err
	}
}

func (s *wsStream) Write(p []byte) (int, error) {
	if err := s.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}
