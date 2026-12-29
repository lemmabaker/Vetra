package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"vetra/internal/core"
	"vetra/internal/packet"
)

func rootDir(path string, mode os.FileMode) error {
	if err := os.Mkdir(path, mode); err == nil {
		// The installer sets umask 077. Keep newly created standard parent
		// directories traversable without modifying an existing Apple directory.
		if err = os.Chmod(path, mode); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Sys().(*syscall.Stat_t).Uid != 0 || info.Mode().Perm()&0022 != 0 {
		return errors.New("unexpected ownership or permissions: " + path)
	}
	return nil
}
func setupDirs() error {
	for _, path := range []string{core.Runtime, packet.Base} {
		if err := rootDir(path, 0711); err != nil {
			return err
		}
	}
	for _, path := range []string{core.Runtime, packet.Base} {
		if err := os.Chmod(path, 0711); err != nil {
			return err
		}
	}
	return nil
}
func checkOwnerMarker(dir string, uid int, allowCreate bool) error {
	name := filepath.Join(dir, "owner")
	info, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) && allowCreate {
		// Never take over an unmarked installation or unrelated data.
		entries, listErr := os.ReadDir(dir)
		if listErr != nil {
			return listErr
		}
		for _, entry := range entries {
			if entry.Name() == "Engine" && entry.IsDir() {
				files, inspectErr := os.ReadDir(filepath.Join(dir, "Engine"))
				if inspectErr == nil && len(files) == 0 {
					continue
				}
			}
			if (entry.Name() == "pf.lock" || entry.Name() == "session.lock") && entry.Type().IsRegular() {
				continue
			}
			return errors.New("каталог службы занят")
		}
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return errors.New("не удалось подтвердить владельца службы")
	}
	stored, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	if string(stored) != strconv.Itoa(uid) {
		return errors.New("служба установлена для другого пользователя")
	}
	return nil
}

// A local build has no notarized daemon. The approved foreground helper
// belongs to this instance of the visible menu bar app. No launchd job is
// installed. An exclusive lock prevents another session from touching its PF.
func SessionLock(uid int, create bool) (*os.File, error) {
	if os.Geteuid() != 0 || uid < 501 || uid > 2147483647 {
		return nil, errors.New("требуется подтверждение администратора")
	}
	for _, name := range []string{core.Service, core.Plist} {
		if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("установлена предыдущая системная служба")
		}
	}
	if err := setupDirs(); err != nil {
		return nil, err
	}
	if err := checkOwnerMarker(core.Runtime, uid, create); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(core.Runtime+"/session.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, errors.New("сеанс Vetra уже открыт")
	}
	// A concurrent startup may have written a different owner before this lock.
	if err = checkOwnerMarker(core.Runtime, uid, create); err == nil && create {
		err = packet.WriteFile(core.Runtime+"/owner", []byte(strconv.Itoa(uid)), 0600)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}
func Remove(uid int) error {
	file, err := SessionLock(uid, false)
	if err != nil {
		return err
	}
	defer file.Close()
	return ClearSession(uid)
}
func ClearSession(uid int) error {
	if err := checkOwnerMarker(core.Runtime, uid, false); err != nil {
		return err
	}
	if err := packet.Recover(); err != nil {
		return err
	}
	return os.RemoveAll(core.Runtime)
}

// An authorization must never reactivate traffic by itself.
func SessionSave(p Preferences) error {
	p.Enabled = false
	return Save(p)
}
func Prepare(uid int) (Preferences, error) {
	if err := checkOwnerMarker(core.Runtime, uid, false); err != nil {
		return Preferences{}, err
	}
	if err := packet.Recover(); err != nil {
		return Preferences{}, err
	}
	if err := packet.Extract(packet.Base); err != nil {
		return Preferences{}, err
	}
	p, err := Load()
	if err != nil {
		// A corrupt store must not strand PF rules or make the control panel
		// unusable. Preserve the file privately and recover with interception off.
		if err = os.Rename(preferences, preferences+".invalid"); err != nil {
			return Preferences{}, err
		}
		p = Defaults()
		err = Save(p)
	}
	p.Enabled = false
	return p, err
}
