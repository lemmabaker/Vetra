package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/ebitengine/purego"

	"vetra/internal/telegram"
)

// A worker can request a native dialog, never read an arbitrary file or URL
// selected in WebKit. Always give a cancelled session a way to finish.
func askNative[T any](ctx context.Context, d *desktop, dialog func() T) T {
	var zero T
	if ctx.Err() != nil {
		return zero
	}
	response := make(chan T, 1)
	d.after(func() {
		if ctx.Err() != nil || d.uiTest {
			response <- zero
			return
		}
		send(d.app, "activateIgnoringOtherApps:", true)
		response <- dialog()
	})
	select {
	case v := <-response:
		return v
	case <-ctx.Done():
		return zero
	}
}

func proxyAlert(title, message string) id {
	a := send(class("NSAlert"), "new")
	send(a, "setMessageText:", text(title))
	send(a, "setInformativeText:", text(message))
	return a
}

func accessoryField(alert id, secure bool) id {
	name := "NSTextField"
	if secure {
		name = "NSSecureTextField"
	}
	field := send(send(class(name), "alloc"), "initWithFrame:", rect{Size: size{Width: 365, Height: 26}})
	send(alert, "setAccessoryView:", field)
	send(field, "release")
	send(send(alert, "window"), "setInitialFirstResponder:", field)
	return field
}

func identityPicker(alert id, choices []string) id {
	picker := send(send(class("NSPopUpButton"), "alloc"), "initWithFrame:pullsDown:", rect{Size: size{Width: 490, Height: 28}}, false)
	send(picker, "setAccessibilityLabel:", text("Ключ SSH-агента"))
	for i, fp := range choices {
		send(picker, "addItemWithTitle:", text(fmt.Sprintf("%d. %s", i+1, fp)))
	}
	send(picker, "selectItemAtIndex:", 0)
	send(alert, "setAccessoryView:", picker)
	send(picker, "release")
	send(send(alert, "window"), "setInitialFirstResponder:", picker)
	return picker
}

const rememberLabel = "Запомнить пароль в Связке ключей"

func rememberSwitch(a id) id {
	send(a, "setShowsSuppressionButton:", true)
	button := send(a, "suppressionButton")
	send(button, "setTitle:", text(rememberLabel))
	send(button, "setAccessibilityLabel:", text(rememberLabel))
	send(button, "setState:", 0)
	return button
}

func (d *desktop) askSSHPassword(ctx context.Context, c telegram.Config) loginAnswer {
	return d.askSecret(ctx, c, false)
}

func (d *desktop) askSecret(ctx context.Context, c telegram.Config, phrase bool) loginAnswer {
	return askNative(ctx, d, func() loginAnswer {
		title := "Пароль SSH"
		info := "Вход на " + c.User + "@" + c.Address() + ". Если сохранить пароль, Vetra при запуске восстановит включённый прокси. Чтобы он остался выключенным, отключите его перед выходом."
		if phrase {
			title = "Кодовая фраза ключа"
			info = "Для входа на " + c.Address() + " откройте выбранный ключ SSH. Кодовая фраза обрабатывается только на этом Mac."
		}
		a := proxyAlert(title, info)
		defer send(a, "release")
		send(a, "addButtonWithTitle:", text("Продолжить"))
		cancel := send(a, "addButtonWithTitle:", text("Отмена"))
		send(cancel, "setKeyEquivalent:", text("\x1b"))
		var remember id
		if !phrase {
			remember = rememberSwitch(a)
		}
		field := accessoryField(a, true)
		send(field, "setPlaceholderString:", text(title))
		send(field, "setAccessibilityLabel:", text(title))
		defer send(field, "setStringValue:", text(""))
		if send(a, "runModal") != 1000 {
			return loginAnswer{}
		}
		return loginAnswer{secret: read(send(field, "stringValue")), accepted: true, remember: !phrase && send(remember, "state") == 1}
	})
}

func (d *desktop) telegramHooks() telegram.Hooks {
	return telegram.Hooks{
		Trust: func(ctx context.Context, c telegram.Config, fingerprint string) bool {
			return askNative(ctx, d, func() bool {
				a := proxyAlert("Проверьте ключ VPS", c.Address()+"\n\n"+fingerprint+
					"\n\nСравните отпечаток SSH с данными в консоли хостинга. Если он не совпадает или вы не можете его проверить, отмените подключение. Vetra запомнит ключ после успешной проверки связи.")
				defer send(a, "release")
				cancel := send(a, "addButtonWithTitle:", text("Отмена"))
				send(cancel, "setKeyEquivalent:", text("\x1b"))
				send(a, "addButtonWithTitle:", text("Ключ совпадает"))
				return send(a, "runModal") == 1001
			})
		},
		Passphrase: func(ctx context.Context, c telegram.Config) (string, bool) {
			answer := d.askSecret(ctx, c, true)
			return answer.secret, answer.accepted
		},
		ChooseIdentity: func(ctx context.Context, c telegram.Config, choices []string) int {
			return askNative(ctx, d, func() int {
				a := proxyAlert("Выберите ключ SSH-агента", "Для входа на "+c.Address()+" нужен один из ваших ключей. Выберите его отпечаток. В Терминале их можно посмотреть командой ssh-add -l.")
				defer send(a, "release")
				send(a, "addButtonWithTitle:", text("Использовать ключ"))
				cancel := send(a, "addButtonWithTitle:", text("Отмена"))
				send(cancel, "setKeyEquivalent:", text("\x1b"))
				picker := identityPicker(a, choices)
				if send(a, "runModal") != 1000 {
					return 0
				}
				return int(send(picker, "indexOfSelectedItem")) + 1
			})
		},
		ChooseKey: func(ctx context.Context, c telegram.Config) (string, bool) {
			path := askNative(ctx, d, func() string {
				panel := send(class("NSOpenPanel"), "openPanel")
				send(panel, "setTitle:", text("Ключ SSH для Vetra"))
				send(panel, "setMessage:", text("Выберите закрытый ключ для "+c.User+"@"+c.Address()+". Файл останется на этом Mac."))
				send(panel, "setPrompt:", text("Выбрать ключ"))
				send(panel, "setCanChooseDirectories:", false)
				send(panel, "setCanChooseFiles:", true)
				send(panel, "setResolvesAliases:", false)
				send(panel, "setAllowsMultipleSelection:", false)
				send(panel, "setShowsHiddenFiles:", true)
				if home, err := os.UserHomeDir(); err == nil {
					dir := filepath.Join(home, ".ssh")
					if info, e := os.Lstat(dir); e == nil && info.IsDir() {
						send(panel, "setDirectoryURL:", fileURL(dir))
					}
				}
				if send(panel, "runModal") != 1 {
					return ""
				}
				url := send(panel, "URL")
				if !nativeBool(url, "isFileURL") {
					return ""
				}
				return read(send(url, "path"))
			})
			return path, path != ""
		},
	}
}

func recognizedTelegram(bundle string) bool {
	switch bundle {
	case "com.tdesktop.Telegram", "org.telegram.desktop", "ru.keepcoder.Telegram":
		return true
	}
	return false
}

// Bind the link to the specific local app that passed signature validation.
// Bundle identifiers alone can be claimed by an unrelated URL handler.
func signedTelegram(path, bundle string) bool {
	if !recognizedTelegram(bundle) || !filepath.IsAbs(path) {
		return false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := send(class("NSAutoreleasePool"), "new")
	defer send(pool, "drain")
	lib, err := purego.Dlopen("/System/Library/Frameworks/Security.framework/Security", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return false
	}
	defer purego.Dlclose(lib)
	var createCode, createRequirement func(id, uint32, *id) int32
	var verify func(id, uint32, id) int32
	var release func(id)
	for name, fn := range map[string]any{
		"SecStaticCodeCreateWithPath": &createCode, "SecRequirementCreateWithString": &createRequirement,
		"SecStaticCodeCheckValidity": &verify, "CFRelease": &release,
	} {
		symbol, err := purego.Dlsym(lib, name)
		if err != nil || symbol == 0 {
			return false
		}
		purego.RegisterFunc(fn, symbol)
	}
	var code, requirement id
	if createCode(fileURL(path), 0, &code) != 0 {
		return false
	}
	defer release(code)
	// Telegram Desktop (direct download) and Telegram's App Store team.
	rule := `anchor apple generic and identifier "` + bundle + `" and (certificate leaf[subject.OU] = "C67CF9S4VU" or certificate leaf[subject.OU] = "6N38VWS5BX")`
	if createRequirement(text(rule), 0, &requirement) != 0 {
		return false
	}
	defer release(requirement)
	const allArchitectures, strict, offline = 1 << 0, 1 << 4, 1 << 29
	return verify(code, allArchitectures|strict|offline, requirement) == 0
}

func (d *desktop) openTelegram(path, bundle string, endpoint telegram.Endpoint) {
	if d.checkingTelegram {
		return
	}
	d.checkingTelegram = true
	seq := d.seq
	go func() {
		valid := signedTelegram(path, bundle)
		d.after(func() {
			d.checkingTelegram = false
			current, available := d.telegramEndpoint(endpoint.MTProto)
			if seq != d.seq || d.inflight || !available || current != endpoint {
				return
			}
			f := d.state
			if !valid {
				f.Error = "Не удалось проверить подпись Telegram. Откройте параметры прокси и добавьте его вручную."
			} else {
				ws := send(class("NSWorkspace"), "sharedWorkspace")
				config := send(class("NSWorkspaceOpenConfiguration"), "configuration")
				send(config, "setAllowsRunningApplicationSubstitution:", false)
				link := send(class("NSURL"), "URLWithString:", text(endpoint.Link()))
				urls := send(class("NSArray"), "arrayWithObject:", link)
				send(ws, "openURLs:withApplicationAtURL:configuration:completionHandler:", urls, fileURL(path), config, id(0))
				f.Notice = "Подтвердите добавление прокси в Telegram. Для ручного ввода откройте параметры прокси."
			}
			d.render(f)
		})
	}()
}

func (d *desktop) telegramEndpoint(local bool) (telegram.Endpoint, bool) {
	if local && d.localProxy != nil {
		return d.localProxy.Endpoint()
	}
	if !local && d.proxy != nil {
		return d.proxy.Endpoint()
	}
	return telegram.Endpoint{}, false
}

func (d *desktop) telegramAction(manual, local bool) {
	if d.uiTest || d.inflight {
		return
	}
	endpoint, ok := d.telegramEndpoint(local)
	f := d.state
	if !ok {
		f.Error = "Сначала подключите прокси на вкладке Telegram."
	} else if manual {
		send(d.app, "activateIgnoringOtherApps:", true)
		title, label := "Настройки SOCKS5 для Telegram", "Локальный пароль SOCKS5"
		info := fmt.Sprintf("Сервер  127.0.0.1\nПорт  %d\nИмя пользователя  %s\n\nНиже — локальный пароль прокси. Введите его только в настройках Telegram на этом Mac. Не передавайте его другим людям.", endpoint.Port, telegram.LocalUser)
		if endpoint.MTProto {
			title, label = "Настройки MTProto для Telegram", "Секрет MTProto"
			info = fmt.Sprintf("Сервер  127.0.0.1\nПорт  %d\n\nНиже — секрет MTProto. Введите его только в настройках Telegram на этом Mac. Не передавайте его другим людям.", endpoint.Port)
		}
		a := proxyAlert(title, info)
		defer send(a, "release")
		send(a, "addButtonWithTitle:", text("Готово"))
		field := accessoryField(a, false)
		send(field, "setEditable:", false)
		send(field, "setSelectable:", true)
		send(field, "setAccessibilityLabel:", text(label))
		send(field, "setStringValue:", text(endpoint.Secret))
		send(a, "runModal")
		send(field, "setStringValue:", text(""))
	} else {
		ws := send(class("NSWorkspace"), "sharedWorkspace")
		route := "tg://socks"
		if endpoint.MTProto {
			route = "tg://proxy"
		}
		scheme := send(class("NSURL"), "URLWithString:", text(route))
		app := send(ws, "URLForApplicationToOpenURL:", scheme)
		bundle := ""
		if app != 0 {
			bundle = read(send(send(class("NSBundle"), "bundleWithURL:", app), "bundleIdentifier"))
		}
		if !recognizedTelegram(bundle) || !nativeBool(app, "isFileURL") {
			f.Error = "Клиент Telegram не найден или не назначен для ссылок tg. Откройте параметры прокси и добавьте его вручную."
		} else {
			// No shell, clipboard, browser, t.me or command-line arguments.
			d.openTelegram(read(send(app, "path")), bundle, endpoint)
			f.Notice = "Проверяем подпись Telegram…"
		}
	}
	d.render(f)
}
