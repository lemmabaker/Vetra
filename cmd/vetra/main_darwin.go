// Vetra uses AppKit and the system WebKit renderer. No server, embedded browser
// runtime, Electron process or remotely served code is involved.
package main

import (
	"encoding/json"
	"fmt"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"structs"
	"sync"
	"time"
	"vetra/internal/core"
	"vetra/internal/kick"
	"vetra/internal/telegram"
	"vetra/internal/update"
)

type id = objc.ID
type sel = objc.SEL
type point struct {
	_    structs.HostLayout
	X, Y float64
}
type size struct {
	_             structs.HostLayout
	Width, Height float64
}
type rect struct {
	_      structs.HostLayout
	Origin point
	Size   size
}

func named(s string) sel               { return objc.RegisterName(s) }
func send(o id, s string, v ...any) id { return o.Send(named(s), v...) }
func class(name string) id             { return id(objc.GetClass(name)) }
func text(s string) id                 { return send(class("NSString"), "stringWithUTF8String:", s) }
func nativeBool(o id, name string, args ...any) bool {
	return o != 0 && objc.Send[bool](o, named(name), args...)
}
func read(s id) string {
	if !nativeBool(s, "isKindOfClass:", class("NSString")) {
		return ""
	}
	return objc.Send[string](s, named("UTF8String"))
}
func responds(obj id, name string) bool {
	return nativeBool(obj, "respondsToSelector:", named(name))
}
func fileURL(path string) id { return send(class("NSURL"), "fileURLWithPath:", text(path)) }
func init()                  { runtime.LockOSThread() }

type desktop struct {
	kick                                       *kickSession
	updates                                    *desktopUpdates
	confirmLaunch                              bool
	proxy                                      *telegram.Controller
	localProxy                                 *telegram.LocalController
	header                                     windowHeader
	app, delegate, window, web, button, status id
	login                                      id
	index                                      string
	bridge                                     interface{ handle(command) frame }
	tray                                       statusMenu
	pollTimer                                  *time.Timer
	state                                      frame
	uiTest, verifyingWindow                    bool
	warningShown, checkingTelegram             bool
	ready                                      bool
	inflight                                   bool
	loading                                    bool
	seq                                        uint64
	pending                                    string
	jobs                                       sync.Mutex
	deliveries                                 []func()
}

func main() {
	// Exit before initializing any UI, credentials, update service or settings.
	if len(os.Args) > 1 && os.Args[1] == kick.AgentFlag {
		os.Exit(kick.Agent())
	}
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	contents := filepath.Dir(filepath.Dir(exe))
	home, err := os.UserHomeDir()
	if err != nil {
		panic(err)
	}
	b := createBridge(filepath.Join(home, "Library/Application Support", core.BundleID), contents)
	if slices.Contains(os.Args, "--doctor") {
		out, err := b.preflight(true)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(out)
		return
	}
	if slices.Contains(os.Args, "--status") {
		f := b.handle(command{Request: core.Request{Op: "status"}})
		fmt.Println(f.State.Phase, "service", f.State.Installed, "version", f.State.Version)
		return
	}
	for _, fw := range []string{"Cocoa", "WebKit", "ServiceManagement"} {
		_, err := purego.Dlopen("/System/Library/Frameworks/"+fw+".framework/"+fw, purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			panic(err)
		}
	}
	pool := send(class("NSAutoreleasePool"), "new")
	defer send(pool, "drain")
	d := &desktop{bridge: b, proxy: &b.proxy, localProxy: &b.localProxy, uiTest: slices.Contains(os.Args, "--ui-check"), index: filepath.Join(contents, "Resources", "web", "index.html")}
	b.prompts = d.telegramHooks()
	b.askPassword = d.askSSHPassword
	b.vault = darwinKeychain{}
	if !d.uiTest {
		d.setupUpdates(b, exe)
		d.confirmLaunch = len(os.Args) == 2 && os.Args[1] == "--update-launch"
	}
	if d.uiTest {
		time.AfterFunc(28*time.Second, func() { fmt.Fprintln(os.Stderr, "WebKit initialization timed out"); os.Exit(1) })
	}
	d.app = send(class("NSApplication"), "sharedApplication")
	send(d.app, "setActivationPolicy:", 1)
	d.installDelegate()
	send(d.app, "setDelegate:", d.delegate)
	if !d.uiTest && !d.confirmLaunch {
		b.resumeProxy()
	}
	send(d.app, "run")
}
func (d *desktop) installDelegate() {
	methods := []objc.MethodDef{
		{Cmd: named("applicationShouldTerminate:"), Fn: func(id, sel, id) uintptr {
			if u := d.updates; u != nil && u.ui.Phase == "installing" && !u.replaced {
				return 0
			}
			return 1
		}},
		{Cmd: named("applicationWillTerminate:"), Fn: func(id, sel, id) {
			d.closeKick(true)
			if u := d.updates; u != nil {
				if u.replaced {
					return
				}
				if u.cancel != nil {
					u.cancel()
				}
			}
			if d.localProxy != nil {
				d.localProxy.Stop()
			}
			if d.proxy != nil {
				d.proxy.Stop()
			}
			if !d.uiTest && d.state.State.Installed && !d.state.Repair {
				_ = endSession(false)
			}
		}},
		{Cmd: named("applicationDidFinishLaunching:"), Fn: func(id, sel, id) { d.start() }},
		{Cmd: named("applicationShouldHandleReopen:hasVisibleWindows:"), Fn: func(_ id, _ sel, _ id, _ bool) bool {
			// Spotlight and Finder are handled here. Don't let AppKit also
			// order windows while the user is tracking the status menu.
			if !d.tray.tracking {
				d.show("")
			}
			return false
		}},
		{Cmd: named("applicationShouldTerminateAfterLastWindowClosed:"), Fn: func(id, sel, id) bool { return false }},
		{Cmd: named("windowDidChangeOcclusionState:"), Fn: func(id, sel, id) {
			if d.web != 0 && d.ready {
				d.syncPanelVisibility()
			}
		}},
		{Cmd: named("traySpaceChanged:"), Fn: func(id, sel, id) {
			if nativeBool(class("NSThread"), "isMainThread") {
				configureStatusButton(d.button)
			} else {
				d.after(func() { configureStatusButton(d.button) })
			}
		}},
		{Cmd: named("menuWillOpen:"), Fn: func(_ id, _ sel, m id) {
			if m == d.tray.root {
				d.tray.tracking = true
				send(d.app, "preventWindowOrdering")
			}
		}},
		{Cmd: named("menuDidClose:"), Fn: func(_ id, _ sel, m id) {
			if m == d.tray.root {
				d.tray.tracking = false
			}
		}},
		{Cmd: named("menuNeedsUpdate:"), Fn: func(_ id, _ sel, m id) {
			// Never wait on the local service in the menu tracking loop.
			if m == d.tray.root && !d.inflight && !d.loading {
				d.request(command{Request: core.Request{Op: "status"}})
			}
		}},
		{Cmd: named("menuClick:"), Fn: func(_ id, _ sel, item id) { d.menuClick(int(send(item, "tag"))) }},
		{Cmd: named("drainQueue:"), Fn: func(id, sel, id) { d.drain() }},
		{Cmd: named("userContentController:didReceiveScriptMessage:"), Fn: func(_ id, _ sel, _ id, m id) { d.receive(m) }},
		{Cmd: named("webViewWebContentProcessDidTerminate:"), Fn: func(_ id, _ sel, web id) {
			if web == d.web {
				d.loadPanel()
			}
		}},
	}
	delegate, err := objc.RegisterClass("VetraDesktopDelegate", objc.GetClass("NSObject"), nil, nil, methods)
	if err != nil {
		panic(err)
	}
	d.delegate = send(id(delegate), "new")
}
func (d *desktop) start() {
	if responds(class("SMAppService"), "mainAppService") {
		d.login = send(send(class("SMAppService"), "mainAppService"), "retain")
	}
	d.makeMenu()
	bar := send(class("NSStatusBar"), "systemStatusBar")
	d.status = send(bar, "statusItemWithLength:", float64(-2))
	send(d.status, "retain")
	d.button = send(d.status, "button")
	d.makeTray()
	d.followMenuSpace(send(send(class("NSWorkspace"), "sharedWorkspace"), "notificationCenter"))
	d.render(frame{State: core.EmptyState(), Busy: "pending"})
	if d.uiTest || d.confirmLaunch || (!slices.Contains(os.Args, "--quiet") && !loginStart()) {
		d.show("")
	}
	d.poll()
}
func loginStart() bool {
	events := send(class("NSAppleEventManager"), "sharedAppleEventManager")
	event := send(events, "currentAppleEvent")
	// keyAEPropData ('prdt') can hold typeType 'lgit' for a login launch.
	desc := send(event, "paramDescriptorForKeyword:", uint32(0x70726474))
	return uint32(send(desc, "enumCodeValue")) == 0x6c676974
}

// AppKit's fullScreenAuxiliary lets a menu app join another app's
// full-screen Space, including an existing Split View. The panel is an
// independent, managed window. Never move it to the caller's Space.
const (
	windowManaged         uint64 = 1 << 2
	windowFullScreenNone  uint64 = 1 << 9
	windowDisallowsTiling uint64 = 1 << 12
	windowPrimary         uint64 = 1 << 16
	desktopBehavior              = windowManaged | windowFullScreenNone | windowDisallowsTiling | windowPrimary
)

func configureDesktopWindow(w id) {
	send(w, "setLevel:", int64(0))
	send(w, "setCollectionBehavior:", desktopBehavior)
	send(w, "setRestorable:", false)
}

func desktopWindowOK(w id) bool {
	return w != 0 && uint64(send(w, "collectionBehavior")) == desktopBehavior &&
		send(w, "level") == 0 && !nativeBool(w, "isRestorable") &&
		uint64(send(w, "styleMask"))&(1<<14) == 0
}

func (d *desktop) buildWindow() {
	bounds := rect{Size: size{Width: 820, Height: 604}}
	style := uint64(1 | 2 | 4 | 8 | 1<<15)
	d.window = send(send(class("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:", bounds, style, 2, false)
	send(d.window, "setDelegate:", d.delegate)
	send(d.window, "setTitle:", text("Vetra"))
	send(d.window, "setTitlebarAppearsTransparent:", true)
	send(d.window, "setTitleVisibility:", 1)
	send(d.window, "setReleasedWhenClosed:", false)
	send(d.window, "setContentMinSize:", size{Width: 635, Height: 532})
	send(d.window, "setContentMaxSize:", size{Width: 1120, Height: 900})
	configureDesktopWindow(d.window)
	send(d.window, "center")
	if !d.uiTest {
		send(d.window, "setFrameAutosaveName:", text("VetraMain"))
	}
	config := send(class("WKWebViewConfiguration"), "new")
	send(config, "setWebsiteDataStore:", send(class("WKWebsiteDataStore"), "nonPersistentDataStore"))
	scripts := send(config, "userContentController")
	send(scripts, "addScriptMessageHandler:name:", d.delegate, text("vetra"))
	send(scripts, "addScriptMessageHandler:name:", d.delegate, text("vetraHeader"))
	send(send(config, "preferences"), "setJavaScriptCanOpenWindowsAutomatically:", false)
	d.web = send(send(class("WKWebView"), "alloc"), "initWithFrame:configuration:", bounds, config)
	send(config, "release")
	send(d.web, "setNavigationDelegate:", d.delegate)
	send(d.web, "setAutoresizingMask:", uint64(2|16))
	d.header.install(d.window, d.web, bounds)
	send(d.web, "release")
	d.loadPanel()
}
func (d *desktop) loadPanel() {
	d.header.reset()
	d.ready = false
	send(d.web, "loadFileURL:allowingReadAccessToURL:", fileURL(d.index), fileURL(filepath.Dir(d.index)))
	if !d.uiTest {
		time.AfterFunc(14*time.Second, func() { d.after(d.checkPanel) })
	}
}
func (d *desktop) checkPanel() {
	if d.ready || d.warningShown || d.window == 0 || !nativeBool(d.window, "isVisible") {
		return
	}
	d.warningShown = true
	alert := send(class("NSAlert"), "new")
	defer send(alert, "release")
	send(alert, "setMessageText:", text("Не удалось открыть панель Vetra"))
	send(alert, "setInformativeText:", text("Проверьте, что приложение полностью распаковано и находится в папке «Программы». Можно повторить загрузку окна."))
	send(alert, "addButtonWithTitle:", text("Повторить"))
	send(alert, "addButtonWithTitle:", text("Закрыть окно"))
	result := send(alert, "runModal")
	d.warningShown = false
	if d.ready {
		return
	}
	if result == 1000 {
		d.loadPanel()
	} else {
		send(d.window, "orderOut:", id(0))
	}
}
func (d *desktop) show(page string) {
	creating := d.window == 0
	if creating {
		d.buildWindow()
	}
	// Order the window on its desktop before activating the app. This also
	// covers reopening from Spotlight and Settings in the menu bar.
	if nativeBool(d.window, "isMiniaturized") {
		send(d.window, "deminiaturize:", id(0))
	}
	send(d.window, "makeKeyAndOrderFront:", id(0))
	send(d.app, "activateIgnoringOtherApps:", true)
	if page != "" {
		d.pending = page
	}
	if d.ready {
		d.request(command{Request: core.Request{Op: "ready"}})
	} else if !creating && !d.uiTest {
		time.AfterFunc(15*time.Second, func() { d.after(d.checkPanel) })
	}
}
func (d *desktop) after(job func()) {
	d.jobs.Lock()
	d.deliveries = append(d.deliveries, job)
	d.jobs.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := send(class("NSAutoreleasePool"), "new")
	send(d.delegate, "performSelectorOnMainThread:withObject:waitUntilDone:", named("drainQueue:"), id(0), false)
	send(pool, "drain")
}
func (d *desktop) drain() {
	d.jobs.Lock()
	list := d.deliveries
	d.deliveries = nil
	d.jobs.Unlock()
	for _, f := range list {
		f()
	}
}
func (d *desktop) poll() {
	d.scheduledUpdate()
	if !d.inflight && !d.loading {
		d.request(command{Request: core.Request{Op: "status"}})
	}
	d.schedulePoll()
}
func (d *desktop) panelVisible() bool {
	const visible = 1 << 1 // NSWindowOcclusionStateVisible
	return d.window != 0 && nativeBool(d.window, "isVisible") && uint64(send(d.window, "occlusionState"))&visible != 0
}
func (d *desktop) syncPanelVisibility() {
	visible := d.panelVisible()
	js := fmt.Sprintf("window.vetraVisibility?.(%t)", visible)
	send(d.web, "evaluateJavaScript:completionHandler:", text(js), id(0))
	if d.pollTimer == nil || d.uiTest {
		return
	}
	// A covered window can spend up to 15 s between idle checks. Refresh on
	// return without re-opening the panel or interrupting a pending command.
	if visible && !d.inflight && !d.loading {
		d.request(command{Request: core.Request{Op: "status"}})
	}
	d.schedulePoll()
}
func (d *desktop) pollDelay() time.Duration {
	// A check started in the menu completes asynchronously. Fetch its result
	// promptly even if the user has never opened the main window.
	if d.state.Telegram.Phase == telegram.Connecting || d.state.Telegram.Phase == telegram.Retrying || d.state.State.Stage != "" || d.state.State.Phase == "starting" || d.state.State.Phase == "stopping" {
		return 600 * time.Millisecond
	}
	if d.panelVisible() {
		return 2 * time.Second
	}
	return 15 * time.Second
}
func (d *desktop) schedulePoll() {
	delay := d.pollDelay()
	if d.pollTimer != nil {
		d.pollTimer.Stop()
	}
	d.pollTimer = time.AfterFunc(delay, func() { d.after(d.poll) })
}
func (d *desktop) receive(m id) {
	if send(m, "webView") != d.web {
		return
	}
	info := send(m, "frameInfo")
	if !nativeBool(info, "isMainFrame") {
		return
	}
	u := send(send(info, "request"), "URL")
	if u == 0 {
		u = send(d.web, "URL")
	}
	if !nativeBool(u, "isFileURL") || filepath.Clean(read(send(u, "path"))) != d.index {
		return
	}
	switch read(send(m, "name")) {
	case "vetraHeader":
		d.header.layout(read(send(m, "body")))
		return
	case "vetra":
	default:
		return
	}
	x, err := decode(read(send(m, "body")))
	if err != nil {
		if !d.inflight && !d.uiTest {
			f := d.state
			f.Error = err.Error()
			d.render(f)
		}
		return
	}
	if d.uiTest {
		switch x.Op {
		case "ready":
		case "ui-result":
			if x.Value != "ok" || !d.header.measured || !desktopWindowOK(d.window) {
				fmt.Fprintln(os.Stderr, "WebKit DOM, desktop window, titlebar or bridge check failed")
				os.Exit(1)
			}
			if slices.Contains(os.Args, "--update-launch") {
				update.NotifyReady()
			}
			fmt.Printf("OK AppKit, WebKit, desktop window, draggable header, native bridge, Onest, Telegram MTProto and VPS, update settings, %d profiles and ten standard checks\n", len(core.All))
			os.Exit(0)
		default:
			return
		}
	}
	if d.updates != nil && d.updates.ui.Phase == "installing" {
		return
	}
	switch x.Op {
	case "update-check", "update-auto", "update-download", "update-cancel", "update-install":
		d.updateAction(x.Op, x.Value, false)
		return
	case "remove":
		if d.updates != nil && d.updates.ui.working() {
			d.refreshUpdate()
			return
		}
	case "ui-result":
		if d.confirmLaunch && d.verifyingWindow && x.Value == "ok" {
			d.confirmLaunch = false
			update.NotifyReady()
			d.updates.bridge.resumeProxy()
		}
		return
	case "ready":
		d.ready = true
		if !d.panelVisible() {
			d.syncPanelVisibility()
		}
	case "quit":
		send(d.app, "terminate:", id(0))
		return
	case "settings":
		if responds(class("SMAppService"), "openSystemSettingsLoginItems") {
			send(class("SMAppService"), "openSystemSettingsLoginItems")
		}
		return
	case "telegram-open", "telegram-details":
		d.telegramAction(x.Op == "telegram-details", false)
		return
	case "telegram-local-open", "telegram-local-details":
		d.telegramAction(x.Op == "telegram-local-details", true)
		return
	case "login":
		d.setLogin(x.Value == "on")
		return
	}
	d.request(x)
}
func (d *desktop) setLogin(enable bool) {
	f := d.state
	action := "unregisterAndReturnError:"
	if enable {
		action = "registerAndReturnError:"
	}
	if !responds(d.login, action) || !nativeBool(d.login, action, id(0)) {
		f.Error = "Проверьте разрешение в «Объекты входа и расширения» macOS."
	} else if enable && send(d.login, "status") != 1 {
		f.Notice = "Разрешите запуск в системных настройках macOS."
	}
	d.render(f)
}
func (d *desktop) request(x command) {
	status := x.Op == "status"
	if d.inflight {
		if x.Op == "ready" {
			f := d.state
			f.Busy = "pending"
			f.Profiles = core.All
			d.render(f)
		}
		return
	}
	if x.Op == "enable" && d.state.NeedsApproval && !d.uiTest {
		d.inflight = true
		x.approval = d.firstActivation(d.state.State.Config)
		d.inflight = false
		if x.approval == "" {
			f := d.state
			f.Error = ""
			f.Notice = "Включение отменено."
			d.render(f)
			return
		}
	}
	if status && d.loading {
		return
	}
	if status {
		d.loading = true
	} else {
		d.seq++
		if x.Op != "ready" {
			d.inflight = true
			d.tray.feedback = ""
			f := d.state
			f.Busy = x.Op
			d.render(f)
		}
	}
	seq := d.seq
	go func() {
		f := d.bridge.handle(x)
		d.after(func() {
			if status {
				d.loading = false
			}
			if seq != d.seq {
				return
			}
			d.inflight = false
			if u := d.updates; u != nil {
				if x.Op == "remove" && f.Error == "" {
					u.ui = updateFrame{Current: core.Version}
					u.packageReady = update.Package{}
				}
				f.Update = u.ui
			}
			// The panel has its own clock. Avoid serializing and re-laying
			// out a stable window, and leave an idle menu bar item alone.
			if status && d.pending == "" {
				f.Login = send(d.login, "status") == 1
				if reflect.DeepEqual(f, d.state) && (d.tray.feedback == "" || time.Now().Before(d.tray.feedbackUntil)) {
					if d.kick == nil && kick.Available && kickActive(f) {
						d.syncKick()
					}
					return
				}
			}
			d.render(f)
		})
	}()
}
func (d *desktop) render(f frame) {
	if d.updates != nil {
		f.Update = d.updates.ui
	}
	f.Login = send(d.login, "status") == 1
	d.updateTray(f)
	d.state = f
	d.syncKick()
	d.state.Notice = ""
	d.state.Error = ""
	d.state.Busy = ""
	d.state.Profiles = nil
	if d.pollTimer != nil {
		d.schedulePoll()
	}
	if !d.ready || d.web == 0 || (f.Busy == "" && f.Error == "" && f.Notice == "" && !nativeBool(d.window, "isVisible")) {
		return
	}
	if d.pending != "" {
		f.Page = d.pending
		d.pending = ""
	}
	if len(f.Profiles) > 0 && d.state.State.Version != "" {
		// Keep the entire catalogue in WebKit. Later snapshots are small.
		f.Profiles = core.All
	}
	if f.Theme != "" {
		appearance := id(0)
		if f.Theme == "dark" {
			appearance = send(class("NSAppearance"), "appearanceNamed:", text("NSAppearanceNameDarkAqua"))
		}
		if f.Theme == "light" {
			appearance = send(class("NSAppearance"), "appearanceNamed:", text("NSAppearanceNameAqua"))
		}
		send(d.window, "setAppearance:", appearance)
	}
	data, err := json.Marshal(f)
	if err != nil {
		return
	}
	js := "window.vetraRender(" + string(data) + ")"
	if d.confirmLaunch && !d.verifyingWindow && len(f.Profiles) == len(core.All) {
		d.verifyingWindow = true
		// Report readiness only after the new main panel rendered successfully.
		js += `;if(document.getElementById('power')?.getBoundingClientRect().width>0 &&
            document.getElementById('updateCheck') && frame.update?.current===` + strconv.Quote(core.Version) + `) {
            window.webkit.messageHandlers.vetra.postMessage(JSON.stringify({op:'ui-result',value:'ok'}));
        }`
	}
	if d.uiTest && !d.verifyingWindow && len(f.Profiles) == len(core.All) {
		d.verifyingWindow = true
		// A locked display suspends animation frames. Force layout and wait
		// for the local web font, without relying on a visible refresh cycle.
		js += `;document.fonts.load('14px Onest').then(()=>document.fonts.ready).then(()=>{
            const good=frame.profiles.length===` + fmt.Sprint(len(core.All)) + ` && document.querySelectorAll('.result').length>=10 &&
            ['result-roblox','result-places','result-twitch','disableYouTubeDNS','disableDirect','disablePreviewDNS','twitchHD','twitch2K','externalPreviewDNS','disableHealth','systemDNSOnly','tryVideo','keepTrial','trialClock','telegram','tgConnect','tgHost','tgPort','tgLocal','tgUser','tgOpen'].every(n=>document.getElementById(n)) &&
            document.getElementById('power').getBoundingClientRect().width>0 &&
            document.getElementById('ribbon').getBoundingClientRect().width>0 &&
            [...document.fonts].some(font=>font.family.replace(/["']/g,'')==='Onest' && font.status==='loaded');
            openPage('telegram',true);
            document.getElementById('tgModeLocal').click();
            const localOK=document.getElementById('tgLocalStart').getBoundingClientRect().width>0 &&
              document.getElementById('tgHost').getBoundingClientRect().width===0 &&
              document.getElementById('tgOpen').disabled && !document.querySelector('#tgLocalPane input');
            document.getElementById('tgModeVPS').click();
            const proxyOK=localOK && document.getElementById('tgHost').getBoundingClientRect().width>0 &&
              document.getElementById('tgConnect').getBoundingClientRect().height>0 &&
              document.getElementById('tgOpen').disabled && document.querySelectorAll('#tgForm input').length===4 &&
              document.querySelectorAll('[data-auth][aria-pressed=true]').length===1 &&
              document.getElementById('tgStatus').scrollHeight<=document.getElementById('tgStatus').clientHeight+1;
            openPage('settings',true);
            const updatesOK=document.getElementById('updateCheck').getBoundingClientRect().width>0 &&
              document.getElementById('updateAuto').getAttribute('role')==='switch' &&
              !document.querySelector('#updateRow input') &&
              document.getElementById('about').textContent==='Vetra '+frame.update.current;
            openPage('home',true);
            window.webkit.messageHandlers.vetra.postMessage(JSON.stringify({op:'ui-result',value:good&&proxyOK&&updatesOK?'ok':'fail'}));
        }).catch(()=>window.webkit.messageHandlers.vetra.postMessage(JSON.stringify({op:'ui-result',value:'fail'})))`
	}
	send(d.web, "evaluateJavaScript:completionHandler:", text(js), id(0))
}
