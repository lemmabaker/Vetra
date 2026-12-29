package main

import (
	"fmt"
	"strings"
	"testing"

	"vetra/internal/core"
)

func activeFrame() frame {
	s := core.EmptyState()
	s.Installed = true
	s.Enabled = true
	s.Phase = "active"
	s.Current = core.Plan{Main: "general", Video: "general-alt14"}
	s.Report = core.Report{Time: 1798448367716, Plan: s.Current}
	for i, key := range []string{"control", "youtube", "image", "video", "discord", "gateway", "media", "roblox", "places", "twitch"} {
		s.Report.Checks = append(s.Report.Checks, core.Check{ID: key, OK: true, MS: 100 + i})
	}
	return frame{State: s}
}
func expectTrayOps(t *testing.T, f frame, expected ...string) {
	t.Helper()
	var actual []string
	model := trayFor(f)
	for _, key := range []int{trayOpen, trayEnable, trayStop, trayCheck, traySearch, trayCancel, trayRepair, traySettings, trayLogin, trayQuit, -1, 42} {
		if op := model.operation(key); op != "" {
			actual = append(actual, op)
		}
	}
	if fmt.Sprint(expected) != fmt.Sprint(actual) {
		t.Fatalf("tray %s/%s busy=%s: want %v, got %v", f.State.Phase, f.State.Stage, f.Busy, expected, actual)
	}
}
func TestTrayColdStart(t *testing.T) {
	f := frame{State: core.EmptyState()}
	expectTrayOps(t, f, "enable", "check")
	m := trayFor(f)
	if !strings.Contains(m.PowerHint, "macOS") || !m.CanLogin || m.Report.Summary != "" || m.Power != "Включить обход" {
		t.Fatal(m)
	}
	f.State.Installed = true
	if trayFor(f).PowerHint != "" {
		t.Fatal("unnecessary second authorization")
	}
	f.State.Report = core.Report{Direct: true, Time: 1798448367716, Checks: []core.Check{{ID: "control", OK: true, MS: 28}, {ID: "discord", Issue: "timeout"}}}
	m = trayFor(f)
	if m.Report.Summary != "Доступно 1 из 2" || !strings.HasPrefix(m.Report.Stamp, "Напрямую") || !strings.Contains(m.Report.Lines[1].Title, "Тайм-аут") {
		t.Fatal(m)
	}
	f.Repair = true
	expectTrayOps(t, f, "repair")
}
func TestTrayActiveAndProgress(t *testing.T) {
	f := activeFrame()
	expectTrayOps(t, f, "stop", "check", "search")
	m := trayFor(f)
	if m.Report.Summary != "Доступно 10 из 10" || m.PowerHint != "General · YouTube ALT14" || !strings.Contains(m.Tip, m.Report.Summary) || !strings.Contains(m.Quit, "Выключить") {
		t.Fatal(m)
	}
	f.State.Stage = "check"
	expectTrayOps(t, f, "stop")
	for _, stage := range []string{"scan", "confirm"} {
		f.State.Stage = stage
		f.State.Attempt = 2
		f.State.Total = 6
		expectTrayOps(t, f, "stop", "cancel")
		m = trayFor(f)
		if !m.Scanning || m.SearchHint != "Вариант 2 из 6" {
			t.Fatal(m)
		}
	}
	f.State.Stage = ""
	f.State.Phase = "paused"
	f.State.Reason = "Включён VPN"
	expectTrayOps(t, f, "stop")
	if !strings.Contains(trayFor(f).Tip, "VPN") {
		t.Fatal("missing pause reason")
	}
	f.State.Phase = "failed"
	f.State.Enabled = false
	expectTrayOps(t, f, "stop", "check")
}
func TestTrayRejectsOverlapsAndStaleActions(t *testing.T) {
	for _, op := range []string{"enable", "repair", "stop", "check", "search", "cancel", "pending", "configure"} {
		f := activeFrame()
		f.Busy = op
		expectTrayOps(t, f)
		if trayFor(f).CanLogin {
			t.Fatal(op)
		}
	}
	for _, phase := range []string{"starting", "stopping"} {
		f := activeFrame()
		f.State.Phase = phase
		expectTrayOps(t, f)
	}
	if trayFor(activeFrame()).operation(trayEnable) != "" || trayFor(frame{State: core.EmptyState()}).operation(trayStop) != "" {
		t.Fatal("stale click toggles the opposite action")
	}
}
func TestTrayReportsOnlyActualChecks(t *testing.T) {
	f := activeFrame()
	f.State.Report.Checks[3] = core.Check{ID: "video", Ignored: true}
	f.State.Report.Checks[2] = core.Check{ID: "image", Code: 429, Issue: "http"}
	f.State.Report.Checks = append(f.State.Report.Checks, core.Check{ID: "site:example.org", Issue: "certificate"}, core.Check{ID: "site:long.long.long.veryveryverylong.example.com", Ignored: true, Issue: "private"})
	m := trayFor(f)
	if m.Report.Summary != "Доступно 8 из 10" || len(m.Report.Lines) != 12 {
		t.Fatal(m.Report)
	}
	for i, words := range map[int]string{2: "HTTP 429", 3: "Исключён", 7: "Запуск Roblox", 8: "Превью плейсов", 9: "Серверы Twitch", 10: "example.org  ·  Сертификат", 11: "…  ·  Пропущен"} {
		if !strings.Contains(m.Report.Lines[i].Title, words) {
			t.Fatal(i, m.Report.Lines[i])
		}
	}
	f.State.Report.Time = 0
	if len(trayFor(f).Report.Lines) > 0 {
		t.Fatal("stale results displayed")
	}
}

func TestTrayHDStatus(t *testing.T) {
	f := activeFrame()
	m := trayFor(f)
	if !m.CanHD || m.HD || m.HDHint != "Выключено" {
		t.Fatal(m)
	}
	f.State.Config.TwitchHD = true
	for mode, label := range map[string]string{"hd": "Список качеств через XBox DNS", "fallback": "XBox DNS недоступен · напрямую", "": "Ожидание запроса Twitch"} {
		f.State.TwitchRoute = mode
		m = trayFor(f)
		if !m.HD || !m.CanHD || m.HDHint != label {
			t.Fatal(m)
		}
	}
	f.State.Stage = "scan"
	if trayFor(f).CanHD {
		t.Fatal("do not interrupt a scan")
	}
}

func TestTray2KConsentAndFallback(t *testing.T) {
	f := activeFrame()
	step := func(action int, allowed, hd, api bool) {
		t.Helper()
		m := trayFor(f)
		c, ok := m.twitchChange(action, f.State.Config)
		if ok != allowed || c.TwitchHD != hd || c.Twitch2K != api {
			t.Fatal(action, ok, c)
		}
		f.State.Config = c
	}
	step(tray2KOn, false, false, false)
	step(trayHDOn, true, true, false)
	step(tray2KOn, true, true, true)
	step(tray2KOn, false, true, true)
	f.State.TwitchRoute = "hd"
	f.State.TwitchAPIRoute = "fallback"
	if !strings.Contains(trayFor(f).HDHint, "напрямую") {
		t.Fatal("API fallback not shown")
	}
	f.State.TwitchAPIRoute = "hd"
	if !strings.Contains(trayFor(f).HDHint, "API через XBox DNS") {
		t.Fatal("2K route missing")
	}
	f.State.Stage = "scan"
	step(tray2KOff, false, true, true)
	f.State.Stage = ""
	step(tray2KOff, true, true, false)
	step(tray2KOn, true, true, true)
	step(trayHDOff, true, false, false)
	step(trayHDOn, true, true, false)
	m := trayFor(f)
	f.State.Config.TwitchHD = false
	if _, ok := m.twitchChange(tray2KOn, f.State.Config); ok {
		t.Fatal("stale 2K action changed consent")
	}
}
