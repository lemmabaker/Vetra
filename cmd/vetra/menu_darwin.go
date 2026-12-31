package main

import (
	"reflect"
	"time"

	"vetra/internal/core"
	"vetra/internal/kick"
)

func menu(name string) id {
	return send(send(class("NSMenu"), "alloc"), "initWithTitle:", text(name))
}
func item(m id, name, action, key string, target id, tag int) id {
	var s sel
	if action != "" {
		s = named(action)
	}
	i := send(send(class("NSMenuItem"), "alloc"), "initWithTitle:action:keyEquivalent:", text(name), s, text(key))
	if target != 0 {
		send(i, "setTarget:", target)
	}
	if tag != 0 {
		send(i, "setTag:", tag)
	}
	send(m, "addItem:", i)
	send(i, "release")
	return i
}
func separator(m id) { send(m, "addItem:", send(class("NSMenuItem"), "separatorItem")) }
func (d *desktop) makeMenu() {
	main := menu("Vetra")
	root := item(main, "Vetra", "", "", 0, 0)
	actions := menu("Vetra")
	item(actions, "Проверить обновления…", "menuClick:", "", d.delegate, trayUpdates)
	item(actions, "Настройки…", "menuClick:", ",", d.delegate, traySettings)
	item(actions, "Проверить сервисы", "menuClick:", "r", d.delegate, trayCheck)
	separator(actions)
	item(actions, "Закрыть окно", "performClose:", "w", 0, 0)
	item(actions, "Выйти из Vetra", "terminate:", "q", 0, 0)
	send(root, "setSubmenu:", actions)
	edit := menu("Правка")
	item(edit, "Отменить", "undo:", "z", 0, 0)
	item(edit, "Вернуть", "redo:", "Z", 0, 0)
	separator(edit)
	item(edit, "Вырезать", "cut:", "x", 0, 0)
	item(edit, "Копировать", "copy:", "c", 0, 0)
	item(edit, "Вставить", "paste:", "v", 0, 0)
	item(edit, "Выделить всё", "selectAll:", "a", 0, 0)
	send(item(main, "Правка", "", "", 0, 0), "setSubmenu:", edit)
	send(d.app, "setMainMenu:", main)
}

// The status menu is owned by AppKit and works even before a window or
// web view has been created. Keep item identities stable during tracking.
type statusMenu struct {
	kickToggle, kickInfo                                                              id
	updates                                                                           id
	updateActions                                                                     map[int]id
	localTitle, localStart, localOpen, localDetails, localStop                        id
	tg, tgStart, tgStop, tgOpen, tgDetails, tgSettings                                id
	tracking                                                                          bool
	videoTrial, videoKeep                                                             id
	root, header, message, check, report, results, stamp, search, cancel, login, quit id
	hd, hdOn, hdOff, api, apiOn, apiOff, hdScope                                      id
	power                                                                             map[int]id
	rows                                                                              []id
	model                                                                             trayModel
	feedback                                                                          string
	feedbackError                                                                     bool
	feedbackUntil                                                                     time.Time
}

func trayIcon(symbol, desc string) id {
	if symbol == "" {
		return 0
	}
	img := send(class("NSImage"), "imageWithSystemSymbolName:accessibilityDescription:", text(symbol), text(desc))
	if img != 0 {
		send(img, "setTemplate:", true)
	}
	return img
}
func addHeader(m id, label string) id {
	h := send(class("NSMenuItem"), "sectionHeaderWithTitle:", text(label))
	send(m, "addItem:", h)
	return h
}
func traySubmenu(parent id, title string) id {
	m := menu(title)
	send(m, "setAutoenablesItems:", false)
	send(parent, "setSubmenu:", m)
	send(m, "release")
	return m
}
func setHint(i id, hint string) {
	if responds(i, "setSubtitle:") {
		var sub id
		if hint != "" {
			sub = text(hint)
		}
		send(i, "setSubtitle:", sub)
	}
	send(i, "setToolTip:", text(hint))
}

// The menu bar button has its own AppKit window. If it was created in
// Split View, a click just after a Space change can return to that Space
// before the menu is drawn. Let the host follow the active Space instead.
// Never apply this behavior to the main panel or combine it with
// canJoinAllSpaces, which is mutually exclusive with moveToActiveSpace.
const (
	windowMoveToActiveSpace      uint64 = 1 << 1
	windowTransient              uint64 = 1 << 3
	windowIgnoresCycle           uint64 = 1 << 6
	windowFullScreenAuxiliary    uint64 = 1 << 8
	windowCanJoinAllApplications uint64 = 1 << 18
	statusBehavior                      = windowMoveToActiveSpace | windowTransient | windowIgnoresCycle |
		windowFullScreenAuxiliary | windowCanJoinAllApplications
)

func configureStatusButton(button id) {
	// Resolve the host on every transition. AppKit may replace it.
	if w := send(button, "window"); w != 0 {
		send(w, "setCollectionBehavior:", statusBehavior)
		send(button, "setRefusesFirstResponder:", true)
		send(button, "setNeedsDisplay:", true)
	}
}

// The observer and its delegate live for the lifetime of the status item.
// No window enumeration or identity of the frontmost application is needed.
func (d *desktop) followMenuSpace(center id) {
	send(center, "addObserver:selector:name:object:", d.delegate, named("traySpaceChanged:"),
		text("NSWorkspaceActiveSpaceDidChangeNotification"), id(0))
	configureStatusButton(d.button)
}

func (d *desktop) makeTray() {
	installMenuLogo(d.button)
	t := &d.tray
	m := menu("Vetra")
	t.root = m
	send(m, "setAutoenablesItems:", false)
	send(m, "setDelegate:", d.delegate)
	add := func(parent id, label, icon, key string, action int) id {
		i := item(parent, label, "menuClick:", key, d.delegate, action)
		if icon != "" {
			send(i, "setImage:", trayIcon(icon, ""))
		}
		return i
	}
	t.header = addHeader(m, "Vetra")
	t.message = item(m, "", "", "", 0, 0)
	send(t.message, "setHidden:", true)
	send(t.message, "setEnabled:", false)
	t.power = map[int]id{
		trayEnable: add(m, "Включить обход", "power", "", trayEnable),
		trayStop:   add(m, "Выключить обход", "power", "", trayStop),
		trayRepair: add(m, "Восстановить службу", "wrench.and.screwdriver", "", trayRepair),
	}
	separator(m)
	t.check = add(m, "Проверить сервисы", "arrow.clockwise", "r", trayCheck)
	t.report = item(m, "Доступность", "", "", 0, 0)
	send(t.report, "setImage:", trayIcon("chart.bar", ""))
	t.results = traySubmenu(t.report, "Доступность")
	t.stamp = addHeader(t.results, "Последняя проверка")
	for range core.BuiltinChecks + core.MaxWatched {
		row := item(t.results, "", "", "", 0, 0)
		send(row, "setEnabled:", false)
		send(row, "setHidden:", true)
		t.rows = append(t.rows, row)
	}
	t.search = item(m, "Подобрать профиль", "", "", 0, 0)
	send(t.search, "setImage:", trayIcon("wand.and.stars", ""))
	sub := traySubmenu(t.search, "Подобрать профиль")
	addHeader(sub, "Соединения могут прерваться")
	add(sub, "Начать подбор", "play", "", traySearch)
	t.videoTrial = add(m, "Проба YouTube на 90 секунд", "play.rectangle", "", trayTryVideo)
	t.videoKeep = add(m, "Оставить профиль YouTube", "checkmark.circle", "", trayKeepVideo)
	t.cancel = add(m, "Отменить подбор", "xmark.circle", "", trayCancel)
	t.tg = item(m, "Telegram", "", "", 0, 0)
	send(t.tg, "setImage:", trayIcon("paperplane", ""))
	tgMenu := traySubmenu(t.tg, "Telegram")
	t.localTitle = addHeader(tgMenu, "Без VPS · MTProto")
	t.localStart = add(tgMenu, "Включить без VPS", "play", "", trayLocalStart)
	t.localOpen = add(tgMenu, "Добавить в Telegram", "paperplane", "", trayLocalOpen)
	t.localDetails = add(tgMenu, "Параметры MTProto…", "key", "", trayLocalDetails)
	t.localStop = add(tgMenu, "Выключить локальный прокси", "stop", "", trayLocalStop)
	separator(tgMenu)
	addHeader(tgMenu, "Свой VPS · SOCKS5")
	t.tgStart = add(tgMenu, "Подключить прокси", "play", "", trayTGStart)
	t.tgOpen = add(tgMenu, "Добавить в Telegram", "paperplane", "", trayTGOpen)
	t.tgDetails = add(tgMenu, "Параметры SOCKS5…", "key", "", trayTGDetails)
	t.tgStop = add(tgMenu, "Отключить прокси", "stop", "", trayTGStop)
	separator(tgMenu)
	t.tgSettings = add(tgMenu, "Настройки Telegram…", "slider.horizontal.3", "", trayTGSettings)
	if kick.Available || d.uiTest {
		k := item(m, "Kick", "", "", 0, 0)
		send(k, "setImage:", trayIcon("play.rectangle.on.rectangle", ""))
		km := traySubmenu(k, "Kick")
		t.kickInfo = addHeader(km, "Ждёт включения обхода")
		t.kickToggle = add(km, "Включать с обходом", "", "", trayKickToggle)
		add(km, "Как работает Kick…", "info.circle", "", trayKickInfo)
		d.kickMenu()
	}
	t.hd = item(m, "Twitch HD", "", "", 0, 0)
	send(t.hd, "setImage:", trayIcon("play.tv", ""))
	hdMenu := traySubmenu(t.hd, "Twitch HD")
	t.hdScope = addHeader(hdMenu, "Только список качеств Twitch")
	addHeader(hdMenu, "XBox DNS временно хранит IP, домен и время")
	t.hdOn = add(hdMenu, "Включить через XBox DNS", "play", "", trayHDOn)
	t.api = item(hdMenu, "Twitch 2K", "", "", 0, 0)
	send(t.api, "setImage:", trayIcon("play.rectangle", ""))
	apiMenu := traySubmenu(t.api, "Twitch 2K")
	addHeader(apiMenu, "Весь API gql.twitch.tv через XBox DNS")
	addHeader(apiMenu, "Провайдер видит IP, домен и время")
	addHeader(apiMenu, "Видео идёт напрямую")
	t.apiOn = add(apiMenu, "Включить 2K", "checkmark", "", tray2KOn)
	t.apiOff = add(hdMenu, "Выключить 2K, оставить HD", "minus.circle", "", tray2KOff)
	t.hdOff = add(hdMenu, "Выключить Twitch HD", "stop", "", trayHDOff)
	separator(m)
	add(m, "Открыть Vetra", "macwindow", "", trayOpen)
	add(m, "Настройки…", "gearshape", ",", traySettings)
	t.login = add(m, "Открывать при входе", "", "", trayLogin)
	t.updates = add(m, "Проверить обновления…", "arrow.triangle.2.circlepath", "", trayUpdates)
	t.updateActions = map[int]id{
		trayDownload:       add(m, "Скачать обновление", "arrow.down.circle", "", trayDownload),
		trayInstall:        add(m, "Установить обновление…", "shippingbox", "", trayInstall),
		trayCancelDownload: add(m, "Отменить загрузку", "xmark.circle", "", trayCancelDownload),
	}
	for _, i := range t.updateActions {
		send(i, "setHidden:", true)
	}
	separator(m)
	t.quit = add(m, "Выйти из Vetra", "rectangle.portrait.and.arrow.right", "q", trayQuit)
	send(d.status, "setMenu:", m)
	send(m, "release")
}
func (d *desktop) updateTray(f frame) {
	t := &d.tray
	if t.root == 0 {
		return
	}
	model := trayFor(f)
	old := t.model
	t.model = model
	send(t.header, "setTitle:", text(model.Header))
	if f.Error != "" || f.Notice != "" {
		t.feedbackError = f.Error != ""
		t.feedback = f.Error
		if !t.feedbackError {
			t.feedback = f.Notice
		}
		t.feedbackUntil = time.Now().Add(45 * time.Second)
	}
	if time.Now().After(t.feedbackUntil) {
		t.feedback = ""
	}
	if t.feedback != "" {
		symbol := "info.circle"
		if t.feedbackError {
			symbol = "exclamationmark.triangle"
		}
		send(t.message, "setImage:", trayIcon(symbol, ""))
		send(t.message, "setTitle:", text(shorten(t.feedback, 44)))
		send(t.message, "setToolTip:", text(t.feedback))
	}
	send(t.message, "setHidden:", t.feedback == "")
	for action, i := range t.power {
		selected := model.PowerAction == action
		send(i, "setHidden:", !selected)
		send(i, "setEnabled:", selected && model.CanPower)
		if selected {
			send(i, "setTitle:", text(model.Power))
			setHint(i, model.PowerHint)
		}
	}
	checkTitle := "Проверить сервисы"
	if model.Checking {
		checkTitle = "Проверяю сервисы…"
	}
	send(t.check, "setTitle:", text(checkTitle))
	send(t.check, "setEnabled:", model.CanCheck)
	if !reflect.DeepEqual(old.Report, model.Report) {
		send(t.report, "setTitle:", text(model.Report.Summary))
		send(t.stamp, "setTitle:", text(model.Report.Stamp))
		for j, i := range t.rows {
			if j >= len(model.Report.Lines) {
				send(i, "setHidden:", true)
				continue
			}
			row := model.Report.Lines[j]
			send(i, "setTitle:", text(row.Title))
			send(i, "setImage:", trayIcon(row.Symbol, ""))
			send(i, "setHidden:", false)
		}
	}
	send(t.report, "setHidden:", len(model.Report.Lines) == 0)
	send(t.search, "setHidden:", model.Scanning || model.Previewing)
	send(t.search, "setEnabled:", model.CanSearch)
	send(t.videoTrial, "setEnabled:", model.CanTry)
	send(t.videoTrial, "setHidden:", model.Scanning)
	send(t.videoKeep, "setHidden:", !model.Previewing)
	send(t.videoKeep, "setEnabled:", model.CanKeep)
	setHint(t.videoKeep, model.TrialHint)
	if model.Previewing {
		send(t.videoTrial, "setTitle:", text("Следующий профиль YouTube"))
		send(t.cancel, "setTitle:", text("Вернуть прежний профиль"))
	} else {
		send(t.videoTrial, "setTitle:", text("Проба YouTube на 90 секунд"))
		send(t.cancel, "setTitle:", text("Отменить подбор"))
	}
	send(t.cancel, "setHidden:", !model.Scanning && !model.Previewing)
	send(t.cancel, "setEnabled:", model.CanCancel)
	setHint(t.cancel, model.SearchHint)
	hint := model.TGHint
	if model.LocalRunning && model.TGRunning {
		hint = "MTProto и VPS"
	} else if model.LocalRunning || f.LocalTelegram.Phase == "failed" || f.Telegram.Server == nil {
		hint = model.LocalHint
	}
	setHint(t.tg, hint)
	send(t.localTitle, "setTitle:", text(model.LocalHint))
	send(t.localStart, "setHidden:", model.LocalRunning)
	send(t.localStart, "setEnabled:", model.LocalCanStart)
	for _, entry := range []id{t.localOpen, t.localDetails, t.localStop} {
		send(entry, "setHidden:", !model.LocalRunning)
		send(entry, "setEnabled:", model.LocalCanStop)
	}
	send(t.tg, "setEnabled:", f.Busy == "")
	send(t.tgStart, "setHidden:", model.TGRunning || f.Telegram.Server == nil)
	send(t.tgStart, "setEnabled:", model.TGCanStart)
	send(t.tgStop, "setHidden:", !model.TGRunning)
	send(t.tgStop, "setEnabled:", model.TGCanStop)
	for _, entry := range []id{t.tgOpen, t.tgDetails} {
		send(entry, "setHidden:", !model.TGActive)
		send(entry, "setEnabled:", model.TGReady)
	}
	if model.LocalRunning && model.TGRunning {
		send(t.tgOpen, "setTitle:", text("Добавить SOCKS5 в Telegram"))
	} else {
		send(t.tgOpen, "setTitle:", text("Добавить в Telegram"))
	}
	setHint(t.hd, model.HDHint)
	send(t.hd, "setEnabled:", model.CanHD)
	scope, off := "Только список качеств Twitch", "Выключить Twitch HD"
	if model.TwoK {
		scope, off = "Список качеств и API gql.twitch.tv", "Выключить HD и 2K"
	}
	send(t.hdScope, "setTitle:", text(scope))
	send(t.hdOff, "setTitle:", text(off))
	send(t.api, "setHidden:", !model.HD || model.TwoK)
	send(t.api, "setEnabled:", model.CanHD && model.HD && !model.TwoK)
	send(t.apiOn, "setEnabled:", model.CanHD && model.HD && !model.TwoK)
	send(t.apiOff, "setHidden:", !model.TwoK)
	send(t.apiOff, "setEnabled:", model.CanHD && model.TwoK)
	send(t.hdOn, "setHidden:", model.HD)
	send(t.hdOff, "setHidden:", !model.HD)
	send(t.hdOn, "setEnabled:", model.CanHD && !model.HD)
	send(t.hdOff, "setEnabled:", model.CanHD && model.HD)
	hdSelected := 0
	if model.HD {
		hdSelected = 1
	}
	send(t.hd, "setState:", hdSelected)
	send(t.login, "setEnabled:", model.CanLogin && d.login != 0)
	selected := 0
	if f.Login {
		selected = 1
	}
	send(t.login, "setState:", selected)
	send(t.quit, "setTitle:", text(model.Quit))
	d.refreshUpdateTray(f)
	tip := model.Tip
	if t.feedback != "" {
		tip += "\n" + t.feedback
	}
	send(d.button, "setToolTip:", text(tip))
	send(d.button, "setAccessibilityLabel:", text(tip))
}
func (d *desktop) menuClick(tag int) {
	if d.updates != nil && d.updates.ui.Phase == "installing" {
		return
	}
	switch tag {
	case trayKickToggle:
		d.toggleKick()
	case trayKickInfo:
		d.explainKick()
	case trayUpdates:
		d.updateAction("update-check", "", true)
	case trayDownload:
		d.updateAction("update-download", "", true)
	case trayInstall:
		d.updateAction("update-install", "", true)
	case trayCancelDownload:
		d.updateAction("update-cancel", "", true)
	case trayOpen:
		d.show("home")
	case traySettings:
		d.show("settings")
	case trayTGSettings:
		if !d.inflight {
			d.show("telegram")
		}
	case trayTGOpen, trayTGDetails:
		if d.tray.model.TGReady {
			d.telegramAction(tag == trayTGDetails, false)
		}
	case trayLocalOpen, trayLocalDetails:
		if d.tray.model.LocalCanStop {
			d.telegramAction(tag == trayLocalDetails, true)
		}
	case trayHDOn, trayHDOff, tray2KOn, tray2KOff:
		cfg, ok := d.tray.model.twitchChange(tag, d.state.State.Config)
		if d.inflight || !ok {
			return
		}
		d.request(command{Request: core.Request{Op: "configure", Config: &cfg}})
	case trayLogin:
		if d.tray.model.CanLogin && d.login != 0 && !d.inflight {
			d.tray.feedback = ""
			d.setLogin(send(d.login, "status") != 1)
		}
	case trayQuit:
		send(d.app, "terminate:", id(0))
	default:
		if op := d.tray.model.operation(tag); op != "" && !d.inflight {
			d.request(command{Request: core.Request{Op: op}})
		}
	}
}
