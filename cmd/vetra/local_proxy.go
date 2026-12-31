package main

// Called with b.mu held. Both endpoints may run at once. Telegram decides
// which one it uses, and switching tabs never changes an existing session.
func (b *bridge) startLocalProxy() error {
	sshPort := 0
	if profile := b.prefs.Telegram; profile != nil {
		sshPort = profile.Server.LocalPort
	}
	p := b.prefs
	next, err := b.localProxy.Start(p.LocalProxy, sshPort)
	if err != nil {
		return err
	}
	if p.LocalProxy != nil && *p.LocalProxy == next {
		return nil
	}
	p.LocalProxy = &next
	if err := b.save(p); err != nil {
		b.localProxy.Stop()
		return err
	}
	return nil
}

func (b *bridge) stopLocalProxy(forget bool) error {
	b.localProxy.Stop()
	p := b.prefs
	if p.LocalProxy == nil {
		return nil
	}
	if forget {
		p.LocalProxy = nil
	} else {
		next := *p.LocalProxy
		next.Enabled = false
		p.LocalProxy = &next
	}
	return b.save(p)
}
