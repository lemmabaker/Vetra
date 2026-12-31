package telegram

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestLocalScopeAndReuse(t *testing.T) {
	var c LocalController
	if c.Status().Phase != Off {
		t.Fatal("unexpected startup")
	}
	p, err := c.Start(nil, 1443)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	if !p.Valid() || !p.Enabled || p.Port == 1443 || c.Status().Used {
		t.Fatal("initial state or port")
	}
	if !c.current.listener.Addr().(*net.TCPAddr).IP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatal("not loopback")
	}
	e, ok := c.Endpoint()
	if !ok || !e.MTProto {
		t.Fatal("local endpoint not available")
	}
	u, err := url.Parse(e.Link())
	if err != nil || u.Host != "proxy" || u.Scheme != "tg" || len(u.Query()) != 3 ||
		u.Query().Get("port") != strconv.Itoa(p.Port) || u.Query().Get("secret") != "dd"+p.Secret ||
		u.Query().Get("server") != "127.0.0.1" {
		t.Fatal("incorrect MTProto link")
	}
	for _, v := range []any{e, c.Status()} {
		b, err := json.Marshal(v)
		if err != nil || bytes.Contains(b, []byte(p.Secret)) {
			t.Fatal("secret in status")
		}
	}
	if _, err = c.Start(nil, 0); err == nil {
		t.Fatal("duplicate start")
	}
	var other LocalController
	if _, err = other.Start(&p, 0); err == nil {
		other.Stop()
		t.Fatal("silently changed saved port")
	}
	if other.Status().Phase != Failed {
		t.Fatal("missing port conflict")
	}
	if _, err = other.Start(nil, 0); err != nil {
		t.Fatal(err)
	}
	other.Stop()
	conn := localConn(t, p)
	c.Stop()
	if _, ok := c.Endpoint(); ok || c.Status().Running() {
		t.Fatal("stale endpoint")
	}
	requireClosed(t, conn)
	copy, err := c.Start(&p, 0)
	if err != nil || copy != p {
		t.Fatal("saved endpoint changed")
	}
	c.Stop()
	if _, err = c.Start(&p, p.Port); err == nil {
		t.Fatal("SSH collision")
	}
	for _, invalid := range []LocalProfile{{Port: 80, Secret: p.Secret}, {Port: 65536, Secret: p.Secret},
		{Port: 1443}, {Port: 1443, Secret: strings.Repeat("x", 32)}, {Port: 1443, Secret: strings.Repeat("0", 32)}} {
		if _, err := c.Start(&invalid, 0); err == nil {
			t.Fatal("invalid profile")
		}
	}
}

func requireClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := conn.Read(make([]byte, 1))
	if err == nil {
		t.Fatal("connection not closed")
	}
	if e, ok := err.(net.Error); ok && e.Timeout() {
		t.Fatal("deadline expired before shutdown")
	}
}

func TestLocalOnlyDialsAfterValidInit(t *testing.T) {
	var calls atomic.Int32
	c := LocalController{dial: func(context.Context, mtTarget) (mtConn, string, error) {
		calls.Add(1)
		return nil, "", errUnavailable
	}}
	p, err := c.Start(nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	key, _ := p.key()
	bad := key
	bad[0] ^= 1
	send := func(h mtHeader) {
		t.Helper()
		conn := localConn(t, p)
		if _, err := conn.Write(h[:]); err != nil {
			t.Fatal("local write")
		}
		requireClosed(t, conn)
	}
	h, _, _ := fixtureInit(mtTarget{0xdddddddd, 2}, bad)
	send(h)
	h, _, _ = fixtureInit(mtTarget{0xdddddddd, -9}, key)
	send(h)
	if calls.Load() != 0 || c.Status().Reason != "" {
		t.Fatal("invalid handshake made an outbound request")
	}
	h, _, _ = fixtureInit(mtTarget{0xdddddddd, 2}, key)
	send(h)
	send(h)
	if calls.Load() != 1 || c.Status().Reason == "" || c.Status().Used {
		t.Fatal("failed dial, replay or false success")
	}
}

func TestLocalDuplex(t *testing.T) {
	peer, upstream := net.Pipe()
	defer upstream.Close()
	defer peer.Close()
	upstream.SetDeadline(time.Now().Add(5 * time.Second))
	c := LocalController{dial: func(_ context.Context, target mtTarget) (mtConn, string, error) {
		if target.dc != -4 {
			return nil, "", errUnavailable
		}
		return peer, "tcp", nil
	}}
	p, err := c.Start(nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	key, _ := p.key()
	client := localConn(t, p)
	h, tx, rx := fixtureInit(mtTarget{0xdddddddd, -4}, key)
	if _, err = client.Write(h[:7]); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Write(h[7:]); err != nil {
		t.Fatal(err)
	}
	var init mtHeader
	if _, err = io.ReadFull(upstream, init[:]); err != nil {
		t.Fatal(err)
	}
	dec, enc := fixtureStreams(init, nil)
	dec.XORKeyStream(init[:], init[:])
	if int16(binary.LittleEndian.Uint16(init[60:])) != -4 {
		t.Fatal("media routing")
	}
	if c.Status().Used {
		t.Fatal("false response before peer data")
	}
	// Reading concurrently avoids relying on the kernel send buffer size.
	transmit := func(from, to net.Conn, body []byte) {
		t.Helper()
		data := bytes.Clone(body)
		written := make(chan error, 1)
		go func() {
			_, err := from.Write(data)
			written <- err
		}()
		if _, err := io.ReadFull(to, body); err != nil {
			t.Fatal(err)
		}
		if err := <-written; err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []int{9, 128, 38447, 192164, 2 << 20} {
		plain := make([]byte, n)
		rand.Read(plain)
		b := bytes.Clone(plain)
		tx.XORKeyStream(b, b)
		transmit(client, upstream, b)
		dec.XORKeyStream(b, b)
		if !bytes.Equal(b, plain) {
			t.Fatal("outbound corruption")
		}
		enc.XORKeyStream(b, b)
		transmit(upstream, client, b)
		rx.XORKeyStream(b, b)
		if !bytes.Equal(b, plain) {
			t.Fatal("inbound corruption")
		}
	}
	if s := c.Status(); !s.Used || s.Transport != "tcp" || s.Reason != "" {
		t.Fatal("missing transport status")
	}
	// A media DC can be offline while the existing connection still works.
	another := localConn(t, p)
	bad, _, _ := fixtureInit(mtTarget{0xdddddddd, -5}, key)
	if _, err = another.Write(bad[:]); err != nil {
		t.Fatal(err)
	}
	requireClosed(t, another)
	if s := c.Status(); !s.Used || !s.Partial || s.Reason != "" || s.Transport != "tcp" {
		t.Fatal("hidden partial outage")
	}
	c.mu.Lock()
	c.current.failures[-5] = time.Now().Add(-2 * time.Minute)
	c.mu.Unlock()
	if c.Status().Partial {
		t.Fatal("stale partial outage")
	}
	c.Stop()
	requireClosed(t, client)
	requireClosed(t, upstream)
}

func TestTelegramRoutes(t *testing.T) {
	for id, ip := range dcAddresses {
		if !allowed(netip.MustParseAddr(ip), 443) {
			t.Fatalf("unapproved DC %d", id)
		}
		for _, n := range []int{id, -id} {
			target := mtTarget{dc: int16(n)}
			routes := target.routes()
			if id == 203 && len(routes) > 0 {
				t.Fatal("non-web DC")
			}
			for _, r := range routes {
				base := "kws" + strconv.Itoa(id)
				if r.name != base+".web.telegram.org" && (n >= 0 || r.name != base+"-1.web.telegram.org") {
					t.Fatal("foreign host")
				}
				if r.pin != "" && (r.pin != webEdge || !allowed(netip.MustParseAddr(r.pin), 443) || id != 2 && id != 4) {
					t.Fatal("unexpected edge")
				}
			}
		}
	}
	for _, ip := range []string{"127.0.0.1", "::1", "10.0.0.1", "169.254.169.254", "192.0.2.1"} {
		if _, err := dialTelegramIP(t.Context(), netip.MustParseAddr(ip)); err != errUnavailable {
			t.Fatal("unexpected dial")
		}
	}
	if _, _, err := dialMT(t.Context(), mtTarget{dc: 9}); err != errUnavailable {
		t.Fatal("invalid DC dial")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := dialMT(ctx, mtTarget{dc: 2}); err != context.Canceled {
		t.Fatal("canceled dial")
	}
}

func TestBinaryWebSocket(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{Subprotocols: []string{"binary"}}
		if r.URL.Path == "/missing" {
			upgrader.Subprotocols = nil
		}
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		c.SetReadDeadline(time.Now().Add(4 * time.Second))
		typ, b, err := c.ReadMessage()
		if err != nil || typ != websocket.BinaryMessage {
			return
		}
		c.WriteMessage(typ, nil)
		c.WriteMessage(typ, b[:3])
		c.WriteMessage(typ, b[3:])
		c.WriteMessage(websocket.TextMessage, []byte("end"))
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	origin := "wss" + strings.TrimPrefix(server.URL, "https")
	roots := x509.NewCertPool()
	d := websocket.Dialer{Subprotocols: []string{"binary"}, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	if c, err := openBinaryWS(t.Context(), &d, origin+"/apiws"); err == nil {
		c.Close()
		t.Fatal("untrusted TLS accepted")
	}
	roots.AddCert(server.Certificate())
	if c, err := openBinaryWS(t.Context(), &d, origin+"/missing"); err == nil {
		c.Close()
		t.Fatal("no binary subprotocol")
	}
	c, err := openBinaryWS(t.Context(), &d, origin+"/apiws")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(4 * time.Second))
	msg := bytes.Repeat([]byte{1, 2, 3}, 40000)
	if _, err = c.Write(msg); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, len(msg))
	if _, err = io.ReadFull(c, b); err != nil || !bytes.Equal(b, msg) {
		t.Fatal("message framing")
	}
	if _, err = c.Read(b); err != errUnavailable {
		t.Fatal("text frame accepted")
	}
}

func TestLocalCancelDuringDial(t *testing.T) {
	started, finished := make(chan struct{}), make(chan struct{})
	c := LocalController{dial: func(ctx context.Context, _ mtTarget) (mtConn, string, error) {
		close(started)
		<-ctx.Done()
		close(finished)
		return nil, "", ctx.Err()
	}}
	p, err := c.Start(nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	key, _ := p.key()
	conn := localConn(t, p)
	h, _, _ := fixtureInit(mtTarget{0xdddddddd, 2}, key)
	if _, err = conn.Write(h[:]); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("dial not started")
	}
	c.Stop()
	if _, err = c.Start(&p, 0); err != nil {
		t.Fatal("port not released on cancel")
	}
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("dial not canceled")
	}
	requireClosed(t, conn)
	if s := c.Status(); s.Reason != "" || !s.Running() || s.Used || s.Partial {
		t.Fatal("stale state crossed listener restart")
	}
}
