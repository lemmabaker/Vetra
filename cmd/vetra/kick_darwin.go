package main

import (
	"context"
	"strconv"
	"time"

	"vetra/internal/kick"
)

// Every action runs on the main AppKit thread. A change to the main bypass,
// Telegram, or a status refresh must not restart this separate window.
type kickSession struct {
	cancel           context.CancelFunc
	done             chan struct{}
	attempt          int
	running, closing bool
}

func (d *desktop) kickMenu() {
	t := &d.tray
	if t.kickStart == 0 {
		return
	}
	s := d.kick
	send(t.kickStart, "setHidden:", s != nil)
	send(t.kickStop, "setHidden:", s == nil)
	label := "Через Nym · " + kick.Domains()
	stopLabel := "Отменить подключение"
	if s != nil {
		label = "Подключаюсь к Nym · до 55 с…"
		if s.attempt > 1 {
			label = "Подключаюсь к Nym · попытка " + strconv.Itoa(s.attempt) + "…"
		}
		if s.running {
			label = "Kick открыт · через Nym"
			stopLabel = "Закрыть окно Kick"
		}
		if s.closing {
			label = "Завершаю сеанс…"
		}
	}
	send(t.kickInfo, "setTitle:", text(label))
	send(t.kickStop, "setTitle:", text(stopLabel))
	send(t.kickStop, "setEnabled:", s != nil && !s.closing)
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
		} else {
			d.kickMenu()
		}
	}
}

func kickPrompt() id {
	a := proxyAlert("Открыть Kick через Nym?", "Через Nym идут только "+kick.Domains()+". Каталог и входной узел видят ваш IP, выходной — домены и время. Видеосерверы на других доменах видят ваш IP.\n\nДо пяти попыток подключения. Загрузка может занять больше минуты. Пока окно открыто, Nym расходует трафик даже на паузе.\n\nТестовый режим 18+. Не входите в аккаунт. Kick может ограничить доступ за нарушение условий. Оставьте поле пустым для главной страницы.")
	field := accessoryField(a, false)
	send(field, "setPlaceholderString:", text("Название канала или ссылка на Kick"))
	send(field, "setAccessibilityLabel:", text("Канал Kick, необязательно"))
	cancel := send(a, "addButtonWithTitle:", text("Отмена"))
	send(cancel, "setKeyEquivalent:", text("\x1b"))
	send(a, "addButtonWithTitle:", text("Открыть через Nym"))
	send(a, "addButtonWithTitle:", text("О сети Nym…"))
	return a
}

func (d *desktop) openKick() {
	if d.kick != nil || d.uiTest || !kick.Available {
		return
	}
	a := kickPrompt()
	defer send(a, "release")
	send(d.app, "activateIgnoringOtherApps:", true)
	switch send(a, "runModal") {
	case 1002:
		link := send(class("NSURL"), "URLWithString:", text("https://nym.com/docs/developers/exit-security"))
		send(send(class("NSWorkspace"), "sharedWorkspace"), "openURL:", link)
		return
	case 1001:
	default:
		return
	}
	start, err := kick.StartURL(read(send(send(a, "accessoryView"), "stringValue")))
	if err != nil {
		d.updateMessage("Канал Kick", err.Error())
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &kickSession{cancel: cancel, done: make(chan struct{})}
	d.kick = s
	d.kickMenu()
	go func() {
		retry := func(attempt int) {
			d.after(func() {
				if d.kick == s && !s.running && !s.closing {
					s.attempt = attempt
					d.kickMenu()
				}
			})
		}
		err := kick.Run(ctx, start, retry, func() {
			d.after(func() {
				if d.kick == s {
					s.running = true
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
			d.kick = nil
			d.kickMenu()
			if err != nil && (!s.closing || err == kick.ErrCleanup) {
				d.updateMessage("Окно Kick", err.Error())
			}
		})
	}()
}
