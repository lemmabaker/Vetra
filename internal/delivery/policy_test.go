package delivery

import (
	"context"
	"net/netip"
	"testing"

	dns "golang.org/x/net/dns/dnsmessage"
	"vetra/internal/core"
)

func TestStrictSystemModeDropsExternalConsent(t *testing.T) {
	cfg := core.Defaults()
	cfg.TwitchHD, cfg.Twitch2K, cfg.ExternalPreviewDNS = true, true, true
	cfg.SystemDNSOnly = true
	if o := For(cfg); len(o.Domains()) != 0 || o.TwitchHD || o.Twitch2K || o.Preview || o.ExternalPreviewDNS || o.Direct || o.YouTube || o.Kick {
		t.Fatal("unvalidated opt-out ignored")
	}
	c, err := cfg.Validate()
	if err != nil || c.Equal(core.Defaults()) || c.TwitchHD || c.Twitch2K || c.ExternalPreviewDNS {
		t.Fatal("opt-out failed", err)
	}
	c.SystemDNSOnly = false
	want := core.Defaults()
	want.DisableKick = true // switching DNS back must not restore a third-party route
	if c.KickAllowed() || !c.Equal(want) {
		t.Fatal("external consent brought back")
	}
}

func TestMetadataUsesOnlyLocalResolver(t *testing.T) {
	c := core.Defaults()
	c.TwitchHD, c.Twitch2K, c.ExternalPreviewDNS = true, true, true
	regular := 0
	h := handler{opts: For(c).policy(), regular: func(ctx context.Context, q dns.Question) (dns.Message, error) {
		regular++
		row := dns.Resource{Header: dns.ResourceHeader{Name: q.Name, Class: dns.ClassINET, Type: q.Type, TTL: 10}}
		switch q.Type {
		case dns.TypeMX:
			row.Body = &dns.MXResource{MX: dns.MustNewName("mx.example.com."), Pref: 10}
		case dns.TypeTXT:
			row.Body = &dns.TXTResource{TXT: []string{"fixture"}}
		case dns.TypeSRV:
			row.Body = &dns.SRVResource{Target: dns.MustNewName("example.com."), Port: 443}
		case dns.TypeNS:
			row.Body = &dns.NSResource{NS: dns.MustNewName("ns.example.com.")}
		case dns.TypeSOA:
			row.Body = &dns.SOAResource{NS: dns.MustNewName("ns.example.com."), MBox: dns.MustNewName("box.example.com.")}
		default:
			t.Fatal("unexpected question")
		}
		other := row
		other.Header.Name = dns.MustNewName("other.example.org.")
		return response(q, other, row, addr(q, "8.8.8.8", 30)), nil
	}, route: func([]netip.Addr, string) error { t.Fatal("metadata changed a route"); return nil }}
	for _, q := range []dns.Question{
		question(core.TwitchPlaylist, dns.TypeTXT), question(core.TwitchAPI, dns.TypeMX),
		question("_service._tcp.rbxcdn.com", dns.TypeSRV), question("googlevideo.com", dns.TypeNS), question("twitch.tv", dns.TypeSOA),
	} {
		data, _ := request(q, 901)
		m, err := unpack(h.answer(context.Background(), data, false), q, 901)
		if err != nil || len(m.Answers) != 1 || m.Answers[0].Header.Type != q.Type || m.Answers[0].Header.Name != q.Name {
			t.Fatalf("%v %v", q, err)
		}
	}
	if regular != 5 {
		t.Fatal(regular)
	}
}
