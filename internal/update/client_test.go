package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }
func response(status int, data []byte, location string) *http.Response {
	h := make(http.Header)
	if location != "" {
		h.Set("Location", location)
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(data)), ContentLength: int64(len(data)), Header: h}
}

func makeZip(t *testing.T, edit func(*zip.FileHeader), extra ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, name := range append(append([]string{}, required...), extra...) {
		h := zip.FileHeader{Name: contentsPrefix + name, Method: zip.Deflate}
		h.SetMode(0644)
		if name == "MacOS/Vetra" || name == "Helpers/VetraService" {
			h.SetMode(0755)
		}
		if edit != nil {
			edit(&h)
		}
		f, err := w.CreateHeader(&h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte("fixture for " + name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type fixture struct {
	*Client
	m         manifest
	r         Release
	raw, data []byte
}

func signedFixture(t *testing.T) fixture {
	t.Helper()
	public, private, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	c := New()
	c.source = trust{42, base64.StdEncoding.EncodeToString(public)}
	data := makeZip(t, nil, "Resources/web/icons.js")
	digest := sha256.Sum256(data)
	m := manifest{Version: "1.10.0", Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:])}
	m.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(private, m.message(42)))
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	r := Release{m.Version, asset{202, "Vetra-1.10.0-macOS-universal.zip", m.Size, "uploaded"}, asset{101, "Vetra-1.10.0-update.json", int64(len(raw)), "uploaded"}}
	return fixture{c, m, r, raw, data}
}
func (f fixture) meta() metadata {
	return metadata{Tag: "v" + f.m.Version, Assets: []asset{f.r.archive, f.r.manifest}}
}
func asJSON(t *testing.T, x any) []byte {
	t.Helper()
	raw, e := json.Marshal(x)
	if e != nil {
		t.Fatal(e)
	}
	return raw
}

func TestChannelAndStableVersions(t *testing.T) {
	if New().source.key() == nil {
		t.Fatal("no pinned key")
	}
	for _, tc := range []struct {
		version, local string
		want           bool
	}{
		{"1.10.0", "1.9.99", true}, {"2.0.0", "1.999999.0", true}, {"1.10.1", "1.10.0", true},
		{"1.10.0", "1.10.0", false}, {"1.9.1", "1.10.0", false}, {"0.0.0", "1.0.0", false},
		{"1.10.01", "1.9.0", false}, {"1.10.0-rc", "1.9.0", false}, {"1.10.0", "", false},
		{"1.2.3.4", "1.0.0", false}, {"+1.4.0", "0.1.0", false}, {"1.1000000.1", "1.0.0", false},
	} {
		if IsNewer(tc.version, tc.local) != tc.want {
			t.Error(tc)
		}
	}
	f := signedFixture(t)
	for _, mutate := range []func(*metadata){
		func(m *metadata) { m.Tag = "1.10.0" }, func(m *metadata) { m.Draft = true }, func(m *metadata) { m.Prerelease = true },
		func(m *metadata) { m.Tag = "v1.10.0-alpha" }, func(m *metadata) { m.Assets = m.Assets[:1] },
		func(m *metadata) { m.Assets = append(m.Assets, m.Assets[0]) }, func(m *metadata) { m.Assets[0].State = "new" },
		func(m *metadata) { m.Assets[0].Size = maxArchive + 1 }, func(m *metadata) { m.Assets[1].Size = maxManifest + 1 },
		func(m *metadata) { m.Assets[0].ID = m.Assets[1].ID }, func(m *metadata) { m.Assets[0].ID = -1 },
	} {
		meta := f.meta()
		mutate(&meta)
		if _, err := choose(asJSON(t, meta), "1.9.1"); err != ErrRelease {
			t.Error("accepted incomplete release")
		}
	}
	if r, e := choose(asJSON(t, f.meta()), "1.10.0"); e != nil || r.Version != "" {
		t.Fatal("current release offered again")
	}
}

func TestManualDownloadAndRedirect(t *testing.T) {
	f := signedFixture(t)
	const prefix = "/repositories/42/releases/"
	const host = "release-assets.githubusercontent.com"
	const destination = "https://" + host + "/fixture?expires=1"
	hits := 0
	f.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		hits++
		if req.URL.Scheme != "https" || req.Method != "GET" || req.Header.Get("User-Agent") != "Vetra-Updater" {
			t.Fatal("request shape")
		}
		if req.Header.Get("Authorization") != "" || req.Header.Get("Proxy-Authorization") != "" || req.Header.Get("Cookie") != "" || req.Referer() != "" {
			t.Fatal("request contains credentials or a referrer")
		}
		if req.URL.Host == host {
			if req.URL.String() != destination || len(req.Header) != 1 {
				t.Fatal("headers leaked to CDN")
			}
			return response(200, f.data, ""), nil
		}
		if req.URL.Host != "api.github.com" || len(req.Header) != 2 || req.URL.User != nil || req.URL.RawQuery != "" {
			t.Fatal("unexpected API headers or destination")
		}
		switch req.URL.Path {
		case prefix + "latest":
			if req.Header.Get("Accept") != "application/vnd.github+json" {
				t.Fatal("metadata accept")
			}
			return response(200, asJSON(t, f.meta()), ""), nil
		case prefix + "assets/101":
			if req.Header.Get("Accept") != "application/octet-stream" {
				t.Fatal("asset accept")
			}
			return response(200, f.raw, ""), nil
		case prefix + "assets/202":
			return response(302, nil, destination), nil
		}
		return nil, errors.New("unexpected request")
	})
	ctx := context.Background()
	r, err := f.Latest(ctx, "1.9.1")
	if err != nil || r != f.r || hits != 1 {
		t.Fatal("check was not metadata-only", err)
	}
	last := 0
	p, err := f.Download(ctx, "1.9.1", r, func(n int) {
		if n <= last || n > 100 {
			t.Fatal("invalid progress")
		}
		last = n
	})
	if err != nil || hits != 4 || last != 100 || p.Version() != r.Version || !bytes.Equal(p.archive, f.data) {
		t.Fatal("download", err, hits, last)
	}
	for _, v := range []string{"1.10.0", "2.0.0", "invalid"} {
		if _, err = f.Download(ctx, v, r, nil); err != ErrRelease || hits != 4 {
			t.Fatal("downgrade allowed")
		}
	}
	dir := t.TempDir()
	if err = unpack(p.archive, dir); err != nil {
		t.Fatal(err)
	}
	for _, path := range required {
		info, e := os.Stat(filepath.Join(dir, contentsPrefix, path))
		if e != nil || !info.Mode().IsRegular() || (info.Mode()&0111 != 0) != (path == "MacOS/Vetra" || path == "Helpers/VetraService") {
			t.Fatal("installed file", path)
		}
	}
}
func TestRedirectAndTransportPolicy(t *testing.T) {
	f := signedFixture(t)
	for _, location := range []string{
		"http://release-assets.githubusercontent.com/test", "https://objects.githubusercontent.com.evil.invalid/test", "/relative",
		"https://objects.githubusercontent.com:443/a", (&url.URL{Scheme: "https", User: url.User("fixture"), Host: "release-assets.githubusercontent.com", Path: "/test"}).String(),
		"https://example.invalid/path", "https://api.github.com/private", "file:///tmp/x", "https://release-assets.githubusercontent.com/a#b",
	} {
		calls := 0
		f.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
			calls++
			return response(302, nil, location), nil
		})
		if _, e := f.request(context.Background(), 101); e != ErrRelease || calls != 1 {
			t.Error("unsafe redirect", location)
		}
	}
	calls := 0
	f.transport = roundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		return response(302, nil, "https://release-assets.githubusercontent.com/test"), nil
	})
	if _, e := f.request(context.Background(), 0); e != ErrRelease || calls != 1 {
		t.Fatal("API redirect")
	}
	if _, e := f.request(context.Background(), 1); e != ErrRelease || calls != 3 {
		t.Fatal("followed multiple redirects")
	}
	for status, want := range map[int]error{401: ErrUnavailable, 403: ErrUnavailable, 404: ErrUnavailable, 429: ErrRate, 503: ErrNetwork, 301: ErrRelease} {
		hits := 0
		f.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
			hits++
			if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
				t.Fatal("unexpected credentials")
			}
			return response(status, nil, ""), nil
		})
		if _, e := f.Latest(context.Background(), "1.9.1"); e != want || hits != 1 {
			t.Error(status, e, hits)
		}
	}
	for _, header := range []string{"X-RateLimit-Remaining", "Retry-After"} {
		f.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
			res := response(403, nil, "")
			res.Header.Set(header, "0")
			return res, nil
		})
		if _, e := f.Latest(t.Context(), "1.9.1"); e != ErrRate {
			t.Error("rate limit", header, e)
		}
	}
	f.transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return nil, &url.Error{Op: "GET", URL: "https://example.invalid/secret", Err: io.ErrUnexpectedEOF}
	})
	if _, e := f.Latest(context.Background(), "1.9.1"); e != ErrNetwork || strings.Contains(e.Error(), "secret") {
		t.Error("leaked network error")
	}
}

func TestRejectTamperingBeforeInstall(t *testing.T) {
	f := signedFixture(t)
	// The test key cannot authenticate a production release.
	if Verify(f.m.Version, f.raw, f.data) != ErrSignature {
		t.Fatal("trust substitution")
	}
	for _, field := range []string{"version", "size", "sha", "signature", "repository", "key", "extra", "invalid"} {
		t.Run(field, func(t *testing.T) {
			f := signedFixture(t)
			m := f.m
			switch field {
			case "version":
				m.Version = "1.10.1"
			case "size":
				m.Size++
			case "sha":
				m.SHA256 = strings.Repeat("a", 64)
			case "signature":
				m.Signature = "invalid"
			case "repository":
				f.source.Repository++
			case "key":
				f.source.PublicKey = ""
			}
			raw := asJSON(t, m)
			if field == "extra" {
				raw = append(raw, []byte("{}")...)
			}
			if field == "invalid" {
				raw = []byte("bad")
			}
			f.r.manifest.Size = int64(len(raw))
			calls := 0
			f.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if !strings.HasSuffix(req.URL.Path, "/101") {
					t.Fatal("fetched archive without signature")
				}
				calls++
				return response(200, raw, ""), nil
			})
			if _, err := f.Download(context.Background(), "1.0.0", f.r, nil); err != ErrSignature || calls > 1 {
				t.Error(field, err, calls)
			}
		})
	}
	for _, mode := range []string{"truncated", "long", "changed", "unknown-size", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			data := bytes.Clone(f.data)
			switch mode {
			case "truncated", "unknown-size":
				data = data[:len(data)-1]
			case "long":
				data = append(data, 0)
			case "changed":
				data[0] ^= 1
			}
			f.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/101") {
					return response(200, f.raw, ""), nil
				}
				r := response(200, data, "")
				if mode == "unknown-size" || mode == "long" {
					r.ContentLength = -1
				}
				if mode == "mismatch" {
					r.ContentLength++
				}
				return r, nil
			})
			if _, err := f.Download(context.Background(), "1.0.0", f.r, nil); err == nil {
				t.Fatal("malformed asset accepted")
			}
		})
	}
}

func TestZIPConstraints(t *testing.T) {
	names := []string{"../../outside", "Resources/web/../../../evil.js", "Helpers/VetraService", "Resources/web/INDEX.HTML", "Resources/web/Index.html", "Resources/web/a\\b.js", "Resources/web/nested/a.js", "Resources/.DS_Store", "Resources/web/.env", "Resources/web/a:split.js", "Resources/web/unknown.sh", "MacOS/Other", "Resources/web/K.js"}
	for i, name := range names {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			dir := t.TempDir()
			if e := unpack(makeZip(t, nil, name), dir); e != ErrArchive {
				t.Fatal("unsafe name accepted")
			}
			if entries, e := os.ReadDir(dir); e != nil || len(entries) > 0 {
				t.Fatal("wrote before validating")
			}
		})
	}
	for i, edit := range []func(*zip.FileHeader){
		func(h *zip.FileHeader) { h.SetMode(os.ModeSymlink | 0777) },
		func(h *zip.FileHeader) { h.SetMode(0777) },
		func(h *zip.FileHeader) { h.SetMode(os.ModeNamedPipe | 0644) },
		func(h *zip.FileHeader) { h.Method = zip.Store },
		func(h *zip.FileHeader) { h.Name = "/" + h.Name },
		func(h *zip.FileHeader) { h.Name = "Other.app/" + h.Name },
		func(h *zip.FileHeader) { h.Flags |= 1 },
	} {
		if _, e := inspect(makeZip(t, edit)); e != ErrArchive {
			t.Error("unsafe archive", i)
		}
	}
	var extra []string
	for i := range 129 {
		extra = append(extra, fmt.Sprintf("Resources/web/file%d.js", i))
	}
	if _, e := inspect(makeZip(t, nil, extra...)); e != ErrArchive {
		t.Fatal("excess entries")
	}
}
