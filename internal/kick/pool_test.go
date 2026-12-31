package kick

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func loopback(t *testing.T) *net.TCPListener {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func background(t *testing.T, spawn starter, empty, idle time.Duration) (string, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	dir := t.TempDir()
	p := &pool{ctx: ctx, parent: dir, empty: empty, idle: idle, cooldown: time.Second, start: spawn, notify: func(Status) {}}
	l := loopback(t)
	done := make(chan struct{})
	go func() { p.serve(l); close(done) }()
	closeAll := sync.OnceFunc(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			t.Error("route failed to drain")
		}
		if entries, e := os.ReadDir(dir); e != nil || len(entries) != 0 {
			t.Error("temporary files after shutdown")
		}
	})
	t.Cleanup(closeAll)
	return l.Addr().String(), closeAll
}

func testCertificate(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, DNSNames: []string{"kick.com", "web.kick.com"}}
	der, e := x509.CreateCertificate(rand.Reader, cert, cert, pub, priv)
	if e != nil {
		t.Fatal(e)
	}
	x, e := x509.ParseCertificate(der)
	if e != nil {
		t.Fatal(e)
	}
	roots := x509.NewCertPool()
	roots.AddCert(x)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, roots
}

// Acts only as a local test endpoint. The test browser verifies the actual
// endpoint certificate and encrypted round trip through both local sockets.
func fakeEndpoint(c net.Conn, cert tls.Certificate) error {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	reader := bufio.NewReader(c)
	first, err := reader.ReadString('\n')
	if err != nil {
		return err
	}
	authority := strings.TrimSuffix(strings.TrimPrefix(first, "CONNECT "), ":443 HTTP/1.1\r\n")
	if !allowed(authority) {
		return errors.New("bad CONNECT target")
	}
	second, _ := reader.ReadString('\n')
	end, _ := reader.ReadString('\n')
	if second != "Host: "+authority+":443\r\n" || end != "\r\n" || reader.Buffered() != 0 {
		return errors.New("unsolicited bytes before ACK")
	}
	if _, e := io.WriteString(c, established); e != nil {
		return e
	}
	server := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13})
	defer server.Close()
	if e := server.Handshake(); e != nil {
		return e
	}
	if server.ConnectionState().ServerName != authority {
		return errors.New("SNI mismatch")
	}
	var data [4]byte
	if _, err := io.ReadFull(server, data[:]); err != nil || string(data[:]) != "ping" {
		return errors.New("request lost")
	}
	_, err = io.WriteString(server, "pong")
	return err
}

func fakeChild(ctx context.Context, port int, closed chan<- struct{}) *relay {
	life, cancel := context.WithCancel(ctx)
	r := &relay{port: port, cancel: cancel, done: make(chan struct{})}
	go func() {
		<-life.Done()
		close(r.done)
		if closed != nil {
			closed <- struct{}{}
		}
	}()
	return r
}

func TestBrowserTLSRoundTripLazySharedAndIdle(t *testing.T) {
	cert, roots := testCertificate(t)
	target := loopback(t)
	var calls atomic.Int32
	stopped := make(chan struct{}, 2)
	addr, stop := background(t, func(ctx context.Context, dir string, notify func(int)) (*relay, error) {
		calls.Add(1)
		time.Sleep(45 * time.Millisecond)
		return fakeChild(ctx, target.Addr().(*net.TCPAddr).Port, stopped), nil
	}, 180*time.Millisecond, time.Second)
	if calls.Load() != 0 {
		t.Fatal("eager start")
	}
	batch := func(count int) {
		results := make(chan error, count*2)
		go func() {
			for i := 0; i < count; i++ {
				c, e := target.AcceptTCP()
				if e != nil {
					results <- e
					continue
				}
				go func() { results <- fakeEndpoint(c, cert) }()
			}
		}()
		request := func(host string) error {
			c, e := tls.DialWithDialer(&net.Dialer{Timeout: 4 * time.Second}, "tcp4", addr, &tls.Config{ServerName: host, RootCAs: roots, MinVersion: tls.VersionTLS13})
			if e != nil {
				return e
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(3 * time.Second))
			if _, e = io.WriteString(c, "ping"); e != nil {
				return e
			}
			var reply [4]byte
			if _, e = io.ReadFull(c, reply[:]); e != nil {
				return e
			}
			if string(reply[:]) != "pong" {
				return errors.New("TLS response modified")
			}
			return nil
		}
		for i := 0; i < count; i++ {
			go func() { results <- request([]string{"kick.com", "web.kick.com"}[i%2]) }()
		}
		for range 2 * count {
			select {
			case e := <-results:
				if e != nil {
					t.Fatal(e)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("browser handshake stalled")
			}
		}
	}
	batch(8)
	if calls.Load() != 1 {
		t.Fatal("concurrent startups", calls.Load())
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("idle relay retained")
	}
	batch(2)
	stop()
	if calls.Load() != 2 {
		t.Fatal("did not reconnect after idle")
	}
}

func TestNoNetworkForInvalidHostOrPlaintext(t *testing.T) {
	var calls atomic.Int32
	addr, _ := background(t, func(context.Context, string, func(int)) (*relay, error) { calls.Add(1); return nil, ErrRelay }, time.Second, time.Second)
	for _, sni := range []string{"127.0.0.1", "other.invalid", "www.kick.com", "web.kick.com.other.invalid", "kick.com.other.invalid", "player.kick.com", "a.web.kick.com"} {
		c, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp4", addr, &tls.Config{ServerName: sni, RootCAs: x509.NewCertPool()})
		if err == nil {
			c.Close()
			t.Fatal("unexpected TLS reply")
		}
	}
	for _, s := range []string{"CONNECT kick.com:443 HTTP/1.1\r\nHost: kick.com\r\n\r\n", "GET / HTTP/1.1\r\n\r\n", "\x16\x03\x03\xff\xff", "no TLS data"} {
		c, err := net.DialTimeout("tcp4", addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(time.Second))
		_, _ = io.WriteString(c, s)
		_ = c.(*net.TCPConn).CloseWrite()
		n, _ := c.Read(make([]byte, 8))
		_ = c.Close()
		if n != 0 {
			t.Fatal("inspector sent bytes to browser")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid TLS triggered third-party connection")
	}
}

func TestCooldownAndCancellationDuringStartup(t *testing.T) {
	var calls atomic.Int32
	addr, stop := background(t, func(context.Context, string, func(int)) (*relay, error) {
		calls.Add(1)
		return nil, ErrRoute
	}, time.Second, time.Second)
	rejected := func(addr string) error {
		c, e := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp4", addr, &tls.Config{ServerName: "kick.com", RootCAs: x509.NewCertPool()})
		if e == nil {
			c.Close()
			return fmt.Errorf("unexpected response")
		}
		return nil
	}
	for range 4 {
		if err := rejected(addr); err != nil {
			t.Fatal(err)
		}
	}
	stop()
	if calls.Load() != 1 {
		t.Fatal("connection storm", calls.Load())
	}
	entered := make(chan struct{})
	addr, stop = background(t, func(ctx context.Context, _ string, _ func(int)) (*relay, error) {
		close(entered)
		<-ctx.Done()
		return nil, ErrRelay
	}, time.Second, time.Second)
	done := make(chan error, 1)
	go func() { done <- rejected(addr) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("startup stalled")
	}
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestNoRelayDataOnRejectedConnect(t *testing.T) {
	for _, host := range []string{"test.invalid", "kick.com\r\nX: injected", "assets.kick.com"} {
		if _, e := link(t.Context(), 49000, host); e == nil {
			t.Fatal("host accepted")
		}
	}
	l := loopback(t)
	done := make(chan error, 1)
	go func() {
		c, err := l.AcceptTCP()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		b := bufio.NewReader(c)
		for range 3 {
			_, _ = b.ReadString('\n')
		}
		_, _ = io.WriteString(c, strings.Repeat("x", len(established)))
		if _, e := b.ReadByte(); e != io.EOF {
			done <- errors.New("data after rejected tunnel")
			return
		}
		done <- nil
	}()
	if c, e := link(t.Context(), l.Addr().(*net.TCPAddr).Port, "kick.com"); e == nil {
		c.Close()
		t.Fatal("false ack accepted")
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}

// Generate a real TLS ClientHello, split it over records and confirm that
// the read-only inspector returns the exact bytes and emits nothing.
func TestFragmentedClientHelloPreserved(t *testing.T) {
	client, wire := net.Pipe()
	defer wire.Close()
	defer client.Close()
	deadline := time.Now().Add(2 * time.Second)
	_ = client.SetDeadline(deadline)
	_ = wire.SetDeadline(deadline)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = tls.Client(client, &tls.Config{ServerName: "web.kick.com", RootCAs: x509.NewCertPool()}).Handshake()
	}()
	header := make([]byte, 5)
	if _, err := io.ReadFull(wire, header); err != nil {
		t.Fatal(err)
	}
	size := int(header[3])*256 + int(header[4])
	if size < 64 || size > 16384 {
		t.Fatal("unexpected browser fixture")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(wire, data); err != nil {
		t.Fatal(err)
	}
	_ = wire.Close()
	<-done
	var records []byte
	for _, chunk := range [][]byte{data[:7], data[7:61], data[61:]} {
		records = append(records, header[0], header[1], header[2], byte(len(chunk)>>8), byte(len(chunk)))
		records = append(records, chunk...)
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	_ = a.SetDeadline(deadline)
	_ = b.SetDeadline(deadline)
	sent := make(chan error, 1)
	go func() { _, e := a.Write(records); sent <- e }()
	host, exact := readHello(t.Context(), b)
	if e := <-sent; e != nil || host != "web.kick.com" || string(records) != string(exact) {
		t.Fatal("changed ClientHello", e)
	}
	_ = b.Close()
	if n, _ := a.Read(make([]byte, 1)); n > 0 {
		t.Fatal("unexpected bytes sent to client")
	}
}

func TestShutdownDuringPartialHello(t *testing.T) {
	var calls atomic.Int32
	addr, stop := background(t, func(context.Context, string, func(int)) (*relay, error) {
		calls.Add(1)
		return nil, ErrRelay
	}, time.Second, time.Second)
	c, err := net.DialTimeout("tcp4", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(time.Second))
	_, _ = c.Write([]byte{22, 3, 3, 1, 1})
	start := time.Now()
	stop()
	if time.Since(start) > time.Second || calls.Load() != 0 {
		t.Fatal("shutdown waited on partial TLS")
	}
	if n, err := c.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Fatal("browser connection survived stop")
	}
}

func TestActiveConnectionQuietTimeout(t *testing.T) {
	dir := t.TempDir()
	stopped := make(chan struct{}, 1)
	ready := make(chan struct{}, 1)
	p := &pool{ctx: t.Context(), parent: dir, empty: 40 * time.Millisecond, idle: 230 * time.Millisecond, cooldown: time.Second,
		notify: func(s Status) {
			if s.Online {
				ready <- struct{}{}
			}
		},
		start: func(ctx context.Context, _ string, _ func(int)) (*relay, error) {
			return fakeChild(ctx, 45600, stopped), nil
		},
	}
	g := p.acquire()
	if g == nil {
		t.Fatal("fixture not started")
	}
	defer g.release()
	<-ready
	for range 5 {
		select {
		case <-stopped:
			t.Fatal("active relay stopped")
		case <-time.After(60 * time.Millisecond):
			g.touch()
		}
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("idle relay with a keep-alive survived")
	}
	p.wg.Wait()
}

func TestUnexpectedChildExitIsNotReplayed(t *testing.T) {
	dir := t.TempDir()
	var runs atomic.Int32
	exited := make(chan struct{})
	result := make(chan error, 1)
	p := &pool{ctx: t.Context(), parent: dir, empty: time.Second, idle: time.Second, cooldown: 2 * time.Second,
		notify: func(s Status) {
			if s.Err != nil {
				result <- s.Err
			}
		},
		start: func(context.Context, string, func(int)) (*relay, error) {
			runs.Add(1)
			return &relay{port: 45700, exit: 4, cancel: func() {}, done: exited}, nil
		},
	}
	g := p.acquire()
	if g == nil {
		t.Fatal("fixture")
	}
	defer g.release()
	close(exited)
	select {
	case e := <-result:
		if e != ErrNoReply {
			t.Fatal("lost no-response status", e)
		}
	case <-time.After(time.Second):
		t.Fatal("did not detect lost relay")
	}
	if g.ctx.Err() == nil || p.acquire() != nil || runs.Load() != 1 {
		t.Fatal("automatic replay or stale identity")
	}
	p.wg.Wait()
}

func TestPendingBrowserDisconnectAndPeek(t *testing.T) {
	l := loopback(t)
	client, e := net.DialTimeout("tcp4", l.Addr().String(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	c, e := l.AcceptTCP()
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if !clientPresent(c) {
		t.Fatal("waiting browser considered gone")
	}
	if _, e := io.WriteString(client, "data"); e != nil {
		t.Fatal(e)
	}
	if !clientPresent(c) {
		t.Fatal("pending bytes considered gone")
	}
	var exact [4]byte
	if _, e := io.ReadFull(c, exact[:]); e != nil || string(exact[:]) != "data" {
		t.Fatal("peek consumed TLS bytes")
	}
	client.Close()
	end := time.Now().Add(time.Second)
	for clientPresent(c) {
		if time.Now().After(end) {
			t.Fatal("stale ClientHello would be sent")
		}
		time.Sleep(time.Millisecond)
	}
}
