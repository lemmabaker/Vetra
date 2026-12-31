// Package daemon owns all network changes in one event loop. Worker goroutines
// can only return tagged results. A cancelled operation can never apply a plan.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"vetra/internal/core"
	"vetra/internal/packet"
)

const offlineMessage = "Нет ответа ни от одного сервиса. Временно вернул прямой доступ."

type Driver interface {
	Start(context.Context, packet.Network, core.Config, core.Plan) error
	Stop() error
	Active() bool
	Alive() bool
}
type Deps struct {
	Engine  Driver
	Changes <-chan struct{}
	Route   func() packet.Network
	Probe   func(context.Context, core.ProbeOptions) (core.Report, error)
	Save    func(Preferences) error
	Now     func() time.Time
}
type command struct {
	request core.Request
	reply   chan core.Response
}
type measurement struct {
	id     uint64
	report core.Report
	err    error
}
type trial struct {
	original core.Plan
	baseline core.Report
	first    core.Report
	pending  []core.Plan
	full     bool
	pass     int
	position int
}
type Controller struct {
	Deps
	prefs                             Preferences
	state                             core.State
	network                           packet.Network
	commands                          chan command
	results                           chan measurement
	generation                        uint64
	cancel                            context.CancelFunc
	scan                              *trial
	playback                          *playbackTrial
	purpose                           string
	lastFailure                       core.Report
	cursor                            int
	noNetwork                         int
	checkAfter, scanAfter, retryAfter time.Time
	auditAfter                        time.Time
	stopPending                       bool
	lock                              sync.RWMutex
	published                         core.State
}

func New(p Preferences, d Deps) *Controller {
	if d.Now == nil {
		d.Now = time.Now
	}
	c := &Controller{Deps: d, prefs: p, state: core.EmptyState(), commands: make(chan command), results: make(chan measurement, 8)}
	c.state.Installed = true
	c.state.Current = p.Config.Plan
	c.publish()
	return c
}
func (c *Controller) publish() {
	c.state.Enabled = c.prefs.Enabled
	c.state.Config = c.prefs.Config
	c.state.DNSIssue = ""
	if e, ok := c.Engine.(interface{ DeliveryIssue() string }); ok && c.state.Phase == "active" {
		c.state.DNSIssue = e.DeliveryIssue()
	}
	c.state.KickRoute = ""
	if c.state.Config.KickAllowed() && c.state.Phase == "active" {
		if e, ok := c.Engine.(interface{ KickRoute() string }); ok {
			c.state.KickRoute = e.KickRoute()
		}
	}
	c.state.YouTubeRoute = ""
	if !c.state.Config.DisableYouTubeDNS && c.state.Phase == "active" {
		if e, ok := c.Engine.(interface{ YouTubeRoute() string }); ok {
			c.state.YouTubeRoute = e.YouTubeRoute()
		}
	}
	c.state.TwitchRoute = ""
	c.state.TwitchAPIRoute = ""
	if c.state.Config.TwitchHD && c.state.Phase == "active" {
		if e, ok := c.Engine.(interface{ TwitchRoute() string }); ok {
			c.state.TwitchRoute = e.TwitchRoute()
		}
		if e, ok := c.Engine.(interface{ TwitchAPIRoute() string }); ok && c.state.Config.Twitch2K {
			c.state.TwitchAPIRoute = e.TwitchAPIRoute()
		}
	}
	c.lock.Lock()
	c.published = c.state
	c.lock.Unlock()
}
func (c *Controller) Snapshot() core.State {
	c.lock.RLock()
	defer c.lock.RUnlock()
	return c.published
}
func (c *Controller) Handle(ctx context.Context, r core.Request) core.Response {
	if r.Op == "status" {
		return core.Response{State: c.Snapshot()}
	}
	msg := command{r, make(chan core.Response, 1)}
	select {
	case c.commands <- msg:
		select {
		case out := <-msg.reply:
			return out
		case <-ctx.Done():
		}
	case <-ctx.Done():
	}
	return core.Response{State: c.Snapshot(), Error: "Служба занята. Проверьте состояние через несколько секунд."}
}
func (c *Controller) Run(ctx context.Context) error {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	defer c.interrupt()
	if c.prefs.Enabled {
		c.connect(ctx)
		c.publish()
	}
	for {
		select {
		case <-ctx.Done():
			c.interrupt()
			return c.Engine.Stop()
		case cmd := <-c.commands:
			err := c.apply(ctx, cmd.request)
			c.publish()
			r := core.Response{State: c.Snapshot()}
			if err != nil {
				r.Error = err.Error()
			}
			cmd.reply <- r
		case m := <-c.results:
			if m.id != c.generation {
				continue
			}
			c.complete(ctx, m)
			c.publish()
		case _, ok := <-c.Changes:
			if !ok {
				c.Changes = nil
			}
			c.auditAfter = time.Time{}
			if c.state.Phase == "paused" && c.state.Reason != offlineMessage {
				c.retryAfter = time.Time{}
			}
		case <-tick.C:
			c.monitor(ctx)
			c.publish()
		}
	}
}
func (c *Controller) clearActivity() {
	c.state.Stage = ""
	c.state.Attempt = 0
	c.state.Total = 0
	c.purpose = ""
}
func (c *Controller) interrupt() {
	c.generation++
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	c.scan = nil
	if c.playback != nil {
		c.state.Current = c.playback.original
		c.playback = nil
		c.state.TrialUntil = 0
	}
	c.clearActivity()
}
func (c *Controller) pause(reason string, failed bool, wait time.Duration) {
	c.interrupt()
	if err := c.Engine.Stop(); err != nil {
		reason = err.Error()
		failed = true
	}
	next := "paused"
	if failed {
		next = "failed"
	}
	if c.state.Reason != reason || c.state.Phase != next {
		c.state.Add(reason)
	} else if c.Changes != nil && !failed && wait < 20*time.Second {
		wait = 20 * time.Second
	}
	c.state.Phase = next
	c.state.Reason = reason
	c.state.Since = 0
	c.state.Network = ""
	c.state.Report = core.Report{}
	c.lastFailure = core.Report{}
	c.noNetwork = 0
	c.retryAfter = c.Now().Add(wait)
}
func (c *Controller) connect(ctx context.Context) {
	c.interrupt()
	n := c.Route()
	if !n.Ready() {
		c.pause(n.Pause, false, 3*time.Second)
		return
	}
	c.network = n
	plan := c.prefs.For(n)
	c.state.Phase = "starting"
	c.state.Reason = ""
	c.state.Current = plan
	c.state.Report = core.Report{}
	c.publish()
	if err := c.Engine.Start(ctx, n, c.prefs.Config, plan); err != nil {
		c.pause(err.Error(), true, 30*time.Second)
		return
	}
	c.auditAfter = c.Now().Add(45 * time.Second)
	c.state.Phase = "active"
	c.state.Network = n.Device
	c.state.Since = c.Now().UnixMilli()
	c.state.Add("Включено · " + plan.Title())
	if check, ok := c.Engine.(interface{ DeliveryIssue() string }); ok {
		if problem := check.DeliveryIssue(); problem != "" {
			c.state.Add(problem)
		}
	}
	c.lastFailure = core.Report{}
	c.noNetwork = 0
	c.scanAfter = time.Time{}
	c.cursor = 0
	c.startCheck(ctx, "health")
}
func (c *Controller) monitor(ctx context.Context) {
	now := c.Now()
	if !c.prefs.Enabled {
		if c.stopPending && !now.Before(c.retryAfter) {
			_ = c.apply(ctx, core.Request{Op: "stop"})
		}
		return
	}
	if c.state.Phase != "active" {
		if !now.Before(c.retryAfter) {
			c.connect(ctx)
		}
		return
	}
	if !c.Engine.Alive() {
		c.pause("Ядро или наблюдатель остановились. Повторю подключение.", true, 6*time.Second)
		return
	}
	if c.trialExpired() {
		c.undoVideo(ctx, "Время пробы истекло. Вернул прежний профиль.")
		return
	}
	// With a routing socket, only audit on change or at the safety interval.
	if c.Changes != nil && now.Before(c.auditAfter) && (c.playback != nil || c.prefs.Config.DisableHealth || c.cancel != nil || now.Before(c.checkAfter)) {
		return
	}
	c.auditAfter = now.Add(45 * time.Second)
	path := c.Route()
	if path != c.network {
		reason := path.Pause
		if reason == "" {
			reason = "Сеть изменилась. Подключаюсь заново."
		}
		c.pause(reason, false, 2*time.Second)
		return
	}
	if !c.Engine.Active() {
		c.pause("Ядро остановилось или правила были удалены. Повторю подключение.", true, 6*time.Second)
		return
	}
	if c.playback == nil && !c.prefs.Config.DisableHealth && c.cancel == nil && !now.Before(c.checkAfter) {
		c.startCheck(ctx, "health")
	}
}
func (c *Controller) apply(ctx context.Context, r core.Request) error {
	if r.Config != nil && r.Op != "configure" && r.Op != "enable" {
		return errors.New("Недопустимые параметры команды.")
	}
	if c.playback != nil && r.Op != "stop" {
		if c.trialExpired() {
			c.undoVideo(ctx, "Время пробы истекло. Вернул прежний профиль.")
			return errors.New("Время пробы истекло.")
		}
		switch r.Op {
		case "cancel":
			c.undoVideo(ctx, "Проба отменена. Вернул прежний профиль.")
			return nil
		case "keep-video":
			return c.keepVideo(ctx)
		case "try-video":
			return c.tryVideo(ctx)
		default:
			return errors.New("Сохраните или отмените пробный профиль YouTube.")
		}
	}
	switch r.Op {
	case "try-video":
		return c.tryVideo(ctx)
	case "keep-video":
		return errors.New("Проба уже завершена.")
	case "stop":
		c.interrupt()
		c.state.Phase = "stopping"
		c.publish()
		c.prefs.Enabled = false
		saveErr := c.Save(c.prefs)
		stopErr := c.Engine.Stop()
		c.state.Phase = "off"
		c.state.Network = ""
		c.state.Since = 0
		c.state.Reason = ""
		c.state.Report = core.Report{}
		c.state.Current = c.prefs.Config.Plan
		c.stopPending = false
		if err := errors.Join(saveErr, stopErr); err != nil {
			c.stopPending = true
			c.retryAfter = c.Now().Add(10 * time.Second)
			c.state.Phase = "failed"
			c.state.Reason = err.Error()
			c.state.Add("Ошибка при остановке. " + err.Error())
			return err
		}
		c.state.Add("Выключено. Правила Vetra сняты.")
	case "enable", "configure":
		if r.Op == "configure" && r.Config == nil {
			return errors.New("Нет настроек.")
		}
		next := c.prefs
		if r.Config != nil {
			v, err := r.Config.Validate()
			if err != nil {
				return err
			}
			next.Config = v
		}
		if r.Op == "enable" {
			next.Enabled = true
		}
		if c.state.Phase == "active" && next.Config.Equal(c.prefs.Config) && c.scan == nil {
			return nil
		}
		if err := c.Save(next); err != nil {
			return errors.New("Не удалось сохранить настройки.")
		}
		previous := c.prefs
		wasActive := c.state.Phase == "active"
		c.prefs = next
		// Changing which of the already included sites is checked does not
		// change any packet rules. Keep established connections untouched.
		onlyWatch := previous.Config
		onlyWatch.Watch = next.Config.Watch
		onlyWatch.DisableHealth = next.Config.DisableHealth
		if r.Op == "configure" && wasActive && c.scan == nil && onlyWatch.Equal(next.Config) {
			c.interrupt()
			c.lastFailure = core.Report{}
			c.state.Report = core.Report{}
			c.scanAfter = time.Time{}
			c.cursor = 0
			c.startCheck(ctx, "health")
			return nil
		}
		if next.Enabled {
			c.stopPending = false
			c.connect(ctx)
			if wasActive && c.state.Phase == "failed" && !next.Config.Equal(previous.Config) {
				why := c.state.Reason
				c.prefs = previous
				err := c.Save(previous)
				c.connect(ctx)
				c.state.Add("Новые параметры не запустились. Восстанавливаю предыдущие.")
				return errors.Join(errors.New(why), err)
			}
		} else {
			c.state.Current = next.Config.Plan
			c.state.Report = core.Report{}
		}
	case "cancel":
		if c.scan != nil {
			c.restore(ctx, "Подбор отменён. Вернул прежний профиль.")
		} else {
			c.interrupt()
			c.checkAfter = c.Now().Add(2 * time.Minute)
		}
	case "check", "search":
		if c.state.Phase != "active" {
			return errors.New("Сначала включите Vetra.")
		}
		if c.cancel != nil {
			return errors.New("Проверка уже идёт.")
		}
		c.startCheck(ctx, r.Op)
	case "forget":
		updated := c.prefs
		updated.Networks = nil
		if err := c.Save(updated); err != nil {
			return err
		}
		c.prefs = updated
		c.state.Add("Сохранённые профили сетей сброшены.")
	default:
		return errors.New("Неизвестная команда.")
	}
	return nil
}
func (c *Controller) startCheck(ctx context.Context, purpose string) {
	if purpose == "health" && c.prefs.Config.DisableHealth {
		return
	}
	c.purpose = purpose
	if c.scan == nil {
		c.state.Stage = "check"
	}
	if c.cancel != nil {
		c.cancel()
	}
	c.generation++
	id := c.generation
	job, cancel := context.WithTimeout(ctx, 9*time.Second)
	c.cancel = cancel
	options := c.prefs.Config.Probes()
	// Roblox and Twitch do not affect profile selection. Probe them only
	// when the user explicitly requests a full connectivity check.
	options.ProfileOnly = purpose != "check"
	go func() {
		r, err := c.Probe(job, options)
		select {
		case c.results <- measurement{id, r, err}:
		case <-ctx.Done():
		}
	}()
}
func (c *Controller) complete(ctx context.Context, m measurement) {
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	r := m.report
	r.Plan = c.state.Current
	purpose := c.purpose
	c.checkAfter = c.Now().Add(4 * time.Minute)
	if m.err != nil || len(r.Checks) == 0 {
		if c.scan != nil {
			c.restore(ctx, "Не удалось завершить проверку. Профиль восстановлен.")
			return
		}
		c.clearActivity()
		c.state.Add("Ошибка локальной проверки. Повторю через минуту.")
		c.checkAfter = c.Now().Add(time.Minute)
		return
	}
	if c.scan != nil {
		c.rate(ctx, r)
		return
	}
	c.clearActivity()
	c.state.Report = r
	if !r.Online() {
		c.lastFailure = core.Report{}
		allFailed := true
		for _, entry := range r.Checks {
			if entry.OK {
				allFailed = false
			}
		}
		if allFailed {
			c.noNetwork++
		} else {
			c.noNetwork = 0
		}
		if c.noNetwork >= 2 {
			c.pause(offlineMessage, false, 90*time.Second)
			return
		}
		c.state.Add("Контрольный сайт недоступен. Подбор отложен.")
		c.checkAfter = c.Now().Add(6 * time.Second)
		if !allFailed {
			c.checkAfter = c.Now().Add(2 * time.Minute)
		}
		return
	}
	c.noNetwork = 0
	if r.Healthy() {
		c.checkAfter = c.Now().Add(8 * time.Minute)
		c.cursor = 0
		c.lastFailure = core.Report{}
		if c.prefs.remember(c.network, c.state.Current) {
			if err := c.Save(c.prefs); err != nil {
				c.state.Add("Не удалось запомнить эту сеть.")
			}
		}
		if r.DeliveryFault() {
			c.checkAfter = c.Now().Add(2 * time.Minute)
			if purpose != "health" {
				c.state.Add("Часть проверок Roblox или Twitch не прошла. Профиль остальных сайтов сохранён.")
			}
		} else if purpose != "health" {
			c.state.Add("Все проверяемые адреса ответили. Смена профиля не требуется.")
		}
		return
	}
	if video, other := r.Faults(); !video && !other {
		c.lastFailure = core.Report{}
		if purpose == "search" {
			c.state.Add("Все целевые адреса исключены. Подбор не нужен.")
		}
		return
	}
	if purpose == "search" {
		c.begin(ctx, r, true, 1)
		return
	}
	if purpose != "health" || !c.prefs.Config.Auto {
		return
	}
	if !r.HasRetryableFailure() {
		c.lastFailure = core.Report{}
		return
	}
	repeated := r.RepeatFailure(c.lastFailure)
	first := !c.lastFailure.Online()
	c.lastFailure = r
	if first {
		c.checkAfter = c.Now().Add(5 * time.Second)
	} else if repeated && !c.Now().Before(c.scanAfter) {
		c.begin(ctx, r, false, 1)
	}
}
func (c *Controller) begin(ctx context.Context, r core.Report, full bool, pass int) {
	var candidates []core.Plan
	if full {
		candidates = c.prefs.Config.Candidates(c.state.Current, r, true)
	} else {
		candidates, c.cursor = c.prefs.Config.NextBatch(c.state.Current, r, c.cursor)
	}
	if len(candidates) == 0 {
		return
	}
	c.scan = &trial{original: c.state.Current, baseline: r, pending: candidates, full: full, pass: pass}
	c.state.Total = len(candidates)
	c.state.Add("Подбираю профиль с проверкой доступности.")
	c.scanAfter = c.Now().Add(20 * time.Minute)
	c.tryNext(ctx)
}
func (c *Controller) tryNext(ctx context.Context) {
	t := c.scan
	if t == nil {
		return
	}
	if ctx.Err() != nil {
		return
	}
	if t.position >= len(t.pending) {
		c.restore(ctx, "Улучшений нет. Вернул прежний профиль.")
		return
	}
	if c.Route() != c.network {
		c.pause("Сеть изменилась. Подбор прерван.", false, 2*time.Second)
		return
	}
	plan := t.pending[t.position]
	t.position++
	c.state.Stage = "scan"
	c.state.Attempt = t.position
	c.state.Current = plan
	c.publish()
	if err := c.Engine.Start(ctx, c.network, c.prefs.Config, plan); err != nil {
		c.restore(ctx, "Ошибка запуска пробного профиля. Возвращаю предыдущий.")
		return
	}
	c.startCheck(ctx, "trial")
}
func (c *Controller) rate(ctx context.Context, r core.Report) {
	t := c.scan
	if !r.Online() {
		c.restore(ctx, "Нет контрольного ответа. Подбор остановлен.")
		return
	}
	if !r.Improves(t.baseline) || (c.state.Stage == "confirm" && !r.Confirms(t.first)) {
		c.tryNext(ctx)
		return
	}
	if c.state.Stage != "confirm" {
		t.first = r
		c.state.Stage = "confirm"
		c.startCheck(ctx, "confirm")
		return
	}
	if c.Route() != c.network || !c.Engine.Active() {
		c.pause("Маршрут изменился во время проверки.", false, 3*time.Second)
		return
	}
	next := c.prefs
	if next.Config.Auto {
		next.remember(c.network, r.Plan)
	} else {
		next.Config.Plan = r.Plan
	}
	if err := c.Save(next); err != nil {
		c.restore(ctx, "Не удалось сохранить результат. Прежний профиль восстановлен.")
		return
	}
	c.prefs = next
	c.cursor = 0
	c.state.Add(fmt.Sprintf("Подтверждён профиль %s.", r.Plan.Title()))
	c.state.Report = r
	c.interrupt()
	c.lastFailure = core.Report{}
	if !r.Healthy() && t.pass == 1 {
		c.begin(ctx, r, t.full, 2)
	}
}
func (c *Controller) restore(ctx context.Context, reason string) {
	t := c.scan
	c.interrupt()
	c.checkAfter = c.Now().Add(4 * time.Minute)
	c.state.Current = t.original
	c.state.Report = t.baseline
	if c.Route() != c.network {
		c.pause("Сеть изменилась. Подбор остановлен.", false, 2*time.Second)
		return
	}
	if err := c.Engine.Start(ctx, c.network, c.prefs.Config, t.original); err != nil {
		c.pause(err.Error(), true, 20*time.Second)
		return
	}
	c.state.Add(reason)
}
