package core

import (
	"slices"
	"strings"
	"testing"
)

func TestVariantsRespectScopesAndSiteExclusions(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range All {
		if !strings.HasPrefix(p.ID, "general") {
			continue
		}
		args, _ := Arguments(Defaults(), Plan{Main: p.ID}, "/test")
		seen[strings.Join(args, "\n")] = true
	}
	for _, v := range variants {
		args, err := Arguments(Defaults(), Plan{Main: v.id}, "/test")
		key := strings.Join(args, "\n")
		if err != nil || seen[key] {
			t.Fatal("duplicate profile or invalid", v.id, err)
		}
		seen[key] = true
		r := profiles[v.id]
		for _, name := range []string{"Domain Quic", "Discord Voice", "Domain TLS", "IP Quic", "IP TLS", "Youtube"} {
			if !slices.Equal(r.group(name), profiles[v.base].group(name)) {
				t.Fatal(v.id, "unexpected replacement", name)
			}
		}
		if v.discord {
			g := r.group("Discord HTTPS")
			if !slices.Contains(g, "--import=h") || !slices.Contains(g, discordGroup) || !slices.Contains(g, "--filter-tcp=443") || slices.Index(args, "--name=Discord HTTPS") >= slices.Index(args, "--name=Domain TLS") || supportsVideo(v.id) {
				t.Fatal(v.id, "discord boundary")
			}
			if !slices.Equal(r.group("Discord Media"), profiles[v.donor].group("Discord Media")) {
				t.Fatal(v.id, "media mismatch")
			}
			if (Plan{Main: v.id}).Youtube() != v.base {
				t.Fatal("lost base video profile")
			}
		} else {
			g := r.group("Googlevideo")
			if !slices.Contains(g, "--hostlist-domains=googlevideo.com") || !slices.Contains(g, "--hostlist-exclude={lists}/list-exclude-user.txt") || slices.Index(args, "--name=Googlevideo") >= slices.Index(args, "--name=Youtube") || !supportsVideo(v.id) {
				t.Fatal(v.id, "stream boundary")
			}
			if !slices.Equal(g[4:], profiles[v.donor].group("Youtube")[4:]) {
				t.Fatal(v.id, "CDN strategy mismatch")
			}
		}
	}
}

func TestScopedFailuresPrioritizeTargetedProfiles(t *testing.T) {
	for _, test := range []struct {
		id      string
		current Plan
		want    string
	}{
		{"video", Plan{Main: "general"}, "stream-9"},
		{"media", Plan{Main: "general"}, "chat-1"},
		{"gateway", Plan{Main: "general"}, "chat-1"},
	} {
		r := Report{Checks: []Check{{ID: "control", OK: true}, {ID: test.id, Issue: "timeout"}}}
		got := Defaults().Candidates(test.current, r, false)
		if len(got) != 6 || (got[0].Main != test.want && got[0].Video != test.want) {
			t.Fatal(test.id, got)
		}
	}
	if (ProbeOptions{Exclude: []string{"bad/path"}}).Valid() {
		t.Fatal("invalid exclude set accepted")
	}
}

func TestSearchDoesNotRepeatEquivalentEngineArgs(t *testing.T) {
	for combination := 0; combination < 4; combination++ {
		cfg := Defaults()
		cfg.IPSet, cfg.Voice = combination&1 != 0, combination&2 != 0
		for _, current := range []Plan{{Main: "general"}, {Main: "stream-6", Video: "general-alt7"}, {Main: "chat-3"}, {Main: "general-alt5"}} {
			for _, failed := range []string{"video", "discord", "media"} {
				report := Report{Checks: []Check{{ID: "control", OK: true}, {ID: failed, Issue: "timeout"}}}
				seen := map[string]Plan{}
				for _, p := range append([]Plan{current}, cfg.Candidates(current, report, true)...) {
					args, err := Arguments(cfg, p, "/test")
					if err != nil {
						t.Fatal(p, err)
					}
					key := strings.Join(args, "\x00")
					if old, ok := seen[key]; ok {
						t.Fatalf("%v and %v both run the same rules", old, p)
					}
					seen[key] = p
				}
			}
		}
	}
}

func TestGooglevideoQUICUsesOnlyReviewedMediaActions(t *testing.T) {
	sources := map[string]string{
		"general": "general-alt14", "general-alt14": "general-alt14",
		"stream-9": "general-alt14", "stream-10": "general-alt5",
		"stream-11": "general-alt9", "stream-12": "general-alt11",
	}
	for _, main := range All {
		for _, video := range append([]Profile{{}}, All...) {
			p := Plan{Main: main.ID, Video: video.ID}
			if !p.Valid() {
				continue
			}
			cfg := Defaults()
			cfg.IPSet, cfg.DisableDirect, cfg.DisableYouTubeDNS = true, true, true
			args, err := Arguments(cfg, p, "/test")
			if err != nil {
				t.Fatal(p, err)
			}
			start := slices.Index(args, "--name=Googlevideo QUIC")
			source, enabled := sources[p.Normal().Youtube()]
			if !enabled {
				if start >= 0 {
					t.Fatal("leaked UDP override", p)
				}
				continue
			}
			end := slices.Index(args, "--name=Domain Quic")
			if start < 0 || start >= end || args[end-1] != "--new" {
				t.Fatal("missing or misplaced overlay", p)
			}
			want := []string{"--name=Googlevideo QUIC", "--filter-l3=ipv4", "--filter-udp=443",
				"--hostlist-domains=googlevideo.com", "--import=h"}
			if main.ID == "general-exp" {
				want = append(want, "--import=i")
			}
			want = append(want, "--payload=quic_initial")
			donor := profiles[source].group("Domain Quic")
			from := slices.Index(donor, "--payload=quic_initial")
			if from < 0 || from == len(donor)-1 {
				t.Fatal("no actions", source)
			}
			for _, action := range donor[from+1:] {
				if !strings.HasPrefix(action, "--lua-desync=") || strings.Contains(action, "zero4") {
					t.Fatal("unexpected action", source)
				}
				want = append(want, action)
			}
			if !slices.Equal(args[start:end-1], want) || slices.Contains(args[end:], want[0]) {
				t.Fatal("incorrect media strategy", p)
			}
			tpl := slices.Index(args, "--template=h")
			if tpl < 0 || tpl >= start || !slices.Contains(args[tpl:start], "--hostlist-exclude=/test/lists/list-exclude-user.txt") ||
				!slices.Contains(args[tpl:start], "--hostlist-exclude=/test/lists/list-exclude.txt") || !slices.Contains(args[tpl:end], "--import=i") {
				t.Fatal("missing exclusion template", p)
			}
			for i, arg := range profiles[p.Main].group("Domain Quic") {
				if args[end+i] != strings.ReplaceAll(arg, "{lists}", "/test/lists") {
					t.Fatal("unrelated domains changed", p)
				}
			}
		}
	}
}

func TestStreamPreviewCyclesAllVariantsOnce(t *testing.T) {
	original := Plan{Main: "general", Video: "general-alt14"}
	current := original
	for _, id := range []string{"stream-9", "stream-10", "stream-11", "stream-12",
		"stream-1", "stream-2", "stream-3", "stream-4", "stream-5", "stream-6", "stream-7", "stream-8", "stream-9"} {
		current = NextStream(current, original)
		if current.Main != original.Main || current.Youtube() != id {
			t.Fatalf("want %s, got %v", id, current)
		}
	}
}

func TestMediaSelectionOptOut(t *testing.T) {
	active := []Plan{{Main: "general"}, {Main: "general", Video: "general-alt14"}, {Main: "general-alt5", Video: "stream-12"}, {Main: "stream-11"}, {Main: "chat-1"}}
	for _, p := range active {
		if !Defaults().UsesMediaSelection(p) {
			t.Fatal("missing media selector", p)
		}
		for _, cfg := range []Config{{SystemDNSOnly: true}, {DisableYouTubeDNS: true}, {Include: []string{"googlevideo.com"}}, {Exclude: []string{"googlevideo.com"}}} {
			if cfg.UsesMediaSelection(p) {
				t.Fatal("enabled despite opt out", p)
			}
		}
	}
	for _, p := range []Plan{{Main: "general", Video: "stream-1"}, {Main: "general-alt5"}, {Main: "stream-11", Video: "general-alt7"}} {
		if Defaults().UsesMediaSelection(p) {
			t.Fatal("legacy profile changed", p)
		}
	}
}
