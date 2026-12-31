package packet

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"vetra/internal/core"
	"vetra/internal/delivery"
	"vetra/internal/local"
)

const scopeKey = "State:/Network/Service/org.vetra.community.delivery/DNS"

func staticBypass(n Network) string {
	bypass := skipAddresses
	local, _ := netip.ParsePrefix(n.Local)
	if local.IsValid() && !local.Addr().IsPrivate() {
		bypass += ", " + local.Masked().String()
	}
	return bypass
}

// The only table this worker may modify is Vetra's existing skip table.
// Never insert a prefix or replace the local/DNS exclusions with a partial list.
type directTable struct {
	fixed   string
	entries map[netip.Addr]time.Time
	replace func(string) error
	// A lower bound: extending an existing entry may leave it earlier
	// than necessary, never later than the first possible expiry.
	pruneAt time.Time
}

func (d *directTable) refresh(ips []netip.Addr, now time.Time) error {
	if len(ips) > 64 {
		return errors.New("too many addresses")
	}
	known := true
	for _, ip := range ips {
		if !core.PublicIPv4(ip) {
			return errors.New("unexpected address")
		}
		if _, ok := d.entries[ip]; !ok {
			known = false
		}
	}
	until := now.Add(10 * time.Minute)
	// Notifications often repeat the same edge many times per stream.
	// Only the supervisor owns this map. Refresh those leases in place,
	// after validating the entire batch, without touching PF.
	if known && (len(d.entries) == 0 || now.Before(d.pruneAt)) {
		for _, ip := range ips {
			d.entries[ip] = until
		}
		if len(ips) != 0 && until.Before(d.pruneAt) {
			d.pruneAt = until
		}
		return nil
	}
	// Stage mutations separately. A failed PF operation must not commit
	// any additions, expirations or renewals, including the prune deadline.
	next := make(map[netip.Addr]time.Time, len(d.entries)+len(ips))
	changed := !known
	for ip, end := range d.entries {
		if end.After(now) {
			next[ip] = end
		} else {
			changed = true
		}
	}
	for _, ip := range ips {
		next[ip] = until
	}
	if len(next) > 768 {
		return errors.New("direct address limit reached")
	}
	if changed {
		var b strings.Builder
		b.WriteString(strings.ReplaceAll(d.fixed, ", ", "\n"))
		b.WriteByte('\n')
		for _, ip := range slices.SortedFunc(maps.Keys(next), netip.Addr.Compare) {
			b.WriteString(ip.String())
			b.WriteByte('\n')
		}
		if err := d.replace(b.String()); err != nil {
			return err
		}
	}
	d.entries = next
	d.pruneAt = time.Time{}
	for _, end := range next {
		if d.pruneAt.IsZero() || end.Before(d.pruneAt) {
			d.pruneAt = end
		}
	}
	return nil
}

// The temporary configd key is owned by scutil's open session. EOF or process
// death removes it without touching networksetup, /etc/hosts or /etc/resolver.
func scopeScript(port int, opts delivery.Options) (string, error) {
	domains := opts.Domains()
	if port < 1024 || port > 65535 || len(domains) == 0 {
		return "", errors.New("invalid scope")
	}
	return fmt.Sprintf("d.init\nd.add ServerAddresses * 127.0.0.1\nd.add ServerPort # %d\nd.add SupplementalMatchDomains * %s\nd.add SupplementalMatchDomainsNoSearch # 1\nd.add SearchOrder # 101000\nadd %s temporary\n", port, strings.Join(domains, " "), scopeKey), nil
}
func scopeVisible(dns string, port int, domains []string) bool {
	seen := map[string]bool{}
	for section := range strings.SplitSeq(dns, "resolver #") {
		host := field(section, "domain")
		if host != "" && field(section, "nameserver[0]") == "127.0.0.1" && field(section, "port") == strconv.Itoa(port) {
			seen[host] = true
		}
	}
	for _, domain := range domains {
		if !seen[domain] {
			return false
		}
	}
	return len(domains) > 0
}
func openPair() (*os.File, *os.File, int, error) {
	for range 4 {
		u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			return nil, nil, 0, err
		}
		port := u.LocalAddr().(*net.UDPAddr).Port
		t, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		if err != nil {
			u.Close()
			continue
		}
		uf, err := u.File()
		u.Close()
		if err != nil {
			t.Close()
			return nil, nil, 0, err
		}
		tf, err := t.File()
		t.Close()
		if err != nil {
			uf.Close()
			return nil, nil, 0, err
		}
		return uf, tf, port, nil
	}
	return nil, nil, 0, errors.New("no loopback port")
}

func (e *Engine) KickRoute() string {
	if e.Kick == nil || e.direct == nil || !e.direct.active.Load() {
		return ""
	}
	if e.direct.kick.Load() {
		return "armed"
	}
	return "busy"
}

type deliverySession struct {
	kick     atomic.Bool
	cancel   context.CancelFunc
	done     chan struct{}
	active   atomic.Bool
	conflict atomic.Bool
	video    atomic.Int64
	unknown  atomic.Int64
	quality  atomic.Uint32
	api      atomic.Uint32
}

func (d *deliverySession) stop() {
	if d != nil {
		d.cancel()
		<-d.done
	}
}

// TwitchRoute reports only the latest local resolver outcome. It does
// not imply that the channel is live, or that its player selected 1080p.
func (e *Engine) TwitchRoute() string {
	if e.direct == nil || !e.direct.active.Load() {
		return delivery.RouteFallback
	}
	return observedRoute(e.direct.quality.Load())
}

func (e *Engine) TwitchAPIRoute() string {
	if e.direct == nil || !e.direct.active.Load() {
		return delivery.RouteFallback
	}
	return observedRoute(e.direct.api.Load())
}

// Do not retain edge addresses or domain names. A working endpoint does
// not assert that a player received a particular stream.
func (e *Engine) YouTubeRoute() string {
	d := e.direct
	if d == nil || !d.active.Load() {
		return ""
	}
	return d.videoStatus(time.Now().Unix())
}

func (d *deliverySession) videoStatus(now int64) string {
	ready := d.video.Load() > now
	if d.unknown.Load() > now {
		if ready {
			return delivery.VideoPartial
		}
		return delivery.VideoUnknown
	}
	if ready {
		return delivery.VideoReady
	}
	return ""
}

func observedRoute(value uint32) string {
	switch value {
	case 1:
		return delivery.RouteHD
	case 2:
		return delivery.RouteFallback
	}
	return ""
}

func (e *Engine) DeliveryIssue() string {
	if d := e.direct; d != nil && !d.active.Load() {
		if d.conflict.Load() {
			return "На Mac действуют другие правила DNS. Подбор адресов и внешние маршруты отключены."
		}
		return "Временные правила DNS недоступны. Vetra продолжает работу с обычными адресами сети."
	}
	return ""
}

func startDelivery(parent context.Context, uid int, n Network, o delivery.Options, observed <-chan netip.Addr, selector *os.File, kick *local.KickPort) *deliverySession {
	if len(o.Domains()) == 0 {
		if selector != nil {
			selector.Close()
		}
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	d := &deliverySession{cancel: cancel, done: make(chan struct{})}
	ready := make(chan struct{})
	go func() {
		defer close(d.done)
		defer d.active.Store(false)
		defer cancel()
		d.supervise(ctx, ready, uid, n, o, observed, selector, kick)
	}()
	select {
	case <-ready:
	case <-d.done:
	case <-ctx.Done():
	case <-time.After(2800 * time.Millisecond):
	}
	return d
}

func (d *deliverySession) supervise(ctx context.Context, ready chan struct{}, uid int, n Network, o delivery.Options, observed <-chan netip.Addr, selector *os.File, kick *local.KickPort) {
	defer func() {
		if selector != nil {
			selector.Close()
		}
	}()
	exe, err := os.Executable()
	if err != nil || uid < 501 || uid > 2147483647 || !n.Ready() {
		return
	}
	o.Servers = delivery.SystemServers()
	if !dnsAllowed(n.Device, o, 0) {
		d.conflict.Store(true)
		return
	}
	uf, tf, port, err := openPair()
	if err != nil {
		return
	}
	defer uf.Close()
	defer tf.Close()
	input, err := scopeScript(port, o)
	if err != nil {
		return
	}
	// Reserve the endpoint before publishing its DNS answer. On conflicts
	// retain the existing DNS route for Kick and all other services.
	if kick != nil && o.Direct {
		if release, err := kick.Reserve(); err == nil {
			defer release()
			o.Kick = true
			d.kick.Store(true)
		}
	}
	child := exec.CommandContext(ctx, exe, "delivery")
	child.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=/var/empty", "LANG=C"}
	child.Dir = "/"
	child.ExtraFiles = []*os.File{uf, tf}
	if selector != nil && o.YouTube {
		child.ExtraFiles = append(child.ExtraFiles, selector)
		child.Env = append(child.Env, "VETRA_MEDIA_FD=5")
	}
	child.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: 20}}
	ctrl, err := child.StdinPipe()
	if err != nil {
		return
	}
	defer ctrl.Close()
	output, err := child.StdoutPipe()
	if err != nil {
		return
	}
	defer output.Close()
	if child.Start() != nil {
		return
	}
	// The resolver now owns the inherited endpoint. Do not retain another
	// reader in the supervisor after the worker exits.
	if selector != nil {
		selector.Close()
		selector = nil
	}
	defer func() { d.cancel(); _ = child.Wait() }()
	if json.NewEncoder(ctrl).Encode(o) != nil {
		return
	}
	data := make(chan delivery.Update)
	go func() {
		defer d.cancel()
		scan := bufio.NewScanner(output)
		scan.Buffer(make([]byte, 2048), 4096)
		for scan.Scan() {
			var update delivery.Update
			if json.Unmarshal(scan.Bytes(), &update) != nil || !update.Valid(o) {
				return
			}
			select {
			case data <- update:
			case <-ctx.Done():
				return
			}
		}
	}()
	table := &directTable{fixed: staticBypass(n), replace: func(input string) error {
		return systemPF.locked(func() error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if _, err := os.Stat(systemPF.path("activation")); err != nil {
				return err
			}
			_, err := pf(input, "-a", anchor, "-t", "vetrasafe", "-T", "replace", "-f", "-")
			return err
		})
	}}
	// Only wire up the supplemental resolver after the worker confirms startup.
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Second):
		return
	case update := <-data:
		if update.Mode != "" || table.refresh(update.Edges, time.Now()) != nil {
			return
		}
		if _, err = io.WriteString(ctrl, "ok\n"); err != nil {
			return
		}
	}
	if !dnsAllowed(n.Device, o, 0) {
		d.conflict.Store(true)
		return
	}
	reg := exec.CommandContext(ctx, "/usr/sbin/scutil")
	reg.Dir = "/"
	reg.Env = child.Env
	in, err := reg.StdinPipe()
	if err != nil {
		return
	}
	if reg.Start() != nil {
		in.Close()
		return
	}
	closed := make(chan struct{})
	go func() { _ = reg.Wait(); close(closed); d.cancel() }()
	defer func() {
		_ = in.Close()
		d.cancel()
		<-closed
	}()
	if _, err = io.WriteString(in, input); err != nil {
		return
	}
	visible := false
	for range 15 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(80 * time.Millisecond):
		}
		out, err := runCommand("", "/usr/sbin/scutil", "--dns")
		if err == nil && scopeVisible(out, port, o.Domains()) {
			if !compatibleDNS(out, n.Device, o.Servers, o.Domains(), port) {
				d.conflict.Store(true)
				return
			}
			visible = true
			break
		}
	}
	if !visible {
		return
	}
	d.active.Store(true)
	close(ready)
	review := time.NewTicker(15 * time.Second)
	defer review.Stop()
	prune := time.NewTicker(time.Minute)
	defer prune.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ip := <-observed:
			// Browser-selected CDN edges need no DNS interception. Keep the
			// engine independent of how quickly pfctl commits the batch.
			_ = table.refresh(edgeBatch(ip, observed), time.Now())
		case <-review.C:
			if !dnsAllowed(n.Device, o, port) {
				d.conflict.Store(true)
				return
			}
		case <-prune.C:
			_ = table.refresh(nil, time.Now())
		case update := <-data:
			switch update.Mode {
			case delivery.VideoReady:
				d.video.Store(time.Now().Unix() + 90)
			case delivery.VideoUnknown:
				d.unknown.Store(time.Now().Unix() + 30)
			case delivery.RouteHD:
				d.quality.Store(1)
			case delivery.RouteFallback:
				d.quality.Store(2)
			case delivery.RouteAPI:
				d.api.Store(1)
			case delivery.RouteAPIFallback:
				d.api.Store(2)
			}
			result := "ok\n"
			if len(update.Edges) > 0 && table.refresh(update.Edges, time.Now()) != nil {
				result = "failed\n"
			}
			if _, err = io.WriteString(ctrl, result); err != nil {
				return
			}
		}
	}
}
