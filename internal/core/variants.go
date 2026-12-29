package core

import (
	"fmt"
	"slices"
	"strings"
)

// These are combinations of reviewed Flowseal groups, not executable recipes
// supplied by the UI. A narrow group precedes the original catch-all group.
// The base owns general QUIC, voice and IP rules, templates and Lua environment.
type variant struct {
	id, name, base, donor string
	discord               bool
}

var variants = []variant{
	{"stream-1", "Поток 1", "general", "general-alt12", false},
	{"stream-2", "Поток 2", "general", "general-alt7", false},
	{"stream-3", "Поток 3", "general-alt14", "general", false},
	{"stream-4", "Поток 4", "general-alt12", "general-alt2", false},
	{"stream-5", "Поток 5", "general-alt2", "general-alt3", false},
	{"stream-6", "Поток 6", "general-simple-fake", "general-alt", false},
	{"stream-7", "Поток 7", "general-alt7", "general-alt10", false},
	{"stream-8", "Поток 8", "general-alt", "general-fake-tls-auto-alt2", false},
	{"stream-9", "Поток 9", "general-alt14", "general-alt7", false},
	{"stream-10", "Поток 10", "general-alt14", "general-alt10", false},
	{"stream-11", "Поток 11", "general-alt14", "general-alt12", false},
	{"stream-12", "Поток 12", "general-alt14", "general-alt", false},
	{"chat-1", "Discord 1", "general", "general-alt14", true},
	{"chat-2", "Discord 2", "general", "general-alt3", true},
	{"chat-3", "Discord 3", "general-alt12", "general-alt2", true},
	{"chat-4", "Discord 4", "general-alt14", "general-simple-fake", true},
}

// Only borrow the reviewed datagram actions, never the donor's full host list.
// General covers a fresh install and ALT14 also covers saved YouTube overrides.
// Older stream variants deliberately keep the main profile's UDP behaviour.
func mediaQUICSource(id string) string {
	switch id {
	case "general", "general-alt14", "stream-9":
		return "general-alt14"
	case "stream-10":
		return "general-alt5"
	case "stream-11":
		return "general-alt9"
	case "stream-12":
		return "general-alt11"
	}
	return ""
}

// UsesMediaSelection is gated by the existing YouTube connection checks.
// With system DNS only or a legacy UDP profile the engine runs without it.
func (c Config) UsesMediaSelection(p Plan) bool {
	return !c.SystemDNSOnly && !c.DisableYouTubeDNS && mediaQUICSource(p.Normal().Youtube()) != "" &&
		!Matches("googlevideo.com", c.Include) && !Matches("googlevideo.com", c.Exclude)
}

func mediaQUIC(source string, main []string) []string {
	g := []string{"--name=Googlevideo QUIC", "--filter-l3=ipv4", "--filter-udp=443",
		"--hostlist-domains=googlevideo.com"}
	// EXP imports host and IP exclusions separately. The other recipes
	// inherit both through h. Keep the main recipe's imports intact.
	for _, arg := range main {
		if strings.HasPrefix(arg, "--import=") {
			g = append(g, arg)
		}
	}
	g = append(g, "--payload=quic_initial")
	for _, arg := range profiles[source].group("Domain Quic") {
		if strings.HasPrefix(arg, "--lua-desync=") {
			g = append(g, arg)
		}
	}
	return g
}

// All six names also appear in list-general.txt. Never widen the domain list
// when changing the treatment of Discord's HTTPS traffic.
const discordGroup = "--hostlist-domains=discord.com,discord.gg,discordapp.com,discordapp.net,discord.media,discordcdn.com"

func (r recipe) group(name string) []string {
	for _, g := range r.Groups {
		if g[0] == "--name="+name {
			return g
		}
	}
	panic("missing profile group: " + name)
}

func (v variant) compose() (recipe, Profile) {
	base, donor := profiles[v.base], profiles[v.donor]
	out := recipe{Head: slices.Clone(base.Head)}
	info := Profile{ID: v.id, Name: v.name, Video: !v.discord}
	var insertBefore, groupName string
	var narrowed []string
	if v.discord {
		insertBefore, groupName = "--name=Domain TLS", "--name=Discord HTTPS"
		// Inherit the base template so both built-in and personal exclusions
		// still apply. Keep plain HTTP on the base rule.
		for _, arg := range donor.group("Domain TLS") {
			switch arg {
			case "--name=Domain TLS":
				arg = groupName
			case "--filter-tcp=80,443":
				arg = "--filter-tcp=443"
			case "--hostlist={lists}/list-general.txt":
				arg = discordGroup
			case "--hostlist={lists}/list-general-user.txt":
				continue
			}
			narrowed = append(narrowed, arg)
		}
		info.Hint = fmt.Sprintf("Для сайтов действует %s, для Discord и его файлов — %s.", Title(v.base), Title(v.donor))
	} else {
		insertBefore, groupName = "--name=Youtube", "--name=Googlevideo"
		narrowed = slices.Clone(donor.group("Youtube"))
		narrowed[0] = groupName
		i := slices.Index(narrowed, "--hostlist={lists}/list-google.txt")
		if i < 0 {
			panic("expected a video host list")
		}
		narrowed[i] = "--hostlist-domains=googlevideo.com"
		info.Hint = fmt.Sprintf("Для страниц YouTube действует %s, для видеопотока — %s.", Title(v.base), Title(v.donor))
		if source := mediaQUICSource(v.id); source != "" {
			info.Hint = fmt.Sprintf("Для страниц YouTube действует %s, для видеопотока — %s по TCP и %s по HTTP/3.", Title(v.base), Title(v.donor), Title(source))
		}
	}
	// A borrowed group must use only the shared Lua libraries.
	if strings.Contains(strings.Join(narrowed, " "), "zero4") {
		panic("group requires a private blob: " + v.id)
	}
	inserted := false
	for _, g := range base.Groups {
		if g[0] == groupName {
			panic("conflicting group: " + v.id)
		}
		if g[0] == insertBefore {
			out.Groups = append(out.Groups, narrowed)
			inserted = true
		}
		if v.discord && g[0] == "--name=Discord Media" {
			g = donor.group("Discord Media")
		}
		out.Groups = append(out.Groups, g)
	}
	if !inserted {
		panic("missing insertion point: " + v.id)
	}
	return out, info
}

// The separate YouTube menu omits variants whose video behaviour is already
// present under their base name. A search can preserve that base independently.
func videoBase(id string) string {
	for _, v := range variants {
		if v.discord && v.id == id {
			return v.base
		}
	}
	return id
}

func supportsVideo(id string) bool {
	return videoBase(id) == id && slices.ContainsFunc(profiles[id].Groups, isVideo)
}

// NextStream changes only the independent YouTube selection. The original
// choice remains available through Cancel, even after several trials.
func NextStream(current, original Plan) Plan {
	var streams, legacy []string
	for _, v := range variants {
		if v.discord {
			continue
		}
		if mediaQUICSource(v.id) != "" {
			streams = append(streams, v.id)
		} else {
			legacy = append(legacy, v.id)
		}
	}
	streams = append(streams, legacy...)
	start := slices.Index(streams, current.Youtube()) + 1
	for i := range streams {
		p := Plan{Main: original.Main, Video: streams[(start+i)%len(streams)]}.Normal()
		if p.Valid() && p != original.Normal() && p != current.Normal() {
			return p
		}
	}
	return original.Normal()
}
