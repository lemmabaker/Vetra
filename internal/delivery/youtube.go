package delivery

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
	dns "golang.org/x/net/dns/dnsmessage"
	"vetra/internal/core"
)

const (
	VideoReady   = "video-ready"
	VideoPartial = "video-partial"
	VideoUnknown = "video-unknown"
	ytAvatar     = "yt3.ggpht.com"
	ytPage       = "www.youtube.com"
)

func videoZones() []string {
	return []string{"googlevideo.com", ytPage, ytAvatar}
}
func (o Options) videoExcluded(host string) bool {
	return core.Matches(host, o.Include) || core.Matches(host, o.Exclude)
}

// Scoped DNS also receives challenges, redirects and arbitrary subdomains.
// Only the player's single-label edge names may trigger reachability tests.
var videoName = regexp.MustCompile(`^rr?[1-9][0-9]{0,2}---sn-[a-z0-9]{4,16}(-[a-z0-9]{2,12})?\.googlevideo\.com$`)

func videoTarget(h string) bool {
	return h == ytAvatar || h == ytPage || videoName.MatchString(h)
}

type edgeResult uint8

const (
	uncertain edgeResult = iota
	verified
	timedOut
)

type videoAttempt func(context.Context, string, netip.Addr) edgeResult
type videoEntry struct {
	done    chan struct{}
	expires time.Time
	// Front-end addresses only. An empty slice leaves DNS intact.
	ips []netip.Addr
}
type videoResolver struct {
	session    context.Context // canceled when the unprivileged DNS worker exits
	opts       Options
	regular    exchange
	tcp, quic  videoAttempt
	notify     func(string)
	mu         sync.Mutex
	cache      map[string]*videoEntry
	lastMode   string
	lastUpdate time.Time
	slots      chan struct{}
}

func newVideo(session context.Context, regular exchange, o Options, notify func(string)) *videoResolver {
	return &videoResolver{
		session: session, opts: o, regular: regular, notify: notify,
		tcp: videoTCP, quic: videoQUIC, cache: make(map[string]*videoEntry), slots: make(chan struct{}, 6),
	}
}

// No monitoring thread and no extra DNS provider. Populate a small cache only
// in response to A queries from macOS. Leave AAAA/HTTPS/SVCB unchanged.
func (v *videoResolver) resolve(parent context.Context, host string, q dns.Question) (dns.Message, error) {
	ctx, cancel := context.WithTimeout(parent, 3600*time.Millisecond)
	defer cancel()
	front := host == ytPage || host == ytAvatar
	eligible := v.opts.YouTube && q.Class == dns.ClassINET && q.Type == dns.TypeA &&
		strings.EqualFold(q.Name.String(), host+".") && !v.opts.videoExcluded(host)
	if eligible && front && ctx.Err() == nil && v.session.Err() == nil {
		// A verified front answer is immutable and bounded by DNS TTL. A
		// media query must still use the current answer for its signed host.
		v.mu.Lock()
		cached := v.cache[host]
		valid := cached != nil && len(cached.ips) > 0 && time.Until(cached.expires) >= time.Second
		v.mu.Unlock()
		if valid {
			if answer, err := videoAnswer(q, cached, dns.Message{}, errDNS); err == nil {
				return answer, nil
			}
		}
	}
	original, stop := context.WithTimeout(ctx, 1850*time.Millisecond)
	m, err := v.regular(original, q)
	stop()
	if !eligible || (!front && !videoName.MatchString(host)) || ctx.Err() != nil {
		return m, err
	}
	rows, ips := linked(m, q)
	isEdge := !front
	// Signed media requests are bound to their actual provider. Never replace
	// one media host with another (even with a valid wildcard certificate).
	if isEdge && (err != nil || len(ips) != 1 || len(rows) != 1 || m.Truncated || m.RCode != dns.RCodeSuccess) {
		return m, err
	}
	if err == nil && (m.Truncated || (m.RCode != dns.RCodeSuccess && m.RCode != dns.RCodeNameError)) {
		return m, err
	}
	if isEdge {
		// The player should never wait for an independent TLS/QUIC probe.
		// Another responsive host may belong to a different stream. Always
		// return this host's own public address, including on every retry.
		ip := ips[0]
		key := host + "/" + ip.String()
		if e, fresh := v.reserve(key); fresh {
			go v.observe(key, e, host, ip, videoTTL(rows, 120))
		}
		return addressAnswer(q, min(rows[0].Header.TTL, 30), ip), nil
	}

	e, fresh := v.reserve(host)
	if e == nil {
		return m, err
	}
	if fresh {
		checked, ttl := v.front(ctx, host, rows, ips)
		v.complete(host, e, checked, ttl, "")
	} else {
		select {
		case <-ctx.Done():
			return m, err
		case <-e.done:
		}
	}
	return videoAnswer(q, e, m, err)
}

// Cache hits share the same probe. Keep the queue bounded even for a burst
// of distinct, syntactically valid edge names. No network work under mu.
func (v *videoResolver) reserve(key string) (*videoEntry, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.session.Err() != nil {
		return nil, false
	}
	now := time.Now()
	if e := v.cache[key]; e != nil {
		if e.expires.IsZero() || e.expires.After(now) {
			return e, false
		}
		delete(v.cache, key)
	}
	// complete schedules eviction. Sweep only when waiting on delayed
	// callbacks would prevent a new edge from being checked.
	const capacity = 96
	if len(v.cache) >= capacity {
		for k, e := range v.cache {
			if !e.expires.IsZero() && !e.expires.After(now) {
				delete(v.cache, k)
			}
		}
		if len(v.cache) >= capacity {
			return nil, false
		}
	}
	select {
	case v.slots <- struct{}{}:
	default:
		return nil, false
	}
	e := &videoEntry{done: make(chan struct{})}
	v.cache[key] = e
	return e, true
}

func (v *videoResolver) observe(key string, e *videoEntry, host string, ip netip.Addr, ttl time.Duration) {
	ctx, cancel := context.WithTimeout(v.session, 1700*time.Millisecond)
	defer cancel()
	result := v.reachable(ctx, host, ip)
	var mode string
	if result != verified {
		ttl = min(ttl, 6*time.Second)
	}
	if ctx.Err() == nil {
		switch result {
		case verified:
			mode = VideoReady
		case timedOut:
			mode = VideoUnknown
		}
	}
	v.complete(key, e, nil, ttl, mode)
}

func (v *videoResolver) complete(key string, current *videoEntry, ips []netip.Addr, ttl time.Duration, mode string) {
	defer func() { <-v.slots }()
	v.mu.Lock()
	now := time.Now()
	current.ips = ips
	current.expires = now.Add(ttl)
	// Release even an idle session's last hostname and address after their
	// lifetime. A delayed callback must never evict a newer result.
	time.AfterFunc(time.Until(current.expires), func() {
		v.mu.Lock()
		if v.cache[key] == current {
			delete(v.cache, key)
		}
		v.mu.Unlock()
	})
	publish := mode != "" && (mode != v.lastMode || now.Sub(v.lastUpdate) > 20*time.Second)
	if publish {
		v.lastMode, v.lastUpdate = mode, now
	}
	v.mu.Unlock()
	if publish && v.notify != nil && v.session.Err() == nil {
		v.notify(mode)
	}
	close(current.done)
}

func videoTTL(rows []dns.Resource, limit uint32) time.Duration {
	for _, r := range rows {
		limit = min(limit, r.Header.TTL)
	}
	return time.Duration(limit) * time.Second
}
func videoAnswer(q dns.Question, c *videoEntry, m dns.Message, err error) (dns.Message, error) {
	remaining := time.Until(c.expires)
	if remaining <= 0 {
		return m, err
	}
	if len(c.ips) != 0 {
		return addressAnswer(q, min(uint32(remaining/time.Second), 30), c.ips...), nil
	}
	return m, err
}

// Keep the first verified address first. For the page only, give the other
// candidates a short chance to finish: a fresh browser connection to an
// otherwise healthy IP can stall. Do not wait for the full timeout on a hit.
func (v *videoResolver) checkFront(ctx context.Context, host string, addresses []netip.Addr) []netip.Addr {
	n := min(len(addresses), 3)
	if n == 0 || ctx.Err() != nil {
		return nil
	}
	d, end := context.WithTimeout(ctx, 950*time.Millisecond)
	defer end()
	values := make(chan netip.Addr, n)
	spacing := 90 * time.Millisecond
	if host == ytPage {
		spacing = 40 * time.Millisecond
	}
	for i, ip := range addresses[:n] {
		go func() {
			if i > 0 {
				select {
				case <-d.Done():
					return
				case <-time.After(time.Duration(i) * spacing):
				}
			}
			if v.tcp(d, host, ip) != verified {
				ip = netip.Addr{}
			}
			values <- ip
		}()
	}
	var checked []netip.Addr
	var finish <-chan time.Time
	for range n {
		select {
		case addr := <-values:
			if !addr.IsValid() {
				continue
			}
			checked = append(checked, addr)
			if host != ytPage || n == 1 {
				return checked
			}
			if finish == nil {
				finish = time.After(110 * time.Millisecond)
			}
		case <-finish:
			return checked
		case <-d.Done():
			return checked
		}
	}
	return checked
}

// For the site and avatars only, prefer responsive answers from the same
// DNS pool, then a Google alias checked with the original name and trust store.
func (v *videoResolver) front(ctx context.Context, host string, rows []dns.Resource, ips []netip.Addr) ([]netip.Addr, time.Duration) {
	var alias string
	switch host {
	case ytAvatar:
		alias = "yt3.googleusercontent.com"
	case ytPage:
		alias = "wide-youtube.l.google.com"
	default:
		return nil, 0
	}
	if checked := v.checkFront(ctx, host, ips); len(checked) > 0 {
		return checked, videoTTL(rows, 30)
	}
	if !v.opts.videoExcluded(alias) && ctx.Err() == nil {
		q := dns.Question{Name: dns.MustNewName(alias + "."), Type: dns.TypeA, Class: dns.ClassINET}
		child, cancel := context.WithTimeout(ctx, 550*time.Millisecond)
		m, err := v.regular(child, q)
		cancel()
		if err == nil {
			other, addrs := linked(m, q)
			if checked := v.checkFront(ctx, host, addrs); len(checked) > 0 {
				return checked, videoTTL(other, 30)
			}
		}
	}
	return nil, 4 * time.Second
}

// Retry on a fresh TCP socket and test QUIC before treating a connection as
// unavailable. A failed certificate, local error or cancellation is not a
// timeout. Unknown results preserve the original DNS answer.
func (v *videoResolver) reachable(parent context.Context, host string, ip netip.Addr) edgeResult {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	results := make(chan edgeResult, 3)
	for i, attempt := range []videoAttempt{v.tcp, v.quic, v.tcp} {
		go func() {
			delay := []time.Duration{0, 125 * time.Millisecond, 390 * time.Millisecond}[i]
			if delay > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
			}
			op, stop := context.WithTimeout(ctx, 1100*time.Millisecond-delay/2)
			defer stop()
			results <- attempt(op, host, ip)
		}()
	}
	outcome := timedOut
	for range 3 {
		select {
		case <-ctx.Done():
			return uncertain
		case r := <-results:
			if r == verified {
				return verified
			}
			if r != timedOut {
				outcome = uncertain
			}
		}
	}
	return outcome
}
func networkOutcome(err error) edgeResult {
	if err == nil {
		return verified
	}
	var e net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &e) && e.Timeout()) {
		return timedOut
	}
	return uncertain
}
func videoTCP(ctx context.Context, host string, ip netip.Addr) edgeResult {
	if !core.PublicIPv4(ip) || !videoTarget(host) {
		return uncertain
	}
	d := tls.Dialer{Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}}}
	c, err := d.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), "443"))
	if c != nil {
		_ = c.Close()
	}
	return networkOutcome(err)
}

// A connected UDP socket accepts only replies from the selected peer.
// Expose only the PacketConn API, never a general UDP listener or server.
type outboundQUIC struct {
	net.PacketConn
	target netip.AddrPort
	send   func([]byte) (int, error)
}

// Only a handshake is performed. Avoid the multi-megabyte socket buffers
// intended for sustained QUIC transfers while retaining a connected socket.
func (c outboundQUIC) SetReadBuffer(n int) error {
	if sock, ok := c.PacketConn.(*net.UDPConn); ok {
		return sock.SetReadBuffer(min(n, 128<<10))
	}
	return errors.ErrUnsupported
}
func (c outboundQUIC) SetWriteBuffer(n int) error {
	if sock, ok := c.PacketConn.(*net.UDPConn); ok {
		return sock.SetWriteBuffer(min(n, 128<<10))
	}
	return errors.ErrUnsupported
}

func (c outboundQUIC) WriteTo(data []byte, dest net.Addr) (int, error) {
	a, ok := dest.(*net.UDPAddr)
	if !ok || a.AddrPort() != c.target {
		return 0, net.InvalidAddrError("unexpected QUIC destination")
	}
	return c.send(data)
}
func videoQUIC(ctx context.Context, host string, ip netip.Addr) edgeResult {
	if !core.PublicIPv4(ip) || !videoName.MatchString(host) || ctx.Err() != nil {
		return uncertain
	}
	target := netip.AddrPortFrom(ip, 443)
	addr := net.UDPAddrFromAddrPort(target)
	s, err := net.DialUDP("udp4", nil, addr)
	if err != nil {
		return uncertain
	}
	defer s.Close()
	return verifyQUICSocket(ctx, host, target, s)
}

// The caller owns the connected socket. A successful check is useful only
// with the same remote address, local port, hostname and verified h3 ALPN.
func verifyQUICSocket(ctx context.Context, host string, target netip.AddrPort, s *net.UDPConn) edgeResult {
	addr := net.UDPAddrFromAddrPort(target)
	pc := outboundQUIC{PacketConn: s, target: target, send: s.Write}
	c, err := quic.Dial(ctx, pc, addr, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS13, NextProtos: []string{"h3"}}, &quic.Config{
		HandshakeIdleTimeout: 1300 * time.Millisecond, MaxIdleTimeout: 2 * time.Second, MaxIncomingStreams: -1,
		MaxIncomingUniStreams: 3, InitialStreamReceiveWindow: 16384, MaxStreamReceiveWindow: 16384,
		InitialConnectionReceiveWindow: 65536, MaxConnectionReceiveWindow: 65536, DisablePathMTUDiscovery: true,
	})
	if err == nil {
		state := c.ConnectionState().TLS
		_ = c.CloseWithError(0, "")
		if len(state.VerifiedChains) == 0 || state.NegotiatedProtocol != "h3" {
			return uncertain
		}
	}
	return networkOutcome(err)
}
