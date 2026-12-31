package main

import (
	"context"
	"strconv"
	"time"

	"vetra/internal/core"
	"vetra/internal/kick"
)

// All UI state is confined to the AppKit thread. The listener belongs to the
// current service lease. The Nym child is created only on a real TLS request.
type kickSession struct {
	cancel    context.CancelFunc
	done      chan struct{}
	status    kick.Status
	closing   bool
	attaching bool
}

func kickActive(f frame) bool {
	s := f.State
	return !f.Repair && s.Enabled && s.Phase == "active" && s.KickRoute == "armed" && s.Config.KickAllowed()
}

func kickLabel(f frame, s *kickSession) string {
	cfg := f.State.Config
	switch {
	case cfg.SystemDNSOnly:
		return "Выбран системный DNS"
	case cfg.DisableDirect:
		return "Выключены правила для Kick"
	case cfg.DisableKick:
		return "Маршрут через Nym выключен"
	case !cfg.KickAllowed():
		return "Приоритет у ваших списков сайтов"
	case f.Repair:
		return "Требуется восстановить службу"
	case !f.State.Enabled:
		return "Ждёт включения обхода"
	case f.State.Phase != "active":
		return "Ждёт подключения Vetra"
	case f.State.KickRoute == "busy":
		return "Порт 443 недоступен · без Nym"
	case f.State.KickRoute != "armed":
		return "Нет локального маршрута DNS"
	case s == nil || s.closing || s.attaching:
		return "Подключаю локальный маршрут…"
	case s.status.Err != nil:
		return s.status.Err.Error()
	case s.status.Online:
		return "Подключено через Nym"
	case s.status.Attempt > 1:
		return "Подключаюсь к Nym · попытка " + strconv.Itoa(s.status.Attempt) + "…"
	case s.status.Attempt == 1:
		return "Подключаюсь к Nym · до 24 с…"
	default:
		return "Готово · откройте Kick в браузере"
	}
}

func canChangeKick(f frame) bool {
	s := f.State
	cfg := s.Config
	cfg.DisableKick = false
	return !f.Repair && f.Busy == "" && s.Phase != "starting" && s.Phase != "stopping" && s.Stage == "" && (!s.Config.DisableKick || cfg.KickAllowed())
}

func (d *desktop) kickMenu() {
	t := &d.tray
	if t.kickToggle == 0 {
		return
	}
	f := d.state
	checked := 0
	if !f.State.Config.DisableKick {
		checked = 1
	}
	send(t.kickInfo, "setTitle:", text(kickLabel(f, d.kick)))
	send(t.kickToggle, "setState:", checked)
	send(t.kickToggle, "setEnabled:", !d.inflight && canChangeKick(f))
}
func (d *desktop) toggleKick() {
	if d.inflight || !canChangeKick(d.state) || (!kick.Available && !d.uiTest) {
		return
	}
	cfg := d.state.State.Config
	cfg.DisableKick = !cfg.DisableKick
	d.request(command{Request: core.Request{Op: "configure", Config: &cfg}, kickChange: true})
}

func (d *desktop) closeKick(wait bool) {
	if s := d.kick; s != nil {
		s.closing = true
		s.cancel()
		if wait {
			select {
			case <-s.done:
			case <-time.After(5 * time.Second):
			}
		}
	}
}

// A controller restart may replace the listener between two identical state
// snapshots. Also run this from the cheap polling path in that case.
func (d *desktop) syncKick() {
	defer d.kickMenu()
	if d.uiTest || !kick.Available {
		return
	}
	d.manageKick(kick.Run)
}

func (d *desktop) manageKick(run func(context.Context, func(kick.Status)) error) {
	if !kickActive(d.state) {
		d.closeKick(false)
		return
	}
	if d.kick != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &kickSession{cancel: cancel, done: make(chan struct{}), attaching: true}
	d.kick = s
	go func() {
		err := run(ctx, func(status kick.Status) {
			d.after(func() {
				if d.kick == s && !s.closing {
					s.attaching = false
					s.status = status
					d.kickMenu()
				}
			})
		})
		cancel()
		close(s.done)
		d.after(func() {
			if d.kick != s {
				return
			}
			s.attaching = false
			if err != nil && !s.closing {
				s.status = kick.Status{Err: err}
			} else {
				s.closing = true
			}
			d.kickMenu()
			// A fresh snapshot is necessary even if the new profile has
			// the same name. Avoid looping on an unavailable service.
			delay := 300 * time.Millisecond
			if err != nil && !s.closing {
				delay = 3 * time.Second
			}
			time.AfterFunc(delay, func() {
				d.after(func() {
					if d.kick != s {
						return
					}
					d.kick = nil
					d.kickMenu()
					if kickActive(d.state) {
						d.request(command{Request: core.Request{Op: "status"}})
					}
				})
			})
		})
	}()
}

const kickDisclosure = "При открытии Kick сеть Nym передаёт HTTPS для kick.com и web.kick.com на этом Mac, в том числе при входе в аккаунт. Сертификат проверяет браузер. Видеосерверы на других доменах видят ваш обычный IP."

func kickDetails() id {
	a := proxyAlert("Как работает Kick", kickDisclosure+"\n\nКаталог и входной узел видят ваш IP, выходной узел видит домены и время. Первое подключение может занять больше минуты. Nym расходует трафик и во время паузы. После простоя Vetra отключает Nym.\n\nСвой DNS браузера может обойти маршрут. Условия Kick ограничивают обход региональных запретов. Возможны ограничения аккаунта.")
	close := send(a, "addButtonWithTitle:", text("Готово"))
	send(close, "setKeyEquivalent:", text("\x1b"))
	send(a, "addButtonWithTitle:", text("О сети Nym…"))
	return a
}
func (d *desktop) explainKick() {
	if d.uiTest || !kick.Available {
		return
	}
	a := kickDetails()
	defer send(a, "release")
	send(d.app, "activateIgnoringOtherApps:", true)
	if send(a, "runModal") == 1001 {
		link := send(class("NSURL"), "URLWithString:", text("https://nym.com/docs/developers/exit-security"))
		send(send(class("NSWorkspace"), "sharedWorkspace"), "openURL:", link)
	}
}
