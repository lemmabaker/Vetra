package core

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestDomainsAreOnlyData(t *testing.T) {
	got, err := Domains([]string{" EXAMPLE.org.  ", "example.ORG", "xn--e1afmkfd.xn--p1ai", "a.b.co"})
	if err != nil || !slices.Equal(got, []string{"example.org", "xn--e1afmkfd.xn--p1ai", "a.b.co"}) {
		t.Fatal(got, err)
	}
	for _, bad := range []string{"", "localhost", "*.example.com", "foo:443", "example.com/", "foo._x.com", "a..com", "foo.a", "127.0.0.1", "1.2.3.4", "::1", "<b>.co", "a.b.co\n--new", "--debug=x.org", "https://example.com", "пример.рф", "a-.com", "-x.org", strings.Repeat("x", 64) + ".co", strings.Repeat("test.", 51) + "com", "a.123", "a.b4"} {
		if _, err := Domains([]string{bad}); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	tooMany := make([]string, 181)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("d%d.test", i)
	}
	if _, err := Domains(tooMany); err == nil {
		t.Fatal("unlimited domains")
	}
	if _, err := Domains(tooMany[:180]); err != nil {
		t.Fatal(err)
	}
	c := Defaults()
	c.Include = []string{"www.example.org"}
	c.Exclude = []string{"EXAMPLE.ORG"}
	if _, err := c.Validate(); err == nil {
		t.Fatal("parent exclusion must win")
	}
	c.Include = []string{"differentexample.org"}
	if _, err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.Include, c.Exclude = []string{"example.org"}, []string{"private.example.org"}
	if _, err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}
func TestClosedCatalog(t *testing.T) {
	if len(All) != 40 {
		t.Fatal("expected 40 profiles", len(All))
	}
	c := Defaults()
	c.Include = []string{"private.example"}
	root := "/Library/Application Support/test"
	seen := map[string]bool{}
	for _, p := range All {
		if seen[p.ID] || p.Name == "—" {
			t.Fatal(p)
		}
		seen[p.ID] = true
		for _, video := range append(slices.Clone(All), Profile{}) {
			plan := Plan{p.ID, video.ID}
			_, err := Arguments(c, plan, root)
			expected := video.ID == "" || video.Video || video.ID == p.ID
			if expected != (err == nil) {
				t.Fatalf("plan %+v %v", plan, err)
			}
			if !expected {
				continue
			}
			for _, ip := range []bool{false, true} {
				c.IPSet = ip
				c.Voice = !ip
				args, err := Arguments(c, plan, root)
				if err != nil {
					t.Fatal(err)
				}
				joined := strings.Join(args, "\n")
				for _, forbidden := range []string{"--wf-", "{lists}", "{root}", "--pidfile", "--user=", "--intercept", "--daemon", "--name=GameFilter", "private.example"} {
					if strings.Contains(joined, forbidden) {
						t.Fatalf("%v contains %s", plan, forbidden)
					}
				}
				for _, wanted := range []string{"--name=Domain TLS", "--name=Domain Quic", "--hostlist=" + root + "/lists/list-google.txt", "--hostlist-exclude=" + root + "/lists/list-exclude-user.txt"} {
					if !slices.Contains(args, wanted) {
						t.Fatalf("%v missing %s", plan, wanted)
					}
				}
				if slices.Contains(args, "--name=IP TLS") != (ip && p.ID != "general-alt5") || slices.Contains(args, "--name=IP Quic") != ip || slices.Contains(args, "--name=Discord Voice") != c.Voice {
					t.Fatalf("switch mismatch %v", plan)
				}
				for _, arg := range args {
					if !strings.HasPrefix(arg, "--") || strings.ContainsAny(arg, "\r\n\x00") {
						t.Fatal("invalid flag", arg)
					}
				}
			}
		}
	}
	for _, p := range []Plan{{}, {"general", "x"}, {"$(uname -a)", ""}, {"general", "general-alt5"}, {"--new", "general"}} {
		if p.Valid() {
			t.Errorf("accepted %v", p)
		}
		if _, err := Arguments(c, p, root); err == nil {
			t.Errorf("accepted %v", p)
		}
	}
}
func checkSet(ids ...string) Report {
	var r Report
	for _, id := range []string{"control", "youtube", "image", "video", "discord", "media"} {
		r.Checks = append(r.Checks, Check{ID: id, OK: slices.Contains(ids, id), MS: 123})
	}
	return r
}
func TestRankConservative(t *testing.T) {
	b := checkSet("control", "youtube", "media")
	up := checkSet("control", "youtube", "media", "image")
	other := checkSet("control", "youtube", "media", "discord")
	faster := checkSet("control", "youtube", "media")
	for i := range faster.Checks {
		faster.Checks[i].MS = 1
	}
	loss := checkSet("control", "youtube", "discord", "video", "image")
	down := checkSet("youtube", "discord", "video", "image", "media")
	if !up.Improves(b) || !other.Improves(b) || loss.Improves(b) || faster.Improves(b) || down.Improves(b) || up.Improves(down) || b.Improves(b) {
		t.Fatal("not a strict improvement")
	}
	if up.Confirms(other) || !up.Confirms(up) || down.Confirms(up) {
		t.Fatal("confirmation must cover the same services")
	}
	if (Report{Checks: up.Checks[:3]}).Improves(b) {
		t.Fatal("partial report")
	}
	up.Plan = Plan{Main: "general-alt"}
	if up.Confirms(b) {
		t.Fatal("different plans")
	}
	if down.Healthy() || up.Healthy() || !checkSet("control", "youtube", "media", "image", "video", "discord").Healthy() {
		t.Fatal("wrong health")
	}
}
func TestCooldownBatches(t *testing.T) {
	p := Plan{Main: "general"}
	for _, r := range []Report{
		checkSet("control", "discord", "media"),
		checkSet("control", "youtube", "image", "video"),
		checkSet("control"),
	} {
		all := Defaults().Candidates(p, r, true)
		a := Defaults().Candidates(p, r, false)
		if len(a) != 6 || len(all) < 23 {
			t.Fatal(len(a), len(all))
		}
		var got []Plan
		for i, offset := 0, 0; i < 20; i++ {
			batch, next := Defaults().NextBatch(p, r, offset)
			if len(batch) > 6 {
				t.Fatal("batch size")
			}
			if i == 0 && !slices.Equal(a, batch) {
				t.Fatal("priority mismatch")
			}
			got = append(got, batch...)
			offset = next
			if next == 0 {
				break
			}
		}
		if !slices.Equal(all, got) {
			t.Fatal("batches do not cover all strategies")
		}
		for i, plan := range got {
			if slices.Contains(got[:i], plan) || !plan.Valid() || plan == p {
				t.Fatal("invalid candidate", plan)
			}
		}
	}
	yt := Defaults().Candidates(p, checkSet("control", "discord", "media"), false)
	discord := Defaults().Candidates(p, checkSet("control", "youtube", "image", "video"), false)
	for _, a := range yt {
		if a.Main != p.Main || a.Video == "" {
			t.Fatal("unrelated main change", a)
		}
	}
	for _, a := range discord {
		if a.Youtube() != p.Youtube() {
			t.Fatal("unrelated video change", a)
		}
	}
}
func TestFailurePatterns(t *testing.T) {
	r := checkSet("control", "youtube", "discord", "video", "media")
	if !r.RepeatFailure(r) {
		t.Fatal("missed repeated thumbnail failure")
	}
	if r.RepeatFailure(checkSet("control", "image", "discord", "video", "media")) {
		t.Fatal("unrelated failures")
	}
	for _, e := range []string{"dns", "certificate", "cancelled", "url", "http"} {
		r.Checks[2].Issue = e
		r.Checks[2].Code = 429
		if r.RepeatFailure(r) {
			t.Fatal("bad trigger for", e)
		}
	}
	r = checkSet("control")
	for i := range r.Checks {
		if i != 0 {
			r.Checks[i].Ignored = true
		}
	}
	if r.Healthy() || r.RepeatFailure(r) || len(Defaults().Candidates(Plan{Main: "general"}, r, true)) > 0 {
		t.Fatal("empty targets must have no effect")
	}
}
func TestEventBound(t *testing.T) {
	s := EmptyState()
	for i := 0; i < 85; i++ {
		s.Add(fmt.Sprint(i))
	}
	if len(s.Events) != 60 || s.Events[0].Message != "84" || s.Events[59].Message != "25" {
		t.Fatal("log must keep the last 60")
	}
}

func TestOptInProbes(t *testing.T) {
	c := Defaults()
	if len(c.Probes().Watch) != 0 {
		t.Fatal("must opt in")
	}
	c.Include = []string{"example.org", "a.example.net", "b.example.net", "c.example.net", "home.lan"}
	for _, bad := range [][]string{{"unlisted.example.com"}, {"home.lan"}, {"example.org", "a.example.net", "b.example.net", "c.example.net"}} {
		c.Watch = bad
		if _, err := c.Validate(); err == nil {
			t.Error("allowed opt-in", bad)
		}
	}
	c.Watch = []string{"Example.ORG.", "a.example.net"}
	updated, err := c.Validate()
	if err != nil || !updated.Probes().Valid() || len(updated.Watch) != 2 || updated.Watch[0] != "example.org" {
		t.Fatal(updated, err)
	}
	c.Exclude = []string{"example.org"}
	if c.Probes().Valid() {
		t.Fatal("watched an excluded domain")
	}
}

func TestIndependentDeliveryCannotDisplaceWorkingProfiles(t *testing.T) {
	for _, id := range []string{"twitch", "roblox", "places"} {
		good := Report{Plan: Plan{Main: "general"}, Checks: []Check{{ID: "control", OK: true}, {ID: "discord", OK: true}, {ID: id, OK: true}}}
		bad := Report{Plan: good.Plan, Checks: []Check{{ID: "control", OK: true}, {ID: "discord", OK: true}, {ID: id, Issue: "timeout"}}}
		if bad.HasRetryableFailure() || bad.RepeatFailure(bad) || !bad.Healthy() || !bad.DeliveryFault() || good.DeliveryFault() || good.Improves(bad) || len(Defaults().Candidates(good.Plan, bad, true)) != 0 {
			t.Fatal("independent probe changed rank", id)
		}
		good.Checks[1].OK = false
		if !bad.Improves(good) {
			t.Fatal("unrelated delivery result blocked repair", id)
		}
	}
}

func TestDirectProfileScopeAndOptOut(t *testing.T) {
	for _, p := range All {
		c := Defaults()
		c.Include = []string{"www.twitch.tv"}
		args, err := Arguments(c, Plan{Main: p.ID}, "/test root")
		if err != nil {
			t.Fatal(err)
		}
		position := slices.Index(args, "--name=Vetra Direct")
		if position < 0 || position >= slices.Index(args, "--name=Domain Quic") || position >= slices.Index(args, "--name=Domain TLS") {
			t.Fatal("direct group too late", p.ID)
		}
		group := args[position:]
		group = group[:slices.Index(group, "--new")]
		for _, value := range []string{"--filter-tcp=443", "--filter-udp=443", "--filter-l3=ipv4", "--hostlist-domains=" + directNames(Defaults()), "--hostlist-exclude=/test root/lists/list-general-user.txt", "--lua-desync=vetra_direct", "--payload=tls_client_hello,quic_initial"} {
			if !slices.Contains(group, value) {
				t.Fatal(p.ID, value)
			}
		}
		if strings.Contains(strings.Join(args, " "), c.Include[0]) || !slices.Contains(args, "--lua-init=@/test root/lua/vetra-direct.lua") {
			t.Fatal("invalid routing options")
		}
		c.DisableDirect = true
		args, err = Arguments(c, Plan{Main: p.ID}, "/test root")
		if err != nil {
			t.Fatal(err)
		}
		raw := strings.Join(args, " ")
		for _, value := range []string{"Vetra Direct", "vetra_direct", "vetra-direct.lua", BrowserEndpoint} {
			if strings.Contains(raw, value) {
				t.Fatal("active after opt-out", value)
			}
		}
	}
}

func TestBackgroundKickPreference(t *testing.T) {
	c := Defaults()
	if !c.KickAllowed() {
		t.Fatal("default preference")
	}
	c.DisableKick = true
	if c.KickAllowed() || c.Equal(Defaults()) {
		t.Fatal("explicit opt-out")
	}
	c = Defaults()
	c.SystemDNSOnly = true
	valid, err := c.Validate()
	if err != nil || !valid.DisableKick || valid.KickAllowed() {
		t.Fatal("system-only DNS must revoke external routing")
	}
	valid.SystemDNSOnly = false
	if valid.KickAllowed() {
		t.Fatal("implicitly restored")
	}
	for _, rule := range []Config{{DisableDirect: true}, {Include: []string{"kick.com"}}, {Exclude: []string{"web.kick.com"}}, {Include: []string{"web.kick.com"}}, {Exclude: []string{"kick.com"}}} {
		if rule.KickAllowed() {
			t.Fatal("ignored domain policy")
		}
	}
	c = Defaults()
	c.Exclude = []string{"assets.kick.com"}
	if !c.KickAllowed() {
		t.Fatal("unrelated names")
	}
}

func TestCanonicalNamesAndSuffixBoundaries(t *testing.T) {
	for _, raw := range []string{"a.example", "a.example.", "EXAMPLE.COM", " example.com", "a.example..", "127.0.0.1", "::1", "xn--abcd.xn--p1ai", "a..example", "a.xn--x-", "a.b.c", strings.Repeat("x", 63) + ".example"} {
		names, err := Domains([]string{raw})
		if ValidDomain(raw) != (err == nil && len(names) == 1 && names[0] == raw) {
			t.Errorf("canonical domain differs from list validation for %q", raw)
		}
	}
	suffixes := []string{"kick.com", "web.kick.com", strings.Repeat("x", 63) + ".example"}
	for _, rule := range suffixes {
		rules := []string{rule}
		for _, host := range []string{"", rule, "a." + rule, "deep.a." + rule, "not" + rule, rule + ".other", rule + "."} {
			want := host == rule || strings.HasSuffix(host, "."+rule)
			if Matches(host, rules) != want {
				t.Fatalf("host %q, rule %q", host, rule)
			}
		}
	}
	if a := testing.AllocsPerRun(100, func() { _ = Matches("no.match.test", suffixes) }); a != 0 {
		t.Errorf("allocated %v times while matching rules", a)
	}
}
