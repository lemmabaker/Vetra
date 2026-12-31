package packet

import (
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"vetra/internal/core"
	"vetra/internal/delivery"
	"vetra/internal/local"
)

func TestVideoEndpointStatusExpiresWithoutAnyNames(t *testing.T) {
	var d deliverySession
	d.video.Store(190)
	d.unknown.Store(145)
	for _, tc := range []struct {
		now  int64
		want string
	}{{110, delivery.VideoPartial}, {145, delivery.VideoReady}, {190, ""}} {
		if got := d.videoStatus(tc.now); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
	d.unknown.Store(230)
	if d.videoStatus(191) != delivery.VideoUnknown || d.videoStatus(230) != "" {
		t.Fatal("late timeout or expiration missing")
	}
	if (&Engine{direct: &d}).YouTubeRoute() != "" {
		t.Fatal("inactive session leaked state")
	}
}

func TestDirectTablePreservesExclusionsAndExpires(t *testing.T) {
	n := validNetwork()
	n.Local = "11.12.13.42/24"
	var applied []string
	fail := false
	table := directTable{fixed: staticBypass(n), replace: func(raw string) error {
		if fail {
			return errors.New("PF unavailable")
		}
		applied = append(applied, raw)
		return nil
	}}
	now := time.Unix(1000, 0)
	a := netip.MustParseAddr("52.85.154.15")
	b := netip.MustParseAddr("52.85.154.57")
	if err := table.refresh([]netip.Addr{a, a}, now); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"127.0.0.0/8", "10.0.0.0/8", "11.12.13.0/24", "8.8.8.8", a.String()} {
		if !strings.Contains(applied[0], "\n"+s+"\n") {
			t.Fatal(s)
		}
	}
	if err := table.refresh([]netip.Addr{b, netip.MustParseAddr("127.0.0.1")}, now); err == nil || len(table.entries) != 1 {
		t.Fatal("non-public entry")
	}
	if err := table.refresh([]netip.Addr{a}, now.Add(time.Minute)); err != nil || len(applied) != 1 {
		t.Fatal("unnecessary update")
	}
	fail = true
	if err := table.refresh([]netip.Addr{b}, now); err == nil || len(table.entries) != 1 {
		t.Fatal("unconfirmed commit")
	}
	fail = false
	if err := table.refresh(nil, now.Add(10*time.Minute)); err != nil || len(applied) != 1 {
		t.Fatal("premature expiry")
	}
	if err := table.refresh(nil, now.Add(12*time.Minute)); err != nil || len(applied) != 2 || strings.Contains(applied[1], a.String()) || len(table.entries) != 0 {
		t.Fatal("stale address")
	}
}
func TestTemporaryDNSRegistration(t *testing.T) {
	opts := delivery.For(core.Defaults())
	opts.Include = []string{"example.org", "test.example\nremove key"}
	script, e := scopeScript(52371, opts)
	if e != nil || !strings.HasSuffix(script, "add "+scopeKey+" temporary\n") || strings.Contains(script, "example") || strings.Contains(script, "remove") || !strings.Contains(script, "SupplementalMatchDomainsNoSearch # 1") {
		t.Fatal(script, e)
	}
	if _, e := scopeScript(53, opts); e == nil {
		t.Fatal("low port")
	}
	if _, e := scopeScript(53512, delivery.Options{}); e == nil {
		t.Fatal("empty scope")
	}
	data := "resolver #1\n  nameserver[0] : 192.168.1.1\nresolver #2\n  domain : ttvnw.net\n  nameserver[0] : 127.0.0.1\n  port : 52371\n"
	if !scopeVisible(data, 52371, []string{"ttvnw.net"}) || scopeVisible(data, 52371, []string{"ttvnw.net", "rbxcdn.com"}) || scopeVisible(data, 12345, []string{"ttvnw.net"}) {
		t.Fatal("wrong resolver identity")
	}
	uf, tf, port, e := openPair()
	if e != nil {
		t.Fatal(e)
	}
	uf.Close()
	tf.Close()
	if port < 1024 || port > 65535 {
		t.Fatal(port)
	}
}

func TestOnlyValidatedUnprivilegedEdgeNotices(t *testing.T) {
	output := make(chan netip.Addr, 128)
	w := &edgeNotices{out: output}
	pieces := []string{"normal text\nVETRA4 13.", "33.235.", "22\n", "VETRA4 127.0.0.1\nVETRA4 fe80::1\nVETRA4 255.255.255.255\nVETRA4 10.1.1.1\n", "VETRA4 1.2.3.4/0\nVETRA4 3.4.5.6 \nX VETRA4 1.2.3.4\nVETRA4 1.2.3.4\x00\n", strings.Repeat("x", 7000), "VETRA4 1.2.3.4\nVETRA4 13.33.235.22\nVETRA4 151.101.2.214\nVETRA4 3.4.5.6"}
	for _, part := range pieces {
		if n, err := w.Write([]byte(part)); err != nil || n != len(part) {
			t.Fatal(n, err)
		}
	}
	if len(output) != 3 {
		t.Fatal("unvalidated or missing address", len(output))
	}
	batch := edgeBatch(<-output, output)
	if len(batch) != 2 || batch[0].String() != "13.33.235.22" || batch[1].String() != "151.101.2.214" || len(output) != 0 {
		t.Fatal(batch)
	}
	w.Write([]byte("\n" + strings.Repeat("VETRA4 151.101.2.214\n", 160)))
	if len(output) != 128 || len(edgeBatch(<-output, output)) != 2 || len(output) != 64 {
		t.Fatal("batch or queue was not bounded")
	}
}

func TestKickReservationAlwaysScopedToActiveDelivery(t *testing.T) {
	e := &Engine{}
	if e.KickRoute() != "" {
		t.Fatal("public build offered a route")
	}
	d := &deliverySession{}
	e.direct = d
	d.active.Store(true)
	if e.KickRoute() != "" {
		t.Fatal("module missing")
	}
	e.Kick = &local.KickPort{}
	if e.KickRoute() != "busy" {
		t.Fatal("reservation failure hidden")
	}
	d.kick.Store(true)
	if e.KickRoute() != "armed" {
		t.Fatal("active listener missing")
	}
	d.active.Store(false)
	if e.KickRoute() != "" {
		t.Fatal("stale DNS registration")
	}
}

// An active stream sends repeated notifications for the same CDN address.
// Record the cost of refreshing only its lifetime on an already-warm table.
func BenchmarkDirectRenew(b *testing.B) {
	for _, size := range []int{32, 512} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			table := directTable{fixed: skipAddresses, replace: func(string) error { return nil }}
			now := time.Unix(1000, 0)
			edge := netip.MustParseAddr("52.85.154.15")
			ip := edge
			for i := 0; i < size; i++ {
				if err := table.refresh([]netip.Addr{ip}, now); err != nil {
					b.Fatal(err)
				}
				ip = ip.Next()
			}
			table.replace = func(string) error { b.Fatal("unexpected PF update"); return nil }
			now = now.Add(time.Minute)
			b.ReportAllocs()
			for b.Loop() {
				if err := table.refresh([]netip.Addr{edge}, now); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestDirectTableRenewalIsAtomic(t *testing.T) {
	now := time.Unix(1000, 0)
	a := netip.MustParseAddr("52.85.154.15")
	b := a.Next()
	updates := 0
	var fail bool
	table := directTable{fixed: skipAddresses, replace: func(string) error {
		updates++
		if fail {
			return errors.New("temporary error")
		}
		return nil
	}}
	if err := table.refresh([]netip.Addr{a, b}, now); err != nil {
		t.Fatal(err)
	}
	before := table.pruneAt
	if err := table.refresh([]netip.Addr{a, netip.MustParseAddr("::1")}, now.Add(time.Minute)); err == nil || table.entries[a] != before || table.pruneAt != before {
		t.Fatal("invalid batch modified a lease")
	}
	if err := table.refresh([]netip.Addr{a, a}, now.Add(2*time.Minute)); err != nil || updates != 1 || !table.entries[a].After(before) {
		t.Fatal("renewal wrote to PF", err)
	}
	fail = true
	current := table.entries[a]
	if err := table.refresh([]netip.Addr{a}, before); err == nil || len(table.entries) != 2 || table.entries[a] != current || table.pruneAt != before {
		t.Fatal("failed replacement changed active entries")
	}
	fail = false
	if err := table.refresh(nil, before); err != nil || len(table.entries) != 1 || table.entries[a] != current || table.pruneAt != current {
		t.Fatal("did not prune exactly one expired edge")
	}
	if err := table.refresh(nil, current); err != nil || len(table.entries) != 0 || !table.pruneAt.IsZero() {
		t.Fatal("stale expiration")
	}
}
