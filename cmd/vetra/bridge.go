package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"vetra/internal/core"
	"vetra/internal/kick"
	"vetra/internal/local"
	"vetra/internal/netcheck"
	"vetra/internal/telegram"
)

// Set by the build after the helper has been signed, before signing Vetra.app.
var helperHash string

type command struct {
	core.Request
	kickChange bool             // native settings action only
	approval   string           // supplied by AppKit only
	Value      string           `json:"value,omitempty"`
	Telegram   *telegram.Config `json:"telegram,omitempty"`
}
type proxyFrame struct {
	telegram.Status
	Server     *telegram.Config `json:"server,omitempty"`
	Remembered bool             `json:"remembered,omitempty"`
}
type frame struct {
	KickModule    bool                 `json:"kickModule,omitempty"`
	Update        updateFrame          `json:"update"`
	LocalTelegram telegram.LocalStatus `json:"localTelegram"`
	Telegram      proxyFrame           `json:"telegram"`
	NeedsApproval bool                 `json:"-"`
	State         core.State           `json:"state"`
	Error         string               `json:"error,omitempty"`
	Notice        string               `json:"notice,omitempty"`
	Theme         string               `json:"theme"`
	Login         bool                 `json:"login"`
	Profiles      []core.Profile       `json:"profiles,omitempty"`
	Busy          string               `json:"busy"`
	LocalData     bool                 `json:"localData"`
	Stored        bool                 `json:"stored"`
	Repair        bool                 `json:"repair"`
	Page          string               `json:"page,omitempty"`
	Engine        string               `json:"engine"`
	Flowseal      string               `json:"flowseal"`
}
type preferences struct {
	Updates          updatePreferences      `json:"updates,omitzero"`
	RememberSSH      bool                   `json:"rememberSSH,omitempty"`
	ResumeTelegram   bool                   `json:"resumeTelegram,omitempty"`
	LocalProxy       *telegram.LocalProfile `json:"localProxy,omitempty"`
	Telegram         *telegram.Profile      `json:"telegram,omitempty"`
	NetworkExplained bool                   `json:"networkExplained"`
	Theme            string                 `json:"theme"`
	Config           core.Config            `json:"config"`
}
type bridge struct {
	vault        credentialStore
	askPassword  loginPrompt
	restoreIssue string
	proxy        telegram.Controller
	localProxy   telegram.LocalController
	prompts      telegram.Hooks
	mu           sync.Mutex
	folder       string
	contents     string
	prefs        preferences
	direct       core.Report
	last         core.State
}

func createBridge(dir, contents string) *bridge {
	b := &bridge{folder: dir, contents: contents, prefs: preferences{Theme: "system", Config: core.Defaults()}, last: core.EmptyState()}
	if data, err := b.readSettings(); err == nil {
		var p preferences
		if json.Unmarshal(data, &p) == nil && validTheme(p.Theme) {
			if v, e := p.Config.Validate(); e == nil {
				p.Config = v
				if p.Telegram != nil && !p.Telegram.Valid() {
					p.Telegram = nil
				}
				if p.LocalProxy != nil && !p.LocalProxy.Valid() {
					p.LocalProxy = nil
				}
				if p.rememberedAccount() == "" {
					p.RememberSSH = false
					p.ResumeTelegram = false
				}
				p.Updates = p.Updates.sanitized()
				b.prefs = p
			}
		}
	}
	return b
}
func (b *bridge) acceptNetworkChoice(choice string, cfg core.Config) error {
	switch choice {
	case "system":
		cfg.SystemDNSOnly = true
	case "continue":
	default:
		return errors.New("Подтвердите параметры подключения в окне Vetra.")
	}
	v, err := cfg.Validate()
	if err != nil {
		return err
	}
	p := b.prefs
	p.NetworkExplained = true
	p.Config = v
	return b.save(p)
}

func validTheme(t string) bool { return t == "light" || t == "dark" || t == "system" }
func decode(input string) (command, error) {
	if len(input) > core.MaxRequest {
		return command{}, errors.New("Список слишком большой.")
	}
	var x command
	d := json.NewDecoder(strings.NewReader(input))
	d.DisallowUnknownFields()
	if err := d.Decode(&x); err != nil {
		return x, errors.New("Неверные параметры.")
	}
	if d.Decode(new(any)) != io.EOF {
		return x, errors.New("Лишние данные в запросе.")
	}
	switch x.Op {
	case "update-auto":
		if x.Value != "on" && x.Value != "off" {
			return command{}, errUpdateCommand
		}
	case "update-check", "update-download", "update-install", "update-cancel":
		if x.Value != "" {
			return command{}, errUpdateCommand
		}
	case "telegram-start":
		if x.Telegram == nil || x.Value != "" {
			return command{}, errors.New("Укажите параметры VPS.")
		}
		input, err := x.Telegram.Validate()
		if err != nil {
			return command{}, err
		}
		x.Telegram = &input
	case "telegram-stop", "telegram-forget", "telegram-forget-password", "telegram-open", "telegram-details",
		"telegram-local-start", "telegram-local-stop", "telegram-local-forget", "telegram-local-open", "telegram-local-details":
		if x.Value != "" {
			return command{}, errors.New("Недопустимые параметры Telegram.")
		}
	case "ui-result", "ready", "status", "enable", "stop", "check", "search", "cancel", "try-video", "keep-video", "forget", "repair", "remove", "theme", "login", "quit", "settings", "configure":
	default:
		return x, errors.New("Неизвестная команда.")
	}
	if (x.Config != nil && x.Op != "configure") || (x.Telegram != nil && x.Op != "telegram-start") {
		return x, errors.New("Недопустимые параметры.")
	}
	return x, nil
}
func (b *bridge) status() frame {
	f := frame{KickModule: kick.Available, Update: updateFrame{updatePreferences: b.prefs.Updates, Current: core.Version}, LocalData: b.localSettingsExist(), NeedsApproval: !b.prefs.NetworkExplained, Theme: b.prefs.Theme, Engine: core.EngineVersion, Flowseal: core.FlowsealVersion}
	f.LocalTelegram = b.localProxy.Status()
	if p := b.prefs.LocalProxy; p != nil {
		f.LocalTelegram.Saved = true
		f.LocalTelegram.Port = p.Port
	}
	f.Telegram.Status = b.proxy.Status()
	f.Telegram.Remembered = b.prefs.rememberedAccount() != ""
	if b.restoreIssue != "" && !f.Telegram.Running() {
		f.Telegram.Status = telegram.Status{Phase: telegram.Failed, Reason: b.restoreIssue}
	}
	if b.prefs.Telegram != nil {
		cfg := b.prefs.Telegram.Server
		f.Telegram.Server = &cfg
	}
	if _, err := os.Stat(core.Runtime + "/owner"); err == nil {
		f.Stored = true
	}
	if resp, err := local.Call(core.Request{Op: "status"}); err == nil {
		b.last = resp.State
		f.State = resp.State
		if resp.State.Version != core.Version {
			f.Repair = true
		}
		// A confirmed manual search can finish asynchronously in the
		// daemon. Mirror only that plan, never other stale preferences.
		if !f.Repair && resp.State.Phase == "active" && resp.State.Stage == "" && !resp.State.Config.Auto && resp.State.Config.Plan.Valid() {
			p := b.prefs
			p.Config.Plan = resp.State.Config.Plan
			if p.Config.Plan != b.prefs.Config.Plan && p.Config.Equal(resp.State.Config) {
				if err := b.save(p); err != nil {
					f.Notice = "Не удалось обновить локальную копию профиля."
				}
			}
		}
		if resp.State.Phase == "off" {
			f.State.Report = b.direct
		}
		return f
	}
	if _, err := os.Stat(core.Service); err == nil || !errors.Is(err, os.ErrNotExist) {
		f.State = b.last
		f.State.Phase = "failed"
		f.State.Installed = true
		f.State.Reason = "В системе осталась предыдущая версия службы. Сначала удалите её из прежней версии приложения."
		f.Repair = true
		return f
	}
	f.State = core.EmptyState()
	f.State.Config = b.prefs.Config
	f.State.Current = b.prefs.Config.Plan
	f.State.Report = b.direct
	return f
}

// Do not let a stale plan draft or WebKit message undo the native switch.
func (x command) validatedConfig(current core.Config) (core.Config, error) {
	input := *x.Config
	if !x.kickChange {
		input.DisableKick = current.DisableKick
	}
	return input.Validate()
}

func (b *bridge) handle(x command) frame {
	b.mu.Lock()
	defer b.mu.Unlock()
	f := b.status()
	if x.Op == "ready" {
		f.Profiles = core.All
		return f
	}
	if x.Op == "status" {
		return f
	}
	fail := func(err error) frame { f.Error = err.Error(); return f }
	switch x.Op {
	case "telegram-local-start":
		if err := b.startLocalProxy(); err != nil {
			f = b.status()
			return fail(err)
		}
		f = b.status()
		f.Notice = "Локальный прокси включён. Если подключаетесь впервые, нажмите «Добавить в Telegram»."
		return f
	case "telegram-local-stop", "telegram-local-forget":
		forget := x.Op == "telegram-local-forget"
		if err := b.stopLocalProxy(forget); err != nil {
			f = b.status()
			return fail(err)
		}
		f = b.status()
		f.Notice = "Локальный прокси выключен. Выберите другое подключение в Telegram."
		if forget {
			f.Notice = "Параметры MTProto сброшены. Удалите прежний прокси в Telegram."
		}
		return f
	case "telegram-start":
		cfg := x.Telegram
		if cfg == nil && b.prefs.Telegram != nil {
			cfg = &b.prefs.Telegram.Server
		}
		if cfg == nil {
			return fail(errors.New("Сначала укажите свой VPS на вкладке Telegram."))
		}
		if err := b.startProxy(*cfg, false); err != nil {
			return fail(err)
		}
		return b.status()
	case "telegram-stop":
		b.proxy.Stop()
		b.restoreIssue = ""
		if err := b.disableResume(); err != nil {
			f = b.status()
			return fail(err)
		}
		f = b.status()
		f.Notice = "Прокси остановлен. В Telegram отключите его, чтобы вернуться к прямому соединению."
		return f
	case "telegram-forget", "telegram-forget-password":
		onlyPassword := x.Op == "telegram-forget-password"
		if onlyPassword && !f.Telegram.Remembered {
			return f
		}
		if err := b.removePassword(); err != nil {
			return fail(err)
		}
		b.proxy.Stop()
		b.restoreIssue = ""
		p := b.prefs
		p.RememberSSH = false
		p.ResumeTelegram = false
		if !onlyPassword {
			p.Telegram = nil
		}
		if err := b.save(p); err != nil {
			f = b.status()
			return fail(err)
		}
		f = b.status()
		if onlyPassword {
			f.Notice = "Пароль удалён из Связки ключей. Параметры VPS сохранены."
		} else {
			f.Notice = "Параметры VPS удалены с этого Mac. Удалите старый прокси и в Telegram."
		}
		return f
	case "telegram-open", "telegram-details", "telegram-local-open", "telegram-local-details":
		return fail(errors.New("Откройте настройки прокси в приложении Vetra."))
	}
	if x.Op == "theme" {
		if !validTheme(x.Value) {
			return fail(errors.New("Выберите тему из списка."))
		}
		p := b.prefs
		p.Theme = x.Value
		if err := b.save(p); err != nil {
			return fail(err)
		}
		f.Theme = p.Theme
		return f
	}
	if x.Op == "remove" {
		if f.State.Installed && !f.Repair {
			if err := endSession(true); err != nil {
				return fail(err)
			}
		} else if f.Stored || f.Repair {
			if err := b.authorize("remove"); err != nil {
				return fail(err)
			}
		}
		b.direct = core.Report{}
		b.last = core.EmptyState()
		if err := b.clearSettings(); err != nil {
			return fail(err)
		}
		f = b.status()
		f.Notice = "Сеанс завершён. Профили, настройки VPS и списки удалены."
		return f
	}
	if x.Op == "repair" {
		if err := b.authorize("session"); err != nil {
			return fail(err)
		}
		f = b.status()
		if f.Repair || !f.State.Installed {
			return fail(errors.New("Завершите предыдущую версию Vetra и откройте приложение снова."))
		}
		f.Notice = "Служба восстановлена."
		return f
	}
	if f.Repair && x.Op != "stop" {
		return fail(errors.New("Сначала восстановите службу."))
	}
	if x.Op == "configure" {
		if x.Config == nil {
			return fail(errors.New("Нет настроек."))
		}
		cfg, err := x.validatedConfig(f.State.Config)
		if err != nil {
			return fail(err)
		}
		x.Config = &cfg
		if !f.State.Installed {
			p := b.prefs
			p.Config = cfg
			if err = b.save(p); err != nil {
				return fail(err)
			}
			b.direct = core.Report{}
			f = b.status()
			f.Notice = "Настройки сохранены."
			return f
		}
	}
	if x.Op == "check" && !f.State.Enabled {
		r := netcheck.Run(context.Background(), f.State.Config.Probes())
		r.Direct = true
		b.direct = r
		return b.status()
	}
	if x.Op == "enable" && !b.prefs.NetworkExplained {
		if err := b.acceptNetworkChoice(x.approval, f.State.Config); err != nil {
			return fail(err)
		}
		x.Config = &b.prefs.Config
		f = b.status()
	}
	if x.Op == "enable" && !f.State.Installed {
		if err := b.authorize("session"); err != nil {
			return fail(err)
		}
		x.Config = &b.prefs.Config
	}
	if x.Op == "enable" || x.Op == "stop" {
		b.direct = core.Report{}
	}
	reply, err := local.Call(x.Request)
	if err != nil {
		f = b.status()
		return fail(errors.New("Нет ответа службы. Сверьте её состояние в настройках."))
	}
	f.State = reply.State
	b.last = reply.State
	f.Error = reply.Error
	if reply.Error == "" && (x.Op == "configure" || x.Op == "keep-video") {
		b.direct = core.Report{}
		f.Notice = "Настройки сохранены."
		if !b.prefs.Config.Equal(reply.State.Config) {
			p := b.prefs
			p.Config = reply.State.Config
			if err = b.save(p); err != nil {
				f.Notice = "Служба обновлена, локальную копию сохранить не удалось."
			}
		}
	}
	return f
}
func shellQuote(x string) string { return "'" + strings.ReplaceAll(x, "'", "'\\''") + "'" }
func installLine(src, digest, mode string, uid int) (string, error) {
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(digest) || (mode != "session" && mode != "remove") ||
		uid < 501 || uid > 2147483647 || !filepath.IsAbs(src) || strings.ContainsAny(src, "\x00\r\n") {
		return "", errors.New("Некорректная сборка или путь к приложению.")
	}
	// Copy first, verify the root-owned staging file, and only then run it.
	// No script, profile ID, interface name or list is read from the web view.
	script := `set -eu
umask 077
export PATH=/usr/bin:/bin:/usr/sbin:/sbin
d=$(/usr/bin/mktemp -d /private/var/tmp/org.vetra.community.XXXXXXXX)
trap '/bin/rm -f "$d/helper" && /bin/rmdir "$d"' EXIT
/usr/bin/install -o root -g wheel -m 0755 ` + shellQuote(src) + ` "$d/helper"
got=$(/usr/bin/shasum -a 256 "$d/helper" | /usr/bin/awk '{print $1}')
[ "$got" = ` + shellQuote(digest) + ` ] || exit 73
/usr/bin/codesign --verify --strict --all-architectures "$d/helper"
/bin/chmod 0711 "$d"
"$d/helper" ` + mode + " " + strconv.Itoa(uid)
	if mode == "session" {
		panel := local.CurrentPanel()
		if !panel.Alive() {
			return "", errors.New("Не удалось подтвердить процесс Vetra. Откройте приложение заново.")
		}
		script += " " + strconv.Itoa(panel.PID) + " " + strconv.FormatInt(panel.Started, 10)
	}
	return script, nil
}
func (b *bridge) verifiedHelper() (string, error) {
	src := filepath.Join(b.contents, "Helpers", "VetraService")
	file, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", errors.New("Не удалось открыть встроенную службу. Переустановите приложение.")
	}
	content, err := privateFile(file, 96<<20, false)
	if err != nil {
		return "", errors.New("Не удалось открыть встроенную службу. Переустановите приложение.")
	}
	sum := sha256.Sum256(content)
	if hex.EncodeToString(sum[:]) != helperHash {
		return "", errors.New("Контрольная сумма службы не совпала. Установка отменена.")
	}
	return src, nil
}

// Verify and initialize the embedded engine as the normal user. The check
// never intercepts packets or installs anything, even when called from the CLI.
func (b *bridge) preflight(full bool) (string, error) {
	src, err := b.verifiedHelper()
	if err != nil {
		return "", err
	}
	timeout := 30 * time.Second
	if full {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	check := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", "--deep", "--all-architectures", filepath.Dir(b.contents))
	if err = check.Run(); err != nil {
		return "", errors.New("macOS не подтвердила целостность Vetra. Заново распакуйте исходный архив.")
	}
	op := "preflight"
	if full {
		op = "selfcheck"
	}
	cmd := exec.CommandContext(ctx, src, op)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=C", "HOME=/var/empty", "TMPDIR=" + os.TempDir()}
	// A crash or toolchain error on stderr may include paths or private
	// environment details. Only normal successful output can reach --doctor.
	output, err := cmd.Output()
	if err != nil {
		if full {
			if ctx.Err() != nil {
				return "", errors.New("Истекло время проверки ядра.")
			}
			return "", errors.New("Проверка ядра не пройдена. Запустите VetraService selfcheck для локальной диагностики.")
		}
		return "", errors.New("Ядро не прошло локальную проверку. Сетевые настройки не изменены. Откройте справку о диагностике в руководстве.")
	}
	return strings.TrimSpace(string(output)), nil
}

func (b *bridge) authorize(mode string) error {
	src, err := b.verifiedHelper()
	if err != nil {
		return err
	}
	if mode == "session" {
		if _, err = b.preflight(false); err != nil {
			return err
		}
	}
	line, err := installLine(src, helperHash, mode, os.Getuid())
	if err != nil {
		return err
	}
	apple := `on run argv
    do shell script (item 1 of argv) with administrator privileges
end run`
	if mode == "session" {
		// Keep a standard user-approved command alive only for the life of
		// this menu app. No system daemon or service at boot is registered.
		cmd := exec.Command("/usr/bin/osascript", "-e", apple, line)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Start(); err != nil {
			return err
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		tick := time.NewTicker(220 * time.Millisecond)
		defer tick.Stop()
		timeout := time.NewTimer(3 * time.Minute)
		defer timeout.Stop()
		for {
			select {
			case <-tick.C:
				if r, e := local.Call(core.Request{Op: "status"}); e == nil && r.State.Installed && r.State.Version == core.Version {
					return nil
				}
			case <-done:
				return sessionError(out.Bytes())
			case <-timeout.C:
				_ = cmd.Process.Kill()
				return errors.New("Время подтверждения истекло. Повторите включение.")
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", apple, line).CombinedOutput()
	if err == nil {
		return nil
	}
	return sessionError(out)
}
func endSession(purge bool) error {
	op := "end"
	if purge {
		op = "purge"
	}
	r, err := local.Call(core.Request{Op: op})
	if err != nil {
		return errors.New("Не удалось связаться со службой.")
	}
	if r.Error != "" {
		return errors.New(r.Error)
	}
	for range 60 {
		_, er := os.Stat(core.Socket)
		_, owner := os.Stat(core.Runtime + "/owner")
		if errors.Is(er, os.ErrNotExist) && (!purge || errors.Is(owner, os.ErrNotExist)) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("Не удалось подтвердить остановку. Проверьте журнал.")
}
func sessionError(out []byte) error {
	if bytes.Contains(out, []byte("-128")) {
		return errors.New("Вы отменили запрос macOS. Сетевые настройки не изменены.")
	}
	for _, msg := range []string{"служба установлена для другого пользователя", "установлена предыдущая системная служба", "каталог службы занят", "не удалось подтвердить владельца службы", "не удалось подтвердить файлы службы", "сеанс Vetra уже открыт", "панель Vetra уже закрыта", "operation not permitted", "permission denied", "bad file descriptor"} {
		if strings.Contains(string(out), msg) {
			return fmt.Errorf("Vetra. %s.", msg)
		}
	}
	return errors.New("macOS не запустила сеанс Vetra. Проверьте запрос администратора или откройте приложение заново.")
}
