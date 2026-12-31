package kick

import (
	"context"
	"net"
	"sync"
	"time"
)

type starter func(context.Context, string, func(int)) (*relay, error)

// A burst of parallel connections shares one lazy, unprivileged Nym child.
// Nothing contacts Nym when only the listener or DNS is active.
type pool struct {
	ctx                   context.Context
	parent                string
	start                 starter
	notify                func(Status)
	empty, idle, cooldown time.Duration
	wg                    sync.WaitGroup

	mu         sync.Mutex
	current    *generation
	retryAfter time.Time
}
type generation struct {
	ctx      context.Context
	cancel   context.CancelFunc
	ready    chan struct{}
	retired  chan struct{}
	emptyNow chan struct{}
	peer     relayPeer // published when ready closes
	p        *pool
	clients  int
	last     time.Time // excludes the mixnet's own cover traffic
}

func (p *pool) acquire() *generation {
	p.mu.Lock()
	// An idle child can spend a moment shutting down. Let a new connection
	// wait for it without replaying a request or overlapping two identities.
	for p.current != nil && p.current.ctx.Err() != nil {
		retired := p.current.retired
		p.mu.Unlock()
		select {
		case <-p.ctx.Done():
			return nil
		case <-retired:
		}
		p.mu.Lock()
	}
	if p.ctx.Err() != nil || time.Now().Before(p.retryAfter) {
		p.mu.Unlock()
		return nil
	}
	g := p.current
	if g == nil {
		ctx, cancel := context.WithCancel(p.ctx)
		g = &generation{ctx: ctx, cancel: cancel, ready: make(chan struct{}), retired: make(chan struct{}), emptyNow: make(chan struct{}, 1), p: p}
		p.current = g
		p.wg.Add(1)
		go g.run()
	}
	g.clients++
	g.last = time.Now()
	p.mu.Unlock()
	select {
	case <-g.ready:
		if g.ctx.Err() == nil {
			return g
		}
	case <-g.ctx.Done():
	}
	g.release()
	return nil
}
func (g *generation) touch() {
	g.p.mu.Lock()
	g.last = time.Now()
	g.p.mu.Unlock()
}
func (g *generation) release() {
	g.p.mu.Lock()
	g.clients--
	g.last = time.Now()
	if g.clients == 0 {
		select {
		case g.emptyNow <- struct{}{}:
		default:
		}
	}
	g.p.mu.Unlock()
}
func (g *generation) activeFor() time.Duration {
	p := g.p
	p.mu.Lock()
	defer p.mu.Unlock()
	limit := p.idle
	if g.clients == 0 {
		limit = p.empty
	}
	d := time.Until(g.last.Add(limit))
	if d <= 0 {
		g.cancel()
	}
	return d
}

func (g *generation) run() {
	p := g.p
	defer p.wg.Done()
	err := withProfile(p.parent, func(dir string) error {
		defer g.cancel()
		progress := func(n int) { p.notify(Status{Attempt: n}) }
		progress(1)
		r, err := p.start(g.ctx, dir, progress)
		if err != nil {
			return err
		}
		defer r.close()
		if g.ctx.Err() != nil {
			return nil
		}
		g.peer = r.peer
		g.touch()
		p.notify(Status{Online: true})
		close(g.ready)
		timer := time.NewTimer(p.empty)
		defer timer.Stop()
		for {
			select {
			case <-g.ctx.Done():
				return nil
			case <-g.emptyNow:
				timer.Reset(p.empty)
			case <-timer.C:
				d := g.activeFor()
				if d <= 0 {
					return nil
				}
				timer.Reset(d)
			case <-r.done:
				g.cancel()
				if r.exit == 4 {
					return ErrNoReply
				}
				return ErrLost
			}
		}
	})
	g.cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.current = nil
	close(g.retired)
	if p.ctx.Err() != nil {
		return
	}
	if err != nil {
		p.retryAfter = time.Now().Add(p.cooldown)
	}
	p.notify(Status{Err: err})
}

func (p *pool) serve(listener *net.TCPListener) {
	ctx, cancel := context.WithCancel(p.ctx)
	p.ctx = ctx
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer func() {
		cancel()
		stop()
		_ = listener.Close()
		p.wg.Wait()
	}()
	limit := make(chan struct{}, maxStreams)
	for {
		c, err := listener.AcceptTCP()
		if err != nil {
			return
		}
		select {
		case limit <- struct{}{}:
			p.wg.Add(1)
			go func() {
				defer p.wg.Done()
				defer func() { <-limit }()
				p.forward(c)
			}()
		default:
			_ = c.Close()
		}
	}
}
