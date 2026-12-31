package delivery

import (
	"context"
	"net/netip"
	"slices"
	"testing"

	dns "golang.org/x/net/dns/dnsmessage"
	"vetra/internal/core"
)

func TestAPIConsentAndListOverride(t *testing.T) {
	c := core.Defaults()
	if c.Twitch2K || For(c).Twitch2K {
		t.Fatal("2K enabled by default")
	}
	c.Twitch2K = true
	normalized, err := c.Validate()
	if err != nil || normalized.Twitch2K || For(c).Twitch2K {
		t.Fatal("2K outlived HD consent")
	}
	c.TwitchHD = true
	hd := c
	hd.Twitch2K = false
	if !For(c).Twitch2K || c.Equal(hd) || For(hd).Twitch2K {
		t.Fatal("separate consent not represented")
	}
	for _, host := range []string{"twitch.tv", core.TwitchAPI, "ttvnw.net", core.TwitchPlaylist} {
		for _, list := range []*[]string{&c.Include, &c.Exclude} {
			*list = []string{host}
			if _, err := c.Validate(); err == nil || For(c).Twitch2K {
				t.Fatal("conflict", host)
			}
			*list = nil
		}
	}
	c.DisableDirect = true
	c.DisableYouTubeDNS = true
	c.DisablePreviewDNS = true
	if !slices.Equal(For(c).Domains(), []string{core.TwitchPlaylist, core.TwitchAPI}) {
		t.Fatal("unexpected scope", For(c).Domains())
	}
	for _, mode := range []string{RouteAPI, RouteAPIFallback} {
		u := Update{Mode: mode}
		if u.Valid(For(hd)) || u.Valid(Options{Twitch2K: true}) || !u.Valid(For(c)) {
			t.Fatal("update accepted outside consent", mode)
		}
	}
}

func TestAPIUsesVerifiedPlaylistCacheAndSeparateTLS(t *testing.T) {
	for _, playlistOK := range []bool{false, true} {
		for _, apiOK := range []bool{false, true} {
			c := core.Defaults()
			c.TwitchHD = true
			c.Twitch2K = true
			var upstream, apiProbes, normal int
			playlist := &streamResolver{
				ask: func(_ context.Context, q dns.Question) (dns.Message, error) {
					upstream++
					if q != question(core.TwitchPlaylist, dns.TypeA) {
						t.Fatal("unexpected external question", q)
					}
					return response(q, addr(q, "87.228.47.197", 180)), nil
				},
				verify: func(_ context.Context, ip netip.Addr) bool { return playlistOK },
			}
			h := handler{opts: For(c).policy(), stream: playlist, api: newAPI(playlist)}
			h.api.verify = func(_ context.Context, ip netip.Addr) bool {
				apiProbes++
				if !playlistOK || ip.String() != "87.228.47.197" {
					t.Fatal("unverified IP")
				}
				return apiOK
			}
			h.regular = func(_ context.Context, q dns.Question) (dns.Message, error) {
				normal++
				if q.Type == dns.TypeA {
					return response(q, addr(q, "199.232.174.214", 120)), nil
				}
				return response(q), nil
			}
			var modes []string
			h.route = func(_ []netip.Addr, mode string) error { modes = append(modes, mode); return nil }
			query := func(name string, typ dns.Type, remote bool, mode string) {
				t.Helper()
				q := question(name, typ)
				raw, _ := request(q, 73)
				m, err := unpack(h.answer(context.Background(), raw, false), q, 73)
				if err != nil || m.RCode != dns.RCodeSuccess || len(modes) == 0 || modes[len(modes)-1] != mode {
					t.Fatal(name, m, err, modes)
				}
				if typ == dns.TypeA {
					answers, ips := linked(m, q)
					if len(ips) != 1 || (ips[0].String() == "87.228.47.197") != remote || answers[0].Header.TTL > 60 || !remote && answers[0].Header.TTL > 15 {
						t.Fatal(name, ips, m)
					}
				} else if len(m.Answers) != 0 {
					t.Fatal("mixed endpoints")
				}
			}
			selected := playlistOK && apiOK
			apiMode := RouteAPIFallback
			if selected {
				apiMode = RouteAPI
			}
			hdMode := RouteFallback
			if playlistOK {
				hdMode = RouteHD
			}
			for _, typ := range []dns.Type{dns.TypeHTTPS, dns.TypeAAAA, dns.TypeA, dns.TypeA, dns.TypeSVCB} {
				query("GQL.Twitch.TV", typ, selected, apiMode)
			}
			query(core.TwitchPlaylist, dns.TypeA, playlistOK, hdMode)
			if upstream != 1 || apiProbes != map[bool]int{true: 1, false: 0}[playlistOK] || selected && normal != 0 || !selected && normal < 5 {
				t.Fatal("bad caching/fallback", upstream, apiProbes, normal)
			}
			if selected && h.api.until.After(playlist.until) {
				t.Fatal("API cache outlived playlist")
			}
		}
	}
}

func TestAPIScopeRejectsUnrelatedNamesAndStaleConsent(t *testing.T) {
	c := core.Defaults()
	c.TwitchHD = true
	c.Twitch2K = true
	h := handler{opts: For(c).policy(), regular: func(_ context.Context, q dns.Question) (dns.Message, error) {
		return response(q, addr(q, "199.232.174.214", 70)), nil
	}}
	h.stream = &streamResolver{ask: func(context.Context, dns.Question) (dns.Message, error) {
		t.Fatal("unrelated connection relayed")
		return dns.Message{}, nil
	}}
	h.api = newAPI(h.stream)
	for _, host := range []string{"www.twitch.tv", "id.twitch.tv", "passport.twitch.tv", "irc-ws.chat.twitch.tv", "x.gql.twitch.tv", "gql.twitch.tv.example.org", "api.twitch.tv", "usher2.ttvnw.net", "video-edge.live-video.net", core.TwitchAPI} {
		if host == core.TwitchAPI {
			c.Twitch2K = false
			h.opts = For(c).policy()
		}
		q := question(host, dns.TypeA)
		raw, _ := request(q, 41)
		m, err := unpack(h.answer(context.Background(), raw, true), q, 41)
		if err != nil || (host == core.TwitchAPI && len(m.Answers) != 1) {
			t.Fatal(host, m, err)
		}
		if _, ok := permittedLookup(hdProvider, q); ok {
			t.Fatal("unexpected external DNS permission", host)
		}
	}
	for _, ip := range []string{"10.0.0.1", "127.0.0.1", "169.254.169.254", "::1"} {
		if verifyAPI(context.Background(), netip.MustParseAddr(ip)) {
			t.Fatal("connected to non-public IP", ip)
		}
	}
}
