package update

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"vetra/internal/core"
)

func testTarget(t *testing.T) Target {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "Vetra Test.app", mainBinary)
	if os.MkdirAll(filepath.Dir(binary), 0755) != nil || os.WriteFile(binary, []byte("existing version"), 0755) != nil {
		t.Fatal("fixture setup")
	}
	target := Installed(binary)
	if err := target.check(); err != nil {
		t.Fatal("temporary target", err)
	}
	return target
}

func TestAtomicInstallation(t *testing.T) {
	f := signedFixture(t)
	pkg := Package{f.m, f.data}
	for _, failure := range []string{"verify", "cancel", "replace", "stop", "launch", "success"} {
		t.Run(failure, func(t *testing.T) {
			target := testTarget(t)
			old := filepath.Join(target.path, mainBinary)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stopped, launched := false, false
			result := target.install(ctx, pkg, "1.9.1", func(ctx context.Context, app, v string) error {
				if app == target.path || v != pkg.Version() || !target.stillInstalled() {
					t.Fatal("touched active copy too early")
				}
				if failure == "cancel" {
					cancel()
				}
				if failure == "replace" {
					if os.Rename(old, old+".old") != nil || os.WriteFile(old, []byte("outside change"), 0755) != nil {
						t.Fatal("file change")
					}
				}
				if failure == "verify" {
					return ErrBundle
				}
				return nil
			}, func() error {
				stopped = true
				if failure == "stop" {
					return ErrChanged
				}
				return nil
			}, func(app, v string) error {
				launched = true
				if !stopped || app != target.path || v != pkg.Version() {
					t.Fatal("launch before shutdown")
				}
				if failure == "launch" {
					return ErrLaunch
				}
				return nil
			})
			want := map[string]error{"verify": ErrBundle, "cancel": ErrChanged, "replace": ErrChanged, "stop": ErrChanged, "launch": ErrLaunch}
			if result != want[failure] {
				t.Fatal(result)
			}
			data, err := os.ReadFile(old)
			if err != nil {
				t.Fatal("app gone")
			}
			expected := "existing version"
			if failure == "success" {
				expected = "fixture for MacOS/Vetra"
			}
			if failure == "replace" {
				expected = "outside change"
			}
			if string(data) != expected || launched != (failure == "launch" || failure == "success") || stopped != (launched || failure == "stop") {
				t.Fatal("transaction failure")
			}
			siblings, e := os.ReadDir(filepath.Dir(target.path))
			if e != nil || len(siblings) != 1 {
				t.Fatal("stale staging folder")
			}
		})
	}
	for _, exe := range []string{"", "/Volumes/Test/Vetra.app/Contents/MacOS/Vetra", "/private/tmp/AppTranslocation/U/Vetra.app/Contents/MacOS/Vetra", "/var/tmp/Test", "./Vetra.app/Contents/MacOS/Vetra"} {
		if Installed(exe).check() != ErrLocation {
			t.Error("unsafe location accepted")
		}
	}
}
func TestOSRequirement(t *testing.T) {
	if !macOSCompatible("14.0", "14.0.1") || !macOSCompatible("14.0", "27.2") || macOSCompatible("14.1", "14.0.1") || macOSCompatible("14.0", "") || macOSCompatible("bad", "26.2") {
		t.Fatal("minimum system version")
	}
}
func TestVerifiedStartup(t *testing.T) {
	if waitForLaunch(exec.Command("/usr/bin/printf", "%s", launchMarker(core.Version)), core.Version) != nil {
		t.Fatal("readiness marker")
	}
	if waitForLaunch(exec.Command("/usr/bin/printf", "%s", launchMarker("2.0.0")), "1.10.0") != ErrLaunch {
		t.Fatal("wrong process")
	}
	if waitForLaunch(exec.Command("/usr/bin/false"), core.Version) != ErrLaunch {
		t.Fatal("failed launch")
	}
}

// Run explicitly after the ZIP and its signed manifest have been built. The
// target and preferences are isolated. No installed copy or service is stopped.
func TestSignedReleaseSwap(t *testing.T) {
	if os.Getenv("VETRA_TEST_SIGNED_RELEASE") != "1" {
		t.Skip("requires local signed build")
	}
	base := filepath.Join("..", "..", "build", "Vetra-"+core.Version)
	raw, e := os.ReadFile(base + "-update.json")
	data, e2 := os.ReadFile(base + "-macOS-universal.zip")
	if e != nil || e2 != nil {
		t.Fatal("missing signed artifacts")
	}
	m, e := New().source.authenticate(core.Version, int64(len(data)), raw)
	if e != nil || !m.matches(data) {
		t.Fatal("signature or digest mismatch")
	}
	checkReleaseSwap(t, Package{m, data}, true)
}

// Opt-in live smoke test for the public feed. No GitHub token, private signing
// key, production install, application launch or service restart is needed.
func TestPublicReleaseDownloadAndSwap(t *testing.T) {
	if os.Getenv("VETRA_CHECK_PUBLIC_UPDATE") != "1" {
		t.Skip("requires explicit access to the public release server")
	}
	c := New()
	const old = "1.9.1"
	release, err := c.Latest(t.Context(), old)
	if err != nil || release.Version == "" {
		t.Fatal("public release metadata", err)
	}
	same, err := c.Latest(t.Context(), release.Version)
	if err != nil || same.Version != "" {
		t.Fatal("offered the same version again", err)
	}
	current, err := c.Latest(t.Context(), core.Version)
	newerVersion, versionErr := newer(release.Version, core.Version)
	if err != nil || versionErr != nil || (current.Version != "") != newerVersion {
		t.Fatal("unexpected offer to installed version", err, versionErr)
	}
	var last int
	p, err := c.Download(t.Context(), old, release, func(progress int) {
		if progress <= last || progress > 100 {
			t.Fatal("invalid progress")
		}
		last = progress
	})
	if err != nil || p.Version() != release.Version || last != 100 {
		t.Fatal("download or verification", err)
	}
	t.Logf("verified public version %s, %d bytes, upgrade available: %t", release.Version, len(p.archive), newerVersion)
	checkReleaseSwap(t, p, false)
}

func checkReleaseSwap(t *testing.T, p Package, launchUI bool) {
	t.Helper()
	target := testTarget(t)
	stop := func() error { return nil }
	err := target.install(t.Context(), p, "1.9.1", validateBundle, stop, func(path, v string) error { return waitForLaunch(exec.Command("/usr/bin/false"), v) })
	if err != ErrLaunch || !target.stillInstalled() {
		t.Fatal("real rollback", err)
	}
	if err = target.install(t.Context(), p, "1.9.1", validateBundle, stop, func(path, v string) error {
		if !launchUI {
			return validateBundle(t.Context(), path, v)
		}
		cmd := exec.Command(filepath.Join(path, mainBinary), "--ui-check", "--update-launch")
		cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
		return waitForLaunch(cmd, v)
	}); err != nil {
		t.Fatal("real install", err)
	}
	if target.stillInstalled() || validateBundle(t.Context(), target.path, p.Version()) != nil {
		t.Fatal("bad replacement")
	}
}
