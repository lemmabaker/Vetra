// Package kick opens one disposable browser session through a tightly scoped
// relay. It has no access to the privileged service, Telegram, or credentials.
package kick

import (
	"encoding/base64"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var (
	ErrRelay    = errors.New("Не удалось подключиться к Nym. Попробуйте позже.")
	ErrRoute    = errors.New("Не удалось проверить защищённое соединение с Kick через Nym. Браузер не запущен.")
	ErrNoReply  = errors.New("Kick не ответил на первый запрос браузера за 35 секунд. Временное окно закрыто. Попробуйте позже.")
	ErrLost     = errors.New("Соединение с Nym прервалось. Временное окно Kick закрыто.")
	ErrBrowser  = errors.New("Понадобится подписанный Яндекс Браузер или Google Chrome в папке «Программы».")
	ErrLaunch   = errors.New("Не удалось открыть отдельное окно Kick.")
	ErrCleanup  = errors.New("Не удалось удалить временный профиль Kick.")
	ErrChannel  = errors.New("Укажите имя канала или ссылку на канал Kick. Можно оставить поле пустым.")
	slugPattern = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,39}$")
)

// Never pass a pasted URL to a shell or the browser. Rebuild a canonical URL
// with just the channel. This drops referral parameters, query and fragment.
func StartURL(input string) (string, error) {
	const root = "https://kick.com/"
	raw := strings.TrimSpace(input)
	if raw == "" {
		return root, nil
	}
	if len(raw) > 2048 || strings.ContainsAny(raw, "\n\r\x00\\") {
		return "", ErrChannel
	}
	raw = strings.ToLower(raw)
	if strings.HasPrefix(raw, "kick.com/") || strings.HasPrefix(raw, "www.kick.com/") {
		raw = "https://" + raw
	}
	if strings.HasPrefix(raw, "https://") {
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || u.Opaque != "" || (u.Host != "kick.com" && u.Host != "www.kick.com") || u.EscapedPath() != u.Path {
			return "", ErrChannel
		}
		raw = strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/")
	}
	if !slugPattern.MatchString(raw) {
		return "", ErrChannel
	}
	switch raw {
	case "auth", "login", "signup", "register", "logout", "settings", "account", "payments", "subscriptions", "dashboard", "oauth", "redirect", "api", "connect", "download", "user", "verify":
		return "", ErrChannel
	}
	return root + raw, nil
}

type scope uint8

const (
	apiOnly    scope = 1
	siteAndAPI scope = 2
	// This single value controls the disclosure, native allowlist and browser.
	current scope = siteAndAPI
)

func Domains() string {
	if current == siteAndAPI {
		return "kick.com и web.kick.com"
	}
	return "web.kick.com"
}

// Do not contact a directory or a gateway for a raw, unreviewed browser
// argument. Only the canonical result of StartURL may reach the launcher.
func validStart(start string) bool {
	if start == "https://kick.com/" {
		return true
	}
	safe, err := StartURL(start)
	return err == nil && safe == start
}

func args(port int, dir, start string, route scope) []string {
	if port <= 1024 || port > 65535 || dir == "" || strings.ContainsRune(dir, 0) || !validStart(start) {
		return nil
	}
	names := []string{"web.kick.com"}
	if route == siteAndAPI {
		names = append(names, "kick.com")
	} else if route != apiOnly {
		return nil
	}
	var match, rules []string
	for _, domain := range names {
		match = append(match, "host===\""+domain+"\"")
		rules = append(rules, "MAP "+domain+" ~NOTFOUND", "MAP "+domain+". ~NOTFOUND")
	}
	rules = append(rules, "MAP blocked.invalid ~NOTFOUND")
	pac := "function FindProxyForURL(url,host){\n" +
		" host=host.toLowerCase().replace(/\\.$/,\"\");\n" +
		" if (" + strings.Join(match, " || ") + ") {\n" +
		"  if (/^(https|wss):\\/\\/[^\\/:]+(:443)?(\\/|$)/i.test(url)) return \"PROXY 127.0.0.1:" + strconv.Itoa(port) + "\";\n" +
		"  return \"PROXY blocked.invalid:443\";\n" +
		" }\n return \"DIRECT\";\n}"
	return []string{
		"--user-data-dir=" + dir,
		"--no-first-run", "--no-default-browser-check", "--incognito",
		"--disable-sync", "--disable-extensions", "--disable-background-networking",
		"--disable-background-mode", "--disable-quic", "--disable-features=MediaRouter",
		"--proxy-pac-url=data:application/x-ns-proxy-autoconfig;base64," + base64.StdEncoding.EncodeToString([]byte(pac)),
		"--host-resolver-rules=" + strings.Join(rules, ","),
		start,
	}
}
