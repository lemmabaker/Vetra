package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"vetra/internal/core"
	"vetra/internal/telegram"
)

type memoryVault struct {
	items               map[string]string
	reads, writes       int
	silent              bool
	denyRead, denyWrite bool
	denyDelete          string
}

func (v *memoryVault) Get(key string, silent bool) (string, error) {
	v.reads++
	v.silent = silent
	if v.denyRead {
		return "", errors.New("private provider error")
	}
	if s, ok := v.items[key]; ok {
		return s, nil
	}
	return "", telegram.ErrMissingPassword
}
func (v *memoryVault) Put(key, s string) error {
	v.writes++
	if v.denyWrite {
		return errors.New(s)
	}
	v.items[key] = s
	return nil
}
func (v *memoryVault) Delete(key string) error {
	if key == v.denyDelete {
		return errors.New("private provider error")
	}
	delete(v.items, key)
	return nil
}
func testLogin(t *testing.T, remember bool) (*bridge, *memoryVault, telegram.Profile, string) {
	t.Helper()
	cfg := dummyServer()
	cfg.Method = telegram.LoginPassword
	fp := make([]byte, 32)
	_, _ = rand.Read(fp)
	p := telegram.Profile{Server: cfg, LocalSecret: rand.Text(), Fingerprint: "SHA256:" + base64.RawStdEncoding.EncodeToString(fp)}
	b := createBridge(t.TempDir(), "")
	v := &memoryVault{items: map[string]string{}}
	b.vault = v
	secret := rand.Text()
	b.askPassword = func(context.Context, telegram.Config) loginAnswer {
		return loginAnswer{secret: secret, accepted: true, remember: remember}
	}
	h := b.loginHooks(false)
	if got, err := h.Password(t.Context(), cfg, p.Fingerprint); got != secret || err != nil || len(v.items) != 0 || v.reads != 0 || b.localSettingsExist() {
		t.Fatal("secret committed before successful probe")
	}
	if err := h.Save(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if b.prefs.ResumeTelegram != remember || b.prefs.RememberSSH != remember || (len(v.items) > 0) != remember {
		t.Fatal("unexpected storage choice")
	}
	return b, v, p, secret
}
func tgControl(op string) command { return command{Request: core.Request{Op: op}} }

func TestRememberedLoginAndManualStop(t *testing.T) {
	b, v, p, secret := testLogin(t, true)
	ctx := t.Context()
	startup := createBridge(b.folder, "")
	startup.vault = v
	startup.askPassword = func(context.Context, telegram.Config) loginAnswer {
		t.Fatal("unnecessary prompt")
		return loginAnswer{}
	}
	if startup.proxy.Status().Running() || v.reads != 0 {
		t.Fatal("loading settings must be passive")
	}
	f := startup.handle(tgControl("ready"))
	data, err := json.Marshal(f)
	if err != nil || !f.Telegram.Remembered || bytes.Contains(data, []byte(secret)) || bytes.Contains(data, []byte(p.LocalSecret)) || bytes.Contains(data, []byte(p.Fingerprint)) {
		t.Fatal("unsafe WebKit projection")
	}
	raw, err := startup.readSettings()
	if err != nil || bytes.Contains(raw, []byte(secret)) || bytes.Contains(raw, []byte(b.prefs.rememberedAccount())) {
		t.Fatal("secret or Keychain metadata in settings")
	}
	h := startup.loginHooks(true)
	if !h.Restoring || h.Trust != nil || v.reads != 0 {
		t.Fatal("restore requires a pinned server")
	}
	if got, e := h.Password(ctx, p.Server, p.Fingerprint); e != nil || got != secret || !v.silent || v.reads != 1 {
		t.Fatal("silent unlock failed")
	}
	settings := filepath.Join(b.folder, preferenceFile)
	before, err := os.Stat(settings)
	if err != nil {
		t.Fatal(err)
	}
	if h.Save(ctx, p) != nil || v.writes != 1 || *startup.prefs.Telegram != p {
		t.Fatal("replaced existing credential during restore")
	}
	if after, err := os.Stat(settings); err != nil || !os.SameFile(before, after) {
		t.Fatal("unchanged settings rewritten on restore", err)
	}
	// Normal termination only closes the controller. An explicit stop also
	// disarms the next launch, retaining the option to reconnect without typing.
	startup.proxy.Stop()
	if !createBridge(b.folder, "").prefs.ResumeTelegram {
		t.Fatal("quit dropped resume state")
	}
	if f := startup.handle(tgControl("telegram-stop")); f.Error != "" || !f.Telegram.Remembered {
		t.Fatal("stop cleared the entry")
	}
	next := createBridge(b.folder, "")
	next.vault = v
	next.resumeProxy()
	if next.prefs.ResumeTelegram || next.proxy.Status().Running() || v.reads != 1 {
		t.Fatal("manual stop ignored")
	}
	if next.startProxy(p.Server, true) == nil {
		t.Fatal("disabled resume accepted")
	}
	h = next.loginHooks(false)
	if got, e := h.Password(ctx, p.Server, p.Fingerprint); got != secret || e != nil || v.silent || h.Save(ctx, p) != nil || !next.prefs.ResumeTelegram {
		t.Fatal("manual reconnect failed")
	}
	if f := next.handle(tgControl("telegram-forget-password")); f.Error != "" || f.Telegram.Remembered || f.Telegram.Server == nil || *f.Telegram.Server != p.Server {
		t.Fatal("could not forget just the password")
	}
	after := createBridge(b.folder, "")
	if after.prefs.RememberSSH || after.prefs.ResumeTelegram || *after.prefs.Telegram != p || len(v.items) != 0 {
		t.Fatal("forget password changed unrelated parameters")
	}
}

func TestCredentialBoundToVerifiedServer(t *testing.T) {
	b, v, p, secret := testLogin(t, true)
	ctx := t.Context()
	other := p.Server
	other.Host = "other.example.org"
	user, port, agent, local := p.Server, p.Server, p.Server, p.Server
	user.User = "other"
	port.Port++
	agent.Method = telegram.LoginAgent
	local.LocalPort++
	h := b.loginHooks(true)
	for _, c := range []telegram.Config{other, user, port, agent} {
		if s, e := h.Password(ctx, c, p.Fingerprint); s != "" || e == nil {
			t.Fatal("cross-account restore allowed")
		}
		if b.startProxy(c, true) == nil {
			t.Fatal("automatic target substitution allowed")
		}
	}
	if s, e := h.Password(ctx, p.Server, p.Fingerprint+"x"); s != "" || e == nil || v.reads != 0 {
		t.Fatal("different fingerprint triggered lookup")
	}
	if s, e := b.loginHooks(false).Password(ctx, local, p.Fingerprint); s != secret || e != nil || v.reads != 1 {
		t.Fatal("local port change lost SSH credential")
	}
	b.askPassword = func(context.Context, telegram.Config) loginAnswer { return loginAnswer{} }
	if s, e := b.loginHooks(false).Password(ctx, other, p.Fingerprint); s != "" || !errors.Is(e, telegram.ErrCancelled) || v.reads != 1 {
		t.Fatal("unexpected fallback")
	}
	old := b.prefs.rememberedAccount()
	next := p
	next.Server = other
	replacement := rand.Text()
	b.askPassword = func(context.Context, telegram.Config) loginAnswer {
		return loginAnswer{secret: replacement, accepted: true, remember: true}
	}
	for _, deny := range []bool{true, false} {
		v.denyDelete = ""
		if deny {
			v.denyDelete = old
		}
		h = b.loginHooks(false)
		if s, e := h.Password(ctx, other, next.Fingerprint); s != replacement || e != nil || v.items[old] != secret {
			t.Fatal("changed stored entry before successful login")
		}
		e := h.Save(ctx, next)
		if deny {
			if !errors.Is(e, telegram.ErrKeychainSave) || v.items[old] != secret || len(v.items) != 1 || *createBridge(b.folder, "").prefs.Telegram != p {
				t.Fatal("old entry not preserved on failure")
			}
		} else if e != nil || v.items[old] != "" || v.items[b.prefs.rememberedAccount()] != replacement || len(v.items) != 1 {
			t.Fatal("credential migration incomplete")
		}
	}
	if err := b.loginHooks(false).Save(ctx, telegram.Profile{Server: agent, Fingerprint: p.Fingerprint, LocalSecret: p.LocalSecret}); err != nil || len(v.items) != 0 || b.prefs.ResumeTelegram {
		t.Fatal("password remained after switching to agent")
	}
}
func TestStorageConsentAndFailures(t *testing.T) {
	ctx := t.Context()
	b, v, p, _ := testLogin(t, false)
	b.resumeProxy()
	if b.proxy.Status().Running() || v.reads+v.writes != 0 {
		t.Fatal("session-only login persisted")
	}
	b.askPassword = func(context.Context, telegram.Config) loginAnswer {
		return loginAnswer{secret: rand.Text(), accepted: true, remember: true}
	}
	for _, failure := range []string{"cancelled", "denied", "settings"} {
		h := b.loginHooks(false)
		if _, e := h.Password(ctx, p.Server, p.Fingerprint); e != nil {
			t.Fatal(e)
		}
		input, cancel := context.WithCancel(ctx)
		if failure == "cancelled" {
			cancel()
		}
		v.denyWrite = failure == "denied"
		if failure == "settings" {
			name := filepath.Join(b.folder, preferenceFile)
			if os.Remove(name) != nil || os.Mkdir(name, 0700) != nil {
				t.Fatal("fixture setup")
			}
		}
		e := h.Save(input, p)
		cancel()
		if e == nil || len(v.items) != 0 || b.prefs.RememberSSH {
			t.Fatal("uncommitted entry retained")
		}
		if failure == "denied" && e != telegram.ErrKeychainSave {
			t.Fatal("provider failure not sanitized")
		}
	}
	for _, op := range []string{"telegram-forget", "reset"} {
		b, v, _, _ := testLogin(t, true)
		v.denyDelete = b.prefs.rememberedAccount()
		if f := b.handle(tgControl("telegram-forget-password")); f.Error != telegram.ErrKeychainSave.Error() || !f.Telegram.Remembered {
			t.Fatal("false deletion confirmation")
		}
		v.denyDelete = ""
		if op == "reset" {
			if e := b.clearSettings(); e != nil {
				t.Fatal(e)
			}
		} else if f := b.handle(tgControl(op)); f.Error != "" {
			t.Fatal("forget failed")
		}
		if len(v.items) != 0 || createBridge(b.folder, "").prefs.Telegram != nil {
			t.Fatal("reset retained entry")
		}
	}
}
func TestRestoreUnavailable(t *testing.T) {
	ctx := t.Context()
	b, v, p, _ := testLogin(t, true)
	var prompts int
	b.askPassword = func(context.Context, telegram.Config) loginAnswer { prompts++; return loginAnswer{} }
	v.denyRead = true
	h := b.loginHooks(true)
	if s, e := h.Password(ctx, p.Server, p.Fingerprint); s != "" || e != telegram.ErrKeychain || prompts > 0 {
		t.Fatal("unsafe locked keychain handling")
	}
	v.denyRead = false
	delete(v.items, b.prefs.rememberedAccount())
	if s, e := h.Password(ctx, p.Server, p.Fingerprint); s != "" || e != telegram.ErrMissingPassword || prompts > 0 {
		t.Fatal("restore prompted for a missing password")
	}
	h.Failed(ctx)
	if createBridge(b.folder, "").prefs.ResumeTelegram {
		t.Fatal("terminal error retained resume")
	}
	if _, err := b.loginHooks(false).Password(ctx, p.Server, p.Fingerprint); !errors.Is(err, telegram.ErrCancelled) || prompts != 1 {
		t.Fatal("manual repair unavailable")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	p.Server.LocalPort = ln.Addr().(*net.TCPAddr).Port
	prefs := b.prefs
	prefs.Telegram = &p
	prefs.ResumeTelegram = true
	if b.save(prefs) != nil {
		t.Fatal("fixture setup")
	}
	b.resumeProxy()
	if s := b.status(); s.Telegram.Phase != telegram.Failed || s.Telegram.Reason == "" || b.prefs.ResumeTelegram || prompts != 1 {
		t.Fatal("local port conflict not recoverable")
	}
}
