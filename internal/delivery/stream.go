package delivery

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"vetra/internal/core"
)

const (
	hdProvider       = "xbox-dns.ru"
	RouteHD          = "hd"
	RouteFallback    = "fallback"
	RouteAPI         = "api"
	RouteAPIFallback = "api-fallback"
)

// No hostname, browsing data or DNS response enters the privileged process.
type Update struct {
	Edges []netip.Addr
	Mode  string
}

func (u Update) Valid(o Options) bool {
	if len(u.Edges) > 64 {
		return false
	}
	switch u.Mode {
	case "":
		return true
	case VideoReady, VideoUnknown:
		return o.YouTube && len(u.Edges) == 0
	case RouteHD, RouteFallback:
		return o.TwitchHD
	case RouteAPI, RouteAPIFallback:
		return o.TwitchHD && o.Twitch2K
	}
	return false
}

type streamResolver struct {
	target string // empty for the playlist, otherwise the exact original hostname
	mu     sync.Mutex
	ask    exchange
	verify func(context.Context, netip.Addr) bool
	ip     netip.Addr
	until  time.Time
}

func newStream() *streamResolver {
	return &streamResolver{ask: altDNS(hdProvider), verify: func(ctx context.Context, ip netip.Addr) bool {
		return checkEdge(ctx, ip, core.TwitchPlaylist)
	}}
}

// 2K is a separate opt-in. The API may use only an edge that has already
// passed the playlist check. Reuse its short-lived result without sending
// an extra DNS query or forwarding client input. Probe with TLS only.
func newAPI(playlist *streamResolver) *streamResolver {
	return &streamResolver{target: core.TwitchAPI, ask: func(ctx context.Context, q dns.Question) (dns.Message, error) {
		if playlist == nil || playlist.target != "" {
			return dns.Message{}, errDNS
		}
		m, ok := playlist.resolve(ctx, q)
		if !ok {
			return dns.Message{}, errDNS
		}
		return m, nil
	}, verify: verifyAPI}
}

func verifyAPI(ctx context.Context, ip netip.Addr) bool {
	if !core.PublicIPv4(ip) {
		return false
	}
	d := tls.Dialer{Config: &tls.Config{ServerName: core.TwitchAPI, MinVersion: tls.VersionTLS12}}
	c, err := d.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), "443"))
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// Archive lookups use only the network's resolver for Twitch's own video
// edge. A connection is eligible only after checking the certificate and
// the response from the original distribution. Nothing is sent to HD DNS.
func newRecordings(o Options, regular exchange) map[string]*streamResolver {
	out := make(map[string]*streamResolver)
	names := o.Domains()
	for _, host := range core.RecordingHosts() {
		if !slices.Contains(names, host) {
			continue
		}
		out[host] = &streamResolver{target: host, ask: regular, verify: func(ctx context.Context, ip netip.Addr) bool {
			return checkEdge(ctx, ip, host)
		}}
	}
	return out
}

// The master playlist, API and each recording host have separate exact names,
// TLS probes, short caches and fallback. No player URL or account data.
func (s *streamResolver) resolve(parent context.Context, q dns.Question) (dns.Message, bool) {
	name := core.TwitchPlaylist
	if s.target != "" {
		if s.target != core.TwitchAPI && !slices.Contains(core.RecordingHosts(), s.target) {
			return dns.Message{}, false
		}
		name = s.target
	}
	if !strings.EqualFold(q.Name.String(), name+".") || q.Class != dns.ClassINET {
		return dns.Message{}, false
	}
	switch q.Type {
	case dns.TypeA, dns.TypeAAAA, dns.TypeHTTPS, dns.TypeSVCB:
	default:
		return dns.Message{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if parent.Err() != nil {
		return dns.Message{}, false
	}
	if !time.Now().Before(s.until) {
		s.ip = netip.Addr{}
		s.lookup(parent)
		if !s.ip.IsValid() && parent.Err() == nil {
			s.until = time.Now().Add(12 * time.Second)
		}
	}
	if !s.ip.IsValid() {
		return dns.Message{}, false
	}
	if q.Type != dns.TypeA {
		// Do not mix the selected IPv4 edge with a different HTTPS hint,
		// CNAME or IPv6 answer. Other names retain the network's answers.
		return dns.Message{Header: dns.Header{Response: true}, Questions: []dns.Question{q}}, true
	}
	return addressAnswer(q, s.ip, uint32(max(0, time.Until(s.until)/time.Second))), true
}

func (s *streamResolver) lookup(parent context.Context) {
	budget := 1900 * time.Millisecond
	name := core.TwitchPlaylist
	if s.target == core.TwitchAPI {
		// Allow a cold playlist check plus the API handshake, reserving
		// time for the network resolver within the worker's 5s deadline.
		budget = 2550 * time.Millisecond
	} else if s.target != "" {
		name = core.RecordingEdge
	}
	ctx, cancel := context.WithTimeout(parent, budget)
	defer cancel()
	q := dns.Question{Name: dns.MustNewName(name + "."), Class: dns.ClassINET, Type: dns.TypeA}
	m, err := s.ask(ctx, q)
	if err != nil {
		return
	}
	rr, _ := linked(m, q)
	checked := 0
	for _, r := range rr {
		a, ok := r.Body.(*dns.AResource)
		if !ok || ctx.Err() != nil {
			continue
		}
		ip := netip.AddrFrom4(a.A)
		if !core.PublicIPv4(ip) {
			continue
		}
		validUntil := time.Now().Add(time.Duration(min(r.Header.TTL, 60)) * time.Second)
		child, end := context.WithTimeout(ctx, 950*time.Millisecond)
		works := s.verify(child, ip)
		end()
		if works && ctx.Err() == nil {
			s.ip = ip
			s.until = validUntil
			return
		}
		checked++
		if checked >= 2 {
			return
		}
	}
}

// Probe the public root, never a signed playlist URL. The playlist service
// returns 403 at its root without a channel. Reject redirects/captive portals.
// The browser will independently validate its own end-to-end TLS session.
func checkEdge(ctx context.Context, ip netip.Addr, host string) bool {
	if !core.PublicIPv4(ip) || (host != core.TwitchPlaylist && !slices.Contains(core.RecordingHosts(), host)) {
		return false
	}
	d := net.Dialer{}
	transport := &http.Transport{DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 16384,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return d.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), "443"))
		},
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}}
	defer transport.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "GET", "https://"+host+"/", nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "")
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusForbidden && resp.TLS != nil && len(resp.TLS.VerifiedChains) > 0 &&
		(host == core.TwitchPlaylist || resp.Header.Get("X-Amz-Cf-Id") != "")
}
