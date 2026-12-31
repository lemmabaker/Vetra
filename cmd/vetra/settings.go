package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"syscall"

	"vetra/internal/core"
)

const preferenceFile = "interface.json"

var errSettings = errors.New("Не удалось безопасно открыть локальные настройки Vetra. Проверьте владельца и права доступа к папке приложения.")

func privateFile(f *os.File, limit int64, private bool) ([]byte, error) {
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errSettings
	}
	if private {
		st := info.Sys().(*syscall.Stat_t)
		if int(st.Uid) != os.Geteuid() || st.Nlink != 1 || info.Mode().Perm()&0077 != 0 {
			return nil, errSettings
		}
	}
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, errSettings
	}
	return body, nil
}

// Anchor reads and atomic replacements to one verified directory handle.
// Never follow a final symlink or wait for a pipe masquerading as settings.
func (b *bridge) settingsRoot(create bool) (*os.Root, error) {
	if create {
		if err := os.MkdirAll(b.folder, 0700); err != nil {
			return nil, errSettings
		}
	}
	info, err := os.Lstat(b.folder)
	if err != nil || !info.IsDir() || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() || info.Mode().Perm()&0022 != 0 {
		return nil, errSettings
	}
	dir, err := os.OpenRoot(b.folder)
	if err != nil {
		return nil, errSettings
	}
	actual, e := dir.Stat(".")
	if e != nil || !os.SameFile(info, actual) {
		dir.Close()
		return nil, errSettings
	}
	return dir, nil
}

func (b *bridge) readSettings() ([]byte, error) {
	dir, err := b.settingsRoot(false)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	f, err := dir.OpenFile(preferenceFile, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errSettings
	}
	return privateFile(f, core.MaxRequest, true)
}

func (b *bridge) save(p preferences) error {
	dir, err := b.settingsRoot(true)
	if err != nil {
		return err
	}
	defer dir.Close()
	if info, e := dir.Lstat(preferenceFile); e == nil {
		st := info.Sys().(*syscall.Stat_t)
		if !info.Mode().IsRegular() || int(st.Uid) != os.Geteuid() || st.Nlink != 1 {
			return errSettings
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return errSettings
	}
	data, err := json.Marshal(p)
	if err != nil || len(data) > core.MaxRequest {
		return errSettings
	}
	name := ".settings-" + rand.Text()
	f, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errSettings
	}
	defer dir.Remove(name)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil || dir.Rename(name, preferenceFile) != nil {
		return errSettings
	}
	b.prefs = p
	return nil
}

func (b *bridge) localSettingsExist() bool {
	dir, err := b.settingsRoot(false)
	if err != nil {
		return false
	}
	defer dir.Close()
	_, err = dir.Lstat(preferenceFile)
	return err == nil
}

func (b *bridge) clearSettings() error {
	if err := b.removePassword(); err != nil {
		return err
	}
	b.proxy.Stop()
	b.localProxy.Stop()
	b.restoreIssue = ""
	dir, err := b.settingsRoot(false)
	if err == nil {
		defer dir.Close()
		info, e := dir.Lstat(preferenceFile)
		if e == nil {
			// Remove only our settings inode. Never recurse into an unexpected
			// directory or change the contents of a linked object.
			if !info.Mode().IsRegular() || dir.Remove(preferenceFile) != nil {
				return errSettings
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return errSettings
		}
	} else if _, e := os.Lstat(b.folder); !errors.Is(e, os.ErrNotExist) {
		return errSettings
	}
	b.prefs = preferences{Theme: "system", Config: core.Defaults()}
	return nil
}
