package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"vetra/internal/core"
)

func TestClosedMessageBoundary(t *testing.T) {
	for _, bad := range []string{`{"op":"exec","value":"echo"}`, `{"op":"status","unknown":1}`, `{"op":"enable","config":{}}`, `{"op":"login"} {}`, `{}`, "[]", strings.Repeat("x", core.MaxRequest+1)} {
		if _, err := decode(bad); err == nil {
			t.Fatal("bad input allowed")
		}
	}
	for _, good := range []string{`{"op":"ready"}`, `{"op":"theme","value":"dark"}`, `{"op":"configure","config":{"plan":{"main":"general"}}}`} {
		if _, err := decode(good); err != nil {
			t.Fatal(good, err)
		}
	}
}
func TestStagingChecksBeforeExecution(t *testing.T) {
	digest := strings.Repeat("d", 64)
	for _, x := range []struct {
		path, digest, mode string
		uid                int
	}{
		{"relative", digest, "session", 501}, {"/file", digest, "session", 0}, {"/x", "abcd", "session", 501}, {"/x", digest, "remove; date", 501}, {"/x\nq", digest, "session", 501},
	} {
		if _, err := installLine(x.path, x.digest, x.mode, x.uid); err == nil {
			t.Fatal("unsafe install command")
		}
	}
	path := "/Applications/Имя Mac's (test) $HOME & x/Vetra.app/Contents/Helpers/VetraService"
	script, err := installLine(path, digest, "session", 501)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-n")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	// Passing through printf checks the quoting only. No installation is run.
	value, err := exec.Command("/bin/sh", "-c", "printf '%s' "+shellQuote(path)).Output()
	if err != nil || string(value) != path {
		t.Fatal("path quoting", err)
	}
	start := strings.Index(script, `"$d/helper" session 501`)
	for _, required := range []string{"umask 077", "/usr/bin/mktemp", "/usr/bin/install", "/usr/bin/shasum", digest, "/usr/bin/codesign --verify --strict"} {
		i := strings.Index(script, required)
		if i < 0 || i > start {
			t.Fatal("missing verification step", required)
		}
	}
	dir := t.TempDir()
	b := createBridge(dir, dir)
	_ = os.MkdirAll(filepath.Join(dir, "Helpers"), 0700)
	_ = os.WriteFile(filepath.Join(dir, "Helpers/VetraService"), []byte("different build"), 0700)
	if err = b.authorize("session"); err == nil || !strings.Contains(err.Error(), "сумма") {
		t.Fatal("unsigned substitution", err)
	}
}
func TestLocalInterfacePreferences(t *testing.T) {
	dir := t.TempDir()
	b := createBridge(dir, dir)
	p := preferences{Config: core.Defaults(), Theme: "light"}
	p.Config.Include = []string{"example.com"}
	if err := b.save(p); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "interface.json")
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("unsafe user file")
	}
	next := createBridge(dir, dir)
	if !next.prefs.Config.Equal(p.Config) || next.prefs.Theme != "light" {
		t.Fatal("preference round trip")
	}
	_ = os.WriteFile(path, []byte("bad json"), 0600)
	if reset := createBridge(dir, dir); reset.prefs.Theme != "system" || !reset.prefs.Config.Equal(core.Defaults()) {
		t.Fatal("invalid fallback")
	}
}
