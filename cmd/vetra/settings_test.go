package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"vetra/internal/core"
)

func TestSettingsRejectLinksPipesAndSharedFiles(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "safe")
	p := preferences{Config: core.Defaults(), Theme: "dark"}
	b := createBridge(real, "")
	if err := b.save(p); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	other := createBridge(link, "")
	if other.prefs.Theme == "dark" || other.save(p) == nil {
		t.Fatal("followed directory link")
	}
	unsafe := filepath.Join(dir, "unsafe")
	if err := os.Mkdir(unsafe, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(unsafe, preferenceFile)
	src := filepath.Join(real, preferenceFile)
	for _, create := range []func() error{
		func() error { return os.Symlink(src, target) },
		func() error { return os.Link(src, target) },
		func() error { return syscall.Mkfifo(target, 0600) },
	} {
		if err := create(); err != nil {
			t.Fatal(err)
		}
		next := createBridge(unsafe, "")
		if _, err := next.readSettings(); err == nil || next.save(p) == nil {
			t.Fatal("unsafe file accepted")
		}
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(src, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := b.readSettings(); err == nil {
		t.Fatal("world-readable file")
	}
	if err := os.Chmod(src, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(src, core.MaxRequest+1); err != nil {
		t.Fatal(err)
	}
	if _, err := b.readSettings(); err == nil {
		t.Fatal("oversized file")
	}
}

func TestFirstActivationRequiresNativeChoice(t *testing.T) {
	dir := t.TempDir()
	b := createBridge(dir, "")
	c := core.Defaults()
	c.TwitchHD, c.Twitch2K, c.ExternalPreviewDNS = true, true, true
	if _, err := decode(`{"op":"enable","approval":"continue"}`); err == nil {
		t.Fatal("renderer supplied consent")
	}
	if b.acceptNetworkChoice("", c) == nil || b.prefs.NetworkExplained {
		t.Fatal("accepted missing consent")
	}
	if err := b.acceptNetworkChoice("system", c); err != nil {
		t.Fatal(err)
	}
	saved := createBridge(dir, "").prefs
	if !saved.NetworkExplained || !saved.Config.SystemDNSOnly || saved.Config.TwitchHD || saved.Config.ExternalPreviewDNS || saved.Config.Twitch2K {
		t.Fatal("scope not enforced")
	}
}

func TestResetWithoutAdminSession(t *testing.T) {
	dir := t.TempDir()
	b := createBridge(dir, "")
	p := preferences{Config: core.Defaults(), Theme: "light", NetworkExplained: true}
	p.Config.Include = []string{"example.org"}
	if b.localSettingsExist() || b.save(p) != nil || !b.localSettingsExist() {
		t.Fatal("local data not detected")
	}
	side := filepath.Join(dir, "other-file")
	if err := os.WriteFile(side, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.clearSettings(); err != nil || b.localSettingsExist() || !b.prefs.Config.Equal(core.Defaults()) || b.prefs.NetworkExplained {
		t.Fatal("local reset", err)
	}
	if buf, err := os.ReadFile(side); err != nil || string(buf) != "untouched" {
		t.Fatal("unrelated file lost")
	}
	if err := b.clearSettings(); err != nil {
		t.Fatal("reset is not idempotent", err)
	}
}

func TestKickNativeSwitchOnly(t *testing.T) {
	dir := t.TempDir()
	b := createBridge(dir, "")
	if _, e := decode("{\"op\":\"configure\",\"kickChange\":true,\"config\":{}}"); e == nil {
		t.Fatal("WebKit forged a native action")
	}
	cfg := core.Defaults()
	cfg.DisableKick = true
	x := command{Request: core.Request{Op: "configure", Config: &cfg}, kickChange: true}
	// The panel normally binds to a session. Verify the preference store
	// independently of any service that may be running on the test Mac.
	p := b.prefs
	p.Config = *x.Config
	if e := b.save(p); e != nil {
		t.Fatal(e)
	}
	saved := createBridge(dir, "").prefs.Config
	if saved.KickAllowed() {
		t.Fatal("opt out did not persist")
	}
	cfg.DisableKick = false
	cfg.DisableHealth = true
	x.kickChange = false
	updated, e := x.validatedConfig(saved)
	if e != nil || !updated.DisableHealth || !updated.DisableKick {
		t.Fatal("stale draft restored Nym", e)
	}
	x.kickChange = true
	updated, e = x.validatedConfig(saved)
	if e != nil || !updated.KickAllowed() {
		t.Fatal("native opt-in ignored", e)
	}
}
