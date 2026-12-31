package telegram

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	Off        = "off"
	Connecting = "connecting"
	Online     = "online"
	Retrying   = "retrying"
	Failed     = "failed"
)

type Status struct {
	Phase  string `json:"phase"`
	Reason string `json:"reason,omitempty"`
	Used   bool   `json:"used"`
}

func (s Status) Running() bool {
	return s.Phase == Connecting || s.Phase == Online || s.Phase == Retrying
}

// A session owns one loopback listener for its whole lifetime. No credentials
// are written to the service, OS proxy settings, a child process or a log.
type session struct {
	ctx      context.Context
	cancel   context.CancelFunc
	listener net.Listener
	endpoint Endpoint
	// protected by Controller.mu
	client *ssh.Client
	linked context.Context
}
type Controller struct {
	mu      sync.Mutex
	current *session
	status  Status
	// Unexported test seams. Production always dials the validated SSH host.
	dial       serverDialer
	retryDelay time.Duration
}

func (c *Controller) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status.Phase == "" {
		return Status{Phase: Off}
	}
	return c.status
}
func (c *Controller) Endpoint() (Endpoint, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current == nil || c.current.client == nil || c.status.Phase != Online {
		return Endpoint{}, false
	}
	return c.current.endpoint, true
}

func (c *Controller) Start(input Config, saved *Profile, hooks Hooks) error {
	cfg, err := input.Validate()
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current != nil {
		return errors.New("Сначала отключите текущий прокси Telegram.")
	}
	if hooks.Save == nil {
		return errors.New("Не удалось подготовить локальный профиль Telegram.")
	}
	if hooks.Restoring && (saved == nil || !saved.Valid() || cfg != saved.Server || cfg.Method != LoginPassword || hooks.Password == nil) {
		return ErrMissingPassword
	}
	p := newProfile(cfg, saved)
	listener, err := net.Listen("tcp4", cfg.localAddress())
	if err != nil {
		return errors.New("Порт на Mac занят или недоступен. Выберите другой локальный порт.")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{ctx: ctx, cancel: cancel, listener: listener, endpoint: Endpoint{Port: cfg.LocalPort, Secret: p.LocalSecret}}
	c.current = s
	c.status = Status{Phase: Connecting}
	go c.accept(s)
	go c.run(s, p, hooks)
	return nil
}

func (c *Controller) Stop() { c.end(nil, nil) }
func (c *Controller) end(want *session, reason error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.current
	if want != nil && s != want {
		return
	}
	c.current = nil
	c.status = Status{Phase: Off}
	if reason != nil && !errors.Is(reason, ErrCancelled) {
		c.status = Status{Phase: Failed, Reason: reason.Error()}
	}
	if s != nil {
		s.cancel()
		_ = s.listener.Close()
		if s.client != nil {
			s.client.Close()
		}
	}
}

func (c *Controller) accept(s *session) {
	limits := make(chan struct{}, 64)
	for {
		socket, err := s.listener.Accept()
		if err != nil {
			if s.ctx.Err() == nil {
				c.end(s, errors.New("Локальный прокси остановлен. Повторите подключение."))
			}
			return
		}
		c.mu.Lock()
		client, ctx := s.client, s.linked
		c.mu.Unlock()
		if client == nil {
			socket.Close()
			continue
		}
		select {
		case limits <- struct{}{}:
			go func() {
				defer func() { <-limits }()
				tunnel(ctx, socket, s.endpoint.Secret, client, func() {
					c.mu.Lock()
					defer c.mu.Unlock()
					if c.current == s && s.client == client {
						c.status.Used = true
					}
				})
			}()
		default:
			socket.Close()
		}
	}
}

func (c *Controller) run(s *session, p Profile, h Hooks) {
	dial := c.dial
	if dial == nil {
		dial = dialServer
	}
	initial := true
	var creds credentials
	defer func() { creds = credentials{} }()
	delay := c.retryDelay
	if delay <= 0 {
		delay = 2 * time.Second
	}
	backoff := delay
	wait := false
	retry := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.current == s {
			c.status = Status{Phase: Retrying}
		}
		wait = true
	}
	fail := func(err error) {
		if s.ctx.Err() == nil && h.Failed != nil {
			h.Failed(s.ctx)
		}
		c.end(s, err)
	}
	for s.ctx.Err() == nil {
		if wait {
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(60*time.Second, 2*backoff)
		}
		peer, err := connect(s.ctx, dial, &p, h, &creds, 30*time.Second)
		if err != nil {
			if (!initial || h.Restoring) && errors.Is(err, errNetwork) {
				retry()
				continue
			}
			fail(err)
			return
		}
		stop := context.AfterFunc(s.ctx, func() { peer.Close() })
		err = checkForwarding(s.ctx, peer)
		if err == nil && initial {
			switch {
			case !p.Valid() || s.ctx.Err() != nil:
				err = ErrCancelled
			default:
				if saveErr := h.Save(s.ctx, p); saveErr != nil {
					err = errors.New("Не удалось сохранить параметры Telegram на этом Mac. Проверьте права на настройки Vetra.")
					if errors.Is(saveErr, ErrKeychainSave) {
						err = ErrKeychainSave
					}
				}
			}
		}
		if err != nil {
			stop()
			peer.Close()
			if (!initial || h.Restoring) && errors.Is(err, errRoute) {
				retry()
				continue
			}
			fail(err)
			return
		}
		linked, drop := context.WithCancel(s.ctx)
		c.mu.Lock()
		if c.current != s {
			c.mu.Unlock()
			drop()
			stop()
			peer.Close()
			return
		}
		c.status = Status{Phase: Online}
		s.client = peer
		s.linked = linked
		c.mu.Unlock()
		initial = false
		wait = true
		backoff = delay
		monitor(linked, peer)
		drop()
		stop()
		peer.Close()
		c.mu.Lock()
		if c.current == s {
			s.client = nil
			s.linked = nil
			c.status = Status{Phase: Retrying}
		}
		c.mu.Unlock()
	}
}

const openSSHSuffix = "@openssh.com"

// A negative reply is still a reply. Only transport failure or a missing
// response indicates a dead connection. The owner closes the SSH socket.
func monitor(ctx context.Context, peer *ssh.Client) {
	done := make(chan struct{})
	go func() { _ = peer.Wait(); close(done) }()
	tick := time.NewTicker(22 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-tick.C:
			reply := make(chan error, 1)
			go func() { _, _, e := peer.SendRequest("keepalive"+openSSHSuffix, true, nil); reply <- e }()
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-time.After(10 * time.Second):
				return
			case err := <-reply:
				if err != nil {
					return
				}
			}
		}
	}
}
