package delivery

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"vetra/internal/core"
	"vetra/internal/netcheck"
)

// The real service may be behind either Akamai or CloudFront. A partial
// CNAME or a public-looking address alone is not evidence that images work.
type previewResolver struct {
	mu      sync.Mutex
	regular exchange
	backups []exchange
	verify  func(context.Context, netip.Addr) bool
	ip      netip.Addr
	expiry  time.Time
}

func newPreview(regular exchange, external bool) *previewResolver {
	p := &previewResolver{regular: regular}
	if external {
		p.backups = []exchange{altDNS("dns.quad9.net"), altDNS("cloudflare-dns.com")}
	}
	p.verify = sampleVerifier(regular)
	return p
}

func (p *previewResolver) resolve(ctx context.Context, q dns.Question) (dns.Message, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() != nil {
		return dns.Message{}, ctx.Err()
	}
	if time.Now().Before(p.expiry) {
		if !p.ip.IsValid() {
			return dns.Message{}, errDNS
		}
		return addressAnswer(q, p.ip, uint32(time.Until(p.expiry)/time.Second)), nil
	}
	seen := map[netip.Addr]bool{}
	try := func(ask exchange, query dns.Question) bool {
		child, cancel := context.WithTimeout(ctx, 1150*time.Millisecond)
		m, err := ask(child, query)
		cancel()
		if err != nil {
			return false
		}
		records, _ := linked(m, query)
		tested := 0
		for _, r := range records {
			a, ok := r.Body.(*dns.AResource)
			if !ok {
				continue
			}
			ip := netip.AddrFrom4(a.A)
			if seen[ip] {
				continue
			}
			seen[ip] = true
			tested++
			probe, end := context.WithTimeout(ctx, 1400*time.Millisecond)
			good := p.verify(probe, ip)
			end()
			if good {
				p.ip = ip
				p.expiry = time.Now().Add(time.Duration(min(r.Header.TTL, 60)) * time.Second)
				return true
			}
			if ctx.Err() != nil || tested >= 2 {
				break
			}
		}
		return false
	}
	// This is a second name on the observed Roblox CNAME chain, not a
	// pinned edge IP. TLS and HTTP always address the original hostname.
	alias := q
	alias.Name = dns.MustNewName("trak.rbxcdn.com.")
	ok := try(p.regular, q) || try(p.regular, alias)
	for _, backup := range p.backups {
		if ok || ctx.Err() != nil {
			break
		}
		ok = try(backup, q)
	}
	if !ok {
		p.ip = netip.Addr{}
		p.expiry = time.Now().Add(2 * time.Second)
		return dns.Message{}, errDNS
	}
	return addressAnswer(q, p.ip, uint32(max(0, time.Until(p.expiry)/time.Second))), nil
}

func addressAnswer(q dns.Question, ip netip.Addr, ttl uint32) dns.Message {
	return dns.Message{Header: dns.Header{Response: true}, Questions: []dns.Question{q}, Answers: []dns.Resource{{Header: dns.ResourceHeader{Name: q.Name, Type: dns.TypeA, Class: dns.ClassINET, TTL: ttl}, Body: &dns.AResource{A: ip.As4()}}}}
}

// Fetch a small public PNG without using an account or following redirects.
// Keep just its canonical URL in memory. If the metadata service is down,
// still require a verified TLS connection to the original image host.
func sampleVerifier(regular exchange) func(context.Context, netip.Addr) bool {
	var url string
	var until time.Time
	return func(ctx context.Context, ip netip.Addr) bool {
		if !core.PublicIPv4(ip) {
			return false
		}
		if time.Now().After(until) {
			child, end := context.WithTimeout(ctx, 700*time.Millisecond)
			url = sampleLink(child, regular)
			end()
			until = time.Now().Add(10 * time.Minute)
			if url == "" {
				until = time.Now().Add(30 * time.Second)
			}
		}
		if url == "" {
			dialer := tls.Dialer{Config: &tls.Config{ServerName: previewHost, MinVersion: tls.VersionTLS12}}
			c, err := dialer.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), "443"))
			if err != nil {
				return false
			}
			c.Close()
			return true
		}
		data := readSample(ctx, ip, url)
		if netcheck.CompletePNG(data, 50) {
			return true
		}
		// Do not let an expired icon URL invalidate other edges indefinitely.
		until = time.Time{}
		return false
	}
}
func sampleLink(ctx context.Context, ask exchange) string {
	q := dns.Question{Name: dns.MustNewName("thumbnails.roblox.com."), Type: dns.TypeA, Class: dns.ClassINET}
	m, err := ask(ctx, q)
	if err != nil {
		return ""
	}
	_, ips := linked(m, q)
	if len(ips) == 0 {
		return ""
	}
	return netcheck.IconURL(readSample(ctx, ips[0], strings.Replace(netcheck.PlaceIcon, "150x150", "50x50", 1)))
}
func readSample(ctx context.Context, ip netip.Addr, url string) []byte {
	if !core.PublicIPv4(ip) {
		return nil
	}
	d := net.Dialer{}
	tr := &http.Transport{DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 32768,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return d.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), "443"))
		}}
	defer tr.CloseIdleConnections()
	c := http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.User != nil || (req.URL.Host != previewHost && req.URL.Host != "thumbnails.roblox.com") {
		return nil
	}
	req.Header.Set("User-Agent", "")
	resp, err := c.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if err != nil || len(data) > 65536 {
		return nil
	}
	return data
}
