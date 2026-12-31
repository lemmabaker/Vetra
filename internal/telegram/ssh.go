package telegram

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// All callbacks run on a worker goroutine. The desktop implementation brings
// native dialogs to the main thread. None of their results come from WebKit.
type Hooks struct {
	Trust          func(context.Context, Config, string) bool
	Password       func(context.Context, Config, string) (string, error) // verified host fingerprint
	Passphrase     func(context.Context, Config) (string, bool)
	Restoring      bool
	Failed         func(context.Context)
	ChooseKey      func(context.Context, Config) (string, bool)
	ChooseIdentity func(context.Context, Config, []string) int // one-based, zero cancels
	Save           func(context.Context, Profile) error
}

var (
	ErrCancelled       = errors.New("Подключение отменено.")
	ErrKeychain        = errors.New("Нет доступа к Связке ключей. Разблокируйте её и нажмите «Подключить».")
	ErrKeychainSave    = errors.New("Не удалось обновить Связку ключей. Проверьте доступ или подключитесь без сохранения пароля.")
	ErrMissingPassword = errors.New("Пароль не найден в Связке ключей. Нажмите «Подключить» и введите его заново.")
	errKeyChanged      = errors.New("Ключ VPS изменился. Вход заблокирован. Сверьте новый отпечаток с владельцем сервера, прежде чем забыть прежний.")
	errKeyFile         = errors.New("Выберите личный закрытый ключ SSH с правами 600 или 400. Ссылки и файлы с общим доступом не подходят.")
	errAgent           = errors.New("Нет доступных ключей в SSH-агенте. Добавьте ключ в агент или выберите «Файл ключа».")
	errPassword        = errors.New("Введите пароль в окне Vetra.")
	errAuth            = errors.New("Сервер отклонил вход. Проверьте логин и способ входа. Если пароль изменился, удалите сохранённый пароль и подключитесь заново.")
	errSSH             = errors.New("Не удалось установить сеанс SSH. Проверьте адрес, порт и настройки сервера.")
	errNetwork         = errors.New("Нет соединения с VPS. Проверьте адрес, порт SSH и сеть.")
	errForward         = errors.New("VPS запретил пересылку TCP. Проверьте AllowTcpForwarding и PermitOpen на сервере.")
	errRoute           = errors.New("С VPS не удалось подключиться к Telegram по TCP. Проверьте исходящие соединения на сервере.")
)

type credentials struct {
	password string
	signer   ssh.Signer
	agentPin string
}

func readKey(path string) ([]byte, error) {
	const limit = 1 << 20
	if !filepath.IsAbs(path) {
		return nil, errKeyFile
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errKeyFile
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > limit ||
		(info.Mode().Perm() != 0600 && info.Mode().Perm() != 0400) {
		return nil, errKeyFile
	}
	st := info.Sys().(*syscall.Stat_t)
	if int(st.Uid) != os.Geteuid() || st.Nlink != 1 {
		return nil, errKeyFile
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		clear(data)
		return nil, errKeyFile
	}
	return data, nil
}

func keySigner(ctx context.Context, c Config, h Hooks) (ssh.Signer, error) {
	if h.ChooseKey == nil {
		return nil, ErrCancelled
	}
	name, ok := h.ChooseKey(ctx, c)
	if !ok || ctx.Err() != nil {
		return nil, ErrCancelled
	}
	data, err := readKey(name)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	signer, err := ssh.ParsePrivateKey(data)
	var locked *ssh.PassphraseMissingError
	if errors.As(err, &locked) {
		if h.Passphrase == nil {
			return nil, ErrCancelled
		}
		pass, ok := h.Passphrase(ctx, c)
		if !ok || ctx.Err() != nil {
			return nil, ErrCancelled
		}
		secret := []byte(pass)
		defer clear(secret)
		signer, err = ssh.ParsePrivateKeyWithPassphrase(data, secret)
		if err != nil {
			return nil, errors.New("Не удалось открыть ключ. Проверьте кодовую фразу.")
		}
	}
	if err != nil {
		return nil, errors.New("Нужен закрытый ключ в формате OpenSSH или PEM.")
	}
	return signer, nil
}

func agentSigners(ctx context.Context) ([]ssh.Signer, func(), error) {
	path := os.Getenv("SSH_AUTH_SOCK")
	if !filepath.IsAbs(path) {
		return nil, nil, errAgent
	}
	d := net.Dialer{Timeout: 4 * time.Second}
	socket, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, nil, errAgent
	}
	_ = socket.SetDeadline(time.Now().Add(150 * time.Second))
	stop := context.AfterFunc(ctx, func() { socket.Close() })
	closeAgent := func() { stop(); socket.Close() }
	// Only local signatures. No agent forwarding or access to remote sessions.
	keys, err := agent.NewClient(socket).Signers()
	if err != nil || len(keys) == 0 {
		closeAgent()
		return nil, nil, errAgent
	}
	return keys, closeAgent, nil
}

// Never advertise all public identities held by the agent. A reconnect
// must use the same public key, even if the agent has reordered its keys.
func selectIdentity(ctx context.Context, c Config, h Hooks, creds *credentials, keys []ssh.Signer) ([]ssh.Signer, error) {
	if len(keys) == 0 || len(keys) > 256 {
		return nil, errAgent
	}
	choices := make([]string, len(keys))
	for i, k := range keys {
		fp := ssh.FingerprintSHA256(k.PublicKey())
		if fp == creds.agentPin {
			return []ssh.Signer{k}, nil
		}
		choices[i] = fp
	}
	if creds.agentPin != "" {
		return nil, errors.New("Выбранный ключ пропал из SSH-агента. Верните ключ в агент и повторите вход.")
	}
	index := 0
	if len(keys) > 1 {
		if h.ChooseIdentity == nil {
			return nil, ErrCancelled
		}
		index = h.ChooseIdentity(ctx, c, choices) - 1
		if index < 0 || index >= len(keys) || ctx.Err() != nil {
			return nil, ErrCancelled
		}
	}
	creds.agentPin = choices[index]
	return []ssh.Signer{keys[index]}, nil
}

type serverDialer func(context.Context, string) (net.Conn, error)

func dialServer(ctx context.Context, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 10 * time.Second, KeepAlive: 20 * time.Second}
	// Check the actual resolved peer too. No loopback or link-local targets,
	// even if the name changes between validation and connection.
	d.ControlContext = func(_ context.Context, _ string, a string, _ syscall.RawConn) error {
		peer, err := netip.ParseAddrPort(a)
		if err != nil || peer.Addr().Zone() != "" || !peer.Addr().Unmap().IsGlobalUnicast() {
			return errNetwork
		}
		return nil
	}
	return d.DialContext(ctx, "tcp", addr)
}

// A system prompt may outlive the SSH server's pre-authentication timeout.
// Renew only before a password has been submitted. An actual rejection,
// a changed key or cancellation never triggers another authentication.
var errRenewLogin = errors.New("renew idle SSH transport")

func connect(ctx context.Context, dial serverDialer, p *Profile, h Hooks, creds *credentials, grace time.Duration) (*ssh.Client, error) {
	peer, err := handshake(ctx, dial, p, h, creds, grace)
	if err != errRenewLogin {
		return peer, err
	}
	if ctx.Err() != nil {
		return nil, ErrCancelled
	}
	return handshake(ctx, dial, p, h, creds, grace)
}

// No proxy command, shell, SSH config file, forwarded agent or remote command.
// The host check runs before user authentication, including after reconnects.
func handshake(ctx context.Context, dial serverDialer, p *Profile, h Hooks, creds *credentials, grace time.Duration) (*ssh.Client, error) {
	c := p.Server
	netConn, err := dial(ctx, c.Address())
	if err != nil {
		return nil, errNetwork
	}
	stop := context.AfterFunc(ctx, func() { netConn.Close() })
	defer stop()
	verified := false
	defer func() {
		if !verified {
			netConn.Close()
		}
	}()
	deadline := func(t time.Duration) { _ = netConn.SetDeadline(time.Now().Add(t)) }
	deadline(16 * time.Second)
	var credentialErr error
	var verifiedHost atomic.Pointer[string]
	var agentClose func()
	defer func() {
		if agentClose != nil {
			agentClose()
		}
	}()
	var method ssh.AuthMethod
	var requested bool
	switch c.Method {
	case LoginPassword:
		method = ssh.PasswordCallback(func() (string, error) {
			requested = true
			verified := verifiedHost.Load()
			if verified == nil || ctx.Err() != nil {
				credentialErr = ErrCancelled
				return "", credentialErr
			}
			if creds.password == "" {
				if h.Password == nil {
					credentialErr = ErrCancelled
					return "", credentialErr
				}
				// Release the unauthenticated socket on a slow prompt. The
				// prompt itself remains cancellable by the owning session.
				start := time.Now()
				deadline(grace)
				s, e := h.Password(ctx, c, *verified)
				expired := time.Since(start) >= grace
				if !expired {
					deadline(18 * time.Second)
				}
				if ctx.Err() != nil || e != nil {
					switch {
					case ctx.Err() != nil || errors.Is(e, ErrCancelled):
						credentialErr = ErrCancelled
					case errors.Is(e, ErrMissingPassword):
						credentialErr = ErrMissingPassword
					default:
						credentialErr = ErrKeychain
					}
					return "", credentialErr
				}
				if s == "" || len(s) > 4096 || strings.ContainsRune(s, 0) {
					credentialErr = errPassword
					return "", credentialErr
				}
				creds.password = s
				if expired {
					// Returning an error from PasswordCallback stops x/crypto
					// before it creates the password request. Retain the pin
					// only in this connection's in-memory profile.
					p.Fingerprint = *verified
					credentialErr = errRenewLogin
					return "", credentialErr
				}
			}
			return creds.password, nil
		})
	case LoginKey, LoginAgent:
		method = ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
			requested = true
			deadline(150 * time.Second)
			defer deadline(25 * time.Second)
			if c.Method == LoginAgent {
				var keys []ssh.Signer
				keys, agentClose, credentialErr = agentSigners(ctx)
				if credentialErr == nil {
					keys, credentialErr = selectIdentity(ctx, c, h, creds, keys)
				}
				return keys, credentialErr
			}
			if creds.signer == nil {
				creds.signer, credentialErr = keySigner(ctx, c, h)
				if credentialErr != nil {
					return nil, credentialErr
				}
			}
			return []ssh.Signer{creds.signer}, nil
		})
	default:
		return nil, errAuth
	}
	alg := ssh.SupportedAlgorithms()
	// Communicate the result once. x/crypto invokes the callback again when
	// rekeying: the original fingerprint remains mandatory, with no second prompt.
	type verification struct {
		fingerprint string
		err         error
	}
	first := make(chan verification, 1)
	pin := p.Fingerprint
	checked := false
	config := &ssh.ClientConfig{
		Config:            ssh.Config{KeyExchanges: alg.KeyExchanges, Ciphers: alg.Ciphers, MACs: alg.MACs},
		HostKeyAlgorithms: alg.HostKeys, User: c.User, Auth: []ssh.AuthMethod{method},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			got := ssh.FingerprintSHA256(key)
			if checked {
				if pin != got {
					return errKeyChanged
				}
				return nil
			}
			checked = true
			var reason error
			if pin == "" {
				deadline(150 * time.Second)
				if h.Trust == nil || !h.Trust(ctx, c, got) || ctx.Err() != nil {
					reason = ErrCancelled
				} else {
					pin = got
				}
				deadline(18 * time.Second)
			} else if pin != got {
				reason = errKeyChanged
			}
			if reason == nil {
				verifiedHost.Store(&got)
			}
			first <- verification{got, reason}
			return reason
		},
	}
	conn, channels, requests, err := ssh.NewClientConn(netConn, c.Address(), config)
	var result verification
	select {
	case result = <-first:
	default:
	}
	if result.err != nil {
		return nil, result.err
	}
	if credentialErr != nil {
		return nil, credentialErr
	}
	if err != nil {
		if result.fingerprint != "" {
			return nil, errAuth
		}
		return nil, errSSH
	}
	if result.fingerprint == "" || ctx.Err() != nil {
		conn.Close()
		return nil, ErrCancelled
	}
	// Do not treat anonymous "none" authentication as the requested login.
	if !requested {
		conn.Close()
		return nil, errAuth
	}
	p.Fingerprint = result.fingerprint
	_ = netConn.SetDeadline(time.Time{})
	verified = true
	return ssh.NewClient(conn, channels, requests), nil
}

func checkForwarding(ctx context.Context, peer forwarder) error {
	// One empty TCP connection, with an alternate DC only on failure. No login,
	// client token or messages. Confirm direct-tcpip actually works, not just SSH.
	for _, addr := range []string{"149.154.167.51:443", "149.154.175.50:443"} {
		check, cancel := context.WithTimeout(ctx, 6*time.Second)
		remote, err := peer.DialContext(check, "tcp", addr)
		cancel()
		if err == nil {
			remote.Close()
			return nil
		}
		if ctx.Err() != nil {
			return ErrCancelled
		}
		var refused *ssh.OpenChannelError
		if errors.As(err, &refused) && refused.Reason == ssh.Prohibited {
			return errForward
		}
	}
	return errRoute
}
