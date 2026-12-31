package telegram

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

// LocalProfile belongs in the per-user settings file only. It is independent
// of the SSH profile, keychain entries and the privileged service.
type LocalProfile struct {
	Port    int    `json:"port"`
	Secret  string `json:"secret"`
	Enabled bool   `json:"enabled"`
}

func (p LocalProfile) key() (key [16]byte, ok bool) {
	if len(p.Secret) != 32 {
		return key, false
	}
	_, err := hex.Decode(key[:], []byte(p.Secret))
	return key, err == nil && key != [16]byte{}
}

func (p LocalProfile) Valid() bool {
	_, ok := p.key()
	return ok && p.Port >= 1024 && p.Port <= 65535
}

// This is the entire local proxy state available to the menu and WebKit.
type LocalStatus struct {
	Status
	Partial   bool   `json:"partial,omitempty"`
	Port      int    `json:"port,omitempty"`
	Saved     bool   `json:"saved"`
	Transport string `json:"transport,omitempty"`
}

type localSession struct {
	ctx      context.Context
	cancel   context.CancelFunc
	listener net.Listener
	endpoint Endpoint
	key      [16]byte
	// Protected by LocalController.mu. Reject repeat inits without tracking
	// any addresses, usernames or payloads. Storage is bounded per session.
	recent     [256][32]byte
	next       int
	responding int
	// At most one time per supported signed DC. Client details and the DC
	// numbers themselves are never sent to the UI or saved between sessions.
	failures map[int16]time.Time
}

type LocalController struct {
	mu      sync.Mutex
	current *localSession
	status  LocalStatus
	dial    mtDial // test seam, production always uses dialMT
}

func (c *LocalController) Status() LocalStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status.Phase == "" {
		return LocalStatus{Status: Status{Phase: Off}}
	}
	out := c.status
	if out.Used && c.current != nil {
		for _, when := range c.current.failures {
			if time.Since(when) < time.Minute {
				out.Partial = true
				break
			}
		}
	}
	return out
}

func (c *LocalController) Endpoint() (Endpoint, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current == nil {
		return Endpoint{}, false
	}
	return c.current.endpoint, true
}

func (c *LocalController) Start(saved *LocalProfile, sshPort int) (LocalProfile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current != nil {
		return LocalProfile{}, errors.New("Локальный прокси уже включён.")
	}
	p := LocalProfile{Port: 1443}
	if saved != nil {
		if !saved.Valid() {
			return LocalProfile{}, errors.New("Сбросьте параметры локального прокси и попробуйте снова.")
		}
		p = *saved
	} else {
		var key [16]byte
		rand.Read(key[:])
		p.Secret = hex.EncodeToString(key[:])
	}
	// Never change a saved port silently: Telegram may already rely on it.
	var listener net.Listener
	for attempt := 0; attempt < 3; attempt++ {
		port := p.Port
		if attempt > 0 {
			port = 0
		}
		if port != 0 && port == sshPort {
			if saved != nil {
				break
			}
			continue
		}
		ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			n := ln.Addr().(*net.TCPAddr).Port
			if n != sshPort && n >= 1024 {
				p.Port = n
				listener = ln
				break
			}
			ln.Close()
		}
		if saved != nil {
			break
		}
	}
	if listener == nil {
		reason := "Не удалось открыть локальный порт. Освободите его или сбросьте параметры прокси."
		c.status = LocalStatus{Status: Status{Phase: Failed, Reason: reason}}
		return LocalProfile{}, errors.New(reason)
	}
	p.Enabled = true
	key, _ := p.key()
	ctx, cancel := context.WithCancel(context.Background())
	s := &localSession{ctx: ctx, cancel: cancel, listener: listener, key: key, failures: make(map[int16]time.Time),
		endpoint: Endpoint{Port: p.Port, Secret: "dd" + p.Secret, MTProto: true}}
	c.current = s
	c.status = LocalStatus{Status: Status{Phase: Online}, Port: p.Port, Saved: true}
	dial := c.dial
	if dial == nil {
		dial = dialMT
	}
	go c.accept(s, dial)
	return p, nil
}

func (c *LocalController) Stop() { c.end(nil) }

func (c *LocalController) end(failed *localSession) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if failed != nil && c.current != failed {
		return
	}
	if s := c.current; s != nil {
		c.current = nil
		s.cancel()
		s.listener.Close()
	}
	c.status = LocalStatus{Status: Status{Phase: Off}}
	if failed != nil {
		c.status.Status = Status{Phase: Failed, Reason: "Локальный прокси остановлен. Включите его снова."}
	}
}

func (c *LocalController) accept(s *localSession, dial mtDial) {
	slots := make(chan struct{}, 64)
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			c.end(s)
			return
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				c.handle(s, conn, dial)
			}()
		default:
			conn.Close()
		}
	}
}

func (c *LocalController) fresh(s *localSession, h mtHeader) bool {
	id := sha256.Sum256(h[8:56])
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current != s {
		return false
	}
	for _, seen := range s.recent {
		if seen == id {
			return false
		}
	}
	s.recent[s.next] = id
	s.next = (s.next + 1) % len(s.recent)
	return true
}

func (c *LocalController) handle(s *localSession, client net.Conn, dial mtDial) {
	defer client.Close()
	stop := context.AfterFunc(s.ctx, func() { client.Close() })
	defer stop()
	var header mtHeader
	client.SetReadDeadline(time.Now().Add(8 * time.Second))
	if _, err := io.ReadFull(client, header[:]); err != nil {
		return
	}
	target, local, ok := header.accept(s.key)
	if !ok || !c.fresh(s, header) {
		return
	}

	answered, clientEnded := false, false
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.current != s {
			return
		}
		if answered {
			s.responding--
			return
		}
		if clientEnded {
			return
		}
		s.failures[target.dc] = time.Now()
		if s.responding == 0 {
			c.status.Reason = "Telegram не ответил. Клиент может повторить подключение или выбрать свой VPS."
			c.status.Used = false
			c.status.Transport = ""
		}
	}()
	peer, kind, err := dial(s.ctx, target)
	if err != nil {
		return
	}
	defer peer.Close()
	stopPeer := context.AfterFunc(s.ctx, func() { peer.Close() })
	defer stopPeer()
	if s.ctx.Err() != nil {
		return
	}
	init, remote := target.relayHeader()
	peer.SetWriteDeadline(time.Now().Add(8 * time.Second))
	if n, err := peer.Write(init[:]); err != nil || n != len(init) {
		return
	}

	// One reader and one writer per socket. Either direction finishing
	// immediately releases the other, including clients closed mid-handshake.
	done := make(chan struct{})
	go func() {
		defer peer.Close()
		defer close(done)
		pumpMT(client, peer, local.forward, remote.forward, nil)
	}()
	pumpMT(peer, client, remote.reverse, local.reverse, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.current == s {
			s.responding++
			delete(s.failures, target.dc)
			answered = true
			c.status.Used = true
			c.status.Transport = kind
			c.status.Reason = ""
		}
	})
	// Do not label normal client cancellation as a DC outage.
	select {
	case <-done:
		clientEnded = true
	default:
	}
	client.Close()
	peer.Close()
	<-done
}

func pumpMT(src, dst mtConn, decode, encode cipher.Stream, first func()) {
	buf := make([]byte, 32<<10)
	idle := 5 * time.Minute
	if first != nil {
		idle = 20 * time.Second
	}
	for {
		src.SetReadDeadline(time.Now().Add(idle))
		n, err := src.Read(buf)
		if n > 0 {
			b := buf[:n]
			decode.XORKeyStream(b, b)
			encode.XORKeyStream(b, b)
			dst.SetWriteDeadline(time.Now().Add(20 * time.Second))
			if written, e := dst.Write(b); e != nil || written != n {
				return
			}
			if first != nil {
				first()
				first = nil
				idle = 5 * time.Minute
			}
		}
		if err != nil {
			return
		}
	}
}
