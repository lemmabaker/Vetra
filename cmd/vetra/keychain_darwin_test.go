package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego"

	"vetra/internal/telegram"
)

// The opt-in integration test passes random fixture data over a private pipe
// between launches of this signed executable. Never target a login keychain.
type testKeychain struct{ Path, Master, Account, Value string }

func TestTemporaryKeychainAcrossLaunches(t *testing.T) {
	if os.Getenv("VETRA_CHECK_KEYCHAIN") != "1" {
		t.Skip("set VETRA_CHECK_KEYCHAIN=1 to test an isolated disposable keychain")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if _, err := purego.Dlopen("/System/Library/Frameworks/Cocoa.framework/Cocoa", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err != nil {
		t.Fatal("Cocoa unavailable")
	}
	pool := send(class("NSAutoreleasePool"), "new")
	defer send(pool, "drain")
	api := loadSecurity()
	if api == nil {
		t.Fatal("Security framework unavailable")
	}
	var create func(string, uint32, *byte, bool, id, *id) int32
	var open func(string, *id) int32
	var unlock func(id, uint32, *byte, bool) int32
	var remove func(id) int32
	for name, fn := range map[string]any{"SecKeychainCreate": &create, "SecKeychainOpen": &open, "SecKeychainUnlock": &unlock, "SecKeychainDelete": &remove} {
		if !bindSymbol(api.library, name, fn) {
			t.Fatal(name)
		}
	}
	var ref id
	if os.Getenv("VETRA_DRY_KEYCHAIN") == "reader" {
		var f testKeychain
		if json.NewDecoder(os.Stdin).Decode(&f) != nil || filepath.Base(f.Path) != "fixture.keychain" || !strings.HasPrefix(filepath.Base(filepath.Dir(f.Path)), "vetra-test-") || f.Master == "" || f.Account == "" {
			t.Fatal("invalid fixture")
		}
		if status := open(f.Path, &ref); status != 0 || ref == 0 {
			t.Fatalf("open: %d", status)
		}
		defer api.release(ref)
		key := []byte(f.Master)
		defer clear(key)
		if status := unlock(ref, uint32(len(key)), &key[0], true); status != 0 {
			t.Fatalf("unlock: %d", status)
		}
		if got, err := (darwinKeychain{isolated: ref}).Get(f.Account, true); err != nil || got != f.Value {
			t.Fatal("secret unavailable after relaunch")
		}
		t.Log("verified next launch")
		return
	}
	dir, err := os.MkdirTemp("", "vetra-test-")
	if err != nil {
		t.Fatal("could not create fixture directory")
	}
	defer os.RemoveAll(dir)
	f := testKeychain{Path: filepath.Join(dir, "fixture.keychain"), Master: rand.Text(), Account: rand.Text(), Value: "тест-🚄" + rand.Text()}
	key := []byte(f.Master)
	defer clear(key)
	if status := create(f.Path, uint32(len(key)), &key[0], false, 0, &ref); status != 0 || ref == 0 {
		t.Fatalf("create: %d", status)
	}
	defer api.release(ref)
	defer func() {
		if status := remove(ref); status != 0 {
			t.Errorf("dispose: %d", status)
		}
	}()
	v := darwinKeychain{isolated: ref}
	missing := func() {
		t.Helper()
		if got, err := v.Get(f.Account, true); got != "" || !errors.Is(err, telegram.ErrMissingPassword) {
			t.Fatal("missing entry was not reported safely")
		}
	}
	missing()
	if v.Put(f.Account, f.Value) != nil {
		t.Fatal("add")
	}
	for _, silent := range []bool{false, true} {
		if got, err := v.Get(f.Account, silent); err != nil || got != f.Value {
			t.Fatal("read")
		}
	}
	other := rand.Text()
	if v.Put(other, f.Value) != nil {
		t.Fatal("add unrelated account")
	}
	old := f.Value
	f.Value = "тест-🛫" + rand.Text()
	if v.Put(f.Account, f.Value) != nil {
		t.Fatal("update")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTemporaryKeychainAcrossLaunches$", "-test.v=true")
	cmd.Env = append(os.Environ(), "VETRA_DRY_KEYCHAIN=reader")
	input, err := json.Marshal(f)
	if err != nil {
		t.Fatal("fixture encoding")
	}
	defer clear(input)
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("verified next launch")) {
		t.Fatal("child could not reopen the saved item")
	}
	if v.Delete(f.Account) != nil || v.Delete(f.Account) != nil {
		t.Fatal("delete")
	}
	missing()
	if got, err := v.Get(other, true); err != nil || got != old {
		t.Fatal("unrelated account changed")
	}
	if v.Delete(other) != nil {
		t.Fatal("delete unrelated")
	}
}
