package delivery

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"vetra/internal/core"
)

func question(name string, typ dns.Type) dns.Question {
	return dns.Question{Name: dns.MustNewName(name + "."), Class: dns.ClassINET, Type: typ}
}
func addr(q dns.Question, value string, ttl uint32) dns.Resource {
	return dns.Resource{Header: dns.ResourceHeader{Name: q.Name, Class: dns.ClassINET, Type: dns.TypeA, TTL: ttl}, Body: &dns.AResource{A: netip.MustParseAddr(value).As4()}}
}
func alias(q dns.Question, target string, ttl uint32) dns.Resource {
	return dns.Resource{Header: dns.ResourceHeader{Name: q.Name, Class: dns.ClassINET, Type: dns.TypeCNAME, TTL: ttl}, Body: &dns.CNAMEResource{CNAME: dns.MustNewName(target + ".")}}
}
func response(q dns.Question, answers ...dns.Resource) dns.Message {
	return dns.Message{Header: dns.Header{Response: true, ID: 900}, Questions: []dns.Question{q}, Answers: answers}
}
func TestDirectPolicyAndListPriority(t *testing.T) {
	c := core.Defaults()
	d := For(c)
	if !d.Preview || !d.Direct || !slices.Equal(d.Domains(), slices.Concat(core.DeliveryDomains(), core.RecordingHosts(), videoZones())) {
		t.Fatal(d)
	}
	c.Include = []string{"ttvnw.net", "roblox.com"}
	c.Exclude = []string{"tr.rbxcdn.com"}
	d = For(c)
	if d.Preview || core.Matches("x.hls.ttvnw.net", d.Domains()) || core.Matches("thumbnails.roblox.com", d.Domains()) {
		t.Fatal(d)
	}
	c = core.Defaults()
	c.DisableDirect = true
	c.DisableYouTubeDNS = true
	if !slices.Equal(For(c).Domains(), []string{previewHost}) {
		t.Fatal("preview-only scope")
	}
	c.DisablePreviewDNS = true
	if len(For(c).Domains()) != 0 || c.Equal(core.Defaults()) {
		t.Fatal("opt out")
	}
}
func queryScoped(t *testing.T, h *handler, host string, typ dns.Type, tcp bool) dns.Message {
	t.Helper()
	q := question(host, typ)
	raw, err := request(q, 75)
	if err != nil {
		t.Fatal(err)
	}
	m, err := unpack(h.answer(context.Background(), raw, tcp), q, 75)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestKickDirectDelivery(t *testing.T) {
	for _, host := range []string{"kick.com", "assets.kick.com", "files.kick.com", "web.kick.com", "websockets.kick.com", "realtime.us-east-1.platform.kick.com", "video.live-video.net"} {
		t.Run(host, func(t *testing.T) {
			q := question(host, dns.TypeA)
			cdn := question("media.cdn.example", dns.TypeA)
			c := core.Defaults()
			var routed, lookups int
			h := handler{opts: For(c).policy(), regular: func(_ context.Context, got dns.Question) (dns.Message, error) {
				if got != q {
					t.Fatal("unexpected question", got)
				}
				lookups++
				return response(q, alias(q, "media.cdn.example", 34), addr(cdn, "52.85.154.15", 100), addr(cdn, "10.0.0.2", 100)), nil
			}, route: func(ips []netip.Addr, mode string) error {
				if mode != "" || !slices.Equal(ips, []netip.Addr{netip.MustParseAddr("52.85.154.15")}) {
					t.Fatal(ips, mode)
				}
				routed++
				return nil
			}}
			for _, tcp := range []bool{false, true} {
				m := queryScoped(t, &h, host, dns.TypeA, tcp)
				if len(m.Answers) != 1 || m.Answers[0].Header.TTL != 34 || m.Answers[0].Header.Name != q.Name {
					t.Fatal(m)
				}
			}
			if routed != 2 || lookups != 2 {
				t.Fatal("missing route before reply", routed, lookups)
			}
			c.Include = []string{host}
			h.opts = For(c).policy()
			queryScoped(t, &h, host, dns.TypeA, false)
			if routed != 2 {
				t.Fatal("forced inclusion was ignored")
			}
		})
	}
	c := core.Defaults()
	for _, name := range []string{"notkick.com", "kick.com.example.org", "cloudfront.net", "cdn.example.org"} {
		if core.Matches(name, For(c).Domains()) {
			t.Fatal("unrelated suffix", name)
		}
	}
	for _, cfg := range []core.Config{{SystemDNSOnly: true}, {DisableDirect: true}, {Include: []string{"kick.com"}}} {
		if core.Matches("assets.kick.com", For(cfg).Domains()) {
			t.Fatal("opt out ignored")
		}
	}
}
func TestNetworkConfiguration(t *testing.T) {
	s := parseServers("search invalid.test\nnameserver 10.1.1.1\nnameserver ::1\nnameserver 10.1.1.1\nnameserver 0.0.0.0\nnameserver not-an-ip\nnameserver 1.0.0.1\nnameserver 8.8.8.8\n")
	if !slices.Equal(s, []string{"10.1.1.1:53", "[::1]:53", "1.0.0.1:53"}) {
		t.Fatal(s)
	}
}
func TestCanonicalAnswersOnly(t *testing.T) {
	q := question(previewHost, dns.TypeA)
	a := question("a.rbxcdn.com", dns.TypeA)
	m := response(q, alias(q, "A.rbxcdn.com", 9), addr(a, "66.33.1.48", 160), addr(a, "192.168.9.9", 10), addr(question("extra.org", dns.TypeA), "8.8.4.4", 99))
	m.Additionals = []dns.Resource{addr(a, "66.33.1.2", 30)}
	rows, ips := linked(m, q)
	if len(ips) != 1 || ips[0].String() != "66.33.1.48" || len(rows) != 1 || rows[0].Header.TTL != 9 || rows[0].Header.Name != q.Name {
		t.Fatal(rows, ips)
	}
	raw, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = unpack(raw, q, 900); err != nil {
		t.Fatal(err)
	}
	if _, err = unpack(raw, a, 900); err == nil {
		t.Fatal("wrong question")
	}
	if _, err = unpack(raw, q, 901); err == nil {
		t.Fatal("wrong transaction ID")
	}
	for _, bad := range []dns.Message{response(q, alias(q, "a.rbxcdn.com", 33), alias(a, previewHost, 20)), response(q, alias(q, "a.rbxcdn.com", 33), addr(q, "66.33.1.48", 160)), response(q, alias(q, "a.rbxcdn.com", 33), alias(q, "other.org", 33)), response(q, addr(q, "10.2.3.4", 25)), response(q, addr(q, "169.254.169.254", 99))} {
		if answers, ips := linked(bad, q); len(answers) > 0 || len(ips) > 0 {
			t.Fatal("accepted unusable answer", bad)
		}
	}
}
func TestOnlyExpectedNamesAndTypesReachTheNetwork(t *testing.T) {
	calls := 0
	h := handler{opts: For(core.Defaults()).policy(), regular: func(_ context.Context, q dns.Question) (dns.Message, error) { calls++; return response(q), nil }}
	for _, q := range []dns.Question{question("roblox.com.x.test", dns.TypeA), question("badttvnw.net", dns.TypeAAAA), question("google.com", dns.TypeA), question("tr.rbxcdn.com", dns.TypeAXFR)} {
		raw, _ := request(q, 34)
		var m dns.Message
		if e := m.Unpack(h.answer(context.Background(), raw, false)); e != nil || m.RCode != dns.RCodeRefused {
			t.Fatal(q, e)
		}
	}
	for _, raw := range [][]byte{nil, {1, 2, 3}, make([]byte, 4097), make([]byte, 22)} {
		if b := h.answer(context.Background(), raw, false); b != nil {
			t.Fatal("malformed question accepted")
		}
	}
	if calls != 0 {
		t.Fatal("unrelated names were forwarded")
	}
	for _, q := range []dns.Question{question("a.rbxcdn.com", dns.TypeA), question(previewHost, dns.TypeAAAA), question("twitch.tv", dns.TypeHTTPS)} {
		if _, err := altDNS("dns.quad9.net")(context.Background(), q); err == nil {
			t.Fatal("outside of DoH allowlist")
		}
	}
}
func TestPreviewFallbackRequiresWorkingImage(t *testing.T) {
	q := question(previewHost, dns.TypeA)
	var network, external, probed int
	p := previewResolver{regular: func(_ context.Context, q dns.Question) (dns.Message, error) {
		network++
		if q.Name.String() == "trak.rbxcdn.com." {
			return response(q, addr(q, "2.19.183.174", 30)), nil
		}
		return response(q, addr(q, "13.249.8.80", 20)), nil
	}, backups: []exchange{func(_ context.Context, q dns.Question) (dns.Message, error) {
		external++
		return response(q, addr(q, "143.204.238.14", 45)), nil
	}}, verify: func(ctx context.Context, ip netip.Addr) bool { probed++; return ip.String() == "143.204.238.14" }}
	for range 2 {
		m, err := p.resolve(context.Background(), q)
		_, ips := linked(m, q)
		if err != nil || len(ips) != 1 || ips[0].String() != "143.204.238.14" {
			t.Fatal(err, ips)
		}
	}
	if network != 2 || external != 1 || probed != 3 {
		t.Fatal(network, external, probed)
	}
	p.expiry = time.Time{}
	p.verify = func(context.Context, netip.Addr) bool { return true }
	_, _ = p.resolve(context.Background(), q)
	if network != 3 || external != 1 {
		t.Fatal("unnecessary alternate resolver")
	}
	p.expiry = time.Time{}
	p.verify = func(context.Context, netip.Addr) bool { return false }
	if _, err := p.resolve(context.Background(), q); err == nil {
		t.Fatal("rejected IP leaked to app")
	}
}
func TestPreviewCancelDoesNotPoisonOtherRequests(t *testing.T) {
	q := question(previewHost, dns.TypeA)
	started := make(chan struct{})
	requests := 0
	p := previewResolver{
		regular: func(ctx context.Context, query dns.Question) (dns.Message, error) {
			requests++
			if requests == 1 {
				close(started)
				<-ctx.Done()
				return dns.Message{}, ctx.Err()
			}
			return response(query, addr(query, "2.19.183.174", 30)), nil
		},
		verify: func(context.Context, netip.Addr) bool { return true },
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() { _, err := p.resolve(ctx, q); finished <- err }()
	<-started
	waiter, stop := context.WithCancel(t.Context())
	stop()
	if _, err := p.resolve(waiter, q); err != context.Canceled {
		t.Fatal("canceled waiter queued a second probe", err)
	}
	cancel()
	if err := <-finished; err != context.Canceled || requests != 1 || !p.expiry.IsZero() {
		t.Fatal("canceled request retried or stored a negative result", err, requests)
	}
	if m, err := p.resolve(t.Context(), q); err != nil || len(m.Answers) != 1 || requests != 2 {
		t.Fatal("next request should succeed immediately", err)
	}
}

func TestCancelledPreviewMetadataIsRetried(t *testing.T) {
	var cancel context.CancelFunc
	calls := 0
	verify := sampleVerifier(func(ctx context.Context, q dns.Question) (dns.Message, error) {
		calls++
		cancel()
		return dns.Message{}, ctx.Err()
	})
	for range 2 {
		var ctx context.Context
		ctx, cancel = context.WithCancel(t.Context())
		if verify(ctx, netip.MustParseAddr("2.19.183.174")) {
			t.Fatal("canceled verification succeeded")
		}
		cancel()
	}
	if calls != 2 {
		t.Fatal("cancellation suppressed the next metadata check")
	}
}

func TestPartialCNAMEUsesRobloxFirst(t *testing.T) {
	q := question(previewHost, dns.TypeA)
	p := previewResolver{regular: func(_ context.Context, x dns.Question) (dns.Message, error) {
		if x == q {
			return response(q, alias(q, "trns1.rbxcdn.com", 25)), nil
		}
		if x.Name.String() != "trak.rbxcdn.com." {
			t.Fatal("unrelated DNS question")
		}
		return response(x, addr(x, "2.19.183.174", 20)), nil
	}, backups: []exchange{func(_ context.Context, q dns.Question) (dns.Message, error) {
		t.Fatal("unexpected external DNS")
		return response(q), nil
	}},
		verify: func(context.Context, netip.Addr) bool { return true }}
	m, err := p.resolve(context.Background(), q)
	if err != nil || m.Answers[0].Header.Name != q.Name || m.Answers[0].Header.TTL > 20 {
		t.Fatal(err, m)
	}
}
func TestLoopbackUDPAndTCP(t *testing.T) {
	u, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var routes atomic.Int32
	h := handler{opts: For(core.Defaults()).policy(), regular: func(_ context.Context, q dns.Question) (dns.Message, error) {
		return response(q, addr(q, "52.85.154.15", 100)), nil
	}, route: func(ips []netip.Addr, _ string) error {
		if len(ips) != 1 || ips[0].String() != "52.85.154.15" {
			t.Error("wrong route")
		}
		routes.Add(1)
		return nil
	}}
	done := make(chan error, 1)
	go func() { done <- h.serve(ctx, u, tcp) }()
	q := question("ClientSettingsCDN.Roblox.com", dns.TypeA)
	raw, _ := request(q, 441)
	for proto, target := range map[string]string{"udp": u.LocalAddr().String(), "tcp": tcp.Addr().String()} {
		data, err := askServer(ctx, proto, target, raw)
		if err != nil {
			t.Fatal(err)
		}
		m, err := unpack(data, q, 441)
		if err != nil || len(m.Answers) != 1 || m.Answers[0].Header.Name != q.Name {
			t.Fatal(err, m)
		}
	}
	if routes.Load() != 2 {
		t.Fatal("route must be set before responding")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stale resolver")
	}
	if _, err := readFrame(strings.NewReader(string(binary.BigEndian.AppendUint16(nil, 6000))), 4096); err == nil {
		t.Fatal("unbounded TCP frame")
	}
}

func TestKickScopedAnswers(t *testing.T) {
	o := For(core.Defaults())
	if o.Kick {
		t.Fatal("route enabled before binding")
	}
	o.Kick = true
	h := handler{opts: o.policy()}
	queries, updates := 0, 0
	h.regular = func(_ context.Context, q dns.Question) (dns.Message, error) {
		queries++
		if q.Type != dns.TypeA {
			return response(q), nil
		}
		return response(q, addr(q, "52.85.154.15", 99)), nil
	}
	h.route = func(ips []netip.Addr, mode string) error {
		updates++
		for _, ip := range ips {
			if ip.IsLoopback() {
				t.Fatal("loopback in direct table")
			}
		}
		return nil
	}
	for _, name := range []string{"kick.com", "web.kick.com", "WeB.KiCk.COM"} {
		for _, tcp := range []bool{false, true} {
			a := queryScoped(t, &h, name, dns.TypeA, tcp)
			if a.RCode != dns.RCodeSuccess || len(a.Answers) != 1 || a.Answers[0].Header.TTL != 3 || a.Answers[0].Body.(*dns.AResource).A != [4]byte{127, 0, 0, 1} {
				t.Fatal("wrong listener", a)
			}
			for _, typ := range []dns.Type{dns.TypeAAAA, dns.TypeHTTPS, dns.TypeSVCB} {
				r := queryScoped(t, &h, name, typ, tcp)
				if r.RCode != dns.RCodeSuccess || len(r.Answers)+len(r.Additionals) != 0 {
					t.Fatal("alternative endpoint", r)
				}
			}
		}
	}
	if queries != 0 || updates != 0 {
		t.Fatal("local query leaked to upstream")
	}
	for _, name := range []string{"websockets.kick.com", "notweb.kick.com", "a.web.kick.com", "www.kick.com", "assets.kick.com", "video.live-video.net", "usher.ttvnw.net"} {
		r := queryScoped(t, &h, name, dns.TypeA, false)
		if len(r.Answers) != 1 || r.Answers[0].Body.(*dns.AResource).A != [4]byte{52, 85, 154, 15} {
			t.Fatal("scope grew", name)
		}
	}
	before := queries
	queryScoped(t, &h, "kick.com", dns.TypeTXT, false)
	if queries != before+1 {
		t.Fatal("metadata handled by the relay")
	}
	for _, rule := range []string{"include", "exclude", "inactive"} {
		o := For(core.Defaults())
		o.Kick = true
		switch rule {
		case "include":
			o.Include = []string{"web.kick.com"}
		case "exclude":
			o.Exclude = []string{"web.kick.com"}
		case "inactive":
			o.Kick = false
		}
		h.opts = o.policy()
		before = queries
		r := queryScoped(t, &h, "web.kick.com", dns.TypeA, false)
		if queries != before+1 || len(r.Answers) != 1 || r.Answers[0].Body.(*dns.AResource).A[0] == 127 {
			t.Fatal("ignored", rule)
		}
	}
}

// Exercise DNS dispatch without a network or any cached answers. The policy
// remains fixed for the lifetime of a worker, even with large custom lists.
func BenchmarkAnswer(b *testing.B) {
	for _, size := range []int{0, 180} {
		c := core.Defaults()
		c.TwitchHD, c.Twitch2K = true, true
		for i := 0; i < size; i++ {
			c.Include = append(c.Include, fmt.Sprintf("user-chosen-site-with-a-long-label-%d.example", i))
			c.Exclude = append(c.Exclude, fmt.Sprintf("excluded-site-with-a-long-label-%d.example", i))
		}
		o := For(c)
		o.Kick = true
		for _, name := range []string{"web.kick.com", "clientsettingscdn.roblox.com", "other.invalid"} {
			b.Run(fmt.Sprintf("%s/%d", name, size), func(b *testing.B) {
				h := handler{opts: o.policy(), regular: func(_ context.Context, q dns.Question) (dns.Message, error) {
					return response(q, addr(q, "66.33.1.48", 120)), nil
				}}
				raw, err := request(question(name, dns.TypeA), 17)
				if err != nil {
					b.Fatal(err)
				}
				b.ReportAllocs()
				for b.Loop() {
					if len(h.answer(b.Context(), raw, false)) < 12 {
						b.Fatal("no reply")
					}
				}
			})
		}
	}
}
