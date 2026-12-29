// Package netcheck probes a small fixed set of public HTTPS and WSS resources.
// Fresh direct IPv4 connections match the packet path. We do not follow
// redirects, persist cookies, log response bodies or use environment proxies.
package netcheck

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"vetra/internal/core"
)

type endpoint struct{ id, url string }

var targets = []endpoint{
	{"control", "https://www.apple.com/library/test/success.html"},
	{"youtube", "https://www.youtube.com/generate_204"},
	{"image", "https://i.ytimg.com/vi/jNQXAC9IVRw/hqdefault.jpg"},
	{"video", "https://redirector.googlevideo.com/generate_204"},
	{"discord", "https://discord.com/api/v10/gateway"},
	{"gateway", "wss://gateway.discord.gg/?v=10&encoding=json"},
	{"media", "https://cdn.discordapp.com/embed/avatars/0.png"},
	{"roblox", "https://clientsettingscdn.roblox.com/v2/settings/application/MacClientBootstrapper"},
	{"places", PlaceIcon},
	{"twitch", "https://static-cdn.jtvnw.net/ttv-static/404_preview-1920x1080.jpg"},
}

func validate(id string, status int, body []byte) bool {
	switch id {
	case "roblox":
		return status == 200 && settingsJSON(body)
	case "places":
		return status == 200 && CompletePNG(body, 150)
	case "twitch":
		return status == 200 && len(body) > 1024 && bytes.HasPrefix(body, []byte{0xff, 0xd8, 0xff}) && bytes.HasSuffix(body, []byte{0xff, 0xd9})
	case "control":
		return status == 200 && bytes.Contains(bytes.ToLower(body), []byte("<title>success</title>"))
	case "youtube", "video":
		return status == 204 && len(body) == 0
	case "image":
		return status == 200 && len(body) >= 512 && bytes.HasPrefix(body, []byte{0xff, 0xd8, 0xff})
	case "media":
		return status == 200 && len(body) >= 128 && bytes.HasPrefix(body, []byte{0x89, 'P', 'N', 'G', 13, 10, 26, 10})
	case "discord":
		var reply struct{ URL string }
		if status != 200 || json.Unmarshal(body, &reply) != nil {
			return false
		}
		u, err := url.Parse(reply.URL)
		return err == nil && u.Scheme == "wss" && u.Hostname() == "gateway.discord.gg"
	}
	return false
}
func issue(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var n net.Error
	switch {
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &cert):
		return "certificate"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.As(err, &n) && n.Timeout():
		return "timeout"
	case strings.Contains(err.Error(), "tls:"):
		return "tls"
	default:
		return "network"
	}
}
func probe(ctx context.Context, client *http.Client, ep endpoint, exclude []string) (value core.Check) {
	value.ID = ep.id
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.url, nil)
	if err != nil {
		value.Issue = "url"
		return
	}
	if ep.id != "control" && (core.Matches(req.URL.Hostname(), exclude) || (ep.id == "places" && core.Matches("tr.rbxcdn.com", exclude))) {
		value.Ignored = true
		return
	}
	req.Header.Set("User-Agent", "")
	req.Header.Set("Cache-Control", "no-cache")
	start := time.Now()
	defer func() { value.MS = max(1, int(time.Since(start).Milliseconds())) }()
	resp, err := client.Do(req)
	if err != nil {
		value.Issue = issue(err)
		return
	}
	defer resp.Body.Close()
	value.Code = resp.StatusCode
	limit := 65536
	if ep.id == "roblox" || ep.id == "places" {
		limit = 196608
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit+1)))
	if err != nil {
		value.Issue = issue(err)
		return
	}
	if ep.id == "places" && ep.url == PlaceIcon && value.Code == 200 && len(body) <= 65536 {
		if imageURL := IconURL(body); imageURL != "" {
			return probe(ctx, client, endpoint{"places", imageURL}, exclude)
		}
		value.Issue = "content"
		return
	}
	value.OK = len(body) <= limit && validate(ep.id, value.Code, body)
	if !value.OK {
		value.Issue = "content"
		if value.Code < 200 || value.Code >= 300 {
			value.Issue = "http"
		}
	}
	return
}
func endpoints(options core.ProbeOptions) []endpoint {
	if !options.ProfileOnly {
		return targets
	}
	return slices.DeleteFunc(slices.Clone(targets), func(ep endpoint) bool {
		return (core.Check{ID: ep.id}).Independent()
	})
}

func Run(parent context.Context, options core.ProbeOptions) core.Report {
	if !options.Valid() {
		return core.Report{}
	}
	exclude := options.Exclude
	ctx, cancel := context.WithTimeout(parent, 5500*time.Millisecond)
	defer cancel()
	d := net.Dialer{Timeout: 3500 * time.Millisecond}
	tr := &http.Transport{
		DialContext:       PublicDialer(d.DialContext),
		DisableKeepAlives: true, DisableCompression: true, TLSHandshakeTimeout: 4 * time.Second,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, ForceAttemptHTTP2: true,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	targets := endpoints(options)
	size := len(targets) + len(options.Watch)
	res := core.Report{Checks: make([]core.Check, size)}
	done := make(chan int, size)
	for i, ep := range targets {
		go func() {
			if ep.id == "twitch" {
				res.Checks[i] = twitchCheck(ctx, client, ep, exclude, d.DialContext)
			} else if ep.id == "gateway" {
				res.Checks[i] = gateway(ctx, ep.url, exclude, gatewayDialer(tr.DialContext))
			} else {
				res.Checks[i] = probe(ctx, client, ep, exclude)
			}
			done <- i
		}()
	}
	for i, host := range options.Watch {
		go func() {
			index := len(targets) + i
			res.Checks[index] = site(ctx, host, net.DefaultResolver.LookupNetIP, d.DialContext)
			done <- index
		}()
	}
	for range size {
		<-done
	}
	res.Time = core.Timestamp()
	return res
}
