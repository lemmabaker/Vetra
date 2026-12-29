package main

import (
	"context"
	"errors"
	"time"

	"vetra/internal/core"
	"vetra/internal/update"
)

var (
	errUpdateCommand = errors.New("Недопустимые параметры обновления.")
	errUpdateMoved   = errors.New("Список выпусков изменился. Проверьте номер версии перед скачиванием.")
	errUpdateStop    = errors.New("Не удалось завершить сеанс Vetra. Установка отменена.")
)

type updatePreferences struct {
	Automatic bool   `json:"automatic,omitempty"`
	Attempt   int64  `json:"attempt,omitempty"`
	Checked   int64  `json:"checked,omitempty"`
	Latest    string `json:"latest,omitempty"`
}

func (p updatePreferences) sanitized() updatePreferences {
	if !update.IsNewer(p.Latest, core.Version) {
		p.Latest = ""
	}
	if p.Checked < 0 || p.Checked > time.Now().Unix()+300 {
		p.Checked = 0
	}
	return p
}
func (p updatePreferences) due(now time.Time) bool {
	return p.Automatic && (p.Attempt <= 0 || p.Attempt > now.Unix()+300 || now.Unix()-p.Attempt >= 86400)
}

// The only update data exposed to local WebKit. It contains neither GitHub
// API responses nor asset IDs, file paths, signed URLs or process logs.
type updateFrame struct {
	updatePreferences
	Current string `json:"current"`
	Phase   string `json:"phase,omitempty"`
	Percent int    `json:"percent,omitempty"`
	Message string `json:"message,omitempty"`
}

func (f updateFrame) working() bool {
	switch f.Phase {
	case "checking", "saving", "downloading", "installing":
		return true
	}
	return false
}
func (f updateFrame) trayAction() (int, string) {
	switch f.Phase {
	case "downloading":
		return trayCancelDownload, "Отменить загрузку"
	case "ready":
		return trayInstall, "Установить Vetra " + f.Latest + "…"
	}
	if f.Latest != "" && !f.working() {
		return trayDownload, "Скачать Vetra " + f.Latest
	}
	return 0, ""
}

type releaseSource interface {
	Latest(context.Context, string) (update.Release, error)
	Download(context.Context, string, update.Release, func(int)) (update.Package, error)
}

type updateJob struct {
	op, value  string
	foreground bool
}

func (b *bridge) saveUpdates(p updatePreferences) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	prefs := b.prefs
	if prefs.Updates == p {
		return nil
	}
	prefs.Updates = p
	return b.save(prefs)
}

// One background job at a time. Never hold the bridge mutex while contacting
// GitHub or downloading an asset.
func (b *bridge) runUpdate(ctx context.Context, src releaseSource, p updatePreferences, job updateJob, progress func(int)) (updatePreferences, update.Package, error) {
	previous := p
	var pkg update.Package
	var err error
	switch job.op {
	case "update-auto":
		p.Automatic = job.value == "on"
	case "update-check", "update-download":
		r, e := src.Latest(ctx, core.Version)
		if ctx.Err() != nil {
			return previous, pkg, context.Canceled
		}
		p.Attempt = time.Now().Unix()
		err = e
		if err == nil {
			p.Checked = p.Attempt
			p.Latest = r.Version
			if job.op == "update-download" {
				if p.Latest == "" || p.Latest != previous.Latest {
					err = errUpdateMoved
				} else {
					pkg, err = src.Download(ctx, core.Version, r, progress)
					if ctx.Err() != nil {
						return previous, update.Package{}, context.Canceled
					}
				}
			}
		}
	default:
		return p, pkg, errUpdateCommand
	}
	if saveErr := b.saveUpdates(p); saveErr != nil {
		return previous, update.Package{}, saveErr
	}
	return p, pkg, err
}
