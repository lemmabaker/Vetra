package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"vetra/internal/telegram"
)

// The lookup key binds the credential to the verified SSH peer and login.
// The loopback port belongs to Telegram and does not change the SSH identity.
func sshAccount(c telegram.Config, fingerprint string) string {
	if c.Method != telegram.LoginPassword || fingerprint == "" {
		return ""
	}
	digest := sha256.Sum256([]byte("vetra-ssh-v1\x00" + c.Address() + "\x00" + c.User + "\x00" + fingerprint))
	return hex.EncodeToString(digest[:])
}

func (p preferences) rememberedAccount() string {
	if !p.RememberSSH || p.Telegram == nil || !p.Telegram.Valid() {
		return ""
	}
	return sshAccount(p.Telegram.Server, p.Telegram.Fingerprint)
}

type credentialStore interface {
	Get(account string, silent bool) (string, error)
	Put(account, secret string) error
	Delete(account string) error
}

// All fields stay private to the native client. In particular there is no
// command, URL or JavaScript switch that can opt the user into storage.
type loginAnswer struct {
	secret             string
	accepted, remember bool
}
type loginPrompt func(context.Context, telegram.Config) loginAnswer

// One instance per connection attempt. Access is serialised by the SSH worker.
// A pending secret is only committed after authentication AND the TCP probe.
type loginAttempt struct {
	store      credentialStore
	ask        loginPrompt
	previous   string
	restoring  bool
	remembered string
	pending    string
}

func (a *loginAttempt) password(ctx context.Context, c telegram.Config, verified string) (string, error) {
	if ctx.Err() != nil {
		return "", telegram.ErrCancelled
	}
	account := sshAccount(c, verified)
	if account == "" {
		return "", telegram.ErrCancelled
	}
	if a.previous == account {
		if a.store == nil {
			return "", telegram.ErrKeychain
		}
		s, err := a.store.Get(account, a.restoring)
		if ctx.Err() != nil {
			return "", telegram.ErrCancelled
		}
		if err == nil && s != "" {
			a.remembered = account
			return s, nil
		}
		if !errors.Is(err, telegram.ErrMissingPassword) {
			return "", telegram.ErrKeychain
		}
	}
	// No password prompt, host approval or credential substitution at login.
	if a.restoring {
		return "", telegram.ErrMissingPassword
	}
	if a.ask == nil {
		return "", telegram.ErrCancelled
	}
	answer := a.ask(ctx, c)
	if !answer.accepted || ctx.Err() != nil {
		return "", telegram.ErrCancelled
	}
	if answer.remember {
		a.remembered = account
		a.pending = answer.secret
	}
	return answer.secret, nil
}

func (b *bridge) loginHooks(auto bool) telegram.Hooks {
	attempt := &loginAttempt{store: b.vault, ask: b.askPassword, previous: b.prefs.rememberedAccount(), restoring: auto}
	hooks := b.prompts
	hooks.Restoring = auto
	if auto {
		hooks.Trust = nil
		attempt.ask = nil
	}
	hooks.Password = attempt.password
	hooks.Save = func(ctx context.Context, p telegram.Profile) error {
		defer func() { attempt.pending = "" }()
		return b.commitProxy(ctx, p, attempt)
	}
	hooks.Failed = func(ctx context.Context) {
		attempt.pending = ""
		b.mu.Lock()
		defer b.mu.Unlock()
		if ctx.Err() == nil {
			_ = b.disableResume()
		}
	}
	return hooks
}

func (b *bridge) startProxy(cfg telegram.Config, auto bool) error {
	if auto && (!b.prefs.ResumeTelegram || b.prefs.rememberedAccount() == "" || cfg != b.prefs.Telegram.Server) {
		return telegram.ErrMissingPassword
	}
	if p := b.prefs.LocalProxy; p != nil && cfg.LocalPort == p.Port {
		return errors.New("Этот порт зарезервирован для MTProto. Выберите другой порт для VPS.")
	}
	b.restoreIssue = ""
	if err := b.proxy.Start(cfg, b.prefs.Telegram, b.loginHooks(auto)); err != nil {
		if auto {
			b.restoreIssue = err.Error()
		}
		return err
	}
	return nil
}

// Launched only from the actual application startup, never --status, --doctor,
// --ui-check, or a request from the renderer. Starting a proxy has no effect
// on the privileged packet service.
func (b *bridge) resumeProxy() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p := b.prefs.LocalProxy; p != nil && p.Enabled && !b.localProxy.Status().Running() {
		_ = b.startLocalProxy()
	}
	if !b.prefs.ResumeTelegram || b.prefs.rememberedAccount() == "" || b.proxy.Status().Running() {
		return
	}
	if err := b.startProxy(b.prefs.Telegram.Server, true); err != nil {
		_ = b.disableResume()
	}
}

func (b *bridge) disableResume() error {
	if !b.prefs.ResumeTelegram {
		return nil
	}
	p := b.prefs
	p.ResumeTelegram = false
	return b.save(p)
}

func (b *bridge) removePassword() error {
	account := b.prefs.rememberedAccount()
	if account == "" {
		return nil
	}
	if b.vault == nil || b.vault.Delete(account) != nil {
		return telegram.ErrKeychainSave
	}
	return nil
}

// Enforce cancellation under the same lock as stop, forget and reset so
// a late SSH completion cannot resurrect a removed profile or password.
func (b *bridge) commitProxy(ctx context.Context, profile telegram.Profile, a *loginAttempt) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !profile.Valid() {
		return errSettings
	}
	old := b.prefs.rememberedAccount()
	if a.previous != old {
		return errSettings
	}
	next := a.remembered
	if next != "" && (next != sshAccount(profile.Server, profile.Fingerprint) || b.vault == nil) {
		return telegram.ErrKeychainSave
	}
	fresh := a.pending != ""
	if fresh {
		if next == "" || b.vault.Put(next, a.pending) != nil {
			return telegram.ErrKeychainSave
		}
	} else if next != "" && next != old {
		return telegram.ErrKeychainSave
	}
	rollback := func() {
		if fresh {
			_ = b.vault.Delete(next)
		}
	}
	if ctx.Err() != nil {
		rollback()
		return ctx.Err()
	}
	previous := b.prefs
	// Restoring the already committed profile changes no preferences. Avoid
	// another synchronous write of both the settings and the SOCKS secret.
	if a.restoring && !fresh && next != "" && next == old && previous.ResumeTelegram &&
		previous.Telegram != nil && *previous.Telegram == profile {
		return nil
	}
	p := previous
	p.Telegram = &profile
	p.RememberSSH = next != ""
	p.ResumeTelegram = p.RememberSSH
	if err := b.save(p); err != nil {
		rollback()
		return err
	}
	// Keep the old credential if the replacement settings could not be
	// committed. A failed cleanup cancels the switch instead of being silent.
	if old != "" && old != next && (b.vault == nil || b.vault.Delete(old) != nil) {
		if err := b.save(previous); err != nil {
			return err
		}
		rollback()
		return telegram.ErrKeychainSave
	}
	return nil
}
