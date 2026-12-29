package packet

import (
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type pfFake struct {
	calls []string
	fail  string
	boot  string
}

func (f *pfFake) cmd(input string, args ...string) (string, error) {
	flag := strings.Join(args, " ")
	f.calls = append(f.calls, flag)
	if flag == f.fail {
		return "", errors.New("mock pf error")
	}
	if flag == "-E" {
		return "No ALTQ support in kernel\nALTQ related functions disabled\npf enabled\nToken : 18223372036854775813\n", nil
	}
	return "", nil
}
func pfTest(t *testing.T) (filterSession, *pfFake) {
	b := &pfFake{boot: "boot-1"}
	return filterSession{dir: t.TempDir(), boot: func() string { return b.boot }, command: b.cmd}, b
}

const clearRules = "-a " + anchor + " -F rules"
const returnToken = "-X 18223372036854775813"

func TestPFSessionOnlyOwnRules(t *testing.T) {
	f, b := pfTest(t)
	if err := f.recover(); err != nil || len(b.calls) > 0 {
		t.Fatal("touched inactive PF", err)
	}
	if err := f.mark("first"); err != nil {
		t.Fatal(err)
	}
	if err := f.acquire(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pf-lease", "pf.lock", "activation"} {
		info, err := os.Lstat(f.path(name))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("permissions", name, err)
		}
	}
	if err := f.recover(); err != nil {
		t.Fatal(err)
	}
	if err := f.recover(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b.calls, []string{"-E", clearRules, returnToken}) {
		t.Fatal(b.calls)
	}
}
func TestPFDelayedGuardAndReboot(t *testing.T) {
	f, b := pfTest(t)
	_ = f.mark("current")
	if err := f.acquire(); err != nil {
		t.Fatal(err)
	}
	if err := f.guard("old", func() error { t.Fatal("killed new engine"); return nil }); err != nil || len(b.calls) != 1 {
		t.Fatal(b.calls, err)
	}
	b.boot = "boot-2"
	called := false
	if err := f.guard("current", func() error { called = true; return nil }); err != nil || !called {
		t.Fatal("guard did not stop engine", err)
	}
	if !slices.Equal(b.calls, []string{"-E", clearRules}) {
		t.Fatal("released reference from another boot", b.calls)
	}
}
func TestConcurrentGuardAndService(t *testing.T) {
	f, b := pfTest(t)
	if err := f.mark("key"); err != nil {
		t.Fatal(err)
	}
	if err := f.acquire(); err != nil {
		t.Fatal(err)
	}
	var stopped atomic.Int32
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if i%2 == 0 {
				err = f.guard("key", func() error { stopped.Add(1); return nil })
			} else {
				err = f.recover()
			}
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if stopped.Load() > 1 || !slices.Equal(b.calls, []string{"-E", clearRules, returnToken}) {
		t.Fatal("non-atomic cleanup", b.calls)
	}
}
func TestPFRetriesCleanup(t *testing.T) {
	f, b := pfTest(t)
	_ = f.mark("key")
	if err := f.acquire(); err != nil {
		t.Fatal(err)
	}
	b.fail = clearRules
	if err := f.recover(); err == nil {
		t.Fatal("ignored flush failure")
	}
	if _, err := os.Stat(f.path("pf-lease")); err != nil {
		t.Fatal("reference lost")
	}
	b.fail = returnToken
	if err := f.recover(); err == nil {
		t.Fatal("ignored release failure")
	}
	b.fail = ""
	if err := f.recover(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b.calls, []string{"-E", clearRules, clearRules, returnToken, clearRules, returnToken}) {
		t.Fatal(b.calls)
	}
}
func TestPFRejectsBadToken(t *testing.T) {
	f, b := pfTest(t)
	if err := WriteFile(f.path("pf-lease"), []byte("-d\nboot-1"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.release(); err == nil || len(b.calls) > 0 {
		t.Fatal("accepted invalid token")
	}
	for _, bad := range []string{"Token : 42; reboot", "Token : -1", "Token : 99999999999999999999", "Other Token : 32", "Token : 123 456"} {
		f.command = func(string, ...string) (string, error) { return bad, nil }
		if err := f.acquire(); err == nil {
			t.Fatal("accepted invalid PF output", bad)
		}
	}
}
