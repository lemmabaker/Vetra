// Package telegram provides user-session-only MTProxy and SSH SOCKS5 endpoints.
// The privileged network service never receives an SSH configuration.
package telegram

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	LoginPassword = "password"
	LoginKey      = "key"
	LoginAgent    = "agent"
	LocalUser     = "vetra"
)

// Config is the only type accepted from WebKit. It cannot grant trust, supply
// an identity file path, select a bind address, or override the destination list.
type Config struct {
	Host      string `json:"host"`
	Port      int    `json:"port"`
	User      string `json:"user"`
	Method    string `json:"method"`
	LocalPort int    `json:"localPort"`
}

var (
	loginName  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,62}$`)
	dnsLabel   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	secretText = regexp.MustCompile(`^[A-Za-z2-7]{26,64}$`)
)

func (c Config) Validate() (Config, error) {
	c.Host = strings.ToLower(strings.TrimSpace(c.Host))
	c.User = strings.TrimSpace(c.User)
	badHost := errors.New("Укажите IP или доменное имя VPS без протокола и порта.")
	if len(c.Host) == 0 || len(c.Host) > 253 {
		return Config{}, badHost
	}
	if strings.HasPrefix(c.Host, "[") && strings.HasSuffix(c.Host, "]") && strings.Contains(c.Host, ":") {
		c.Host = c.Host[1 : len(c.Host)-1]
	}
	if ip, err := netip.ParseAddr(c.Host); err == nil {
		if ip.Zone() != "" || !ip.Unmap().IsGlobalUnicast() {
			return Config{}, badHost
		}
		c.Host = ip.Unmap().String()
	} else {
		if !strings.Contains(c.Host, ".") || strings.HasSuffix(c.Host, ".localhost") ||
			strings.Trim(c.Host, "0123456789.") == "" {
			return Config{}, badHost
		}
		for _, s := range strings.Split(c.Host, ".") {
			if !dnsLabel.MatchString(s) {
				return Config{}, badHost
			}
		}
	}
	if c.Port < 1 || c.Port > 65535 {
		return Config{}, errors.New("Укажите порт SSH от 1 до 65535.")
	}
	if !loginName.MatchString(c.User) {
		return Config{}, errors.New("Укажите имя пользователя SSH на сервере.")
	}
	if c.Method != LoginPassword && c.Method != LoginKey && c.Method != LoginAgent {
		return Config{}, errors.New("Выберите способ входа на VPS.")
	}
	if c.LocalPort < 1024 || c.LocalPort > 65535 {
		return Config{}, errors.New("Выберите порт на Mac от 1024 до 65535.")
	}
	return c, nil
}

func (c Config) Address() string { return net.JoinHostPort(c.Host, strconv.Itoa(c.Port)) }
func (c Config) localAddress() string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(c.LocalPort))
}

// Profile is stored only in the user-owned 0600 settings file. The random
// loopback password is unrelated to the SSH password. Never send this entire
// structure to a renderer, log, diagnostic report or the privileged service.
type Profile struct {
	Server      Config `json:"server"`
	Fingerprint string `json:"fingerprint"`
	LocalSecret string `json:"localSecret"`
}

func (p Profile) Valid() bool {
	cfg, err := p.Server.Validate()
	key, ok := strings.CutPrefix(p.Fingerprint, "SHA256:")
	digest, decErr := base64.RawStdEncoding.DecodeString(key)
	return err == nil && cfg == p.Server && ok && decErr == nil && len(digest) == 32 &&
		base64.RawStdEncoding.EncodeToString(digest) == key && secretText.MatchString(p.LocalSecret)
}

func newProfile(c Config, old *Profile) Profile {
	p := Profile{Server: c, LocalSecret: rand.Text()}
	if old != nil && old.Valid() && c.Address() == old.Server.Address() {
		p.Fingerprint = old.Fingerprint
		if c.User == old.Server.User && c.LocalPort == old.Server.LocalPort {
			p.LocalSecret = old.LocalSecret
		}
	}
	return p
}

// Endpoint is available only to the native "Add to Telegram" and manual
// setup actions while the session is healthy.
type Endpoint struct {
	Port    int
	Secret  string `json:"-"`
	MTProto bool
}

func (e Endpoint) Link() string {
	if e.MTProto {
		args := url.Values{"server": {"127.0.0.1"}, "port": {strconv.Itoa(e.Port)}, "secret": {e.Secret}}
		return (&url.URL{Scheme: "tg", Host: "proxy", RawQuery: args.Encode()}).String()
	}
	args := url.Values{"server": {"127.0.0.1"}, "port": {strconv.Itoa(e.Port)}, "user": {LocalUser}, "pass": {e.Secret}}
	return (&url.URL{Scheme: "tg", Host: "socks", RawQuery: args.Encode()}).String()
}
