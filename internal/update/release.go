// Package update implements the unprivileged update channel for the desktop.
// Neither the service nor the web view handles the archive or its URL.
package update

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"vetra/internal/core"
)

const (
	maxMetadata = 1024 * 1024
	maxManifest = 4096
	maxArchive  = 96 << 20
	maxExpanded = 160 << 20
)

// These are the only errors that may leave this package. In particular a
// transport error can include a private, time-limited GitHub asset URL.
var (
	ErrUnavailable = errors.New("Выпуск Vetra на GitHub недоступен. Повторите проверку позже.")
	ErrRate        = errors.New("GitHub ограничил частоту запросов. Повторите проверку позже.")
	ErrNetwork     = errors.New("Не удалось связаться с GitHub. Проверьте подключение и повторите попытку.")
	ErrRelease     = errors.New("Выпуск неполный или имеет неверный формат. Повторите проверку позже.")
	ErrSignature   = errors.New("Подлинность обновления не подтверждена. Установка отменена.")
	ErrArchive     = errors.New("Архив повреждён или содержит неожиданные файлы. Установка отменена.")
	ErrLocation    = errors.New("Переместите Vetra в доступную для записи папку «Программы» и откройте оттуда.")
	ErrBundle      = errors.New("macOS не подтвердила целостность или совместимость новой версии.")
	ErrChanged     = errors.New("Установленная копия изменилась. Откройте её заново и проверьте обновления.")
	ErrLaunch      = errors.New("Новая версия не запустилась. Восстановлена прежняя копия.")
	ErrRestore     = errors.New("Не удалось подтвердить откат. Старая копия сохранена рядом с приложением.")
)

//go:embed trust.json
var channel []byte

type trust struct {
	Repository int64  `json:"repository"`
	PublicKey  string `json:"publicKey"`
}

func (t trust) key() ed25519.PublicKey {
	key, err := base64.StdEncoding.Strict().DecodeString(t.PublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize || t.Repository < 1 {
		return nil
	}
	return key
}

func parseVersion(s string) ([3]int, bool) {
	var parts [3]int
	v := strings.Split(s, ".")
	if len(v) != 3 {
		return parts, false
	}
	for i, x := range v {
		if len(x) < 1 || len(x) > 6 {
			return parts, false
		}
		n, err := strconv.Atoi(x)
		if err != nil || n < 0 || strconv.Itoa(n) != x {
			return parts, false
		}
		parts[i] = n
	}
	return parts, true
}

// IsNewer rejects malformed or non-stable versions, including local preferences.
func IsNewer(version, installed string) bool {
	ok, err := newer(version, installed)
	return err == nil && ok
}

func newer(version, installed string) (bool, error) {
	a, ok := parseVersion(version)
	b, valid := parseVersion(installed)
	if !ok || !valid {
		return false, ErrRelease
	}
	for k := range a {
		if a[k] != b[k] {
			return a[k] > b[k], nil
		}
	}
	return false, nil
}

type asset struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	State string `json:"state"`
}
type metadata struct {
	Tag        string  `json:"tag_name"`
	Prerelease bool    `json:"prerelease"`
	Draft      bool    `json:"draft"`
	Assets     []asset `json:"assets"`
}

// Release has no URL. Asset IDs are kept in native memory.
type Release struct {
	Version           string
	archive, manifest asset
}

func (r Release) Size() int64 { return r.archive.Size }
func (r Release) valid() bool {
	_, ok := parseVersion(r.Version)
	a, m := r.archive, r.manifest
	return ok && a.ID > 0 && m.ID > 0 && a.ID != m.ID && a.State == "uploaded" && m.State == "uploaded" &&
		a.Name == "Vetra-"+r.Version+"-macOS-universal.zip" && a.Size > 0 && a.Size <= maxArchive &&
		m.Name == "Vetra-"+r.Version+"-update.json" && m.Size > 0 && m.Size <= maxManifest
}

func choose(data []byte, current string) (Release, error) {
	var meta metadata
	if len(data) > maxMetadata || json.Unmarshal(data, &meta) != nil || meta.Prerelease || meta.Draft || !strings.HasPrefix(meta.Tag, "v") {
		return Release{}, ErrRelease
	}
	r := Release{Version: meta.Tag[1:]}
	ok, err := newer(r.Version, current)
	if !ok || err != nil {
		return Release{}, err
	}
	var archives, manifests int
	for _, a := range meta.Assets {
		switch a.Name {
		case "Vetra-" + r.Version + "-macOS-universal.zip":
			r.archive = a
			archives++
		case "Vetra-" + r.Version + "-update.json":
			r.manifest = a
			manifests++
		}
	}
	if archives != 1 || manifests != 1 || !r.valid() {
		return Release{}, ErrRelease
	}
	return r, nil
}

type manifest struct {
	Version   string `json:"version"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
}

func (m manifest) message(repository int64) []byte {
	return []byte(fmt.Sprintf("Vetra update v1\n%s\n%d\n%s\n%d\n%s\n", core.BundleID, repository, m.Version, m.Size, m.SHA256))
}

func (t trust) authenticate(version string, size int64, raw []byte) (manifest, error) {
	var m manifest
	key := t.key()
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	_, valid := parseVersion(version)
	if !valid || key == nil || len(raw) > maxManifest || d.Decode(&m) != nil || d.Decode(new(any)) != io.EOF ||
		m.Version != version || m.Size != size || size < 1 || size > maxArchive {
		return manifest{}, ErrSignature
	}
	digest, e := hex.DecodeString(m.SHA256)
	signature, err := base64.StdEncoding.Strict().DecodeString(m.Signature)
	if e != nil || len(digest) != sha256.Size || hex.EncodeToString(digest) != m.SHA256 ||
		err != nil || base64.StdEncoding.EncodeToString(signature) != m.Signature || !ed25519.Verify(key, m.message(t.Repository), signature) {
		return manifest{}, ErrSignature
	}
	return m, nil
}

func (m manifest) matches(data []byte) bool {
	if m.Size != int64(len(data)) {
		return false
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]) == m.SHA256
}

// Verify also works offline for maintainers and does not install anything.
func Verify(version string, signed, archive []byte) error {
	var t trust
	if json.Unmarshal(channel, &t) != nil {
		return ErrSignature
	}
	m, err := t.authenticate(version, int64(len(archive)), signed)
	if err != nil || !m.matches(archive) {
		return ErrSignature
	}
	return nil
}
