package telegram

// A loopback-only SSH peer. It implements no shell, file access or real
// forwarding. Accepted direct-tcpip channels echo their own payload.
import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type testPeer struct {
	listener                   net.Listener
	server                     *ssh.ServerConfig
	pin                        string
	pass                       string
	clientKey                  ed25519.PrivateKey
	login, forward, unexpected atomic.Int32
	block                      atomic.Bool
	connections                sync.Map
}

func ephemeral(t *testing.T) (ed25519.PrivateKey, ssh.Signer) {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return k, s
}
func newTestPeer(t *testing.T, anonymous bool) *testPeer {
	t.Helper()
	_, host := ephemeral(t)
	key, client := ephemeral(t)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &testPeer{listener: listener, clientKey: key, pass: rand.Text(), pin: ssh.FingerprintSHA256(host.PublicKey())}
	p.server = &ssh.ServerConfig{
		NoClientAuth: anonymous,
		PasswordCallback: func(m ssh.ConnMetadata, b []byte) (*ssh.Permissions, error) {
			p.login.Add(1)
			if m.User() != baseConfig().User || string(b) != p.pass {
				return nil, errors.New("bad credentials")
			}
			return nil, nil
		},
		PublicKeyCallback: func(m ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			p.login.Add(1)
			if m.User() != baseConfig().User || !bytes.Equal(k.Marshal(), client.PublicKey().Marshal()) {
				return nil, errors.New("wrong key")
			}
			return nil, nil
		},
	}
	p.server.AddHostKey(host)
	done := make(chan struct{})
	var workers sync.WaitGroup
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			p.connections.Store(conn, true)
			workers.Go(func() { defer p.connections.Delete(conn); p.serve(conn) })
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
		p.drop()
		workers.Wait()
		if p.unexpected.Load() != 0 {
			t.Error("unexpected SSH operation or non-Telegram destination")
		}
	})
	return p
}

func (p *testPeer) drop() {
	p.connections.Range(func(k, v any) bool { _ = k.(net.Conn).Close(); return true })
}
func (p *testPeer) dial(ctx context.Context, addr string) (net.Conn, error) {
	if addr != baseConfig().Address() {
		return nil, errors.New("unexpected peer")
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp4", p.listener.Addr().String())
}
func (p *testPeer) serve(c net.Conn) {
	defer c.Close()
	conn, chans, requests, err := ssh.NewServerConn(c, p.server)
	if err != nil {
		return
	}
	defer conn.Close()
	var workers sync.WaitGroup
	defer workers.Wait()
	workers.Go(func() {
		for r := range requests {
			if r.Type != "keepalive"+openSSHSuffix {
				p.unexpected.Add(1)
			}
			_ = r.Reply(false, nil)
		}
	})
	for ch := range chans {
		var info struct {
			Host   string
			Port   uint32
			Source string
			Origin uint32
		}
		if ch.ChannelType() != "direct-tcpip" || ssh.Unmarshal(ch.ExtraData(), &info) != nil {
			p.unexpected.Add(1)
			_ = ch.Reject(ssh.Prohibited, "denied")
			continue
		}
		addr, err := netip.ParseAddr(info.Host)
		if err != nil || info.Port > 65535 || !allowed(addr, uint16(info.Port)) {
			p.unexpected.Add(1)
			_ = ch.Reject(ssh.Prohibited, "denied")
			continue
		}
		p.forward.Add(1)
		if p.block.Load() {
			_ = ch.Reject(ssh.Prohibited, "not allowed")
			continue
		}
		stream, reqs, e := ch.Accept()
		if e != nil {
			continue
		}
		workers.Go(func() { ssh.DiscardRequests(reqs) })
		workers.Go(func() { defer stream.Close(); _, _ = io.Copy(stream, stream) })
	}
}

type dialogs struct {
	trusts, passwords, saves atomic.Int32
	saved                    chan Profile
	hooks                    Hooks
}

func (p *testPeer) dialogs() *dialogs {
	d := &dialogs{saved: make(chan Profile, 4)}
	d.hooks = Hooks{
		Trust: func(_ context.Context, c Config, fp string) bool {
			d.trusts.Add(1)
			return fp == p.pin && c.Address() == baseConfig().Address()
		},
		Password: func(_ context.Context, _ Config, verified string) (string, error) {
			d.passwords.Add(1)
			if verified != p.pin || d.trusts.Load() == 0 {
				return "", ErrCancelled
			}
			return p.pass, nil
		},
		Save: func(ctx context.Context, v Profile) error {
			if ctx.Err() != nil || !v.Valid() || v.Fingerprint != p.pin {
				return errors.New("profile not verified")
			}
			d.saves.Add(1)
			d.saved <- v
			return nil
		},
	}
	return d
}
func sample(t *testing.T, p *testPeer) (*Controller, Config) {
	t.Helper()
	c := &Controller{dial: p.dial, retryDelay: 100 * time.Millisecond}
	t.Cleanup(c.Stop)
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	cfg := baseConfig()
	cfg.LocalPort = l.Addr().(*net.TCPAddr).Port
	l.Close()
	return c, cfg
}
func waitFor(t *testing.T, c *Controller, phase string) Status {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for {
		s := c.Status()
		if s.Phase == phase {
			return s
		}
		if time.Now().After(deadline) || s.Phase == Failed {
			t.Fatalf("expected %s, got %s (%s)", phase, s.Phase, s.Reason)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func begin(t *testing.T, c *Controller, cfg Config, old *Profile, h Hooks) {
	t.Helper()
	if err := c.Start(cfg, old, h); err != nil {
		t.Fatal(err)
	}
}
func socket(t *testing.T, cfg Config) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp4", cfg.localAddress(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err = conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return conn
}
func exchange(t *testing.T, c net.Conn, send []byte, want []byte) {
	t.Helper()
	if _, err := c.Write(send); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("unexpected response (%v)", err)
	}
}
func auth(t *testing.T, conn net.Conn, pass string, code byte) {
	t.Helper()
	exchange(t, conn, []byte{5, 2, 0, 2}, []byte{5, 2})
	data := append([]byte{1, byte(len(LocalUser))}, LocalUser...)
	data = append(data, byte(len(pass)))
	exchange(t, conn, append(data, pass...), []byte{1, code})
}
func attach(t *testing.T, cfg Config, e Endpoint) net.Conn {
	t.Helper()
	s := socket(t, cfg)
	auth(t, s, e.Secret, 0)
	exchange(t, s, request("149.154.167.51", 443, 1), []byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	b := make([]byte, 8000)
	rand.Read(b)
	exchange(t, s, b, b)
	return s
}
func closed(t *testing.T, s net.Conn) {
	t.Helper()
	_ = s.SetReadDeadline(time.Now().Add(time.Second))
	var b [1]byte
	n, err := s.Read(b[:])
	var timeout net.Error
	if n != 0 || err == nil || (errors.As(err, &timeout) && timeout.Timeout()) {
		t.Fatal("connection not closed")
	}
}
