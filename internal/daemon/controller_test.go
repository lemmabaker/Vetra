package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"vetra/internal/core"
	"vetra/internal/packet"
)

type fakeDriver struct {
	live      bool
	starts    []core.Plan
	stopCount int
	failNext  bool
	stopErr   error
}

func (d *fakeDriver) Start(ctx context.Context, n packet.Network, c core.Config, p core.Plan) error {
	d.starts = append(d.starts, p)
	if d.failNext {
		d.failNext = false
		d.live = false
		return errors.New("test engine failed to start")
	}
	d.live = true
	return ctx.Err()
}
func (d *fakeDriver) Alive() bool  { return d.live }
func (d *fakeDriver) Active() bool { return d.live }
func (d *fakeDriver) Stop() error  { d.live = false; d.stopCount++; return d.stopErr }

type mediaDriver struct{ fakeDriver }

func (*mediaDriver) YouTubeRoute() string { return "video-partial" }
func TestVideoNotificationOnlyDuringEnabledSession(t *testing.T) {
	d := &mediaDriver{}
	p := Defaults()
	c := New(p, Deps{Engine: d})
	c.state.Phase = "active"
	c.publish()
	if c.Snapshot().YouTubeRoute != "video-partial" {
		t.Fatal("notification missing")
	}
	c.prefs.Config.DisableYouTubeDNS = true
	c.publish()
	if c.Snapshot().YouTubeRoute != "" {
		t.Fatal("disabled route retained")
	}
	c.prefs.Config.DisableYouTubeDNS = false
	c.state.Phase = "off"
	c.publish()
	if c.Snapshot().YouTubeRoute != "" {
		t.Fatal("stale route")
	}
}
func network() packet.Network {
	return packet.Network{Device: "en0", Gateway: "192.168.10.1", Router: "02:11:22:33:44:55", Local: "192.168.10.42/24"}
}
func report(fail ...string) core.Report {
	var r core.Report
	for _, id := range []string{"control", "youtube", "image", "video", "discord", "media"} {
		r.Checks = append(r.Checks, core.Check{ID: id, OK: !slices.Contains(fail, id), MS: 50})
	}
	return r
}

type harness struct {
	t   *testing.T
	ctx context.Context
	*Controller
	engine   *fakeDriver
	n        packet.Network
	now      time.Time
	saved    Preferences
	failSave bool
}

func setup(t *testing.T, auto bool) *harness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h := &harness{t: t, ctx: ctx, n: network(), now: time.Unix(1_800_000_000, 0), saved: Defaults(), engine: &fakeDriver{}}
	h.saved.Config.Auto = auto
	h.Controller = New(h.saved, Deps{Engine: h.engine, Route: func() packet.Network { return h.n }, Now: func() time.Time { return h.now },
		Save: func(p Preferences) error {
			if h.failSave {
				return errors.New("disk failure")
			}
			h.saved = p
			return nil
		},
		Probe: func(ctx context.Context, ex core.ProbeOptions) (core.Report, error) {
			<-ctx.Done()
			return core.Report{}, ctx.Err()
		}})
	t.Cleanup(func() { cancel(); h.interrupt() })
	return h
}
func (h *harness) do(op string) {
	h.t.Helper()
	if err := h.apply(h.ctx, core.Request{Op: op}); err != nil {
		h.t.Fatalf("%s: %v", op, err)
	}
	h.publish()
}
func (h *harness) tick(d time.Duration) { h.now = h.now.Add(d); h.monitor(h.ctx); h.publish() }
func (h *harness) reply(r core.Report) {
	h.t.Helper()
	if h.cancel == nil {
		h.t.Fatal("no pending probe")
	}
	h.complete(h.ctx, measurement{id: h.generation, report: r})
	h.publish()
}
func (h *harness) beginAuto(fail ...string) {
	h.t.Helper()
	h.do("enable")
	h.reply(report(fail...))
	if h.scan != nil {
		h.t.Fatal("search on first transient error")
	}
	h.tick(6 * time.Second)
	h.reply(report(fail...))
	if h.scan == nil || h.state.Stage != "scan" || h.state.Total > 6 {
		h.t.Fatal("no bounded search")
	}
}
func TestAutomaticRecoveryAndRemember(t *testing.T) {
	h := setup(t, true)
	h.beginAuto("video")
	picked := h.state.Current
	if picked.Main != "general" || picked.Video == "" {
		t.Fatal("unrelated domains changed", picked)
	}
	h.reply(report())
	if h.state.Stage != "confirm" || len(h.saved.Networks) != 0 {
		t.Fatal("early commit")
	}
	h.reply(report())
	if h.scan != nil || h.saved.For(h.n) != picked || !h.state.Report.Healthy() || h.state.Stage != "" {
		t.Fatal("result not committed")
	}
	h.do("stop")
	if h.saved.Enabled || h.engine.live || h.state.Since != 0 || h.state.Phase != "off" {
		t.Fatal("incomplete stop")
	}
	h.do("enable")
	if h.state.Current != picked {
		t.Fatal("did not reuse working plan")
	}
	h.reply(report())
	h.do("forget")
	if len(h.saved.Networks) > 0 {
		t.Fatal("did not forget")
	}
}
func TestInconsistentMeasurementsAndRegressions(t *testing.T) {
	h := setup(t, true)
	h.beginAuto("video", "discord")
	h.reply(report("video"))
	if h.state.Stage != "confirm" {
		t.Fatal("not confirming")
	}
	h.reply(report("discord"))
	if h.state.Attempt != 2 || h.state.Stage != "scan" || len(h.saved.Networks) > 0 {
		t.Fatal("learned inconsistent success")
	}
	h.reply(report("youtube"))
	if h.state.Attempt != 3 {
		t.Fatal("accepted loss of a working service")
	}
	h.reply(report("control"))
	if h.scan != nil || h.state.Current != h.saved.Config.Plan || h.state.Stage != "" {
		t.Fatal("did not stop after losing control")
	}
}
func TestPartialRecoveryAndSeparateSecondPass(t *testing.T) {
	h := setup(t, true)
	h.beginAuto("video", "discord")
	first := h.state.Current
	h.reply(report("video"))
	h.reply(report("video"))
	if h.saved.For(h.n) != first || h.scan == nil || h.scan.pass != 2 || h.state.Current.Main != first.Main || h.state.Current.Video == "" {
		t.Fatal("wrong followup", h.state.Current, first)
	}
	h.do("cancel")
	if h.state.Current != first || h.scan != nil || h.cancel != nil || h.saved.For(h.n) != first {
		t.Fatal("did not restore confirmed plan")
	}
}
func TestRejectStaleAndCancel(t *testing.T) {
	h := setup(t, true)
	h.beginAuto("discord")
	original := h.scan.original
	generation := h.generation
	h.do("cancel")
	if h.state.Current != original || h.cancel != nil || h.scan != nil || h.generation <= generation || !h.engine.live {
		t.Fatal("wrong rollback")
	}
	h.tick(time.Minute)
	if h.cancel != nil {
		t.Fatal("unexpected automatic retry")
	}
	h.do("search")
	h.reply(report("discord"))
	if h.state.Total <= 6 {
		t.Fatal("manual search must cover the catalogue")
	}
	h.do("stop")
	h.tick(time.Hour)
	if h.scan != nil || h.engine.live || h.state.Phase != "off" || h.saved.Enabled {
		t.Fatal("stop raced search")
	}
}
func TestManualModeAndExplicitSearch(t *testing.T) {
	h := setup(t, false)
	h.do("enable")
	for range 4 {
		h.reply(report("youtube"))
		h.tick(5 * time.Minute)
	}
	if len(h.engine.starts) != 1 || h.scan != nil {
		t.Fatal("manual mode changed strategy")
	}
	h.reply(report("youtube"))
	h.do("search")
	h.reply(report("youtube"))
	choice := h.state.Current
	h.reply(report())
	h.reply(report())
	if h.saved.Config.Plan != choice || h.saved.Config.Auto || len(h.saved.Networks) != 0 {
		t.Fatal("did not pin successful manual choice")
	}
}
func TestFailedSearchRollsBackAndAdvances(t *testing.T) {
	h := setup(t, true)
	h.beginAuto("video")
	first := slices.Clone(h.scan.pending)
	for h.scan != nil {
		h.reply(report("video"))
	}
	if h.state.Current != h.saved.Config.Plan || h.state.Stage != "" || len(h.saved.Networks) != 0 {
		t.Fatal("lost original profile")
	}
	h.tick(5 * time.Minute)
	h.reply(report("video"))
	if h.scan != nil {
		t.Fatal("ignored cooldown")
	}
	h.tick(16 * time.Minute)
	h.reply(report("video"))
	if h.scan == nil || slices.Contains(first, h.state.Current) {
		t.Fatal("did not advance the batch")
	}
}
func TestNoInternetAndVPN(t *testing.T) {
	h := setup(t, true)
	h.n = packet.Network{Pause: "VPN"}
	h.do("enable")
	if h.engine.live || h.state.Phase != "paused" || !h.saved.Enabled {
		t.Fatal("active despite VPN")
	}
	h.n = network()
	h.tick(4 * time.Second)
	if !h.engine.live {
		t.Fatal("did not reconnect")
	}
	failed := report("control", "youtube", "image", "video", "discord", "media")
	h.reply(failed)
	h.tick(7 * time.Second)
	h.reply(failed)
	if h.engine.live || h.state.Phase != "paused" || h.scan != nil {
		t.Fatal("missed loss of connectivity")
	}
	h.tick(10 * time.Second)
	if h.engine.live {
		t.Fatal("failed to keep direct access during recovery")
	}
	h.tick(81 * time.Second)
	h.reply(report())
	h.n.Router = "02:aa:bb:cc:dd:ee"
	h.tick(time.Second)
	if h.engine.live || h.state.Phase != "paused" {
		t.Fatal("roaming did not release old route")
	}
	h.tick(4 * time.Second)
	h.reply(report())
	if !h.engine.live || len(h.saved.Networks) != 2 {
		t.Fatal("did not bind to new route")
	}
}
func TestEngineCrashAndSaveFailures(t *testing.T) {
	h := setup(t, true)
	h.failSave = true
	if err := h.apply(h.ctx, core.Request{Op: "enable"}); err == nil || h.engine.live {
		t.Fatal("state applied without persistence")
	}
	h.failSave = false
	h.do("enable")
	h.reply(report())
	h.engine.live = false
	h.tick(time.Second)
	if h.state.Phase != "failed" || h.state.Since != 0 {
		t.Fatal("did not notice crash")
	}
	h.tick(7 * time.Second)
	if !h.engine.live {
		t.Fatal("did not restart")
	}
	h.reply(report())
	old := h.saved.Config
	changed := old
	changed.Voice = !old.Voice
	h.engine.failNext = true
	if err := h.apply(h.ctx, core.Request{Op: "configure", Config: &changed}); err == nil || !h.engine.live || !h.saved.Config.Equal(old) {
		t.Fatal("failed settings persisted")
	}
	h.failSave = true
	if err := h.apply(h.ctx, core.Request{Op: "stop"}); err == nil || h.engine.live {
		t.Fatal("must release rules even on disk failure")
	}
}
func TestRejectBrokenCandidate(t *testing.T) {
	for _, kind := range []string{"network", "save", "engine", "measurement"} {
		t.Run(kind, func(t *testing.T) {
			h := setup(t, true)
			h.beginAuto("image")
			h.reply(report())
			switch kind {
			case "network":
				h.n = packet.Network{Pause: "changed"}
			case "save":
				h.failSave = true
			case "engine":
				h.engine.live = false
			case "measurement":
				h.complete(h.ctx, measurement{err: context.DeadlineExceeded})
			}
			if kind != "measurement" {
				h.reply(report())
			}
			if len(h.saved.Networks) != 0 || h.scan != nil {
				t.Fatal("stored invalid candidate")
			}
			if kind == "save" || kind == "measurement" {
				if h.state.Current != h.saved.Config.Plan || !h.engine.live {
					t.Fatal("incomplete rollback")
				}
			} else if h.engine.live {
				t.Fatal("kept invalid network")
			}
		})
	}
}
func TestHistoryBoundedAndPrivate(t *testing.T) {
	p := Defaults()
	n := network()
	plan := core.Plan{Main: "general-alt2"}
	for i := 1; i <= 16; i++ {
		n.Router = fmt.Sprintf("02:01:02:03:04:%02x", i)
		if !p.remember(n, plan) {
			t.Fatal("not remembered")
		}
	}
	if p.remember(n, plan) || len(p.Networks) != 12 {
		t.Fatal("invalid history length")
	}
	stored, _ := json.Marshal(p)
	for _, s := range []string{n.Device, n.Local, n.Router, n.Gateway} {
		if strings.Contains(string(stored), s) {
			t.Fatal("stored raw network identifier")
		}
	}
	q := Defaults()
	if p.key(n) == q.key(n) {
		t.Fatal("unsalted key")
	}
	if p.For(n) != plan {
		t.Fatal("missing most recent network")
	}
	n.Router = "02:01:02:03:04:01"
	if p.For(n) != p.Config.Plan {
		t.Fatal("oldest not evicted")
	}

}
func TestEventLoopCancellationAndConcurrentReaders(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	done := make(chan error, 1)
	driver := &fakeDriver{}
	var saves int
	c := New(Defaults(), Deps{Engine: driver, Route: network, Save: func(Preferences) error { saves++; return nil }, Probe: func(ctx context.Context, _ core.ProbeOptions) (core.Report, error) {
		arrived <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return report(), nil
	}})
	go func() { done <- c.Run(ctx) }()
	request := func(op string) core.State {
		deadline, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		r := c.Handle(deadline, core.Request{Op: op})
		if r.Error != "" {
			t.Fatal(r.Error)
		}
		return r.State
	}
	if request("enable").Phase != "active" {
		t.Fatal("start failed")
	}
	select {
	case <-arrived:
	case <-time.After(time.Second):
		t.Fatal("probe not running")
	}
	var clients sync.WaitGroup
	for i := 0; i < 8; i++ {
		clients.Add(1)
		go func() {
			defer clients.Done()
			for range 160 {
				s := c.Snapshot()
				if _, err := json.Marshal(s); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	if request("stop").Enabled {
		t.Fatal("stop failed")
	}
	close(release)
	clients.Wait()
	if s := request("status"); s.Phase != "off" || s.Report.Healthy() {
		t.Fatal("stale result reinstated")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown timed out")
	}
	if saves != 2 || driver.live {
		t.Fatal("unexpected mutation", saves)
	}
}

func TestIdleAuditsAndFastCrashDetection(t *testing.T) {
	h := setup(t, true)
	routes := 0
	h.Changes = make(chan struct{})
	h.Route = func() packet.Network { routes++; return h.n }
	h.do("enable")
	h.reply(report())
	for range 20 {
		h.tick(2 * time.Second)
	}
	if routes != 1 {
		t.Fatal("polled route during quiet interval", routes)
	}
	h.tick(6 * time.Second)
	if routes != 2 {
		t.Fatal("safety audit missed", routes)
	}
	h.engine.live = false
	h.tick(time.Second)
	if h.state.Phase != "failed" {
		t.Fatal("crash hidden by audit interval")
	}
}
func TestOffStateCleanupRetry(t *testing.T) {
	h := setup(t, true)
	h.do("enable")
	h.failSave = true
	if err := h.apply(h.ctx, core.Request{Op: "stop"}); err == nil {
		t.Fatal("expected save failure")
	}
	if h.engine.live || !h.stopPending {
		t.Fatal("cleanup not scheduled")
	}
	h.failSave = false
	h.tick(11 * time.Second)
	if h.stopPending || h.saved.Enabled || h.engine.live || h.state.Phase != "off" {
		t.Fatal("left stale enabled preference")
	}
}

func TestOptInDoesNotRestartActiveEngine(t *testing.T) {
	h := setup(t, true)
	cfg := h.prefs.Config
	cfg.Include = []string{"example.org"}
	if err := h.apply(h.ctx, core.Request{Op: "enable", Config: &cfg}); err != nil {
		t.Fatal(err)
	}
	h.reply(report())
	cfg.Watch = []string{"example.org"}
	if err := h.apply(h.ctx, core.Request{Op: "configure", Config: &cfg}); err != nil {
		t.Fatal(err)
	}
	if len(h.engine.starts) != 1 || !h.engine.live || h.state.Stage != "check" || len(h.saved.Config.Watch) != 1 {
		t.Fatal("opt-in cycled packet engine")
	}
}

func TestOwnerMarkerProtectsUnknownData(t *testing.T) {
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "Engine"), 0711); err != nil {
		t.Fatal(err)
	}
	if err := checkOwnerMarker(base, 501, true); err != nil {
		t.Fatal(err)
	}
	if err := checkOwnerMarker(base, 501, false); err == nil {
		t.Fatal("unmarked removal")
	}
	other := filepath.Join(base, "somebody-elses-file")
	if err := os.WriteFile(other, []byte("501"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkOwnerMarker(base, 501, true); err == nil {
		t.Fatal("claimed occupied directory")
	}
	owner := filepath.Join(base, "owner")
	if err := os.Symlink(other, owner); err != nil {
		t.Fatal(err)
	}
	if err := checkOwnerMarker(base, 501, false); err == nil {
		t.Fatal("followed owner symlink")
	}
	if err := os.Remove(owner); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(owner, []byte("501"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkOwnerMarker(base, 502, false); err == nil {
		t.Fatal("owner mismatch")
	}
	if err := checkOwnerMarker(base, 501, false); err != nil {
		t.Fatal(err)
	}
}

func TestBackgroundPrivacyKeepsLocalSupervisionAndManualChecks(t *testing.T) {
	h := setup(t, true)
	ch := make(chan core.ProbeOptions, 6)
	h.Deps.Probe = func(ctx context.Context, o core.ProbeOptions) (core.Report, error) {
		ch <- o
		<-ctx.Done()
		return core.Report{}, ctx.Err()
	}
	expect := func(only bool) {
		t.Helper()
		select {
		case o := <-ch:
			if o.ProfileOnly != only {
				t.Fatal("wrong check scope", o)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("missing probe")
		}
	}
	h.do("enable")
	expect(true)
	cfg := h.prefs.Config
	cfg.DisableHealth = true
	if err := h.apply(h.ctx, core.Request{Op: "configure", Config: &cfg}); err != nil {
		t.Fatal(err)
	}
	h.tick(15 * time.Minute)
	if len(h.engine.starts) != 1 || h.cancel != nil || h.state.Stage != "" || len(ch) != 0 {
		t.Fatal("background activity after opt-out")
	}
	h.do("check")
	expect(false)
	h.reply(report())
	h.do("search")
	expect(true)
	h.reply(report())
	h.tick(30 * time.Minute)
	if h.cancel != nil || len(ch) != 0 {
		t.Fatal("manual actions re-enabled background checks")
	}
	h.engine.live = false
	h.tick(time.Second)
	if h.state.Phase == "active" {
		t.Fatal("local supervision disabled")
	}
}

type kickDriver struct {
	fakeDriver
	route string
}

func (d *kickDriver) KickRoute() string { return d.route }
func TestKickOnlyDuringActiveDelivery(t *testing.T) {
	d := &kickDriver{route: "armed"}
	c := New(Defaults(), Deps{Engine: d})
	for _, phase := range []string{"off", "starting", "paused", "failed", "active", "stopping"} {
		c.state.Phase = phase
		c.publish()
		if (c.Snapshot().KickRoute == "armed") != (phase == "active") {
			t.Fatal("stale listener", phase)
		}
	}
	d.route = "busy"
	c.state.Phase = "active"
	c.publish()
	if c.Snapshot().KickRoute != "busy" {
		t.Fatal("port conflict missing")
	}
	c.prefs.Config.DisableKick = true
	c.publish()
	if c.Snapshot().KickRoute != "" {
		t.Fatal("opt out ignored")
	}
}
