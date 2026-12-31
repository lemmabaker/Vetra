package main

import (
	"strings"
	"vetra/internal/core"
	"vetra/internal/kick"
)

// Used by the menu and the panel. This prompt is native and always runs on
// the main thread. The renderer cannot manufacture an acceptance.
func (d *desktop) firstActivation(cfg core.Config) string {
	alert := send(class("NSAlert"), "new")
	defer send(alert, "release")
	send(alert, "setMessageText:", text("Первое включение Vetra"))
	lines := []string{"Правила фильтра действуют для вашей учётной записи. Сеанс завершится при выходе из Vetra."}
	if cfg.SystemDNSOnly {
		lines = append(lines, "Настройки DNS останутся системными.")
	} else {
		lines = append(lines, "Для YouTube, Twitch, Kick и Roblox Vetra временно добавит правила DNS для всех пользователей Mac. На общем или рабочем Mac можно оставить системный DNS.")
	}
	if kick.Available && cfg.KickAllowed() {
		lines = append(lines, kickDisclosure)
	}
	if !cfg.DisableHealth {
		lines = append(lines, "В фоне Vetra проверяет соединение с Apple, YouTube, Discord и выбранными вами сайтами. Они видят IP и время запроса. Проверки можно выключить в «Стратегии».")
	}
	if cfg.TwitchHD || cfg.ExternalPreviewDNS {
		lines = append(lines, "Также действуют выбранные в «Стратегии» сторонние службы. При выборе системного DNS они отключатся.")
	}
	send(alert, "setInformativeText:", text(strings.Join(lines, "\n\n")))
	send(alert, "addButtonWithTitle:", text("Продолжить"))
	cancel := send(alert, "addButtonWithTitle:", text("Отмена"))
	send(cancel, "setKeyEquivalent:", text("\x1b"))
	if !cfg.SystemDNSOnly {
		send(alert, "addButtonWithTitle:", text("Только системный DNS"))
	}
	send(d.app, "activateIgnoringOtherApps:", true)
	switch send(alert, "runModal") {
	case 1000:
		return "continue"
	case 1002:
		return "system"
	}
	return ""
}
