package update

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path"
	"strings"
)

const contentsPrefix = "Vetra.app/Contents/"

var required = []string{
	"Info.plist", "MacOS/Vetra", "Helpers/VetraService", "_CodeSignature/CodeResources",
	"Resources/Vetra.icns", "Resources/web/index.html", "Resources/web/panel.js", "Resources/web/ui.css",
	"Resources/Licenses/Vetra.txt",
}

func permitted(name string) bool {
	switch name {
	case "Info.plist", "MacOS/Vetra", "Helpers/VetraService", "_CodeSignature/CodeResources", "Resources/Vetra.icns":
		return true
	}
	file := path.Base(name)
	if len(file) > 96 || len(file) < 3 || file[0] == '.' || strings.Contains(file, "..") {
		return false
	}
	for _, c := range file {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_.", c)) {
			return false
		}
	}
	if name == "Resources/Licenses/"+file {
		return path.Ext(file) == ".txt"
	}
	if name == "Resources/web/"+file {
		switch path.Ext(file) {
		case ".css", ".html", ".js", ".ttf", ".png":
			return true
		}
	}
	return false
}

func inspect(archive []byte) ([]*zip.File, error) {
	z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil || len(z.File) > 128 {
		return nil, ErrArchive
	}
	names := make(map[string]bool)
	remaining := uint64(maxExpanded)
	for _, f := range z.File {
		name, ok := strings.CutPrefix(f.Name, contentsPrefix)
		key := strings.ToLower(name)
		mode := uint32(0100644)
		if name == "MacOS/Vetra" || name == "Helpers/VetraService" {
			mode = 0100755
		}
		if !ok || !permitted(name) || names[key] || f.Flags&1 != 0 || f.CreatorVersion>>8 != 3 ||
			f.ExternalAttrs>>16 != mode || !f.Mode().IsRegular() || f.Method != zip.Deflate ||
			f.UncompressedSize64 == 0 || f.UncompressedSize64 > remaining {
			return nil, ErrArchive
		}
		names[key] = true
		remaining -= f.UncompressedSize64
	}
	for _, name := range required {
		if !names[strings.ToLower(name)] {
			return nil, ErrArchive
		}
	}
	return z.File, nil
}

// The signed release ZIP is extracted into a new private sibling of the app.
// Only release-builder files are allowed. Nothing from the ZIP is a link,
// directory entry, permission instruction or external archive command.
func unpack(archive []byte, dir string) error {
	files, err := inspect(archive)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ErrLocation
	}
	defer root.Close()
	for _, f := range files {
		if root.MkdirAll(path.Dir(f.Name), 0755) != nil {
			return ErrLocation
		}
		if err := unpackFile(root, f); err != nil {
			return err
		}
	}
	return nil
}

func unpackFile(root *os.Root, f *zip.File) error {
	in, err := f.Open()
	if err != nil {
		return ErrArchive
	}
	defer in.Close()
	out, err := root.OpenFile(f.Name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, f.Mode().Perm())
	if err != nil {
		return ErrLocation
	}
	size := int64(f.UncompressedSize64)
	n, err := io.Copy(out, io.LimitReader(in, size+1))
	if err == nil {
		err = out.Sync()
	}
	closeErr := out.Close()
	if err != nil || closeErr != nil || n != size {
		return ErrArchive
	}
	return nil
}
