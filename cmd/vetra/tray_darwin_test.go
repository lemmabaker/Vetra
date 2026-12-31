package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"vetra/internal/core"
	"vetra/internal/kick"
	"vetra/internal/local"
	"vetra/internal/telegram"
)

// AppKit requires the main thread. The child never runs the system service,
// requests authorization, changes login items, or shows a window.
func TestMain(m *testing.M) {
	if os.Getenv("VETRA_DRY_DRAG") == "1" {
		exerciseHeader()
		os.Exit(0)
	}
	if os.Getenv("VETRA_DRY_TRAY") == "1" {
		exerciseNativeTray()
		os.Exit(0)
	}
	os.Exit(m.Run())
}
func TestAppKitMenu(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "VETRA_DRY_TRAY=1")
	data, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(data), "OK AppKit tray, window count 0") {
		t.Fatalf("%v: %s", err, data)
	}
	t.Log(strings.TrimSpace(string(data)))
}

type modelBridge struct {
	mu    sync.Mutex
	state frame
	ops   chan string
}

func (b *modelBridge) handle(x command) frame {
	b.mu.Lock()
	defer b.mu.Unlock()
	if x.Op == "status" {
		return b.state
	}
	b.ops <- x.Op
	return b.state
}
func (b *modelBridge) set(f frame) { b.mu.Lock(); b.state = f; b.mu.Unlock() }
func assertMenu(ok bool, label string) {
	if !ok {
		panic(label)
	}
}
func exerciseNativeTray() {
	_, err := purego.Dlopen("/System/Library/Frameworks/Cocoa.framework/Cocoa", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}
	pool := send(class("NSAutoreleasePool"), "new")
	defer send(pool, "drain")
	b := &modelBridge{ops: make(chan string, 12)}
	d := &desktop{bridge: b, uiTest: true}
	d.app = send(class("NSApplication"), "sharedApplication")
	send(d.app, "setActivationPolicy:", 2)
	d.installDelegate()
	bar := send(class("NSStatusBar"), "systemStatusBar")
	d.status = send(bar, "statusItemWithLength:", float64(-2))
	send(d.status, "setVisible:", false)
	defer send(bar, "removeStatusItem:", d.status)
	d.button = send(d.status, "button")
	d.makeTray()
	// Use a private notification center to exercise the real observer
	// without broadcasting a synthetic workspace change to the session.
	center := send(class("NSNotificationCenter"), "new")
	defer send(center, "release")
	d.followMenuSpace(center)
	defer send(center, "removeObserver:", d.delegate)
	top := d.tray.root
	assertMenu(top != 0 && send(d.status, "menu") == top, "status button is not attached")
	assertMenu(!nativeBool(top, "autoenablesItems"), "system validation overrides state")
	noPanel := func() {
		assertMenu(d.window == 0 && d.web == 0 && !d.ready && d.pending == "", "unexpected window or page change")
	}
	f := frame{State: core.EmptyState()}
	set := func(snapshot frame) {
		b.set(snapshot)
		d.render(snapshot)
		noPanel()
	}
	visible := func(i id) bool { return i != 0 && !nativeBool(i, "isHidden") }
	enabled := func(i id) bool { return visible(i) && nativeBool(i, "isEnabled") }
	title := func(i id) string { return read(send(i, "title")) }
	set(f)
	assertMenu(enabled(d.tray.updates) && title(d.tray.updates) == "Проверить обновления…", "update entry")
	f.Update = updateFrame{updatePreferences: updatePreferences{Latest: "2.0.0"}}
	set(f)
	assertMenu(enabled(d.tray.updateActions[trayDownload]) && !visible(d.tray.updateActions[trayInstall]), "no unsolicited installation")
	f.Update.Phase = "downloading"
	f.Update.Percent = 37
	set(f)
	assertMenu(!enabled(d.tray.updates) && strings.Contains(title(d.tray.updates), "37%") && enabled(d.tray.updateActions[trayCancelDownload]), "download progress")
	f.Update.Phase = "ready"
	set(f)
	assertMenu(enabled(d.tray.updateActions[trayInstall]) && !visible(d.tray.updateActions[trayDownload]), "verified package")
	f.Update = updateFrame{}
	set(f)
	assertMenu(enabled(d.tray.power[trayEnable]) && !visible(d.tray.power[trayStop]) && enabled(d.tray.check) && !visible(d.tray.report) && !enabled(d.tray.search), "cold start controls")
	run := send(class("NSRunLoop"), "currentRunLoop")
	wait := func(done func() bool) {
		deadline := time.Now().Add(10 * time.Second)
		for !done() && time.Now().Before(deadline) {
			send(run, "runUntilDate:", send(class("NSDate"), "dateWithTimeIntervalSinceNow:", 0.012))
		}
		assertMenu(done(), "run loop did not finish")
	}
	// Exercise the real status button host, its NSMenu delegate and the
	// reopen callback without displaying anything in the user's session.
	host := send(d.button, "window")
	assertMenu(host != 0 && !nativeBool(host, "canBecomeKeyWindow") && !nativeBool(host, "canBecomeMainWindow"), "status button can take focus")
	const expected = 1<<1 | 1<<3 | 1<<6 | 1<<8 | 1<<18
	assertMenu(send(host, "collectionBehavior") == expected && expected&desktopBehavior == 0, "menu and panel Space policies")
	initialLevel := send(host, "level")
	initialKey := send(d.app, "keyWindow")
	initialActive := nativeBool(d.app, "isActive")
	for _, fallback := range []uint64{1 << 8, 1<<0 | 1<<8, 0} {
		send(host, "setCollectionBehavior:", fallback)
		send(d.button, "setRefusesFirstResponder:", false)
		send(center, "postNotificationName:object:", text("NSWorkspaceActiveSpaceDidChangeNotification"), id(0))
		assertMenu(send(host, "collectionBehavior") == expected && nativeBool(d.button, "refusesFirstResponder"), "button belongs to the previous Space")
		assertMenu(nativeBool(d.button, "isEnabled") && send(d.status, "menu") == top && !d.loading, "Space change detached menu or polled service")
		send(d.delegate, "menuNeedsUpdate:", top)
		send(d.delegate, "menuWillOpen:", top)
		assertMenu(d.tray.tracking && send(host, "collectionBehavior") == expected, "menu lost its Space policy")
		send(d.delegate, "menuDidClose:", d.tray.results)
		assertMenu(d.tray.tracking, "submenu closed the root")
		for _, visible := range []bool{false, true} {
			assertMenu(!nativeBool(d.delegate, "applicationShouldHandleReopen:hasVisibleWindows:", d.app, visible), "AppKit default reopen not suppressed")
			noPanel()
		}
		wait(func() bool { return !d.loading })
		send(d.delegate, "menuDidClose:", top)
		assertMenu(!d.tray.tracking && len(b.ops) == 0, "menu dismissal issued an action")
		assertMenu(send(host, "level") == initialLevel && send(d.app, "keyWindow") == initialKey && nativeBool(d.app, "isActive") == initialActive, "menu changed focus")
		noPanel()
	}
	fmt.Println("OK Space changes, native menu open, refresh, nested close, reopen guard, dismissal, no activation")
	click := func(i id, name string, reply frame) {
		assertMenu(enabled(i), "item unavailable: "+name)
		assertMenu(send(i, "target") == d.delegate, "missing delegate")
		b.set(reply)
		m := send(i, "menu")
		idx := int(send(m, "indexOfItem:", i))
		assertMenu(idx >= 0, "missing native action")
		send(m, "performActionForItemAtIndex:", idx)
		wait(func() bool { return !d.inflight && len(b.ops) > 0 })
		assertMenu(<-b.ops == name, "wrong action: "+name)
		noPanel()
		fmt.Println("native", name, "->", title(d.tray.header))
	}
	assertMenu(enabled(d.tray.kickToggle) && send(d.tray.kickToggle, "state") == 1 && title(d.tray.kickInfo) == "Ждёт включения обхода", "default Kick background switch")
	ka := kickDetails()
	assertMenu(send(ka, "accessoryView") == 0 && send(send(ka, "buttons"), "count") == 2 && strings.Contains(read(send(ka, "informativeText")), "web.kick.com"), "Kick information must not request input")
	send(ka, "release")
	without := f
	without.State.Config.DisableKick = true
	click(d.tray.kickToggle, "configure", without)
	assertMenu(send(d.tray.kickToggle, "state") == 0 && title(d.tray.kickInfo) == "Маршрут через Nym выключен", "Kick opt-out")
	click(d.tray.kickToggle, "configure", f)
	armed := f
	armed.State.Enabled, armed.State.Phase, armed.State.KickRoute = true, "active", "armed"
	set(armed)
	assertMenu(kickActive(armed) && !kickActive(f), "lease gating")
	// Verify the actual asynchronous panel lifecycle with an offline
	// callback in place of the real service. No network or browser access.
	started := make(chan struct{}, 2)
	stopped := make(chan struct{}, 2)
	startRoute := func(ctx context.Context, notify func(kick.Status)) error {
		started <- struct{}{}
		notify(kick.Status{})
		<-ctx.Done()
		stopped <- struct{}{}
		return nil
	}
	d.manageKick(startRoute)
	wait(func() bool { return len(started) == 1 && d.kick != nil && !d.kick.attaching })
	first := d.kick
	for range 10 {
		d.manageKick(startRoute)
	}
	assertMenu(d.kick == first && len(started) == 1, "poll restarted active listener")
	set(f)
	d.manageKick(startRoute)
	wait(func() bool { return len(stopped) == 1 && d.kick == nil })
	assertMenu(len(started) == 1, "automatic restart while off")
	set(armed)
	kc, stop := context.WithCancel(context.Background())
	d.kick = &kickSession{cancel: stop}
	d.kickMenu()
	assertMenu(title(d.tray.kickInfo) == "Готово · откройте Kick в браузере", "Kick ready without launching a browser")
	d.kick.status = kick.Status{Attempt: 5}
	d.kickMenu()
	assertMenu(title(d.tray.kickInfo) == "Подключаюсь к Nym · попытка 5…", "Kick retry progress")
	d.kick.status = kick.Status{Online: true}
	d.kickMenu()
	assertMenu(title(d.tray.kickInfo) == "Подключено через Nym", "Kick connected")
	armed.State.KickRoute = "busy"
	set(armed)
	assertMenu(!kickActive(armed) && strings.Contains(title(d.tray.kickInfo), "443"), "Kick endpoint conflict")
	d.closeKick(false)
	assertMenu(kc.Err() != nil, "lease cancellation")
	d.kick = nil
	set(f)
	noPanel()
	fmt.Println("OK one-click Kick, no input, no window, opt-out and cancellation")
	assertMenu(enabled(d.tray.tgSettings) && !visible(d.tray.tgStart) && !visible(d.tray.tgStop), "cold proxy controls")
	assertMenu(enabled(d.tray.localStart) && !visible(d.tray.localOpen) && !visible(d.tray.localDetails), "local startup")
	mt := f
	mt.LocalTelegram.Phase = telegram.Online
	click(d.tray.localStart, "telegram-local-start", mt)
	assertMenu(!visible(d.tray.localStart) && enabled(d.tray.localOpen) && enabled(d.tray.localDetails) && !visible(d.tray.tgOpen), "local controls")
	click(d.tray.localStop, "telegram-local-stop", f)
	assertMenu(!visible(d.tray.localDetails) && !visible(d.tray.localOpen) && visible(d.tray.localStart), "stale local controls")
	server := dummyServer()
	idle := f
	idle.Telegram.Server = &server
	set(idle)
	linked := idle
	linked.Telegram.Phase = telegram.Online
	click(d.tray.tgStart, "telegram-start", linked)
	assertMenu(enabled(d.tray.tgOpen) && enabled(d.tray.tgDetails) && !visible(d.tray.tgStart), "proxy setup controls")
	click(d.tray.tgStop, "telegram-stop", idle)
	assertMenu(!visible(d.tray.tgOpen) && !visible(d.tray.tgDetails), "stale proxy controls")
	set(f)
	// Authorization is simulated at the model boundary. Use the actual NSMenu
	// and the production target, request dispatch and main-thread delivery.
	cancelled := f
	cancelled.Error = sessionError([]byte("(-128)")).Error()
	click(d.tray.power[trayEnable], "enable", cancelled)
	assertMenu(visible(d.tray.message) && strings.Contains(title(d.tray.message), "отменили"), "missing inline cancellation")
	d.tray.feedbackUntil = time.Now().Add(-time.Second)
	set(f)
	assertMenu(!visible(d.tray.message), "stale message")
	logo := send(d.button, "image")
	assertMenu(logo != 0 && nativeBool(logo, "isTemplate") && read(send(d.button, "title")) == "", "missing template logo")
	assertMenu(objc.Send[size](logo, named("size")) == (size{Width: 20, Height: 18}), "unexpected size")
	reps := send(logo, "representations")
	assertMenu(send(reps, "count") == 2, "both menu scales required")
	for i := 0; i < 2; i++ {
		rep := send(reps, "objectAtIndex:", i)
		assertMenu(int(send(rep, "pixelsWide")) == 20*(i+1) && int(send(rep, "pixelsHigh")) == 18*(i+1), "incorrect logo resolution")
	}
	assertMenu(strings.Contains(read(send(d.button, "accessibilityLabel")), "выключен"), "missing state in label")
	direct := f
	direct.State.Report = activeFrame().State.Report
	direct.State.Report.Direct = true
	click(d.tray.check, "check", direct)
	assertMenu(visible(d.tray.report) && !visible(d.tray.message) && strings.Contains(title(d.tray.stamp), "Напрямую"), "direct check")
	active := activeFrame()
	click(d.tray.power[trayEnable], "enable", active)
	assertMenu(enabled(d.tray.power[trayStop]) && !visible(d.tray.power[trayEnable]) && enabled(d.tray.search), "active controls")
	assertMenu(nativeBool(d.tray.report, "isEnabled") && send(d.tray.report, "submenu") == d.tray.results && title(d.tray.report) == "Доступно 10 из 10" && visible(d.tray.rows[9]) && !visible(d.tray.rows[10]) && strings.Contains(title(d.tray.rows[8]), "Превью плейсов"), "report not populated")
	assertMenu(enabled(d.tray.hdOn) && !visible(d.tray.hdOff), "HD requires an explicit menu action")
	tried := active
	tried.State.Stage = "preview"
	tried.State.Current.Video = "stream-1"
	tried.State.TrialUntil = time.Now().Add(90 * time.Second).UnixMilli()
	click(d.tray.videoTrial, "try-video", tried)
	assertMenu(enabled(d.tray.videoKeep) && enabled(d.tray.cancel) && !enabled(d.tray.hd) && !enabled(d.tray.search), "trial controls")
	click(d.tray.videoKeep, "keep-video", active)
	click(d.tray.videoTrial, "try-video", tried)
	click(d.tray.cancel, "cancel", active)
	hd := active
	hd.State.Config.TwitchHD = true
	hd.State.TwitchRoute = "hd"
	click(d.tray.hdOn, "configure", hd)
	assertMenu(enabled(d.tray.hdOff) && !visible(d.tray.hdOn) && send(d.tray.hd, "state") == 1, "HD menu selection")
	assertMenu(enabled(d.tray.api) && !visible(d.tray.apiOff) && send(d.tray.api, "submenu") != 0, "2K requires its own submenu")
	two := hd
	two.State.Config.Twitch2K = true
	two.State.TwitchAPIRoute = "hd"
	click(d.tray.apiOn, "configure", two)
	assertMenu(!visible(d.tray.api) && enabled(d.tray.apiOff) && strings.Contains(title(d.tray.hdScope), "gql.twitch.tv") && strings.Contains(title(d.tray.hdOff), "2K"), "2K scope missing")
	click(d.tray.apiOff, "configure", hd)
	assertMenu(enabled(d.tray.api) && !visible(d.tray.apiOff) && !strings.Contains(title(d.tray.hdScope), "gql.twitch.tv"), "API stayed enabled")
	click(d.tray.hdOff, "configure", active)
	assertMenu(!visible(d.tray.api) && !visible(d.tray.apiOff) && !nativeBool(d.tray.apiOn, "isEnabled"), "2K visible without HD")
	assertMenu(send(d.tray.hd, "state") == 0, "HD menu deselection")
	if responds(d.tray.power[trayStop], "subtitle") {
		assertMenu(read(send(d.tray.power[trayStop], "subtitle")) == "General · YouTube ALT14", "profile subtitle")
	}
	for i := 0; i < int(send(top, "numberOfItems")); i++ {
		child := send(top, "itemAtIndex:", i)
		if visible(child) && !nativeBool(child, "isSeparatorItem") {
			fmt.Println("menu", title(child))
		}
	}
	checking := active
	checking.State.Stage = "check"
	click(d.tray.check, "check", checking)
	assertMenu(!enabled(d.tray.check) && !enabled(d.tray.search), "overlapping requests")
	b.set(active)
	assertMenu(d.pollDelay() == 600*time.Millisecond, "hidden menu check delayed")
	d.schedulePoll()
	wait(func() bool { return d.state.State.Stage == "" && !d.loading })
	d.pollTimer.Stop()
	assertMenu(d.pollDelay() == 15*time.Second, "idle tray still polling rapidly")
	noPanel()
	assertMenu(enabled(d.tray.check), "quiet poll did not restore checks")
	picking := active
	picking.State.Stage = "scan"
	picking.State.Attempt = 1
	picking.State.Total = 5
	click(send(send(d.tray.search, "submenu"), "itemWithTag:", traySearch), "search", picking)
	assertMenu(enabled(d.tray.cancel) && !visible(d.tray.search), "cancel unavailable")
	click(d.tray.cancel, "cancel", active)
	f.State.Installed = true
	click(d.tray.power[trayStop], "stop", f)
	assertMenu(!visible(d.tray.report), "old checks remain after stop")
	f.Repair = true
	set(f)
	assertMenu(enabled(d.tray.power[trayRepair]) && !enabled(d.tray.check), "missing repair")
	f.Repair = false
	click(d.tray.power[trayRepair], "repair", f)
	assertMenu(len(b.ops) == 0, "extra operations")
	assertMenu(send(d.button, "image") == logo, "state replaced the logo")
	set(active)
	assertMenu(send(d.button, "image") == logo && strings.Contains(read(send(d.button, "toolTip")), "включён"), "logo or state lost")
	fmt.Println("OK stable template logo, 20x18pt, 1x and 2x, accessible state")
	if d.pollTimer != nil {
		d.pollTimer.Stop()
	}
	if os.Getenv("VETRA_LIVE_MENU_CHECK") == "1" {
		// This child has the owner UID but is not the authorized menu process.
		// Expect only the three fields used by --status, and no active probes.
		summary, err := local.Call(core.Request{Op: "status"})
		s := summary.State
		assertMenu(err == nil && s.Installed && s.Version == core.Version && s.Phase == "active", "no matching active session")
		assertMenu(len(s.Events) == 0 && len(s.Report.Checks) == 0 && s.Network == "" && s.TwitchRoute == "" && s.TwitchAPIRoute == "" && !s.Config.Twitch2K &&
			len(s.Config.Include) == 0 && len(s.Config.Exclude) == 0 && len(s.Config.Watch) == 0 && !s.Config.TwitchHD &&
			s.Current.Main == "" && s.Config.Plan.Main == "", "sensitive status fields visible")
		_, err = local.Call(core.Request{Op: "check"})
		assertMenu(err != nil, "another process started an active check")
		noPanel()
		fmt.Println("LIVE reduced status, unrelated client denied, no panel")
	}
	alert := proxyAlert("SSH", "Test")
	assertMenu(!nativeBool(alert, "showsSuppressionButton"), "unexpected storage switch")
	remember := rememberSwitch(alert)
	field := accessoryField(alert, true)
	assertMenu(nativeBool(alert, "showsSuppressionButton") && send(remember, "state") == 0 && read(send(remember, "title")) == rememberLabel, "password storage must be opt-in")
	send(remember, "setState:", 1)
	assertMenu(send(remember, "state") == 1, "remember switch cannot be selected")
	assertMenu(nativeBool(field, "isKindOfClass:", class("NSSecureTextField")) &&
		send(send(alert, "window"), "initialFirstResponder") == field &&
		!nativeBool(send(alert, "window"), "isVisible"), "insecure native prompt")
	picker := identityPicker(alert, []string{"SHA256:one", "SHA256:two"})
	assertMenu(send(picker, "numberOfItems") == 2 && send(picker, "indexOfSelectedItem") == 0, "agent menu entries")
	send(picker, "selectItemAtIndex:", 1)
	assertMenu(send(picker, "indexOfSelectedItem") == 1, "agent menu selection")
	send(alert, "release")
	assertMenu(recognizedTelegram("com.tdesktop.Telegram") && !recognizedTelegram("") && !recognizedTelegram("unknown.client"), "URL handler policy")
	noPanel()
	assertMenu(!signedTelegram("/System/Applications/Calculator.app", "com.tdesktop.Telegram"), "unrelated app accepted")
	if os.Getenv("VETRA_CHECK_TELEGRAM_HANDLER") == "1" {
		ws := send(class("NSWorkspace"), "sharedWorkspace")
		handler := send(ws, "URLForApplicationToOpenURL:", send(class("NSURL"), "URLWithString:", text("tg://socks")))
		bundle := read(send(send(class("NSBundle"), "bundleWithURL:", handler), "bundleIdentifier"))
		assertMenu(signedTelegram(read(send(handler, "path")), bundle), "installed Telegram handler not validated")
		cfg := send(class("NSWorkspaceOpenConfiguration"), "configuration")
		send(cfg, "setAllowsRunningApplicationSubstitution:", false)
		assertMenu(!nativeBool(cfg, "allowsRunningApplicationSubstitution"), "target substitution permitted")
		fmt.Println("OK locally installed Telegram signature, no link opened")
	}
	fmt.Println("OK native Telegram controls, secure prompt and link policy")
	fmt.Println("OK AppKit tray, window count 0")
}
