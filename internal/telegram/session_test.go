package telegram

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSSHAndSOCKS(t *testing.T) {
	p := newTestPeer(t, false)
	c, cfg := sample(t, p)
	d := p.dialogs()
	if c.Status().Running() {
		t.Fatal("auto-started")
	}
	begin(t, c, cfg, nil, d.hooks)
	if err := c.Start(cfg, nil, d.hooks); err == nil {
		t.Fatal("parallel start allowed")
	}
	if waitFor(t, c, Online).Used {
		t.Fatal("probe counted as user traffic")
	}
	saved := <-d.saved
	e, ok := c.Endpoint()
	if !ok || e.Port != cfg.LocalPort || e.Secret == p.pass || e.Secret != saved.LocalSecret || d.trusts.Load() != 1 || d.passwords.Load() != 1 || p.forward.Load() != 1 {
		t.Fatal("wrong trust, login, probe or local credentials")
	}
	s := socket(t, cfg)
	exchange(t, s, []byte{5, 1, 0}, []byte{5, 255})
	closed(t, s)
	s = socket(t, cfg)
	auth(t, s, rand.Text(), 1)
	closed(t, s)
	for _, cmd := range []struct {
		req   []byte
		reply byte
	}{
		{request("127.0.0.1", 443, 1), 2}, {request("example.org", 443, 3), 2}, {request("149.154.167.51", 22, 1), 2},
		{[]byte{5, 3, 0, 1}, 7}, {[]byte{5, 2, 0, 1}, 7},
	} {
		s = socket(t, cfg)
		auth(t, s, e.Secret, 0)
		exchange(t, s, cmd.req, []byte{5, cmd.reply, 0, 1, 0, 0, 0, 0, 0, 0})
		closed(t, s)
	}
	if p.forward.Load() != 1 || c.Status().Used {
		t.Fatal("forbidden request escaped")
	}
	a := attach(t, cfg, e)
	b := attach(t, cfg, e)
	if !c.Status().Used || p.forward.Load() != 3 {
		t.Fatal("traffic went outside SSH")
	}
	c.Stop()
	closed(t, a)
	closed(t, b)
	if _, ok := c.Endpoint(); ok || c.Status().Phase != Off {
		t.Fatal("endpoint left active")
	}
	if leak, err := net.DialTimeout("tcp4", cfg.localAddress(), 200*time.Millisecond); err == nil {
		leak.Close()
		t.Fatal("listener left active")
	}
	begin(t, c, cfg, &saved, d.hooks)
	waitFor(t, c, Online)
	if again, ok := c.Endpoint(); !ok || again != e || d.trusts.Load() != 1 || d.passwords.Load() != 2 {
		t.Fatal("manual reconnect skipped fresh login or lost trust")
	}
}

func TestReconnectAndChangedHost(t *testing.T) {
	p := newTestPeer(t, false)
	other := newTestPeer(t, false)
	c, cfg := sample(t, p)
	d := p.dialogs()
	var attempts atomic.Int32
	c.dial = func(ctx context.Context, addr string) (net.Conn, error) {
		switch attempts.Add(1) {
		case 2:
			return nil, errors.New("synthetic transport outage")
		case 4:
			return other.dial(ctx, addr)
		}
		return p.dial(ctx, addr)
	}
	begin(t, c, cfg, nil, d.hooks)
	waitFor(t, c, Online)
	e, _ := c.Endpoint()
	s := attach(t, cfg, e)
	p.drop()
	waitFor(t, c, Retrying)
	closed(t, s)
	if _, ok := c.Endpoint(); ok {
		t.Fatal("disconnected endpoint was offered")
	}
	closed(t, socket(t, cfg))
	waitFor(t, c, Online)
	if again, ok := c.Endpoint(); !ok || again != e || c.Status().Used || d.trusts.Load() != 1 || d.passwords.Load() != 1 || d.saves.Load() != 1 {
		t.Fatal("recovery lost session or requested new secrets")
	}
	s = attach(t, cfg, e)
	p.drop()
	status := waitFor(t, c, Failed)
	closed(t, s)
	if status.Reason != errKeyChanged.Error() || other.login.Load() != 0 || other.forward.Load() != 0 || d.trusts.Load() != 1 {
		t.Fatal("different server received credentials")
	}
}

func TestRejectBeforeSaving(t *testing.T) {
	for _, test := range []struct {
		name   string
		reason error
	}{
		{"declined", ErrCancelled}, {"cancel-login", ErrCancelled}, {"mismatch", errKeyChanged}, {"bad-password", errAuth},
		{"anonymous", errAuth}, {"prohibited", errForward}, {"unreachable", errNetwork}, {"save", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := newTestPeer(t, test.name == "anonymous")
			c, cfg := sample(t, peer)
			d := peer.dialogs()
			var prior *Profile
			switch test.name {
			case "declined":
				d.hooks.Trust = nil
			case "cancel-login":
				d.hooks.Password = nil
			case "bad-password":
				d.hooks.Password = func(context.Context, Config, string) (string, error) { return rand.Text(), nil }
			case "mismatch":
				p := newProfile(cfg, nil)
				p.Fingerprint = newTestPeer(t, false).pin
				prior = &p
			case "prohibited":
				peer.block.Store(true)
			case "unreachable":
				c.dial = func(context.Context, string) (net.Conn, error) { return nil, errors.New(peer.pass) }
			case "save":
				d.hooks.Save = func(context.Context, Profile) error { return errors.New(peer.pass) }
			}
			begin(t, c, cfg, prior, d.hooks)
			phase := Failed
			if test.reason == ErrCancelled {
				phase = Off
			}
			s := waitFor(t, c, phase)
			if phase == Failed && (s.Reason == "" || (test.reason != nil && s.Reason != test.reason.Error())) {
				t.Fatalf("unexpected failure category: %s", s.Reason)
			}
			if strings.Contains(s.Reason, peer.pass) || strings.Contains(s.Reason, cfg.Host) || strings.Contains(s.Reason, cfg.User) {
				t.Fatal("secret in error")
			}
			if _, ok := c.Endpoint(); ok || d.saves.Load() != 0 {
				t.Fatal("unverified profile saved or offered")
			}
			if (test.name == "declined" || test.name == "mismatch") && (peer.login.Load() != 0 || d.passwords.Load() != 0) {
				t.Fatal("untrusted login")
			}
			if test.name == "mismatch" && d.trusts.Load() != 0 {
				t.Fatal("host pin could be overwritten")
			}
		})
	}
}

func TestStopWhileWaitingForCredentials(t *testing.T) {
	peer := newTestPeer(t, false)
	c, cfg := sample(t, peer)
	d := peer.dialogs()
	ready := make(chan struct{})
	done := make(chan struct{})
	d.hooks.Password = func(ctx context.Context, _ Config, _ string) (string, error) {
		close(ready)
		<-ctx.Done()
		close(done)
		return "", ErrCancelled
	}
	begin(t, c, cfg, nil, d.hooks)
	select {
	case <-ready:
	case <-time.After(4 * time.Second):
		t.Fatal("missing password prompt")
	}
	closed(t, socket(t, cfg))
	c.Stop()
	begin(t, c, cfg, nil, peer.dialogs().hooks)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("prompt still blocked")
	}
	waitFor(t, c, Online)
	if d.saves.Load() != 0 {
		t.Fatal("cancelled session wrote settings")
	}
}

func TestLocalPortInUseAndLoopbackPolicy(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	cfg := baseConfig()
	cfg.LocalPort = l.Addr().(*net.TCPAddr).Port
	var c Controller
	defer c.Stop()
	if err := c.Start(cfg, nil, Hooks{Save: func(context.Context, Profile) error { return nil }}); err == nil || c.Status().Running() {
		t.Fatal("occupied port not rejected")
	}
	if conn, err := dialServer(t.Context(), l.Addr().String()); err == nil {
		conn.Close()
		t.Fatal("resolved loopback VPS allowed")
	}
}

func TestRestoreAfterOfflineLaunch(t *testing.T) {
	peer := newTestPeer(t, false)
	c, cfg := sample(t, peer)
	old := newProfile(cfg, nil)
	old.Fingerprint = peer.pin
	var attempts, reads, failed atomic.Int32
	c.dial = func(ctx context.Context, addr string) (net.Conn, error) {
		if attempts.Add(1) == 1 {
			return nil, errors.New("synthetic transport outage")
		}
		return peer.dial(ctx, addr)
	}
	d := peer.dialogs()
	h := d.hooks
	h.Restoring = true
	h.Trust = nil
	h.Password = func(_ context.Context, got Config, fp string) (string, error) {
		reads.Add(1)
		if got != cfg || fp != peer.pin {
			return "", ErrMissingPassword
		}
		return peer.pass, nil
	}
	h.Failed = func(ctx context.Context) { failed.Add(1) }
	changed := cfg
	changed.User = "other"
	if c.Start(changed, &old, h) == nil || c.Start(cfg, nil, h) == nil {
		t.Fatal("restore requires a matching profile")
	}
	begin(t, c, cfg, &old, h)
	waitFor(t, c, Retrying)
	if reads.Load() != 0 || peer.login.Load() != 0 {
		t.Fatal("password requested before host verification")
	}
	waitFor(t, c, Online)
	endpoint, ok := c.Endpoint()
	if !ok || endpoint.Secret != old.LocalSecret || reads.Load() != 1 || failed.Load() != 0 || d.saves.Load() != 1 || (<-d.saved) != old {
		t.Fatal("restore lost the saved endpoint")
	}
	link := attach(t, cfg, endpoint)
	peer.drop()
	waitFor(t, c, Retrying)
	closed(t, link)
	waitFor(t, c, Online)
	c.Stop()
	if reads.Load() != 1 || failed.Load() != 0 || peer.login.Load() != 2 {
		t.Fatal("unexpected repeat prompt, login or failure")
	}
}

func TestRestoreStopsOnPermanentFailure(t *testing.T) {
	for _, test := range []struct {
		name          string
		reason        error
		logins, reads int32
	}{
		{"host", errKeyChanged, 0, 0}, {"missing", ErrMissingPassword, 0, 1},
		{"locked", ErrKeychain, 0, 1}, {"auth", errAuth, 1, 1}, {"blocked", errForward, 1, 1},
		{"keychain-write", ErrKeychainSave, 1, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := newTestPeer(t, false)
			c, cfg := sample(t, peer)
			old := newProfile(cfg, nil)
			old.Fingerprint = peer.pin
			d := peer.dialogs()
			h := d.hooks
			h.Restoring = true
			var reads, failed atomic.Int32
			switch test.name {
			case "host":
				old.Fingerprint = newTestPeer(t, false).pin
			case "blocked":
				peer.block.Store(true)
			case "keychain-write":
				h.Save = func(context.Context, Profile) error { return ErrKeychainSave }
			}
			h.Password = func(_ context.Context, cfg Config, fp string) (string, error) {
				reads.Add(1)
				if fp != peer.pin {
					return "", ErrCancelled
				}
				switch test.name {
				case "auth":
					return rand.Text(), nil
				case "locked":
					return "", errors.New(peer.pass)
				case "missing":
					return "", ErrMissingPassword
				}
				return peer.pass, nil
			}
			h.Failed = func(context.Context) { failed.Add(1) }
			begin(t, c, cfg, &old, h)
			s := waitFor(t, c, Failed)
			if s.Reason != test.reason.Error() || reads.Load() != test.reads || peer.login.Load() != test.logins || d.saves.Load() != 0 || d.trusts.Load() != 0 || failed.Load() != 1 || s.Running() {
				t.Fatal("unexpected retry, credential access, profile write or unfiltered reason")
			}
		})
	}
}
