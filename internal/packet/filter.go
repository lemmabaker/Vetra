package packet

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

// filterSession has no externally selectable paths or commands. In production
// systemPF always uses the private runtime directory and /sbin/pfctl.
type filterSession struct {
	dir     string
	command func(string, ...string) (string, error)
	boot    func() string
}

var tokenPattern = regexp.MustCompile(`(?im)^\s*token\s*:\s*([0-9]{1,20})\s*$`)
var tokenNumber = regexp.MustCompile(`^[0-9]{1,20}$`)

func (f filterSession) path(name string) string { return filepath.Join(f.dir, name) }
func (f filterSession) mark(key string) error {
	return WriteFile(f.path("activation"), []byte(key), 0600)
}

// Daemon and guard use a common cross-process lock. A guard for a previous
// activation must never clear the next activation's routes, even after a crash.
func (f filterSession) locked(run func() error) error {
	file, err := os.OpenFile(f.path("pf.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	return run()
}
func (f filterSession) acquire() error {
	out, err := f.command("", "-E")
	match := tokenPattern.FindStringSubmatch(out)
	if err != nil || len(match) != 2 {
		return errors.New("PF не выдал идентификатор включения.")
	}
	if _, err = strconv.ParseUint(match[1], 10, 64); err != nil {
		return errors.New("PF выдал неизвестный идентификатор.")
	}
	// A reference is local to this boot. Do not release a token from a previous boot.
	if err = WriteFile(f.path("pf-lease"), []byte(match[1]+"\n"+f.boot()), 0600); err != nil {
		_, _ = f.command("", "-X", match[1])
		return err
	}
	return nil
}
func (f filterSession) release() error {
	name := f.path("pf-lease")
	data, err := os.ReadFile(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	token, previous, _ := strings.Cut(string(data), "\n")
	_, invalid := strconv.ParseUint(token, 10, 64)
	if err != nil || invalid != nil || !tokenNumber.MatchString(token) {
		return errors.New("Не удалось прочитать идентификатор PF.")
	}
	if now := f.boot(); previous != "" && now != "" && now != previous {
		return os.Remove(name)
	}
	if out, e := f.command("", "-X", token); e != nil {
		if !strings.Contains(out, "Invalid argument") && !strings.Contains(out, "No such file") && !strings.Contains(out, "not found") {
			return errors.New("Не удалось освободить ссылку Vetra на PF.")
		}
	}
	return os.Remove(name)
}
func (f filterSession) recover() error { return f.locked(f.recoverLocked) }
func (f filterSession) recoverLocked() error {
	_, a := os.Lstat(f.path("activation"))
	_, b := os.Lstat(f.path("pf-lease"))
	if errors.Is(a, os.ErrNotExist) && errors.Is(b, os.ErrNotExist) {
		return nil
	}
	// Never reload pf.conf, discard global states, change another anchor or call -d.
	if _, err := f.command("", "-a", anchor, "-F", "rules"); err != nil {
		return errors.New("Не удалось убрать правила Vetra. Откройте настройки и удалите службу.")
	}
	if err := f.release(); err != nil {
		return err
	}
	if err := os.Remove(f.path("activation")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
func (f filterSession) guard(key string, stopEngine func() error) error {
	return f.locked(func() error {
		active, err := os.ReadFile(f.path("activation"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if string(active) != key {
			return nil
		}
		if err = f.recoverLocked(); err != nil {
			return err
		}
		return stopEngine()
	})
}
