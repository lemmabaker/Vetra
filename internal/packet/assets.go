package packet

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"vetra/internal/core"
)

//go:embed data
var stock embed.FS

// The source tree carries no executable. scripts/build.py overlays this
// placeholder with a freshly built and signed Universal 2 image.
//
//go:embed engine.stub
var embeddedEngine []byte

func WriteFile(name string, data []byte, mode fs.FileMode) error {
	file, err := os.CreateTemp(filepath.Dir(name), ".write-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err = file.Write(data); err != nil {
		return err
	}
	if err = file.Chmod(mode); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), name)
}

// Payload comes from the signed helper itself. It never follows paths supplied
// by the GUI, downloads scripts or sources a user's configuration.
func Extract(base string) error {
	if len(embeddedEngine) < 48 || string(embeddedEngine[:8]) != "\xca\xfe\xba\xbe\x00\x00\x00\x02" {
		return errors.New("Ядро не собрано. Запустите scripts/build.py.")
	}
	if err := extractAssets(base); err != nil {
		return err
	}
	return WriteFile(filepath.Join(base, "nfqws2"), embeddedEngine, 0755)
}

func extractAssets(base string) error {
	return fs.WalkDir(stock, "data", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == "data" {
			return nil
		}
		target := filepath.Join(base, strings.TrimPrefix(name, "data/"))
		if d.IsDir() {
			if err = os.Mkdir(target, 0755); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			info, e := os.Lstat(target)
			if e != nil || !info.IsDir() {
				return fmt.Errorf("unsafe payload path: %s", target)
			}
			return os.Chmod(target, 0755)
		}
		data, err := stock.ReadFile(name)
		if err != nil {
			return err
		}
		return WriteFile(target, data, 0644)
	})
}
func WriteLists(root string, c core.Config) error {
	validated, err := c.Validate()
	if err != nil {
		return err
	}
	for name, list := range map[string][]string{
		"list-general-user": validated.Include, "list-exclude-user": validated.Exclude, "ipset-exclude-user": nil,
	} {
		path := filepath.Join(root, "lists", name+".txt")
		text := strings.Join(list, "\n") + "\n"
		if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
			return errors.New("Недопустимый путь к списку.")
		}
		// Write a new inode on every start, even for an unchanged list.
		// The engine reads it once before dropping to nobody.
		if err := WriteFile(path, []byte(text), 0600); err != nil {
			return err
		}
	}
	return nil
}
