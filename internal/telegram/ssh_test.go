package telegram

import (
	"context"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func TestProtectedKey(t *testing.T) {
	peer := newTestPeer(t, false)
	c, cfg := sample(t, peer)
	d := peer.dialogs()
	cfg.Method = LoginKey
	phrase := rand.Text()
	block, err := ssh.MarshalPrivateKeyWithPassphrase(peer.clientKey, "test", []byte(phrase))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "identity")
	if err := os.WriteFile(file, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	d.hooks.ChooseKey = func(_ context.Context, _ Config) (string, bool) { return file, d.trusts.Load() == 1 }
	d.hooks.Passphrase = func(_ context.Context, _ Config) (string, bool) {
		d.passwords.Add(1)
		return phrase, true
	}
	begin(t, c, cfg, nil, d.hooks)
	waitFor(t, c, Online)
	if d.passwords.Load() != 1 || d.saves.Load() != 1 || peer.login.Load() == 0 {
		t.Fatal("key authentication not used")
	}
	e, _ := c.Endpoint()
	attach(t, cfg, e)
	c.Stop()
	d.hooks.Passphrase = func(context.Context, Config) (string, bool) { return rand.Text(), true }
	if _, err := keySigner(t.Context(), cfg, d.hooks); err == nil {
		t.Fatal("wrong passphrase accepted")
	}
}
func TestRejectUnsafeKeyFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "identity")
	if err := os.WriteFile(file, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0400, 0600, 0644, 0700, 0660} {
		if err := os.Chmod(file, mode); err != nil {
			t.Fatal(err)
		}
		_, err := readKey(file)
		if (err == nil) != (mode == 0600 || mode == 0400) {
			t.Fatalf("incorrect SSH file policy for mode %o", mode)
		}
	}
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"identity", dir, link} {
		if _, err := readKey(name); !errors.Is(err, errKeyFile) {
			t.Error("unsafe SSH path accepted")
		}
	}
	if err := os.Link(file, filepath.Join(dir, "second")); err != nil {
		t.Fatal(err)
	}
	if _, err := readKey(file); !errors.Is(err, errKeyFile) {
		t.Error("hard link accepted")
	}
}
func TestLocalAgent(t *testing.T) {
	peer := newTestPeer(t, false)
	c, cfg := sample(t, peer)
	d := peer.dialogs()
	cfg.Method = LoginAgent
	t.Setenv("SSH_AUTH_SOCK", "")
	if _, _, err := agentSigners(t.Context()); !errors.Is(err, errAgent) {
		t.Fatal("agent not available")
	}
	// Darwin's sockaddr_un is shorter than many paths under TMPDIR.
	dir, err := os.MkdirTemp("/tmp", "vt-agent-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "socket")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	t.Setenv("SSH_AUTH_SOCK", path)
	ring := agent.NewKeyring()
	if err := ring.Add(agent.AddedKey{PrivateKey: peer.clientKey}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s, e := l.Accept()
		if e != nil {
			return
		}
		defer s.Close()
		_ = agent.ServeAgent(ring, s)
	}()
	begin(t, c, cfg, nil, d.hooks)
	waitFor(t, c, Online)
	if d.passwords.Load() != 0 || d.trusts.Load() != 1 || peer.login.Load() == 0 {
		t.Fatal("unexpected agent authentication")
	}
	e, _ := c.Endpoint()
	attach(t, cfg, e)
	select {
	case <-done:
	case <-t.Context().Done():
		t.Fatal("agent retained after authentication")
	}
}

func TestAgentOnlyOffersChosenIdentity(t *testing.T) {
	_, first := ephemeral(t)
	_, second := ephemeral(t)
	creds := &credentials{}
	keys := []ssh.Signer{first, second}
	if _, err := selectIdentity(t.Context(), baseConfig(), Hooks{}, creds, keys); !errors.Is(err, ErrCancelled) {
		t.Fatal("agent offered unrelated keys")
	}
	h := Hooks{ChooseIdentity: func(_ context.Context, _ Config, fps []string) int {
		if len(fps) != 2 || fps[1] != ssh.FingerprintSHA256(second.PublicKey()) {
			t.Error("wrong identity labels")
		}
		return 2
	}}
	chosen, err := selectIdentity(t.Context(), baseConfig(), h, creds, keys)
	if err != nil || len(chosen) != 1 || chosen[0] != second {
		t.Fatal("selection ignored")
	}
	chosen, err = selectIdentity(t.Context(), baseConfig(), Hooks{}, creds, []ssh.Signer{second, first})
	if err != nil || len(chosen) != 1 || chosen[0] != second {
		t.Fatal("reconnect changed identity")
	}
	if _, err = selectIdentity(t.Context(), baseConfig(), Hooks{}, creds, []ssh.Signer{first}); err == nil {
		t.Fatal("agent substituted another key")
	}
}

type testForwarder func(context.Context, string, string) (net.Conn, error)

func (f testForwarder) DialContext(ctx context.Context, n, h string) (net.Conn, error) {
	return f(ctx, n, h)
}
func TestTelegramProbeFallback(t *testing.T) {
	count := 0
	dial := testForwarder(func(ctx context.Context, n, h string) (net.Conn, error) {
		count++
		a, e := net.ResolveTCPAddr(n, h)
		if _, ok := ctx.Deadline(); !ok || e != nil || n != "tcp" || a.Port != 443 {
			t.Fatal("probe scope")
		}
		if count == 1 {
			return nil, net.ErrClosed
		}
		left, right := net.Pipe()
		right.Close()
		return left, nil
	})
	if err := checkForwarding(t.Context(), dial); err != nil || count != 2 {
		t.Fatal("alternate DC not checked")
	}
	failed := testForwarder(func(context.Context, string, string) (net.Conn, error) { return nil, net.ErrClosed })
	if !errors.Is(checkForwarding(t.Context(), failed), errRoute) {
		t.Fatal("probe accepted a broken route")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(checkForwarding(ctx, failed), ErrCancelled) {
		t.Fatal("probe ignored cancellation")
	}
}

// Wait past the allowed lifetime of a pre-auth connection. A fresh handshake
// must recheck the original pin and must never ask for or submit a secret twice.
func TestSlowLoginPrompt(t *testing.T) {
	for _, test := range []struct {
		name                   string
		want                   error
		dials, authentications int32
	}{
		{"restore", nil, 2, 1},
		{"first-use", nil, 2, 1},
		{"changed-key", errKeyChanged, 2, 0},
		{"cancelled", ErrCancelled, 1, 0},
		{"wrong-secret", errAuth, 2, 1},
		{"keychain-denied", ErrKeychain, 1, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := newTestPeer(t, false)
			other := newTestPeer(t, false)
			p := newProfile(baseConfig(), nil)
			dialogs := peer.dialogs()
			h := dialogs.hooks
			var wantTrust int32
			if test.name == "first-use" {
				wantTrust = 1
			} else {
				p.Fingerprint = peer.pin
				h.Trust = nil
				h.Restoring = true
			}
			var dials, reads int32
			dial := func(ctx context.Context, addr string) (net.Conn, error) {
				dials++
				if dials > 1 && test.name == "changed-key" {
					return other.dial(ctx, addr)
				}
				return peer.dial(ctx, addr)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			h.Password = func(_ context.Context, c Config, fp string) (string, error) {
				reads++
				if c != p.Server || fp != peer.pin {
					return "", ErrCancelled
				}
				// The server went away while the user was answering the prompt.
				peer.drop()
				time.Sleep(25 * time.Millisecond)
				switch test.name {
				case "cancelled":
					cancel()
				case "wrong-secret":
					return rand.Text(), nil
				case "keychain-denied":
					return "", ErrKeychain
				}
				return peer.pass, nil
			}
			client, err := connect(ctx, dial, &p, h, &credentials{}, 5*time.Millisecond)
			if client != nil {
				client.Close()
			}
			if !errors.Is(err, test.want) || (client == nil) != (test.want != nil) || dials != test.dials || reads != 1 || dialogs.trusts.Load() != wantTrust || peer.login.Load() != test.authentications || other.login.Load() != 0 || dialogs.saves.Load() != 0 {
				t.Fatalf("unexpected handshake outcome: %v, dials=%d, prompts=%d, logins=%d/%d", err, dials, reads, peer.login.Load(), other.login.Load())
			}
		})
	}
}
