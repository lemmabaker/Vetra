package update

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type Client struct {
	source    trust
	transport http.RoundTripper
}

func New() *Client {
	c := &Client{}
	if json.Unmarshal(channel, &c.source) != nil {
		c.source = trust{}
	}
	c.transport = &http.Transport{
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2: true, DisableCompression: true,
		MaxResponseHeaderBytes: 64 << 10, IdleConnTimeout: 15 * time.Second,
		TLSHandshakeTimeout: 12 * time.Second, ResponseHeaderTimeout: 20 * time.Second,
	}
	return c
}

func assetHost(u *url.URL) bool {
	if u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Fragment != "" || u.Path == "" {
		return false
	}
	switch u.Host {
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com":
		return true
	}
	return false
}

// Both metadata and assets are public. Never attach credentials or use a cookie jar.
// Never follow an API redirect implicitly. An asset may be a 200 response or
// a signed 302 to GitHub's CDN. The second request has entirely new headers,
// no Authorization, cookies or Referer and may not redirect again.
func (c *Client) request(ctx context.Context, assetID int64) (*http.Response, error) {
	if c.source.key() == nil || assetID < 0 {
		return nil, ErrSignature
	}
	endpoint := "https://api.github.com/repositories/" + strconv.FormatInt(c.source.Repository, 10) + "/releases/"
	accept := "application/vnd.github+json"
	if assetID > 0 {
		endpoint += "assets/" + strconv.FormatInt(assetID, 10)
		accept = "application/octet-stream"
	} else {
		endpoint += "latest"
	}
	hc := http.Client{Transport: c.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, ErrNetwork
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "Vetra-Updater")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, ErrNetwork
	}
	if assetID > 0 && resp.StatusCode == http.StatusFound {
		resp.Body.Close()
		dest, e := url.Parse(resp.Header.Get("Location"))
		if e != nil || !assetHost(dest) {
			return nil, ErrRelease
		}
		next, e := http.NewRequestWithContext(ctx, http.MethodGet, dest.String(), nil)
		if e != nil {
			return nil, ErrRelease
		}
		next.Header.Set("User-Agent", "Vetra-Updater")
		resp, err = hc.Do(next)
		if err != nil {
			return nil, ErrNetwork
		}
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	resp.Body.Close()
	switch {
	case resp.StatusCode == 429 || resp.StatusCode == 403 && (resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != ""):
		return nil, ErrRate
	case resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404:
		return nil, ErrUnavailable
	case resp.StatusCode >= 500:
		return nil, ErrNetwork
	default:
		return nil, ErrRelease
	}
}

// Latest fetches release metadata only, even when a new version is available.
func (c *Client) Latest(ctx context.Context, current string) (Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	res, err := c.request(ctx, 0)
	if err != nil {
		return Release{}, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxMetadata+1))
	if err != nil {
		return Release{}, ErrNetwork
	}
	return choose(data, current)
}

func (c *Client) assetBytes(ctx context.Context, a asset, progress func(int)) ([]byte, error) {
	res, err := c.request(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.ContentLength >= 0 && res.ContentLength != a.Size {
		return nil, ErrRelease
	}
	body := make([]byte, a.Size+1)
	n, reported := 0, 0
	for n < len(body) {
		k, e := res.Body.Read(body[n:])
		n += k
		percent := int(int64(n) * 100 / a.Size)
		if progress != nil && percent >= reported+2 && percent < 100 {
			progress(percent)
			reported = percent
		}
		if e == io.EOF {
			break
		}
		if e != nil || k == 0 {
			return nil, ErrNetwork
		}
	}
	if int64(n) != a.Size {
		return nil, ErrRelease
	}
	return body[:n], nil
}

// Package is opaque to the UI. Only Download constructs it after verifying
// the channel signature followed by the exact size and digest of the bytes.
type Package struct {
	manifest manifest
	archive  []byte
}

func (p Package) Version() string { return p.manifest.Version }

func (c *Client) Download(ctx context.Context, current string, r Release, progress func(int)) (Package, error) {
	ok, err := newer(r.Version, current)
	if !ok || err != nil || !r.valid() {
		return Package{}, ErrRelease
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	raw, err := c.assetBytes(ctx, r.manifest, nil)
	if err != nil {
		return Package{}, err
	}
	m, err := c.source.authenticate(r.Version, r.archive.Size, raw)
	if err != nil {
		return Package{}, err
	}
	archive, err := c.assetBytes(ctx, r.archive, progress)
	if err != nil {
		return Package{}, err
	}
	if !m.matches(archive) {
		return Package{}, ErrSignature
	}
	if progress != nil {
		progress(100)
	}
	return Package{m, archive}, nil
}
