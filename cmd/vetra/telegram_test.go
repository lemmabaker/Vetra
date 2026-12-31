package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vetra/internal/core"
	"vetra/internal/telegram"
)

func dummyServer() telegram.Config {
	return telegram.Config{Host: "vps.example.org", Port: 22, User: "test_relay", Method: telegram.LoginAgent, LocalPort: 17890}
}
func TestTelegramBridgeBoundary(t *testing.T) {
	start := command{Request: core.Request{Op: "telegram-start"}}
	server := dummyServer()
	start.Telegram = &server
	msg, err := json.Marshal(start)
	if err != nil {
		t.Fatal(err)
	}
	x, err := decode(string(msg))
	if err != nil || x.Telegram == nil || *x.Telegram != server {
		t.Fatal("valid Telegram command rejected")
	}
	raw, err := json.Marshal(x.Request)
	if err != nil || bytes.Contains(raw, []byte(server.Host)) || bytes.Contains(raw, []byte(server.User)) {
		t.Fatal("profile leaked to service")
	}
	for _, extra := range []string{"password", "passphrase", "localSecret", "fingerprint", "identityFile", "privateKey", "rememberSSH", "resumeTelegram", "remembered", "bind", "destination", "command", "approval"} {
		changed := strings.Replace(string(msg), `"host":`, `"`+extra+`":"test","host":`, 1)
		if _, err := decode(changed); err == nil {
			t.Fatalf("untrusted %s accepted", extra)
		}
	}
	for _, bad := range []string{`{"op":"telegram-start"}`, `{"op":"telegram-stop","value":"123"}`, `{"op":"telegram-open","telegram":{}}`,
		`{"op":"telegram-details","config":{}}`, `{"op":"telegram-forget","value":"abc"}`,
		`{"op":"telegram-forget-password","value":"abc"}`, `{"op":"telegram-forget-password","telegram":{}}`,
		`{"op":"telegram-start","resumeTelegram":true}`, `{"op":"telegram-start","rememberSSH":true}`, `{"op":"enable","telegram":{}}`,
		strings.Replace(string(msg), server.Host, "127.0.0.1", 1), strings.Replace(string(msg), "telegram-start", "configure", 1),
	} {
		if _, err := decode(bad); err == nil {
			t.Fatal("invalid bridge input accepted")
		}
	}
	for _, op := range []string{"telegram-stop", "telegram-open", "telegram-details", "telegram-forget", "telegram-forget-password"} {
		if _, err := decode(`{"op":"` + op + `"}`); err != nil {
			t.Error("valid control rejected")
		}
	}
}
func TestTelegramPreferences(t *testing.T) {
	dir := t.TempDir()
	b := createBridge(dir, "")
	if b.prefs.Telegram != nil || b.proxy.Status().Running() {
		t.Fatal("proxy should be opt-in")
	}
	cfg := dummyServer()
	profile := telegram.Profile{Server: cfg, LocalSecret: rand.Text(), Fingerprint: "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))}
	if err := b.commitProxy(t.Context(), profile, &loginAttempt{}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, preferenceFile))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("unsafe storage permissions")
	}
	copy := createBridge(dir, "")
	if copy.prefs.Telegram == nil || *copy.prefs.Telegram != profile || copy.proxy.Status().Running() {
		t.Fatal("local reconnect profile not restored safely")
	}
	ready := copy.handle(command{Request: core.Request{Op: "ready"}})
	data, err := json.Marshal(ready)
	if err != nil || ready.Telegram.Server == nil || *ready.Telegram.Server != cfg || bytes.Contains(data, []byte(profile.LocalSecret)) || bytes.Contains(data, []byte(profile.Fingerprint)) {
		t.Fatal("wrong WebKit projection")
	}
	f := copy.handle(command{Request: core.Request{Op: "telegram-forget"}})
	if f.Error != "" || f.Telegram.Server != nil || copy.prefs.Telegram != nil || createBridge(dir, "").prefs.Telegram != nil {
		t.Fatal("forget left profile behind")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := copy.commitProxy(cancelled, profile, &loginAttempt{}); err == nil || copy.prefs.Telegram != nil {
		t.Fatal("late connection resurrected deleted profile")
	}
	invalid := profile
	invalid.LocalSecret = ""
	if err := copy.commitProxy(t.Context(), invalid, &loginAttempt{}); err == nil {
		t.Fatal("unconfirmed credentials saved")
	}
	if err := b.clearSettings(); err != nil || b.prefs.Telegram != nil || b.localSettingsExist() {
		t.Fatal("reset retained server")
	}
}
func TestTelegramTrayIndependence(t *testing.T) {
	cfg := dummyServer()
	for _, f := range []frame{activeFrame(), {State: core.EmptyState()}, {State: core.EmptyState(), Repair: true}} {
		if trayFor(f).TGCanStart {
			t.Fatal("unsaved proxy available")
		}
		f.Telegram.Server = &cfg
		if trayFor(f).operation(trayTGStart) != "telegram-start" {
			t.Fatal("saved proxy not available")
		}
		for _, phase := range []string{telegram.Connecting, telegram.Online, telegram.Retrying} {
			f.Telegram.Status = telegram.Status{Phase: phase}
			m := trayFor(f)
			if m.TGCanStart || !m.TGCanStop || m.TGReady != (phase == telegram.Online) || m.operation(trayTGStop) != "telegram-stop" {
				t.Fatal("wrong proxy menu controls")
			}
			if strings.Contains(m.Tip, cfg.Host) || strings.Contains(m.Tip, cfg.User) {
				t.Fatal("connection details in menu")
			}
		}
		f.Busy = "check"
		m := trayFor(f)
		if m.TGCanStop || m.TGReady || m.TGCanStart {
			t.Fatal("overlapping operation allowed")
		}
	}
}

func TestLocalTelegramBridge(t *testing.T) {
	for _, suffix := range []string{"start", "stop", "open", "details", "forget"} {
		op := "telegram-local-" + suffix
		x := `{"op":"` + op + `"`
		if _, err := decode(x + "}"); err != nil {
			t.Fatalf("missing action %s", op)
		}
		for _, field := range []string{`"telegram":{}`, `"value":"x"`, `"config":{}`,
			`"port":9090`, `"host":"example.org"`, `"secret":"test"`, `"localProxy":{}`, `"localTelegram":{}`} {
			if _, err := decode(x + "," + field + "}"); err == nil {
				t.Fatalf("unexpected input in %s", op)
			}
		}
	}
	b, v, profile, _ := testLogin(t, true)
	defer b.localProxy.Stop()
	start := tgControl("telegram-local-start")
	f := b.handle(start)
	p := b.prefs.LocalProxy
	if f.Error != "" || !f.LocalTelegram.Running() || p == nil || !p.Valid() ||
		!p.Enabled || !f.LocalTelegram.Saved || f.LocalTelegram.Port != p.Port || f.LocalTelegram.Used {
		t.Fatal("missing local listener or incorrect state")
	}
	if v.reads != 0 || v.writes != 1 || *b.prefs.Telegram != profile || !b.prefs.ResumeTelegram {
		t.Fatal("SSH changed")
	}
	raw, err := json.Marshal(f)
	if err != nil || bytes.Contains(raw, []byte(p.Secret)) || bytes.Contains(raw, []byte("tg://")) {
		t.Fatal("local secret in renderer")
	}
	info, err := os.Stat(filepath.Join(b.folder, preferenceFile))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("unsafe local credentials")
	}
	server := profile.Server
	server.LocalPort = p.Port
	change := tgControl("telegram-start")
	change.Telegram = &server
	if bad := b.handle(change); bad.Error == "" || bad.Telegram.Running() || !bad.LocalTelegram.Running() {
		t.Fatal("ambiguous listener")
	}
	if v.reads != 0 || *b.prefs.Telegram != profile {
		t.Fatal("conflict asked for credentials")
	}
	if off := b.handle(tgControl("telegram-stop")); !off.LocalTelegram.Running() {
		t.Fatal("VPS stop disabled local")
	}
	b.localProxy.Stop()
	b2 := createBridge(b.folder, "")
	defer b2.localProxy.Stop()
	if b2.localProxy.Status().Running() || b2.prefs.LocalProxy == nil || *b2.prefs.LocalProxy != *p {
		t.Fatal("loading must be passive")
	}
	b2.resumeProxy()
	b2.resumeProxy()
	e, ok := b2.localProxy.Endpoint()
	if !ok || e.Secret != "dd"+p.Secret || e.Port != p.Port || !e.MTProto {
		t.Fatal("automatic local restore")
	}
	if off := b2.handle(tgControl("telegram-local-stop")); off.LocalTelegram.Running() || !off.LocalTelegram.Saved {
		t.Fatal("manual stop")
	}
	b3 := createBridge(b.folder, "")
	defer b3.localProxy.Stop()
	b3.resumeProxy()
	if b3.localProxy.Status().Running() {
		t.Fatal("manual stop ignored")
	}
	if !b3.handle(start).LocalTelegram.Running() || *b3.prefs.LocalProxy != *p {
		t.Fatal("manual restore changed key")
	}
	if f := b3.handle(tgControl("telegram-local-forget")); f.LocalTelegram.Saved || f.LocalTelegram.Running() {
		t.Fatal("forget left endpoint")
	}
	if b3.prefs.LocalProxy != nil || b3.prefs.Telegram == nil || *b3.prefs.Telegram != profile || !b3.prefs.RememberSSH {
		t.Fatal("reset crossed profiles")
	}
	if !b3.handle(start).LocalTelegram.Running() || b3.prefs.LocalProxy.Secret == p.Secret {
		t.Fatal("reset did not rotate key")
	}
	b3.vault = v
	if err := b3.clearSettings(); err != nil || b3.localProxy.Status().Running() || b3.prefs.LocalProxy != nil || b3.localSettingsExist() {
		t.Fatal("reset failed")
	}
}

func TestLocalTelegramSaveFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, preferenceFile), 0700); err != nil {
		t.Fatal(err)
	}
	b := createBridge(dir, "")
	defer b.localProxy.Stop()
	if f := b.handle(tgControl("telegram-local-start")); f.Error == "" || f.LocalTelegram.Running() || b.prefs.LocalProxy != nil {
		t.Fatal("unsaved local endpoint active")
	}
}

func TestLocalTelegramTray(t *testing.T) {
	for _, f := range []frame{activeFrame(), {State: core.EmptyState()}, {State: core.EmptyState(), Repair: true}} {
		m := trayFor(f)
		if m.operation(trayLocalStart) != "telegram-local-start" || m.operation(trayLocalStop) != "" {
			t.Fatal("local startup in menu")
		}
		f.Telegram.Phase = telegram.Online
		f.LocalTelegram.Phase = telegram.Online
		f.LocalTelegram.Used = true
		m = trayFor(f)
		if !m.TGReady || !m.LocalCanStop || m.operation(trayLocalStop) != "telegram-local-stop" ||
			m.operation(trayLocalStart) != "" || m.operation(trayTGStop) != "telegram-stop" {
			t.Fatal("independent local/SSH controls")
		}
		f.Busy = "check"
		m = trayFor(f)
		if m.LocalCanStop || m.LocalCanStart || m.TGReady || m.operation(trayLocalStop) != "" {
			t.Fatal("stale local controls")
		}
	}
}
