// Package delivery handles scoped DNS and checks CDN availability on the
// physical route. The DNS worker is started with the user's credentials. No
// hostnames or DNS messages cross its status pipe into the privileged process.
package delivery

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"vetra/internal/core"
	"vetra/internal/netcheck"
)

const previewHost = "tr.rbxcdn.com"

type Options struct {
	Servers            []string
	Recordings         []string
	Direct             bool
	Preview            bool
	ExternalPreviewDNS bool
	TwitchHD           bool
	Twitch2K           bool
	Include            []string
	Kick               bool // true only while the matching local TCP listener is reserved
	YouTube            bool
	Exclude            []string
}

func For(c core.Config) Options {
	if c.SystemDNSOnly {
		return Options{}
	}
	preview := !c.DisablePreviewDNS && !core.Matches(previewHost, c.Exclude) && !core.Matches(previewHost, c.Include)
	hd := c.TwitchHD && !core.Matches(core.TwitchPlaylist, c.Include) && !core.Matches(core.TwitchPlaylist, c.Exclude)
	return Options{Recordings: c.Recordings(), Direct: !c.DisableDirect, Preview: preview, ExternalPreviewDNS: preview && c.ExternalPreviewDNS,
		Include: c.Include, Exclude: c.Exclude, YouTube: !c.DisableYouTubeDNS, TwitchHD: hd,
		Twitch2K: hd && c.Twitch2K && !core.Matches(core.TwitchAPI, c.Include) && !core.Matches(core.TwitchAPI, c.Exclude)}
}

// The OS registry only accepts built-in suffixes. Explicitly including a site
// in the user's list requests regular Vetra processing for that site.
func (o Options) Domains() []string {
	var names []string
	if o.Direct {
		for _, host := range core.DeliveryDomains() {
			if !core.Matches(host, o.Include) {
				names = append(names, host)
			}
		}
		for _, h := range core.RecordingHosts() {
			if slices.Contains(o.Recordings, h) && !core.Matches(h, o.Include) {
				names = append(names, h)
			}
		}
	}
	if o.Preview && !core.Matches(previewHost, names) {
		names = append(names, previewHost)
	}
	if o.TwitchHD && !core.Matches(core.TwitchPlaylist, names) {
		names = append(names, core.TwitchPlaylist)
	}
	if o.TwitchHD && o.Twitch2K && !core.Matches(core.TwitchAPI, names) {
		names = append(names, core.TwitchAPI)
	}
	if o.YouTube {
		for _, name := range videoZones() {
			if !o.videoExcluded(name) {
				names = append(names, name)
			}
		}
	}
	return names
}

type exchange func(context.Context, dns.Question) (dns.Message, error)

// Only one request per resolver checks an edge and updates its cache.
// Expired waiters release their DNS worker without waiting for that network
// call or starting a duplicate lookup. A zero value is ready to use.
type lookupGate struct {
	once sync.Once
	slot chan struct{}
}

func (g *lookupGate) enter(ctx context.Context) bool {
	g.once.Do(func() { g.slot = make(chan struct{}, 1) })
	select {
	case g.slot <- struct{}{}:
		if ctx.Err() == nil {
			return true
		}
		g.leave()
	case <-ctx.Done():
	}
	return false
}

func (g *lookupGate) leave() { <-g.slot }

// A worker handles one configuration. Build its suffix list once, before
// starting TCP and UDP handlers. Never accept this derived list over IPC.
type resolverPolicy struct {
	Options
	zones []string
}

func (o Options) policy() resolverPolicy {
	return resolverPolicy{Options: o, zones: o.Domains()}
}

type handler struct {
	recordings map[string]*streamResolver
	opts       resolverPolicy
	regular    exchange
	video      *videoResolver
	preview    *previewResolver
	stream     *streamResolver
	api        *streamResolver
	route      func([]netip.Addr, string) error
}

// SystemServers returns the default DNS endpoints for comparison with the native macOS resolver list.
func SystemServers() []string {
	raw, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return nil
	}
	return parseServers(string(raw))
}
func parseServers(config string) []string {
	var servers []string
	for line := range strings.SplitSeq(config, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		addr, err := netip.ParseAddr(f[1])
		if err != nil || addr.IsMulticast() || addr.IsUnspecified() {
			continue
		}
		server := net.JoinHostPort(addr.String(), "53")
		if !slices.Contains(servers, server) {
			servers = append(servers, server)
		}
		if len(servers) == 3 {
			break
		}
	}
	return servers
}

func request(q dns.Question, id uint16) ([]byte, error) {
	m := dns.Message{Header: dns.Header{ID: id, RecursionDesired: true}, Questions: []dns.Question{q}}
	return m.Pack()
}

var errDNS = errors.New("invalid DNS response")

func unpack(raw []byte, q dns.Question, id uint16) (dns.Message, error) {
	var m dns.Message
	if err := m.Unpack(raw); err != nil || !m.Response || m.ID != id || m.OpCode != 0 || len(m.Questions) != 1 {
		return dns.Message{}, errDNS
	}
	got := m.Questions[0]
	if got.Class != q.Class || got.Type != q.Type || !strings.EqualFold(got.Name.String(), q.Name.String()) {
		return dns.Message{}, errDNS
	}
	return m, nil
}

// Use the current network's nameservers, not the supplemental resolver we
// register with macOS. A connected socket and a fresh ID bind every response
// to the question. No browser cookies or EDNS client subnet are forwarded.
func networkDNS(servers []string) exchange {
	return func(ctx context.Context, q dns.Question) (dns.Message, error) {
		var token [2]byte
		if _, err := rand.Read(token[:]); err != nil {
			return dns.Message{}, err
		}
		id := binary.BigEndian.Uint16(token[:])
		packet, err := request(q, id)
		if err != nil {
			return dns.Message{}, err
		}
		for _, server := range servers {
			if ctx.Err() != nil {
				break
			}
			raw, err := askServer(ctx, "udp", server, packet)
			if err != nil {
				continue
			}
			if len(raw) >= 12 && binary.BigEndian.Uint16(raw) == id && raw[2]&2 != 0 {
				raw, err = askServer(ctx, "tcp", server, packet)
				if err != nil {
					continue
				}
			}
			m, err := unpack(raw, q, id)
			if err == nil && !m.Truncated && (m.RCode == dns.RCodeSuccess || m.RCode == dns.RCodeNameError) {
				return m, nil
			}
		}
		return dns.Message{}, errDNS
	}
}
func askServer(parent context.Context, network, addr string, packet []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, 1200*time.Millisecond)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	until, _ := ctx.Deadline()
	if err = c.SetDeadline(until); err != nil {
		return nil, err
	}
	if network == "tcp" {
		if _, err = c.Write(binary.BigEndian.AppendUint16(nil, uint16(len(packet)))); err != nil {
			return nil, err
		}
	}
	if _, err = c.Write(packet); err != nil {
		return nil, err
	}
	if network == "tcp" {
		return readFrame(c, 16384)
	}
	buf := make([]byte, 4096)
	n, err := c.Read(buf)
	return buf[:n], err
}
func readFrame(r io.Reader, limit int) ([]byte, error) {
	var header [2]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(header[:]))
	if n < 12 || n > limit {
		return nil, errDNS
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return b, err
}

func permittedLookup(server string, q dns.Question) (string, bool) {
	var host string
	switch server {
	case "dns.quad9.net", "cloudflare-dns.com":
		host = previewHost
	case hdProvider:
		host = core.TwitchPlaylist
	default:
		return "", false
	}
	return host, q.Class == dns.ClassINET && q.Type == dns.TypeA && strings.EqualFold(q.Name.String(), host+".")
}

func altDNS(server string) exchange {
	dialer := net.Dialer{Timeout: 1800 * time.Millisecond}
	client := http.Client{Timeout: 2400 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DisableCompression: true, ForceAttemptHTTP2: true, MaxResponseHeaderBytes: 32768, IdleConnTimeout: 45 * time.Second, MaxConnsPerHost: 2,
			DialContext:     netcheck.PublicDialer(dialer.DialContext),
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}}
	return func(ctx context.Context, q dns.Question) (dns.Message, error) {
		// Every provider is bound to a single public name and a single RR
		// type. No original query bytes, identifiers, EDNS or cookies.
		name, ok := permittedLookup(server, q)
		if !ok {
			return dns.Message{}, errDNS
		}
		q.Name = dns.MustNewName(name + ".")
		packet, err := request(q, 0)
		if err != nil {
			return dns.Message{}, err
		}
		req, err := http.NewRequestWithContext(ctx, "GET", "https://"+server+"/dns-query?dns="+base64.RawURLEncoding.EncodeToString(packet), nil)
		if err != nil {
			return dns.Message{}, err
		}
		req.Header.Set("Accept", "application/dns-message")
		req.Header.Set("User-Agent", "")
		res, err := client.Do(req)
		if err != nil {
			return dns.Message{}, err
		}
		defer res.Body.Close()
		if res.StatusCode != 200 || strings.TrimSpace(strings.SplitN(res.Header.Get("Content-Type"), ";", 2)[0]) != "application/dns-message" {
			return dns.Message{}, errDNS
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 8193))
		if err != nil || len(data) > 8192 {
			return dns.Message{}, errDNS
		}
		return unpack(data, q, 0)
	}
}

// All callers have already selected public IPv4 addresses for the original
// name. Construct fresh records so response filtering cannot alter the cache.
func addressAnswer(q dns.Question, ttl uint32, ips ...netip.Addr) dns.Message {
	rows := make([]dns.Resource, len(ips))
	for i, ip := range ips {
		rows[i] = dns.Resource{
			Header: dns.ResourceHeader{Name: q.Name, Type: dns.TypeA, Class: dns.ClassINET, TTL: ttl},
			Body:   &dns.AResource{A: ip.As4()},
		}
	}
	return dns.Message{Header: dns.Header{Response: true}, Questions: []dns.Question{q}, Answers: rows}
}

// Accept records on the actual CNAME chain, never addresses from the
// authority or additional sections. Returning the terminal address with the
// shortest TTL avoids re-querying an alias via the original failing resolver.
func linked(m dns.Message, q dns.Question) ([]dns.Resource, []netip.Addr) {
	if m.RCode != dns.RCodeSuccess || m.Truncated {
		return nil, nil
	}
	name := q.Name.String()
	ttl := uint32(120)
	for hop := 0; hop <= 12; hop++ {
		var next string
		var records []dns.Resource
		var addresses []netip.Addr
		add := func(ip netip.Addr) {
			if core.PublicIPv4(ip) && !slices.Contains(addresses, ip) && len(addresses) < 32 {
				addresses = append(addresses, ip)
			}
		}
		for _, a := range m.Answers {
			if a.Header.Class != dns.ClassINET || !strings.EqualFold(a.Header.Name.String(), name) {
				continue
			}
			if c, ok := a.Body.(*dns.CNAMEResource); ok {
				if next != "" && !strings.EqualFold(next, c.CNAME.String()) {
					return nil, nil
				}
				next = c.CNAME.String()
				ttl = min(ttl, a.Header.TTL)
				continue
			}
			if a.Header.Type != q.Type || len(records) >= 32 {
				continue
			}
			switch v := a.Body.(type) {
			case *dns.AResource:
				ip := netip.AddrFrom4(v.A)
				if !core.PublicIPv4(ip) {
					continue
				}
				add(ip)
			case *dns.AAAAResource:
				ip := netip.AddrFrom16(v.AAAA)
				if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is4In6() {
					continue
				}
			case *dns.HTTPSResource:
				hints, _ := v.GetParam(dns.SVCParamIPv4Hint)
				for len(hints) >= 4 {
					add(netip.AddrFrom4([4]byte(hints)))
					hints = hints[4:]
				}
			case *dns.SVCBResource, *dns.TXTResource, *dns.MXResource, *dns.NSResource, *dns.SRVResource, *dns.SOAResource:
			default:
				continue
			}
			a.Header.Name = q.Name
			a.Header.TTL = min(ttl, a.Header.TTL)
			records = append(records, a)
		}
		if next == "" {
			return records, addresses
		}
		if len(records) > 0 || strings.EqualFold(name, next) {
			return nil, nil
		}
		name = next
	}
	return nil, nil
}

func (h *handler) answer(ctx context.Context, raw []byte, tcp bool) []byte {
	var msg dns.Message
	if len(raw) > 4096 || msg.Unpack(raw) != nil || msg.Response || msg.OpCode != 0 || msg.Truncated || len(msg.Questions) != 1 || len(msg.Answers) != 0 || len(msg.Authorities) != 0 {
		return nil
	}
	q := msg.Questions[0]
	host := strings.ToLower(strings.TrimSuffix(q.Name.String(), "."))
	reply := dns.Message{Header: dns.Header{ID: msg.ID, Response: true, RecursionDesired: msg.RecursionDesired, RecursionAvailable: true}, Questions: msg.Questions}
	pack := func(code dns.RCode) []byte {
		reply.RCode = code
		data, err := reply.Pack()
		if err != nil {
			return nil
		}
		if !tcp && len(data) > 512 {
			reply.Truncated = true
			reply.Answers = nil
			data, _ = reply.Pack()
		}
		return data
	}
	if q.Class != dns.ClassINET || !core.Matches(host, h.opts.zones) {
		return pack(dns.RCodeRefused)
	}
	// Supplemental DNS domains include subdomains on macOS, while an
	// archive rule must match exactly. Never forward nested/unrelated names.
	if strings.HasSuffix(host, ".cloudfront.net") && !slices.Contains(core.RecordingHosts(), host) {
		return pack(dns.RCodeRefused)
	}
	metadata := q.Type == dns.TypeTXT || q.Type == dns.TypeMX || q.Type == dns.TypeNS || q.Type == dns.TypeSRV || q.Type == dns.TypeSOA
	validated := host
	if metadata {
		// SRV and TXT service selectors can begin with underscores.
		validated = strings.ReplaceAll(host, "_", "a")
	}
	if !core.ValidDomain(validated) {
		return pack(dns.RCodeRefused)
	}
	switch q.Type {
	case dns.TypeA, dns.TypeAAAA, dns.TypeHTTPS, dns.TypeSVCB:
	case dns.TypeTXT, dns.TypeMX, dns.TypeNS, dns.TypeSRV, dns.TypeSOA:
		// Ordinary metadata never enters the optional media providers,
		// address filters, caches or PF table.
		local, cancel := context.WithTimeout(ctx, 2300*time.Millisecond)
		defer cancel()
		m, err := h.regular(local, q)
		if err != nil || m.Truncated {
			return pack(dns.RCodeServerFailure)
		}
		reply.Answers, _ = linked(m, q)
		return pack(m.RCode)
	default:
		return pack(dns.RCodeRefused)
	}
	// The existing kick.com suffix also covers the player and CDN. Only
	// these two exact names use the session listener. Never publish an
	// alternative address, HTTPS hint, or a loopback edge to PF.
	if h.opts.Kick && h.opts.Direct && (host == "kick.com" || host == "web.kick.com") &&
		!core.Matches(host, h.opts.Include) && !core.Matches(host, h.opts.Exclude) {
		if q.Type == dns.TypeA {
			reply.Answers = []dns.Resource{{
				Header: dns.ResourceHeader{Name: q.Name, Class: dns.ClassINET, Type: dns.TypeA, TTL: 3},
				Body:   &dns.AResource{A: [4]byte{127, 0, 0, 1}},
			}}
		}
		return pack(dns.RCodeSuccess)
	}
	// YouTube must stay on the selected packet profile. Never forward a
	// googlevideo.com address to the direct table or the Twitch resolver.
	if h.opts.YouTube && core.Matches(host, videoZones()) {
		var m dns.Message
		var err error
		if h.video != nil && !h.opts.videoExcluded(host) && videoTarget(host) && q.Type == dns.TypeA {
			m, err = h.video.resolve(ctx, host, q)
		} else {
			local, cancel := context.WithTimeout(ctx, 2300*time.Millisecond)
			m, err = h.regular(local, q)
			cancel()
		}
		if err != nil || m.Truncated {
			return pack(dns.RCodeServerFailure)
		}
		reply.Answers, _ = linked(m, q)
		return pack(m.RCode)
	}
	var m dns.Message
	var err error
	mode := ""
	selected := false
	switch {
	case h.opts.TwitchHD && host == core.TwitchPlaylist && h.stream != nil:
		m, selected = h.stream.resolve(ctx, q)
		mode = RouteFallback
		if selected {
			mode = RouteHD
		}
	case h.opts.TwitchHD && h.opts.Twitch2K && host == core.TwitchAPI && h.api != nil:
		m, selected = h.api.resolve(ctx, q)
		mode = RouteAPIFallback
		if selected {
			mode = RouteAPI
		}
	case h.opts.Direct && h.recordings[host] != nil:
		m, selected = h.recordings[host].resolve(ctx, q)
	}
	if !selected {
		if h.opts.Preview && host == previewHost && q.Type == dns.TypeA {
			m, err = h.preview.resolve(ctx, q)
		} else {
			local, cancel := context.WithTimeout(ctx, 2300*time.Millisecond)
			m, err = h.regular(local, q)
			cancel()
		}
	}
	answers, ips := linked(m, q)
	if !selected && (mode != "" || h.recordings[host] != nil) {
		// Retry an unavailable HD provider on the next short cache cycle.
		for i := range answers {
			answers[i].Header.TTL = min(answers[i].Header.TTL, 15)
		}
	}
	if err != nil || m.Truncated {
		if !selected && mode != "" && h.route != nil {
			_ = h.route(nil, mode)
		}
		return pack(dns.RCodeServerFailure)
	}
	if (!h.opts.Direct || core.Matches(host, h.opts.Include)) && !selected {
		ips = nil
	}
	if h.route != nil && (len(ips) > 0 || mode != "") {
		// A PF failure must not block DNS. Fall back to the existing packet path.
		_ = h.route(ips, mode)
	}
	reply.Answers = answers
	return pack(m.RCode)
}
