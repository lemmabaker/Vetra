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
