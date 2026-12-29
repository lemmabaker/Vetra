package daemon

import (
	"context"
	"errors"
	"time"

	"vetra/internal/core"
)

// A successful site probe cannot tell whether a real video starts. Keep
// playback trials independent from automatic measurements and persistence.
const previewDuration = 90 * time.Second

type playbackTrial struct {
	original core.Plan
	report   core.Report
	until    time.Time
}

func (c *Controller) trialExpired() bool {
	if c.playback == nil {
		return false
	}
	now := c.Now()
	// Also compare wall time so sleeping a Mac does not extend the trial.
	return !now.Before(c.playback.until) || now.UnixMilli() >= c.state.TrialUntil
}

func (c *Controller) tryVideo(ctx context.Context) error {
	if c.state.Phase != "active" || !c.prefs.Enabled || c.scan != nil || c.cancel != nil {
		return errors.New("Дождитесь включения Vetra и окончания проверки.")
	}
	if c.Route() != c.network || !c.Engine.Active() {
		c.pause("Сеть изменилась. Проба отменена.", false, 2*time.Second)
		return errors.New("Подключитесь к сети и повторите пробу.")
	}
	if c.playback == nil {
		c.playback = &playbackTrial{original: c.state.Current, report: c.state.Report}
	}
	plan := core.NextStream(c.state.Current, c.playback.original)
	c.state.Stage = "preview"
	c.state.Report = core.Report{}
	if err := c.Engine.Start(ctx, c.network, c.prefs.Config, plan); err != nil {
		c.undoVideo(ctx, "Пробный профиль не запустился. Вернул прежний.")
		return errors.New("Не удалось запустить пробный профиль.")
	}
	c.state.Current = plan
	c.playback.until = c.Now().Add(previewDuration)
	c.state.TrialUntil = c.playback.until.UnixMilli()
	c.state.Add("Проба YouTube на 90 секунд · " + core.Title(plan.Youtube()))
	return nil
}

func (c *Controller) undoVideo(ctx context.Context, reason string) {
	old := c.playback
	if old == nil {
		return
	}
	c.interrupt()
	c.state.Current = old.original
	c.state.Report = old.report
	if c.Route() != c.network {
		c.pause("Сеть изменилась. Проба отменена.", false, 2*time.Second)
		return
	}
	if err := c.Engine.Start(ctx, c.network, c.prefs.Config, old.original); err != nil {
		c.pause("Не удалось восстановить профиль. Повторю подключение.", true, 6*time.Second)
		return
	}
	c.lastFailure = core.Report{}
	c.checkAfter = c.Now().Add(2 * time.Minute)
	c.state.Add(reason)
}

func (c *Controller) keepVideo(ctx context.Context) error {
	if c.playback == nil {
		return errors.New("Проба уже завершена.")
	}
	if c.Route() != c.network || !c.Engine.Active() {
		c.pause("Маршрут изменился во время пробы.", false, 2*time.Second)
		return errors.New("Профиль не сохранён. Интернет-соединение изменилось.")
	}
	if c.trialExpired() {
		c.undoVideo(ctx, "Время пробы истекло. Вернул прежний профиль.")
		return errors.New("Время пробы истекло.")
	}
	next := c.prefs
	if next.Config.Auto {
		next.remember(c.network, c.state.Current)
	} else {
		next.Config.Plan = c.state.Current
	}
	if err := c.Save(next); err != nil {
		c.undoVideo(ctx, "Не удалось сохранить результат. Вернул прежний профиль.")
		return errors.New("Не удалось сохранить профиль.")
	}
	c.prefs = next
	// The selection is now committed. There is no old plan to restore.
	c.playback = nil
	c.state.TrialUntil = 0
	c.interrupt()
	c.cursor = 0
	c.lastFailure = core.Report{}
	c.checkAfter = c.Now().Add(30 * time.Second)
	c.state.Add("Выбран профиль YouTube · " + core.Title(c.state.Current.Youtube()))
	return nil
}
