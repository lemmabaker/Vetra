package delivery

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"vetra/internal/core"
)

const (
	goodEdge = "rr1---sn-example01-abcd.googlevideo.com"
	badEdge  = "rr5---sn-sample-12.googlevideo.com"
	hintEdge = "rr4---sn-sample-3a.c.youtube.com"
)

func TestYouTubeNamesAndPreferences(t *testing.T) {
	c := core.Defaults()
	for _, s := range []string{goodEdge, badEdge, "r17---sn-ab1234.googlevideo.com", ytPage, ytAvatar} {
		if !videoTarget(s) || !core.Matches(s, For(c).Domains()) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{hintEdge, "googlevideo.com", "rr---sn-a.googlevideo.com", "r0---sn-example01-abcd.googlevideo.com", "accounts.google.com", "redirector.googlevideo.com", "rr5.sn-sample-12.googlevideo.com", "foo." + badEdge, badEdge + ".attacker.test", "www.youtube.com.evil.test", "another.www.youtube.com", "m.youtube.com", "rr5---sn-abc-5-5.googlevideo.com", strings.Repeat("a", 192) + badEdge} {
		if videoTarget(s) {
			t.Error("unexpected test", s)
		}
	}
	c.DisableYouTubeDNS = true
	if c.Equal(core.Defaults()) || For(c).YouTube || core.Matches(goodEdge, For(c).Domains()) || !core.Matches("www.twitch.tv", For(c).Domains()) {
		t.Fatal("not independently switchable")
	}
	c.DisableYouTubeDNS = false
	c.Include = []string{"youtube.com"}
	c.Exclude = []string{"googlevideo.com"}
	if core.Matches(hintEdge, For(c).Domains()) || core.Matches(ytPage, For(c).Domains()) || core.Matches(goodEdge, For(c).Domains()) || !core.Matches(ytAvatar, For(c).Domains()) {
		t.Fatal("manual rules")
	}
}
func testYTHandler(t *testing.T, c core.Config, ask exchange) *handler {
	t.Helper()
	o := For(c)
	h := &handler{regular: ask, opts: o.policy(), route: func([]netip.Addr, string) error { t.Error("youtube must not bypass profiles"); return nil }}
	h.video = newVideo(t.Context(), ask, o, nil)
	return h
}
func noCall(t *testing.T) videoAttempt {
	return func(context.Context, string, netip.Addr) edgeResult {
		t.Error("unexpected connection")
		return uncertain
	}
}
func simpleA(_ context.Context, q dns.Question) (dns.Message, error) {
	ip := "142.251.110.12"
	if strings.EqualFold(q.Name.String(), goodEdge+".") {
		ip = "142.251.110.11"
	}
	return response(q, addr(q, ip, 300)), nil
}
func waitProbes(t *testing.T, v *videoResolver) {
	t.Helper()
	v.mu.Lock()
	var pending []chan struct{}
	for _, e := range v.cache {
		pending = append(pending, e.done)
	}
	v.mu.Unlock()
	for _, done := range pending {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("probe did not finish")
		}
	}
}

func TestYouTubeTimeoutKeepsSignedDestinationEvenWithHealthyPeer(t *testing.T) {
	for _, prove := range []bool{false, true} {
		h := testYTHandler(t, core.Defaults(), simpleA)
		v := h.video
		var modes []string
		v.notify = func(s string) { modes = append(modes, s) }
		var tries atomic.Int32
		v.tcp = func(_ context.Context, host string, ip netip.Addr) edgeResult {
			if host == goodEdge {
				return verified
			}
			tries.Add(1)
			return timedOut
		}
		v.quic = func(_ context.Context, host string, ip netip.Addr) edgeResult { tries.Add(1); return timedOut }
		if prove {
			if m := queryScoped(t, h, strings.ToUpper(goodEdge), dns.TypeA, false); len(m.Answers) != 1 || m.Answers[0].Header.TTL > 30 {
				t.Fatal(m)
			}
			waitProbes(t, v)
		}
		for _, tcp := range []bool{false, true} {
			m := queryScoped(t, h, badEdge, dns.TypeA, tcp)
			if m.RCode != dns.RCodeSuccess || len(m.Answers) != 1 || len(m.Authorities) != 0 || m.Answers[0].Body.(*dns.AResource).A != [4]byte{142, 251, 110, 12} {
				t.Fatal("single usable route lost or negative cached", m)
			}
		}
		waitProbes(t, v)
		if tries.Load() != 3 {
			t.Fatal("unexpected attempts", tries.Load())
		}
		if prove {
			if !slices.Equal(modes, []string{VideoReady, VideoUnknown}) {
				t.Fatal(modes)
			}
		} else if !slices.Equal(modes, []string{VideoUnknown}) {
			t.Fatal(modes)
		}
		v.mu.Lock()
		for k, x := range v.cache {
			if strings.HasPrefix(k, badEdge+"/") {
				if time.Until(x.expires) > 8*time.Second {
					t.Fatal("timeout decision lasted too long")
				}
				x.expires = time.Now().Add(-1 * time.Second)
			}
		}
		v.mu.Unlock()
		v.tcp = func(context.Context, string, netip.Addr) edgeResult { return verified }
		if m := queryScoped(t, h, badEdge, dns.TypeA, true); len(m.Answers) != 1 {
			t.Fatal("recovered node did not return")
		}
		waitProbes(t, v)
		if modes[len(modes)-1] != VideoReady {
			t.Fatal("missing recovery", modes)
		}
	}
}
func TestYouTubeKeepsQUICOnlyAndIndeterminateRoutes(t *testing.T) {
	for _, r := range []edgeResult{verified, uncertain} {
		h := testYTHandler(t, core.Defaults(), simpleA)
		h.video.tcp = func(_ context.Context, host string, _ netip.Addr) edgeResult {
			if host == goodEdge {
				return verified
			}
			return timedOut
		}
		h.video.quic = func(context.Context, string, netip.Addr) edgeResult { return r }
		queryScoped(t, h, goodEdge, dns.TypeA, true)
		m := queryScoped(t, h, badEdge, dns.TypeA, true)
		if len(m.Answers) != 1 || m.Answers[0].Body.(*dns.AResource).A != [4]byte{142, 251, 110, 12} {
			t.Fatal("changed media destination", m)
		}
	}
}
func TestYouTubeNoAddressSubstitution(t *testing.T) {
	for _, tc := range []string{"multiple", "private", "nxdomain", "timeout", "exclude", "include", "unrelated", "new-address"} {
		c := core.Defaults()
		host := badEdge
		if tc == "exclude" {
			c.Exclude = []string{host}
		}
		if tc == "include" {
			c.Include = []string{host}
		}
		if tc == "unrelated" {
			host = "redirector.googlevideo.com"
		}
		var n int
		h := testYTHandler(t, c, func(_ context.Context, q dns.Question) (dns.Message, error) {
			n++
			if q.Name.String() != host+"." {
				t.Fatal("unexpected destination", q)
			}
			switch tc {
			case "multiple":
				return response(q, addr(q, "142.251.110.25", 55), addr(q, "142.251.110.26", 55)), nil
			case "private":
				return response(q, addr(q, "10.0.0.30", 55)), nil
			case "nxdomain":
				m := response(q)
				m.RCode = dns.RCodeNameError
				return m, nil
			case "timeout":
				return dns.Message{}, context.DeadlineExceeded
			case "new-address":
				if n >= 2 {
					return response(q, addr(q, "142.251.110.26", 55)), nil
				}
			}
			return response(q, addr(q, "142.251.110.25", 55)), nil
		})
		h.video.tcp = noCall(t)
		h.video.quic = noCall(t)
		if tc == "new-address" {
			h.video.tcp = func(context.Context, string, netip.Addr) edgeResult { return verified }
		}
		m := queryScoped(t, h, host, dns.TypeA, true)
		switch tc {
		case "new-address":
			if updated := queryScoped(t, h, host, dns.TypeA, true); len(updated.Answers) != 1 || updated.Answers[0].Body.(*dns.AResource).A[3] != 26 {
				t.Fatal(updated)
			}
		case "private":
			if len(m.Answers) != 0 {
				t.Fatal(m)
			}
		case "nxdomain":
			if m.RCode != dns.RCodeNameError {
				t.Fatal(m)
			}
		case "timeout":
			if m.RCode != dns.RCodeServerFailure {
				t.Fatal(m)
			}
		case "multiple":
			if len(m.Answers) != 2 {
				t.Fatal(m)
			}
		default:
			if len(m.Answers) != 1 {
				t.Fatal(m)
			}
		}
	}
}
func TestYouTubeAuxiliaryNamesVerifiedSeparately(t *testing.T) {
	for host, alias := range map[string]string{ytPage: "wide-youtube.l.google.com", ytAvatar: "yt3.googleusercontent.com"} {
		for _, test := range []string{"working", "verified", "rejected", "alias-excluded"} {
			c := core.Defaults()
			if test == "alias-excluded" {
				c.Exclude = []string{alias}
			}
			var calls []string
			h := testYTHandler(t, c, func(_ context.Context, q dns.Question) (dns.Message, error) {
				name := strings.TrimSuffix(q.Name.String(), ".")
				calls = append(calls, name)
				if name == host {
					return response(q, addr(q, "142.251.120.12", 77)), nil
				}
				if name != alias {
					t.Fatal("unexpected alias", name)
				}
				return response(q, addr(q, "142.251.120.13", 29)), nil
			})
			h.video.tcp = func(_ context.Context, name string, ip netip.Addr) edgeResult {
				if name != host || !core.PublicIPv4(ip) {
					t.Error("wrong TLS name or IP", name)
				}
				if test == "working" || test == "verified" && ip.As4()[3] == 13 {
					return verified
				}
				return uncertain
			}
			h.video.quic = noCall(t)
			m := queryScoped(t, h, host, dns.TypeA, false)
			if len(m.Answers) != 1 {
				t.Fatal(m)
			}
			a := m.Answers[0]
			if (a.Body.(*dns.AResource).A[3] == 13) != (test == "verified") || a.Header.Name.String() != host+"." {
				t.Fatal("unverified fallback", test, m)
			}
			if (len(calls) == 1) != (test == "working" || test == "alias-excluded") {
				t.Fatal(calls)
			}
			for _, server := range []string{hdProvider, "dns.quad9.net", "cloudflare-dns.com"} {
				if _, ok := permittedLookup(server, question(host, dns.TypeA)); ok {
					t.Fatal("unexpected external lookup")
				}
			}
		}
	}
}
func TestYouTubePageAlternativesAndCache(t *testing.T) {
	var asks, probes atomic.Int32
	h := testYTHandler(t, core.Defaults(), func(_ context.Context, q dns.Question) (dns.Message, error) {
		asks.Add(1)
		if q.Name.String() != ytPage+"." {
			t.Error("unnecessary alternate lookup")
		}
		return response(q, addr(q, "142.251.110.11", 50), addr(q, "142.251.110.12", 27),
			addr(q, "142.251.110.13", 90), addr(q, "142.251.110.14", 85)), nil
	})
	h.video.tcp = func(_ context.Context, host string, ip netip.Addr) edgeResult {
		probes.Add(1)
		if host != ytPage || ip.As4()[3] > 13 {
			t.Error("outside front-end probe budget")
		}
		if ip.As4()[3] == 12 {
			return uncertain
		}
		return verified
	}
	h.video.quic = noCall(t)
	for range 2 {
		m := queryScoped(t, h, ytPage, dns.TypeA, false)
		rows, ips := linked(m, question(ytPage, dns.TypeA))
		if len(ips) != 2 || !slices.Contains(ips, netip.MustParseAddr("142.251.110.11")) ||
			!slices.Contains(ips, netip.MustParseAddr("142.251.110.13")) {
			t.Fatal("lost verified choices or included an unverified one", ips)
		}
		for _, record := range rows {
			if record.Header.TTL > 27 || record.Header.Name.String() != ytPage+"." {
				t.Fatal("wrong name or extended TTL")
			}
		}
		m.Answers[0].Body.(*dns.AResource).A = [4]byte{}
	}
	if asks.Load() != 1 || probes.Load() != 3 {
		t.Fatalf("repeated DNS or TLS: %d / %d", asks.Load(), probes.Load())
	}
}

func TestYouTubePageDoesNotWaitForStalledAlternatives(t *testing.T) {
	v := newVideo(t.Context(), nil, Options{YouTube: true}, nil)
	slowDone := make(chan struct{})
	v.tcp = func(ctx context.Context, host string, ip netip.Addr) edgeResult {
		if ip.As4()[3] == 11 {
			return verified
		}
		<-ctx.Done()
		close(slowDone)
		return timedOut
	}
	fast := netip.MustParseAddr("142.251.110.11")
	start := time.Now()
	got := v.checkFront(t.Context(), ytPage, []netip.Addr{fast, netip.MustParseAddr("142.251.110.12")})
	if !slices.Equal(got, []netip.Addr{fast}) || time.Since(start) > 750*time.Millisecond {
		t.Fatal("blocked on unresponsive secondary server", got)
	}
	select {
	case <-slowDone:
	case <-time.After(time.Second):
		t.Fatal("remaining probe not stopped")
	}
}

func TestYouTubeConcurrentAndCancelledChecks(t *testing.T) {
	h := testYTHandler(t, core.Defaults(), simpleA)
	var calls atomic.Int32
	h.video.tcp = func(_ context.Context, host string, ip netip.Addr) edgeResult {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return verified
	}
	h.video.quic = noCall(t)
	var wg sync.WaitGroup
	q := question(goodEdge, dns.TypeA)
	for range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, e := h.video.resolve(context.Background(), goodEdge, q)
			if e != nil || len(m.Answers) != 1 {
				t.Error("lost concurrent response")
			}
		}()
	}
	wg.Wait()
	waitProbes(t, h.video)
	if calls.Load() != 1 {
		t.Fatal("duplicate handshakes", calls.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if h.video.reachable(ctx, goodEdge, netip.MustParseAddr("142.251.110.11")) != uncertain {
		t.Fatal("cancelled result")
	}
	for _, typ := range []dns.Type{dns.TypeAAAA, dns.TypeSVCB, dns.TypeHTTPS} {
		queryScoped(t, h, badEdge, typ, false)
	}
}
func TestMediaReplyDoesNotWaitForChecksAndHonorsWorkerExit(t *testing.T) {
	h := testYTHandler(t, core.Defaults(), simpleA)
	session, stop := context.WithCancel(t.Context())
	defer stop()
	attempted := make(chan struct{}, 3)
	v := newVideo(session, simpleA, h.opts.Options, func(string) { t.Error("published after shutdown") })
	v.tcp = func(ctx context.Context, host string, ip netip.Addr) edgeResult {
		attempted <- struct{}{}
		<-ctx.Done()
		return timedOut
	}
	v.quic = v.tcp
	replied := make(chan bool, 1)
	go func() {
		for range 2 {
			m, err := v.resolve(t.Context(), goodEdge, question(goodEdge, dns.TypeA))
			if err != nil || len(m.Answers) != 1 || m.Answers[0].Body.(*dns.AResource).A[3] != 11 {
				replied <- false
				return
			}
		}
		replied <- true
	}()
	select {
	case <-attempted:
	case <-time.After(2 * time.Second):
		t.Fatal("no media check")
	}
	select {
	case ok := <-replied:
		if !ok {
			t.Fatal("lost original answer")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("player blocked on a separate check")
	}
	stop()
	waitProbes(t, v)
	if e, fresh := v.reserve("cancelled"); fresh || e != nil {
		t.Fatal("new work after exit")
	}
}

func TestYouTubeCacheExpiryAndPressure(t *testing.T) {
	v := newVideo(t.Context(), nil, Options{YouTube: true}, nil)
	old := &videoEntry{expires: time.Now().Add(-time.Second)}
	v.cache["old"] = old
	if e, fresh := v.reserve("old"); !fresh || e == old {
		t.Fatal("expired address reused")
	}
	for i := range 95 {
		v.cache[string(rune(i))] = &videoEntry{expires: time.Now().Add(time.Minute)}
	}
	if e, fresh := v.reserve("another"); e != nil || fresh {
		t.Fatal("cache exceeded its bound")
	}
	v.cache["V"] = old
	if e, fresh := v.reserve("another"); e == nil || !fresh || len(v.cache) != 96 || v.cache["V"] != nil {
		t.Fatal("expired entry blocked new lookup")
	}
	if again, fresh := v.reserve("old"); again == nil || fresh {
		t.Fatal("discarded pending lookup")
	}
}

func TestYouTubeCacheIsBounded(t *testing.T) {
	h := testYTHandler(t, core.Defaults(), simpleA)
	v := h.video
	for i := range cap(v.slots) {
		key := string(rune('a' + i))
		e, fresh := v.reserve(key)
		if !fresh || e == nil {
			t.Fatal("missing slot")
		}
		if again, fresh := v.reserve(key); fresh || again != e {
			t.Fatal("parallel duplicate")
		}
	}
	if e, fresh := v.reserve("over-limit"); fresh || e != nil {
		t.Fatal("excess connections allowed")
	}
	if m := queryScoped(t, h, goodEdge, dns.TypeA, true); len(m.Answers) != 1 {
		t.Fatal("saturated resolver lost a media address")
	}
	if core.Matches(hintEdge, h.opts.zones) {
		t.Fatal("preconnect hint registered as a playback target")
	}
}

func TestVideoUpdatesAndAddressBoundaries(t *testing.T) {
	if (Update{Mode: VideoPartial}).Valid(Options{YouTube: true}) {
		t.Fatal("combined status must be derived locally")
	}
	for _, s := range []string{VideoReady, VideoUnknown} {
		if (Update{Mode: s}).Valid(Options{}) || !(Update{Mode: s}).Valid(Options{YouTube: true}) || (Update{Mode: s, Edges: []netip.Addr{netip.MustParseAddr("142.251.110.12")}}).Valid(Options{YouTube: true}) {
			t.Fatal(s)
		}
	}
	for _, a := range []string{"192.168.1.1", "127.0.0.1", "169.254.1.1", "224.2.2.2", "::1", "10.254.249.2"} {
		for _, fn := range []videoAttempt{videoTCP, videoQUIC} {
			if fn(context.Background(), goodEdge, netip.MustParseAddr(a)) != uncertain {
				t.Fatal(a)
			}
		}
	}
	if networkOutcome(errors.New("non-timeout")) != uncertain || networkOutcome(context.DeadlineExceeded) != timedOut {
		t.Fatal("network error grouping")
	}
	pc := outboundQUIC{target: netip.MustParseAddrPort("142.251.110.11:443"), send: func(p []byte) (int, error) { return len(p), nil }}
	if n, err := pc.WriteTo([]byte{1}, net.UDPAddrFromAddrPort(pc.target)); n != 1 || err != nil {
		t.Fatal("outbound")
	}
	if _, err := pc.WriteTo(nil, net.UDPAddrFromAddrPort(netip.MustParseAddrPort("142.251.110.11:444"))); err == nil {
		t.Fatal("unexpected alternate port")
	}
}
