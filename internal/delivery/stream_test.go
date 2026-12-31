package delivery

import (
	"context"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"vetra/internal/core"
)

func TestHDOptInAndSingleName(t *testing.T) {
	c := core.Defaults()
	if c.TwitchHD || For(c).TwitchHD {
		t.Fatal("unexpected external service")
	}
	c.TwitchHD = true
	if c.Equal(core.Defaults()) || !For(c).TwitchHD {
		t.Fatal("change not detected")
	}
	for _, host := range []string{"ttvnw.net", core.TwitchPlaylist} {
		for _, list := range []*[]string{&c.Include, &c.Exclude} {
			*list = []string{host}
			if _, err := c.Validate(); err == nil || For(c).TwitchHD {
				t.Fatal("custom rule must win", host)
			}
			*list = nil
		}
	}
	c.DisableDirect = true
	c.DisableYouTubeDNS = true
	c.DisablePreviewDNS = true
	if !slices.Equal(For(c).Domains(), []string{core.TwitchPlaylist}) {
		t.Fatal("scope too large")
	}
	for _, name := range []string{core.TwitchPlaylist, previewHost, "gql.twitch.tv", "www.twitch.tv", "x.usher.ttvnw.net", "clientsettingscdn.roblox.com", "twitch.tv.example.org"} {
		for _, server := range []string{hdProvider, "cloudflare-dns.com", "dns.quad9.net", "another.example.org"} {
			for _, kind := range []dns.Type{dns.TypeA, dns.TypeAAAA, dns.TypeTXT, dns.TypeHTTPS} {
				q := question(name, kind)
				want := kind == dns.TypeA && (server == hdProvider && name == core.TwitchPlaylist || (server == "cloudflare-dns.com" || server == "dns.quad9.net") && name == previewHost)
				got, ok := permittedLookup(server, q)
				if ok != want || ok && got != name {
					t.Fatal(name, server, kind, want)
				}
			}
		}
	}
}

func TestHDFailOpenAndCache(t *testing.T) {
	for _, available := range []bool{false, true} {
		var queries, checks, regular, updates int
		now := time.Now()
		s := &streamResolver{
			ask: func(_ context.Context, q dns.Question) (dns.Message, error) {
				queries++
				if q.Name.String() != core.TwitchPlaylist+"." || q.Type != dns.TypeA {
					t.Fatal("unexpected external query")
				}
				return response(q, addr(q, "10.0.0.11", 30), addr(q, "87.228.47.197", 180)), nil
			},
			verify: func(_ context.Context, ip netip.Addr) bool {
				if !core.PublicIPv4(ip) {
					t.Fatal("private IP probe")
				}
				checks++
				return available
			},
		}
		h := handler{opts: Options{Direct: true, TwitchHD: true}.policy(), stream: s, regular: func(_ context.Context, q dns.Question) (dns.Message, error) {
			regular++
			if q.Type == dns.TypeA {
				return response(q, addr(q, "52.85.154.15", 120)), nil
			}
			return response(q), nil
		}, route: func(ips []netip.Addr, status string) error {
			updates++
			if (status == RouteHD) != available || (status == RouteFallback) == available {
				t.Fatal("wrong status", status)
			}
			for _, ip := range ips {
				if (ip.String() == "87.228.47.197") != available {
					t.Fatal("wrong edge")
				}
			}
			return nil
		}}
		for _, kind := range []dns.Type{dns.TypeAAAA, dns.TypeHTTPS, dns.TypeA, dns.TypeA, dns.TypeSVCB} {
			q := question("USHER.TTVNW.net", kind)
			data, _ := request(q, 1234)
			m, e := unpack(h.answer(context.Background(), data, false), q, 1234)
			if e != nil || m.RCode != dns.RCodeSuccess {
				t.Fatal("lost access to Twitch", m, e)
			}
			if kind == dns.TypeA {
				if len(m.Answers) != 1 || m.Answers[0].Header.TTL > 60 || !available && m.Answers[0].Header.TTL > 15 {
					t.Fatal("bad answer", m)
				}
			} else if len(m.Answers) > 0 {
				t.Fatal("mixed resolvers")
			}
		}
		if queries != 1 || checks != 1 || updates != 5 || available && regular != 0 || !available && regular != 5 || s.until.After(now.Add(61*time.Second)) {
			t.Fatal(queries, checks, regular, updates, s.until)
		}
		s.until = time.Time{}
		_, valid := s.resolve(context.Background(), question(core.TwitchPlaylist, dns.TypeA))
		if valid != available || queries != 2 {
			t.Fatal("no refresh")
		}
	}
}

func TestCancelledStreamWaiterReleasesDNSWorker(t *testing.T) {
	s := newStream()
	if !s.gate.enter(t.Context()) {
		t.Fatal("cannot simulate a playlist check")
	}
	defer s.gate.leave()
	ctx, cancel := context.WithCancel(t.Context())
	stop := make(chan bool, 1)
	go func() {
		_, ok := s.resolve(ctx, question(core.TwitchPlaylist, dns.TypeA))
		stop <- ok
	}()
	cancel()
	select {
	case ok := <-stop:
		if ok {
			t.Fatal("canceled request received an edge")
		}
	case <-time.After(time.Second):
		t.Fatal("canceled waiter retained the worker")
	}
}

func TestHDCoalescesAndRejectsBadReplies(t *testing.T) {
	var count atomic.Int32
	s := streamResolver{ask: func(ctx context.Context, q dns.Question) (dns.Message, error) {
		count.Add(1)
		return response(q, addr(question("unrelated.net", dns.TypeA), "8.8.8.8", 45), addr(q, "127.0.0.1", 45)), nil
	}, verify: func(context.Context, netip.Addr) bool { t.Error("verified untrusted address"); return true }}
	if _, ok := s.resolve(context.Background(), question("gql.twitch.tv", dns.TypeA)); ok || count.Load() > 0 {
		t.Fatal("other host")
	}
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			if _, ok := s.resolve(context.Background(), question(core.TwitchPlaylist, dns.TypeA)); ok {
				t.Error("bad answer allowed")
			}
		})
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal("repeated queries", count.Load())
	}
	if (Update{Mode: "unknown"}).Valid(Options{TwitchHD: true}) || (Update{Mode: RouteHD}).Valid(Options{}) || (Update{Edges: make([]netip.Addr, 65)}).Valid(Options{TwitchHD: true}) || !(Update{Mode: RouteFallback}).Valid(Options{TwitchHD: true}) {
		t.Fatal("invalid notification surface")
	}
}

func TestRecordingEdgesStayOnTwitchAndFailOpen(t *testing.T) {
	host := core.RecordingHosts()[0]
	for _, ok := range []bool{false, true} {
		c := core.Defaults()
		c.TwitchHD = true
		var calls, checks, normal int
		regular := func(_ context.Context, q dns.Question) (dns.Message, error) {
			if q.Name.String() == core.RecordingEdge+"." {
				calls++
				if q.Type != dns.TypeA {
					t.Fatal("unexpected type")
				}
				return response(q, addr(q, "10.0.0.1", 30), addr(q, "13.33.235.28", 180)), nil
			}
			if q.Name.String() != host+"." {
				t.Fatal("wrong fallback name", q)
			}
			normal++
			return response(q, addr(q, "3.164.60.2", 30)), nil
		}
		h := handler{opts: For(c).policy(), regular: regular}
		h.recordings = newRecordings(h.opts.zones, regular)
		h.recordings[host].verify = func(_ context.Context, ip netip.Addr) bool {
			checks++
			if ip.String() != "13.33.235.28" {
				t.Fatal("bad target", ip)
			}
			return ok
		}
		h.stream = &streamResolver{ask: func(context.Context, dns.Question) (dns.Message, error) {
			t.Fatal("VOD leaked to HD provider")
			return dns.Message{}, nil
		}}
		h.route = func(ips []netip.Addr, mode string) error {
			if mode != "" || len(ips) != 1 || (ips[0].String() == "13.33.235.28") != ok {
				t.Fatal("wrong edge or status", ips, mode)
			}
			return nil
		}
		for range 2 {
			q := question(host, dns.TypeA)
			raw, _ := request(q, 204)
			m, err := unpack(h.answer(context.Background(), raw, false), q, 204)
			if err != nil || len(m.Answers) != 1 || m.Answers[0].Header.TTL > 60 || m.Answers[0].Header.Name != q.Name {
				t.Fatal("invalid VOD response", m, err)
			}
		}
		if calls != 1 || checks != 1 || normal != map[bool]int{true: 0, false: 2}[ok] {
			t.Fatal(calls, checks, normal)
		}
		for _, name := range []string{"x." + host, "unrelated.cloudfront.net", "cloudfront.net", host + ".example.org"} {
			q := question(name, dns.TypeA)
			raw, _ := request(q, 204)
			m, err := unpack(h.answer(context.Background(), raw, false), q, 204)
			if err != nil || m.RCode != dns.RCodeRefused {
				t.Fatal(name)
			}
		}
	}
}

func TestRecordingOptOutAndExternalPreviewConsent(t *testing.T) {
	c := core.Defaults()
	h := core.RecordingHosts()[0]
	if For(c).ExternalPreviewDNS || len(newPreview(nil, For(c).ExternalPreviewDNS).backups) != 0 {
		t.Fatal("outside provider by default")
	}
	c.ExternalPreviewDNS = true
	if !For(c).ExternalPreviewDNS || len(newPreview(nil, For(c).ExternalPreviewDNS).backups) != 2 {
		t.Fatal("opt-in lost")
	}
	c.DisablePreviewDNS = true
	normalized, err := c.Validate()
	if err != nil || normalized.ExternalPreviewDNS || For(c).ExternalPreviewDNS {
		t.Fatal("consent kept while disabled")
	}
	for _, name := range []string{h, "cloudfront.net", core.RecordingEdge, "twitch.tv"} {
		for _, field := range []*[]string{&c.Include, &c.Exclude} {
			*field = []string{name}
			if slices.Contains(For(c).Domains(), h) || newRecordings(For(c).Domains(), nil)[h] != nil {
				t.Fatal("explicit preference ignored", name)
			}
			*field = nil
		}
	}
	c.DisableDirect = true
	if len(newRecordings(For(c).Domains(), nil)) != 0 {
		t.Fatal("archive rules still active")
	}
	if _, ok := permittedLookup(hdProvider, question(core.RecordingEdge, dns.TypeA)); ok {
		t.Fatal("archive name sent to HD provider")
	}
	for _, host := range core.RecordingHosts() {
		for _, provider := range []string{hdProvider, "dns.quad9.net", "cloudflare-dns.com"} {
			if _, ok := permittedLookup(provider, question(host, dns.TypeA)); ok {
				t.Fatal(host, provider)
			}
		}
	}
}
