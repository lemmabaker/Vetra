// Package core holds the unprivileged protocol and decisions, without OS side effects.
package core

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	Version         = "1.12.0"
	EngineVersion   = "1.0.9"
	FlowsealVersion = "2.0.0"
	BundleID        = "org.vetra.community"
	Label           = BundleID + ".service"
	Runtime         = "/Library/Application Support/" + BundleID
	Socket          = Runtime + "/control.sock"
	Service         = "/Library/PrivilegedHelperTools/" + Label
	Plist           = "/Library/LaunchDaemons/" + Label + ".plist"
	MaxRequest      = 131072
	BuiltinChecks   = 10
	TwitchPlaylist  = "usher.ttvnw.net"
	TwitchAPI       = "gql.twitch.tv"
)

type Plan struct {
	Main  string `json:"main"`
	Video string `json:"video"` // Empty means follow Main.
}

func (p Plan) Normal() Plan {
	if p.Main == p.Video || videoBase(p.Main) == p.Video {
		p.Video = ""
	}
	return p
}
func (p Plan) Youtube() string {
	if p.Video != "" {
		return p.Video
	}
	return videoBase(p.Main)
}
func (p Plan) Valid() bool {
	_, ok := profiles[p.Main]
	return ok && (p.Video == "" || p.Video == p.Main || supportsVideo(p.Video))
}
func (p Plan) Title() string {
	title := Title(p.Main)
	if p.Normal().Video != "" {
		title += " + " + Title(p.Video)
	}
	return title
}

type Config struct {
	Auto  bool `json:"auto"`
	Plan  Plan `json:"plan"`
	IPSet bool `json:"ipset"`
	Voice bool `json:"voice"`
	// Negative fields preserve the new defaults in preferences written before 1.3.
	SystemDNSOnly      bool     `json:"systemDNSOnly"`
	DisableKick        bool     `json:"disableKick,omitempty"`
	DisableDirect      bool     `json:"disableDirect"`
	DisableYouTubeDNS  bool     `json:"disableYouTubeDNS"`
	DisablePreviewDNS  bool     `json:"disablePreviewDNS"`
	ExternalPreviewDNS bool     `json:"externalPreviewDNS"`
	DisableHealth      bool     `json:"disableHealth"`
	TwitchHD           bool     `json:"twitchHD"`
	Twitch2K           bool     `json:"twitch2K"`
	Include            []string `json:"include"`
	Exclude            []string `json:"exclude"`
	Watch              []string `json:"watch"`
}

// This preference is effective only in a local build with the optional
// Kick module. User lists and system-only DNS always take precedence.
func (c Config) KickAllowed() bool {
	if c.DisableKick || c.SystemDNSOnly || c.DisableDirect {
		return false
	}
	for _, site := range []string{"kick.com", "web.kick.com"} {
		if Matches(site, c.Include) || Matches(site, c.Exclude) {
			return false
		}
	}
	return true
}

func Defaults() Config {
	return Config{Auto: true, Plan: Plan{Main: "general"}, Voice: true, Include: []string{}, Exclude: []string{}, Watch: []string{}}
}
func (c Config) Equal(other Config) bool {
	return c.Auto == other.Auto && c.Plan == other.Plan && c.IPSet == other.IPSet && c.Voice == other.Voice &&
		c.SystemDNSOnly == other.SystemDNSOnly && c.DisableKick == other.DisableKick && c.DisableDirect == other.DisableDirect && c.DisableYouTubeDNS == other.DisableYouTubeDNS && c.DisablePreviewDNS == other.DisablePreviewDNS && c.TwitchHD == other.TwitchHD && c.Twitch2K == other.Twitch2K && c.ExternalPreviewDNS == other.ExternalPreviewDNS && c.DisableHealth == other.DisableHealth &&
		slices.Equal(c.Include, other.Include) && slices.Equal(c.Exclude, other.Exclude) && slices.Equal(c.Watch, other.Watch)
}

var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
var tld = regexp.MustCompile(`^([a-z]{2,63}|xn--[a-z0-9-]{2,59})$`)

// ValidDomain accepts one canonical lower-case hostname. User input is
// normalized in Domains. Wire data and outbound dials must already be valid.
func ValidDomain(name string) bool {
	lastDot := strings.LastIndexByte(name, '.')
	// The TLD requires letters or the xn-- prefix. IPv4 and IPv6 literals
	// cannot match this grammar.
	if lastDot <= 0 || len(name) > 253 || !tld.MatchString(name[lastDot+1:]) {
		return false
	}
	for part := range strings.SplitSeq(name, ".") {
		if !label.MatchString(part) {
			return false
		}
	}
	return true
}

func Domains(values []string) ([]string, error) {
	if len(values) > 180 {
		return nil, errors.New("В одном списке может быть до 180 доменов.")
	}
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for i, item := range values {
		key := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(item)), ".")
		if !ValidDomain(key) {
			return nil, fmt.Errorf("Строка %d. Укажите домен без https://, пути и пробелов. Для кириллицы используйте Punycode.", i+1)
		}
		if !seen[key] {
			out = append(out, key)
			seen[key] = true
		}
	}
	return out, nil
}
func Matches(host string, rules []string) bool {
	for _, s := range rules {
		// Check the label boundary without allocating a new suffix per rule.
		dot := len(host) - len(s) - 1
		if host == s || (dot >= 0 && host[dot] == '.' && strings.HasSuffix(host, s)) {
			return true
		}
	}
	return false
}

const MaxWatched = 3

type ProbeOptions struct {
	ProfileOnly bool     `json:"profileOnly"`
	Exclude     []string `json:"exclude"`
	Watch       []string `json:"watch"`
}

func (c Config) Probes() ProbeOptions { return ProbeOptions{Exclude: c.Exclude, Watch: c.Watch} }
func (p ProbeOptions) Valid() bool {
	exclude, err := Domains(p.Exclude)
	if err != nil || !slices.Equal(exclude, p.Exclude) {
		return false
	}
	watch, err := Domains(p.Watch)
	if err != nil || !slices.Equal(watch, p.Watch) || len(watch) > MaxWatched {
		return false
	}
	for _, host := range watch {
		if Matches(host, p.Exclude) || Matches(host, []string{"localhost", "local", "home.arpa", "invalid", "test", "lan", "internal", "onion", "arpa"}) {
			return false
		}
	}
	return true
}
func (c Config) Validate() (Config, error) {
	if !c.Plan.Valid() {
		return c, errors.New("Неизвестный профиль. Выберите вариант из списка.")
	}
	c.Plan = c.Plan.Normal()
	var err error
	if c.Include, err = Domains(c.Include); err != nil {
		return c, fmt.Errorf("Сайты. %w", err)
	}
	if c.Exclude, err = Domains(c.Exclude); err != nil {
		return c, fmt.Errorf("Исключения. %w", err)
	}
	for _, host := range c.Include {
		if Matches(host, c.Exclude) {
			return c, fmt.Errorf("Домен %s уже в исключениях.", host)
		}
	}
	if c.SystemDNSOnly {
		// Opting out also withdraws consent. Re-enabling local DNS alone
		// must not restore previous third-party routes.
		c.TwitchHD, c.Twitch2K, c.ExternalPreviewDNS = false, false, false
		c.DisableKick = true
	}
	if c.DisablePreviewDNS {
		c.ExternalPreviewDNS = false
	}
	if !c.TwitchHD {
		c.Twitch2K = false
	}
	if c.Twitch2K && (Matches(TwitchAPI, c.Include) || Matches(TwitchAPI, c.Exclude)) {
		return c, errors.New("Правило для gql.twitch.tv конфликтует с Twitch 2K. Отключите 2K или уберите домен из своих списков.")
	}
	if c.TwitchHD && (Matches(TwitchPlaylist, c.Include) || Matches(TwitchPlaylist, c.Exclude)) {
		return c, errors.New("Правило для usher.ttvnw.net конфликтует с Twitch HD. Отключите Twitch HD или уберите домен из своих списков.")
	}
	if c.Watch, err = Domains(c.Watch); err != nil || !c.Probes().Valid() {
		return c, errors.New("Для проверки выберите до трёх публичных доменов из списка «Мои».")
	}
	for _, host := range c.Watch {
		if !slices.Contains(c.Include, host) {
			return c, errors.New("Проверять можно только домены из списка «Мои».")
		}
	}
	return c, nil
}

type Check struct {
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	MS      int    `json:"ms"`
	Code    int    `json:"code,omitempty"`
	Issue   string `json:"issue,omitempty"`
	Ignored bool   `json:"ignored,omitempty"`
}
type Report struct {
	Time   int64   `json:"time"`
	Checks []Check `json:"checks"`
	Direct bool    `json:"direct"`
	Plan   Plan    `json:"plan"`
}

func Timestamp() int64 { return time.Now().UnixMilli() }

type Event struct {
	Time    int64  `json:"time"`
	Message string `json:"message"`
}
type State struct {
	Installed      bool    `json:"installed"`
	Version        string  `json:"version"`
	Phase          string  `json:"phase"` // off, starting, active, paused, stopping, failed
	Enabled        bool    `json:"enabled"`
	Config         Config  `json:"config"`
	Current        Plan    `json:"current"`
	Since          int64   `json:"since"`
	Network        string  `json:"network"`
	Reason         string  `json:"reason,omitempty"`
	Report         Report  `json:"report"`
	KickRoute      string  `json:"kickRoute,omitempty"`
	TwitchRoute    string  `json:"twitchRoute,omitempty"`
	DNSIssue       string  `json:"dnsIssue,omitempty"`
	YouTubeRoute   string  `json:"youtubeRoute,omitempty"`
	TwitchAPIRoute string  `json:"twitchAPIRoute,omitempty"`
	Stage          string  `json:"stage"` // check, scan, confirm, preview
	TrialUntil     int64   `json:"trialUntil,omitempty"`
	Attempt        int     `json:"attempt"`
	Total          int     `json:"total"`
	Events         []Event `json:"events"`
}

func EmptyState() State {
	return State{Version: Version, Phase: "off", Config: Defaults(), Current: Defaults().Plan, Events: []Event{}}
}
func (s *State) Add(message string) {
	s.Events = append([]Event{{Timestamp(), message}}, s.Events...)
	if len(s.Events) > 60 {
		s.Events = s.Events[:60]
	}
}

type Request struct {
	Op     string  `json:"op"`
	Config *Config `json:"config,omitempty"`
}
type Response struct {
	State State  `json:"state"`
	Error string `json:"error,omitempty"`
}
