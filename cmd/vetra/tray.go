package main

import (
	"fmt"
	"strings"
	"time"

	"vetra/internal/core"
	"vetra/internal/telegram"
)

// Distinct actions prevent a click on "Stop" from becoming "Enable" after
// a concurrent state update. The service still validates every operation.
const (
	trayOpen = 1 + iota
	trayEnable
	trayStop
	trayCheck
	traySearch
	trayCancel
	trayRepair
	traySettings
	trayLogin
	trayQuit
	trayHDOn
	trayHDOff
	tray2KOn
	tray2KOff
	trayTryVideo
	trayKeepVideo
	trayTGSettings
	trayTGStart
	trayTGStop
	trayTGOpen
	trayTGDetails
	trayUpdates
	trayDownload
	trayInstall
	trayCancelDownload
	trayKickToggle
	trayKickInfo
	trayLocalStart
	trayLocalStop
	trayLocalOpen
	trayLocalDetails
)

type trayLine struct{ Title, Symbol string }
type trayReport struct {
	Summary, Stamp string
	Lines          []trayLine
}
type trayModel struct {
	LocalHint                                           string
	LocalRunning, LocalCanStart, LocalCanStop           bool
	TGHint                                              string
	TGRunning, TGCanStart, TGCanStop, TGReady, TGActive bool
	Previewing, CanTry, CanKeep                         bool
	TrialHint                                           string
	Header, Tip                                         string
	Power, PowerHint                                    string
	PowerAction                                         int
	CanHD, HD, TwoK                                     bool
	HDHint                                              string
	Checking, Scanning                                  bool
	CanPower, CanCheck, CanSearch, CanCancel, CanLogin  bool
	SearchHint                                          string
	Quit                                                string
	Report                                              trayReport
}

func checkName(id string) string {
	switch id {
	case "roblox":
		return "Запуск Roblox"
	case "places":
		return "Превью плейсов"
	case "twitch":
		return "Серверы Twitch"
	case "control":
		return "Интернет"
	case "youtube":
		return "YouTube"
	case "image":
		return "Превью YouTube"
	case "video":
		return "Узел Googlevideo"
	case "discord":
		return "Discord"
	case "gateway":
		return "Шлюз Discord"
	case "media":
		return "Файлы Discord"
	}
	if host, ok := strings.CutPrefix(id, "site:"); ok {
		return shorten(host, 34)
	}
	return "Другой сайт"
}
func shorten(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > maxRunes {
		return string(r[:maxRunes-1]) + "…"
	}
	return s
}
func checkLabel(c core.Check) (string, string) {
	if c.Ignored {
		if c.Issue == "private" {
			return "Пропущен", "minus.circle"
		}
		return "Исключён", "minus.circle"
	}
	if c.OK {
		return fmt.Sprintf("%d мс", c.MS), "checkmark.circle"
	}
	if c.Issue == "http" && c.Code > 0 {
		return fmt.Sprintf("HTTP %d", c.Code), "exclamationmark.circle"
	}
	message := map[string]string{"dns": "Ошибка DNS", "timeout": "Тайм-аут", "tls": "Ошибка TLS", "certificate": "Сертификат", "content": "Другой ответ", "network": "Нет связи", "cancelled": "Отменено"}[c.Issue]
	if message == "" {
		message = "Нет ответа"
	}
	return message, "exclamationmark.circle"
}
func summarize(r core.Report) trayReport {
	var info trayReport
	if r.Time <= 0 || len(r.Checks) == 0 {
		return info
	}
	source := "Через Vetra"
	if r.Direct {
		source = "Напрямую"
	}
	info.Stamp = source + " · " + time.UnixMilli(r.Time).Local().Format("15:04:05")
	total, passed := 0, 0
	for _, c := range r.Checks {
		if !c.Ignored {
			total++
			if c.OK {
				passed++
			}
		}
		value, icon := checkLabel(c)
		info.Lines = append(info.Lines, trayLine{checkName(c.ID) + "  ·  " + value, icon})
	}
	if total > 0 {
		info.Summary = fmt.Sprintf("Доступно %d из %d", passed, total)
	} else {
		info.Summary = "Все проверки пропущены"
	}
	return info
}
func trayFor(f frame) trayModel {
	s := f.State
	busy := f.Busy != "" || s.Phase == "starting" || s.Phase == "stopping"
	t := trayModel{Header: "Обход выключен", Power: "Включить обход", PowerAction: trayEnable,
		CanPower: !busy, CanLogin: !busy, Quit: "Выйти из Vetra", Report: summarize(s.Report)}
	if s.Enabled {
		t.Power, t.PowerAction = "Выключить обход", trayStop
		t.Quit = "Выключить и выйти"
		if s.Current.Valid() {
			t.PowerHint = core.Title(s.Current.Main)
			if v := s.Current.Normal().Video; v != "" {
				t.PowerHint += " · YouTube " + core.Title(v)
			}
		}
	} else if !s.Installed {
		t.PowerHint = "Потребуется подтверждение macOS"
	}
	switch s.Phase {
	case "active":
		t.Header = "Обход включён"
	case "paused":
		t.Header = "Пауза"
	case "failed":
		t.Header = "Ошибка"
		if !s.Enabled {
			t.Power, t.PowerAction = "Повторить остановку", trayStop
		}
	case "starting":
		t.Header = "Включение…"
	case "stopping":
		t.Header = "Выключение…"
	}
	if s.Reason != "" {
		t.PowerHint = shorten(s.Reason, 46)
	}
	t.Checking = s.Stage == "check" || f.Busy == "check" || f.Busy == "search"
	t.Scanning = s.Stage == "scan" || s.Stage == "confirm"
	t.CanCheck = !busy && !f.Repair && s.Stage == "" && (!s.Enabled || s.Phase == "active")
	t.CanSearch = t.CanCheck && s.Enabled && s.Phase == "active"
	t.CanHD = t.CanCheck && !s.Config.SystemDNSOnly
	t.HD = s.Config.TwitchHD
	t.TwoK = t.HD && s.Config.Twitch2K
	switch {
	case s.Config.SystemDNSOnly:
		t.HDHint = "Только системный DNS"
	case s.DNSIssue != "" && t.HD:
		t.HDHint = "Другие правила DNS · напрямую"
	case !t.HD:
		t.HDHint = "Выключено"
	case s.Phase != "active":
		t.HDHint = "При включении обхода"
	case t.TwoK && (s.TwitchRoute == "fallback" || s.TwitchAPIRoute == "fallback"):
		t.HDHint = "2K · часть запросов идёт напрямую"
	case t.TwoK && s.TwitchRoute == "hd" && s.TwitchAPIRoute == "hd":
		t.HDHint = "2K · список и API через XBox DNS"
	case t.TwoK:
		t.HDHint = "2K · ожидание запросов Twitch"
	case s.TwitchRoute == "hd":
		t.HDHint = "Список качеств через XBox DNS"
	case s.TwitchRoute == "fallback":
		t.HDHint = "XBox DNS недоступен · напрямую"
	default:
		t.HDHint = "Ожидание запроса Twitch"
	}
	t.Previewing = s.Stage == "preview"
	t.CanKeep = t.Previewing && !busy && !f.Repair && s.Phase == "active" && s.Enabled
	t.CanTry = t.CanKeep || t.CanSearch
	t.CanCancel = !busy && (t.Scanning || t.Previewing) && !f.Repair
	if t.Previewing {
		t.Header = "Проба YouTube"
		t.TrialHint = core.Title(s.Current.Youtube()) + " · возврат в " + time.UnixMilli(s.TrialUntil).Local().Format("15:04:05")
	}
	if t.Scanning {
		t.Header = "Подбор профиля…"
		if s.Stage == "confirm" {
			t.Header = "Проверка профиля…"
		}
		if s.Total > 0 {
			t.SearchHint = fmt.Sprintf("Вариант %d из %d", s.Attempt, s.Total)
		}
	} else if t.Checking {
		t.Header = "Проверка сервисов…"
	}
	if f.Repair {
		t.Header = "Нет связи со службой"
		t.Power, t.PowerAction, t.PowerHint = "Восстановить службу", trayRepair, "Потребуется подтверждение macOS"
	}
	switch f.Busy {
	case "enable", "repair":
		t.Header = "Включение…"
		if !s.Installed || f.Repair {
			t.PowerHint = "Подтвердите запрос macOS"
		}
	case "stop":
		t.Header = "Выключение…"
	case "try-video":
		t.Header = "Проба YouTube…"
	case "cancel":
		t.Header = "Возврат к профилю…"
	}
	t.TGRunning = f.Telegram.Running()
	t.TGCanStart = f.Busy == "" && f.Telegram.Server != nil && !t.TGRunning
	t.TGCanStop = f.Busy == "" && t.TGRunning
	t.TGActive = f.Telegram.Phase == telegram.Online
	t.TGReady = f.Busy == "" && t.TGActive
	t.TGHint = "Настроить свой VPS"
	if f.Telegram.Server != nil {
		t.TGHint = "Прокси выключен"
	}
	switch f.Telegram.Phase {
	case telegram.Connecting:
		t.TGHint = "Подключение к VPS…"
	case telegram.Retrying:
		t.TGHint = "Восстановление связи…"
	case telegram.Failed:
		t.TGHint = "Ошибка подключения"
	case telegram.Online:
		t.TGHint = "Прокси готов"
		if f.Telegram.Used {
			t.TGHint = "Подключение подтверждено"
		}
	}
	t.LocalRunning = f.LocalTelegram.Running()
	t.LocalCanStart = f.Busy == "" && !t.LocalRunning
	t.LocalCanStop = f.Busy == "" && t.LocalRunning
	t.LocalHint = "Без VPS · MTProto"
	switch {
	case f.LocalTelegram.Phase == telegram.Failed:
		t.LocalHint = "Без VPS · ошибка запуска"
	case t.LocalRunning && f.LocalTelegram.Reason != "":
		t.LocalHint = "Без VPS · нет ответа"
	case t.LocalRunning && f.LocalTelegram.Partial:
		t.LocalHint = "Без VPS · часть серверов недоступна"
	case t.LocalRunning && f.LocalTelegram.Used:
		t.LocalHint = "Без VPS · Telegram ответил"
	case t.LocalRunning:
		t.LocalHint = "Без VPS · ждёт Telegram"
	}
	if t.TGRunning || t.LocalRunning {
		t.Quit = "Выключить и выйти"
	}
	t.Header = "Vetra · " + t.Header
	t.Tip = t.Header
	if t.LocalRunning || f.LocalTelegram.Phase == telegram.Failed {
		t.Tip += "\nTelegram · " + t.LocalHint
	}
	if t.TGRunning || f.Telegram.Phase == telegram.Failed {
		t.Tip += "\nTelegram · " + t.TGHint
	}
	if s.Reason != "" {
		t.Tip += "\n" + s.Reason
	}
	if t.Report.Summary != "" && !t.Checking && !t.Scanning && !f.Repair {
		t.Tip += "\n" + t.Report.Summary + " · " + t.Report.Stamp
	}
	return t
}

// Consent is scoped to the action that was clicked. A stale menu must
// never re-enable either route when the user has just opted out.
func (t trayModel) twitchChange(action int, c core.Config) (core.Config, bool) {
	if !t.CanHD || t.HD != c.TwitchHD || t.TwoK != c.Twitch2K {
		return c, false
	}
	switch {
	case action == trayHDOn && !t.HD:
		c.TwitchHD = true
	case action == trayHDOff && t.HD:
		c.TwitchHD = false
		c.Twitch2K = false
	case action == tray2KOn && t.HD && !t.TwoK:
		c.Twitch2K = true
	case action == tray2KOff && t.HD && t.TwoK:
		c.Twitch2K = false
	default:
		return c, false
	}
	return c, true
}

func (t trayModel) operation(action int) string {
	switch {
	case t.CanPower && action == t.PowerAction:
		switch action {
		case trayEnable:
			return "enable"
		case trayStop:
			return "stop"
		case trayRepair:
			return "repair"
		}
	case action == trayLocalStart && t.LocalCanStart:
		return "telegram-local-start"
	case action == trayLocalStop && t.LocalCanStop:
		return "telegram-local-stop"
	case action == trayTGStart && t.TGCanStart:
		return "telegram-start"
	case action == trayTGStop && t.TGCanStop:
		return "telegram-stop"
	case t.CanCheck && action == trayCheck:
		return "check"
	case t.CanTry && action == trayTryVideo:
		return "try-video"
	case t.CanKeep && action == trayKeepVideo:
		return "keep-video"
	case t.CanSearch && action == traySearch:
		return "search"
	case t.CanCancel && action == trayCancel:
		return "cancel"
	}
	return ""
}
