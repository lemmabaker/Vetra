package update

import (
	"context"
	"debug/macho"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"vetra/internal/core"
)

// The running application decides the only possible destination at startup.
// No install path, executable name or launch argument is accepted from a feed.
type Target struct {
	path            string
	app, executable os.FileInfo
}

const mainBinary = "Contents/MacOS/Vetra"

func Installed(executable string) Target {
	path := filepath.Dir(filepath.Dir(filepath.Dir(executable)))
	if !filepath.IsAbs(path) || filepath.Ext(path) != ".app" || filepath.Join(path, mainBinary) != executable ||
		strings.Contains(path, "/AppTranslocation/") || strings.HasPrefix(path, "/Volumes/") || os.Geteuid() == 0 {
		return Target{}
	}
	if actual, err := filepath.EvalSymlinks(path); err != nil || actual != path {
		return Target{}
	}
	app, err := os.Lstat(path)
	if err != nil || !app.IsDir() {
		return Target{}
	}
	info, err := os.Lstat(executable)
	if err != nil || !info.Mode().IsRegular() {
		return Target{}
	}
	return Target{path, app, info}
}
func (t Target) stillInstalled() bool {
	a, e := os.Lstat(t.path)
	b, f := os.Lstat(filepath.Join(t.path, mainBinary))
	return e == nil && f == nil && os.SameFile(a, t.app) && os.SameFile(b, t.executable)
}
func (t Target) check() error {
	if t.path == "" {
		return ErrLocation
	}
	if !t.stillInstalled() {
		return ErrChanged
	}
	return nil
}

func macOSCompatible(required, actual string) bool {
	normalize := func(v string) string {
		if strings.Count(v, ".") == 1 {
			return v + ".0"
		}
		return v
	}
	tooOld, err := newer(normalize(required), normalize(actual))
	return err == nil && !tooOld
}

func universal(path string) bool {
	file, err := macho.OpenFat(path)
	if err != nil {
		return false
	}
	defer file.Close()
	if len(file.Arches) != 2 {
		return false
	}
	seen := map[macho.Cpu]bool{}
	for _, arch := range file.Arches {
		if arch.Type != macho.TypeExec {
			return false
		}
		seen[arch.Cpu] = true
	}
	return seen[macho.CpuArm64] && seen[macho.CpuAmd64]
}

func validateBundle(ctx context.Context, path, version string) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	check := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", "--deep", "--all-architectures", path)
	if check.Run() != nil {
		return ErrBundle
	}
	for key, want := range map[string]string{
		"CFBundleIdentifier": core.BundleID, "CFBundleExecutable": "Vetra",
		"CFBundlePackageType": "APPL", "CFBundleShortVersionString": version,
	} {
		got, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", key, "raw", "-o", "-", filepath.Join(path, "Contents/Info.plist")).Output()
		if err != nil || strings.TrimSuffix(string(got), "\n") != want {
			return ErrBundle
		}
	}
	minimum, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", "LSMinimumSystemVersion", "raw", "-o", "-", filepath.Join(path, "Contents/Info.plist")).Output()
	system, e := unix.Sysctl("kern.osproductversion")
	if err != nil || e != nil || !macOSCompatible(strings.TrimSpace(string(minimum)), system) ||
		!universal(filepath.Join(path, mainBinary)) || !universal(filepath.Join(path, "Contents/Helpers/VetraService")) {
		return ErrBundle
	}
	// Local checks only. The new privileged service will still require the
	// normal, separate confirmation when the user turns it on.
	pre := exec.CommandContext(ctx, filepath.Join(path, "Contents/Helpers/VetraService"), "preflight")
	pre.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=C", "HOME=/var/empty", "TMPDIR=" + os.TempDir()}
	if pre.Run() != nil {
		return ErrBundle
	}
	return nil
}

func exchange(a, b string) error { return unix.RenamexNp(a, b, unix.RENAME_SWAP) }

// Install must be called only after foreground confirmation. The old bundle
// stays intact until a fresh process has initialized its native UI. On failure
// restore it with another same-volume atomic exchange.
func (t Target) Install(ctx context.Context, p Package, stop func() error) error {
	return t.install(ctx, p, core.Version, validateBundle, stop, launch)
}
func (t Target) install(ctx context.Context, p Package, current string, verify func(context.Context, string, string) error, stop func() error, start func(string, string) error) error {
	if err := t.check(); err != nil {
		return err
	}
	if ok, e := newer(p.Version(), current); e != nil || !ok || !p.manifest.matches(p.archive) {
		return ErrSignature
	}
	dir, err := os.MkdirTemp(filepath.Dir(t.path), ".vetra-update-")
	if err != nil {
		return ErrLocation
	}
	clean := true
	defer func() {
		if clean {
			_ = os.RemoveAll(dir)
		}
	}()
	if err = unpack(p.archive, dir); err != nil {
		return err
	}
	next := filepath.Join(dir, "Vetra.app")
	if err = verify(ctx, next, p.Version()); err != nil {
		return err
	}
	if err = t.check(); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ErrChanged
	}
	// Never use copy-over or remove-then-move as a fallback.
	if exchange(t.path, next) != nil {
		return ErrLocation
	}
	clean = false
	old, e := os.Lstat(next)
	if e != nil || !os.SameFile(old, t.app) {
		if exchange(t.path, next) != nil {
			return ErrRestore
		}
		clean = true
		return ErrChanged
	}
	err = stop()
	if err == nil {
		err = start(t.path, p.Version())
	}
	if err != nil {
		if exchange(t.path, next) != nil {
			return ErrRestore
		}
		clean = true
		return err
	}
	clean = true
	return nil
}

// The pipe carries just a version marker from the process we launched. It is
// independent of the network, the desktop IPC bridge and the privileged service.
func launch(path, version string) error {
	cmd := exec.Command(filepath.Join(path, mainBinary), "--update-launch")
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return waitForLaunch(cmd, version)
}
func waitForLaunch(cmd *exec.Cmd, version string) error {
	r, w, err := os.Pipe()
	if err != nil {
		return ErrLaunch
	}
	defer r.Close()
	cmd.Stdout = w
	err = cmd.Start()
	w.Close()
	if err != nil {
		return ErrLaunch
	}
	ready := make(chan bool, 1)
	go func() {
		expected := launchMarker(version)
		data := make([]byte, len(expected))
		_, err := io.ReadFull(r, data)
		ready <- err == nil && string(data) == expected
	}()
	select {
	case ok := <-ready:
		if ok {
			_ = cmd.Process.Release()
			return nil
		}
	case <-time.After(45 * time.Second):
	}
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return ErrLaunch
	}
	_ = cmd.Wait()
	return ErrLaunch
}
func launchMarker(v string) string { return "Vetra ready " + v + "\n" }
func NotifyReady()                 { _, _ = io.WriteString(os.Stdout, launchMarker(core.Version)) }
