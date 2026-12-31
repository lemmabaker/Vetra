package main

import (
	"context"
	"fmt"
	"time"

	"vetra/internal/core"
	"vetra/internal/update"
)

// AppKit owns this state. Network and filesystem work is serialized through
// one cancellable job, separate from the service health and proxy workers.
type desktopUpdates struct {
	bridge       *bridge
	source       releaseSource
	target       update.Target
	ui           updateFrame
	packageReady update.Package
	cancel       context.CancelFunc
	earliest     time.Time
	replaced     bool
}

func (d *desktop) setupUpdates(b *bridge, exe string) {
	d.updates = &desktopUpdates{bridge: b, source: update.New(), target: update.Installed(exe), earliest: time.Now().Add(10 * time.Second)}
	d.updates.ui = updateFrame{updatePreferences: b.prefs.Updates, Current: core.Version}
}
func (d *desktop) scheduledUpdate() {
	u := d.updates
	if u == nil || d.uiTest || d.inflight || u.ui.working() || u.ui.Phase == "ready" || time.Now().Before(u.earliest) {
		return
	}
	if u.ui.due(time.Now()) {
		u.earliest = time.Now().Add(24 * time.Hour)
		d.runUpdate(updateJob{op: "update-check"}, false)
	}
}
func (d *desktop) refreshUpdate() {
	u := d.updates
	if u == nil {
		return
	}
	f := d.state
	f.Update = u.ui
	f.LocalData = f.LocalData || u.ui.Automatic || u.ui.Attempt > 0
	if d.inflight {
		if u.ui.Phase != "installing" {
			return
		}
		f.Busy = "update-install"
	}
	d.render(f)
}

func (d *desktop) updateAction(op, value string, tray bool) {
	u := d.updates
	if u == nil || d.uiTest || d.inflight {
		return
	}
	if op == "update-cancel" && u.ui.Phase == "downloading" && u.cancel != nil {
		u.cancel()
		return
	}
	if u.ui.working() {
		return
	}
	switch op {
	case "update-install":
		if u.ui.Phase == "ready" {
			d.confirmUpdate()
		}
		return
	case "update-download":
		if u.ui.Latest == "" || u.ui.Phase == "ready" {
			return
		}
	case "update-auto", "update-check":
	default:
		return
	}
	d.runUpdate(updateJob{op: op, value: value, foreground: true}, tray)
}
func (d *desktop) updateQuestion(title, detail, action string) bool {
	a := proxyAlert(title, detail)
	defer send(a, "release")
	send(a, "addButtonWithTitle:", text(action))
	cancel := send(a, "addButtonWithTitle:", text("Позже"))
	send(cancel, "setKeyEquivalent:", text("\x1b"))
	send(d.app, "activateIgnoringOtherApps:", true)
	return send(a, "runModal") == 1000
}
func (d *desktop) updateMessage(title, detail string) {
	a := proxyAlert(title, detail)
	defer send(a, "release")
	send(a, "addButtonWithTitle:", text("OK"))
	send(d.app, "activateIgnoringOtherApps:", true)
	send(a, "runModal")
}

func (d *desktop) runUpdate(job updateJob, tray bool) {
	u := d.updates
	if u.ui.working() {
		return
	}
	old := u.ui
	u.ui.Message = ""
	u.ui.Percent = 0
	switch job.op {
	case "update-check":
		u.ui.Phase = "checking"
	case "update-download":
		u.ui.Phase = "downloading"
	default:
		u.ui.Phase = "saving"
	}
	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel
	d.refreshUpdate()
	progress := func(n int) {
		d.after(func() {
			if ctx.Err() == nil && u.ui.Phase == "downloading" {
				u.ui.Percent = n
				d.refreshUpdate()
			}
		})
	}
	go func() {
		p, pkg, err := u.bridge.runUpdate(ctx, u.source, old.updatePreferences, job, progress)
		foreground, op := job.foreground, job.op
		d.after(func() {
			cancelled := ctx.Err() != nil
			cancel()
			u.cancel = nil
			u.ui = updateFrame{updatePreferences: p, Current: core.Version}
			switch {
			case cancelled:
				u.ui.Message = "Загрузка отменена."
			case err != nil:
				u.ui.Message = err.Error()
			case op == "update-auto":
				u.ui.Message = old.Message
				u.earliest = time.Time{}
			case op == "update-download":
				u.packageReady = pkg
			}
			if u.packageReady.Version() != p.Latest {
				u.packageReady = update.Package{}
			}
			if u.packageReady.Version() != "" {
				u.ui.Phase = "ready"
			}
			d.refreshUpdate()
			if !foreground || cancelled || d.inflight {
				return
			}
			if err != nil {
				if tray {
					d.updateMessage("Обновления Vetra", u.ui.Message)
				}
				return
			}
			switch op {
			case "update-auto":
				if p.due(time.Now()) {
					d.runUpdate(updateJob{op: "update-check", foreground: true}, false)
				}
			case "update-download":
				d.confirmUpdate()
			case "update-check":
				if !tray {
					return
				}
				if p.Latest == "" {
					d.updateMessage("Обновлений нет", "Установлена Vetra "+core.Version+".")
				}
				if u.ui.Phase == "ready" {
					d.confirmUpdate()
				} else if p.Latest != "" && d.updateQuestion("Доступна Vetra "+p.Latest, "Vetra скачает архив с GitHub и проверит подпись. Перед перезапуском появится отдельный запрос.", "Скачать") {
					d.updateAction("update-download", "", true)
				}
			}
		})
	}()
}

func (d *desktop) confirmUpdate() {
	u := d.updates
	if u.ui.Phase != "ready" || d.inflight || !update.IsNewer(u.packageReady.Version(), core.Version) {
		return
	}
	info := "Подпись проверена. Vetra закроется и запустится снова. Настройки сохранятся. Прокси Telegram на время перезапуска остановится. Чтобы включить обход, понадобится подтверждение macOS."
	if !d.updateQuestion("Установить Vetra "+u.packageReady.Version()+"?", info, "Установить и перезапустить") {
		return
	}
	if d.inflight || u.ui.Phase != "ready" {
		return
	}
	d.seq++
	d.inflight = true
	u.ui.Phase = "installing"
	u.ui.Message = ""
	d.refreshUpdate()
	installed := d.state.State.Installed && !d.state.Repair && d.state.State.Version == core.Version
	go func() {
		stopped := false
		err := u.target.Install(context.Background(), u.packageReady, func() error {
			if installed && endSession(false) != nil {
				return errUpdateStop
			}
			u.bridge.proxy.Stop()
			u.bridge.localProxy.Stop()
			stopped = true
			return nil
		})
		if err != nil && stopped {
			u.bridge.resumeProxy()
		}
		d.after(func() {
			if err == nil {
				u.replaced = true
				send(d.app, "terminate:", id(0))
				return
			}
			d.inflight = false
			u.ui.Phase = "ready"
			u.ui.Message = err.Error()
			d.refreshUpdate()
			d.updateMessage("Обновление не завершено", err.Error())
			d.poll()
		})
	}()
}

func (d *desktop) refreshUpdateTray(f frame) {
	t := &d.tray
	u := f.Update
	title := "Проверить обновления…"
	switch u.Phase {
	case "checking":
		title = "Проверяем обновления…"
	case "downloading":
		title = fmt.Sprintf("Загрузка Vetra %s · %d%%", u.Latest, u.Percent)
	case "installing":
		title = "Устанавливаем обновление…"
	}
	send(t.updates, "setTitle:", text(title))
	send(t.updates, "setEnabled:", !u.working() && !d.inflight)
	setHint(t.updates, u.Message)
	action, label := u.trayAction()
	for tag, i := range t.updateActions {
		if action == tag {
			send(i, "setTitle:", text(label))
		}
		send(i, "setEnabled:", action == tag && !d.inflight)
		send(i, "setHidden:", action != tag)
	}
	send(t.quit, "setEnabled:", u.Phase != "installing")
}
