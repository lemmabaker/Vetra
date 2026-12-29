package core

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

//go:embed profiles.json
var catalog []byte

type recipe struct {
	Head   []string
	Groups [][]string
}
type Profile struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Video bool   `json:"video"`
	Hint  string `json:"hint,omitempty"`
}

var profiles map[string]recipe
var All []Profile

func init() {
	if err := json.Unmarshal(catalog, &profiles); err != nil {
		panic(err)
	}
	keys := []string{"general", "general-alt"}
	for i := 2; i <= 14; i++ {
		keys = append(keys, fmt.Sprint("general-alt", i))
	}
	keys = append(keys, "general-simple-fake", "general-simple-fake-alt", "general-simple-fake-alt2",
		"general-fake-tls-auto", "general-fake-tls-auto-alt", "general-fake-tls-auto-alt2",
		"general-fake-tls-auto-alt3", "general-fake-tls-auto-alt4", "general-exp")
	for _, id := range keys {
		if _, ok := profiles[id]; !ok {
			panic("missing profile: " + id)
		}
		info := Profile{ID: id, Name: Title(id), Video: supportsVideo(id)}
		if source := mediaQUICSource(id); source != "" {
			info.Hint = fmt.Sprintf("Для видео YouTube по HTTP/3 действует отдельное правило %s.", Title(source))
		}
		All = append(All, info)
		if id == "general" {
			for _, v := range variants {
				if _, exists := profiles[v.id]; exists {
					panic("duplicate profile: " + v.id)
				}
				r, info := v.compose()
				profiles[v.id] = r
				All = append(All, info)
			}
		}
	}
	if len(All) != len(profiles) {
		panic("catalog mismatch")
	}
}
func Title(key string) string {
	for _, v := range variants {
		if v.id == key {
			return v.name
		}
	}
	if key == "general" {
		return "General"
	}
	if _, ok := profiles[key]; !ok {
		return "—"
	}
	v := strings.ToUpper(strings.ReplaceAll(strings.TrimPrefix(key, "general-"), "-", " "))
	for _, pair := range [][2]string{{"SIMPLE", "Simple"}, {"FAKE", "Fake"}, {"AUTO", "Auto"}} {
		v = strings.ReplaceAll(v, pair[0], pair[1])
	}
	return v
}
func isVideo(group []string) bool {
	return group[0] == "--name=Youtube" || group[0] == "--name=Googlevideo"
}

// DeliveryDomains is the complete list of suffixes shared by the optional
// system resolver and the engine's read-only connection notifications.
func DeliveryDomains() []string {
	return []string{"roblox.com", "rbxcdn.com", "twitch.tv", "ttvnw.net", "jtvnw.net", "twitchcdn.net", "live-video.net", "kick.com"}
}

// These exact distributions appeared in Twitch's public archive metadata
// (animatedPreviewURL / seekPreviewsURL) and were verified over TLS. Keep
// other CloudFront customers on their own profiles. Never pin an edge IP.
const RecordingEdge = "vod-secure.twitch.tv"

func RecordingHosts() []string {
	return []string{
		"dgeft87wbj63p.cloudfront.net",
		"d2vi6trrdongqn.cloudfront.net",
		"d2nvs31859zcd8.cloudfront.net",
		"d1m7jfoe9zdc1j.cloudfront.net",
		"d3fi1amfgojobc.cloudfront.net",
		"d3stzm2eumvgb4.cloudfront.net",
		"d3vd9lfkzbru3h.cloudfront.net",
	}
}

func (c Config) Recordings() []string {
	if c.DisableDirect || Matches(RecordingEdge, c.Include) || Matches(RecordingEdge, c.Exclude) {
		return nil
	}
	return slices.DeleteFunc(RecordingHosts(), func(host string) bool {
		return Matches(host, c.Include) || Matches(host, c.Exclude)
	})
}
func directNames(c Config) string {
	names := append(DeliveryDomains(), "^"+BrowserEndpoint)
	for _, host := range c.Recordings() {
		names = append(names, "^"+host)
	}
	return strings.Join(names, ",")
}

// The browser's encrypted DNS uses persistent connections, which can stall
// just like the media transfer. This is an exact endpoint match only. It
// never becomes a system resolver and Vetra never sends queries to it.
const BrowserEndpoint = "chrome.cloudflare-dns.com"

// Arguments returns a closed argv vector, never a command string. User domains are
// only written to data files. Variant groups keep different zero4 blobs separate.
func Arguments(c Config, p Plan, base string) ([]string, error) {
	p = p.Normal()
	if !p.Valid() {
		return nil, errors.New("unknown profile")
	}
	r := profiles[p.Main]
	args := slices.Clone(r.Head)
	var groups [][]string
	var movie [][]string
	if !c.DisableDirect {
		// Put this before all modifying profiles. An explicit Include still
		// belongs to the normal profiles. User data is never part of argv.
		args = append(args, "--lua-init=@{root}/lua/vetra-direct.lua")
		groups = append(groups, []string{
			"--name=Vetra Direct", "--filter-l3=ipv4", "--filter-tcp=443", "--filter-udp=443",
			"--hostlist-domains=" + directNames(c),
			"--hostlist-exclude={lists}/list-general-user.txt",
			"--payload=tls_client_hello,quic_initial", "--lua-desync=vetra_direct",
		})
	}
	if p.Video != "" {
		v := profiles[p.Video]
		for _, h := range v.Head {
			if strings.HasPrefix(h, "--blob=zero4:") {
				args = append(args, strings.Replace(h, "zero4:", "vetraVideo4:", 1))
			}
		}
		for _, group := range v.Groups {
			if !isVideo(group) {
				continue
			}
			g := slices.Clone(group)
			for i, arg := range g {
				g[i] = strings.ReplaceAll(arg, "blob=zero4:", "blob=vetraVideo4:")
			}
			movie = append(movie, g)
		}
		if len(movie) == 0 {
			return nil, errors.New("no separate video group")
		}
	}
	for _, g := range r.Groups {
		if !c.IPSet && (g[0] == "--name=IP Quic" || g[0] == "--name=IP TLS") {
			continue
		}
		if !c.Voice && g[0] == "--name=Discord Voice" {
			continue
		}
		if p.Video != "" && isVideo(g) {
			continue
		}
		if g[0] == "--name=Domain Quic" {
			// QUIC is selected by the effective video plan, even when the
			// main profile has a different rule for other UDP/443 traffic.
			if source := mediaQUICSource(p.Youtube()); source != "" {
				groups = append(groups, mediaQUIC(source, g))
			}
		}
		if g[0] == "--name=Domain TLS" {
			groups = append(groups, movie...)
			movie = nil
		}
		groups = append(groups, g)
	}
	if len(movie) != 0 {
		return nil, errors.New("missing insertion point")
	}
	for i, group := range groups {
		if i > 0 {
			args = append(args, "--new")
		}
		args = append(args, group...)
	}
	for i, a := range args {
		args[i] = strings.ReplaceAll(strings.ReplaceAll(a, "{root}", base), "{lists}", base+"/lists")
	}
	return args, nil
}
