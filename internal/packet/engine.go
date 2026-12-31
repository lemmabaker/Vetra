package packet

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"vetra/internal/core"
	"vetra/internal/delivery"
	"vetra/internal/local"
)

const (
	Base      = core.Runtime + "/Engine"
	pfctl     = "/sbin/pfctl"
	readyFile = core.Runtime + "/engine.pid"
)

func pf(stdin string, args ...string) (string, error) { return runCommand(stdin, pfctl, args...) }

var systemPF = filterSession{dir: core.Runtime, command: pf, boot: bootID}

func Recover() error { return systemPF.recover() }

func EngineConflict() bool {
	for _, n := range []string{"utunws", "nfqws2", "zapret2mac"} {
		if _, err := runCommand("", "/usr/bin/pgrep", "-x", n); err == nil {
			return true
		}
	}
	for _, a := range []string{"com.apple/zapret-macos", "com.apple/zapret2mac"} {
		if out, e := pf("", "-a", a, "-s", "rules"); e == nil && strings.Contains(out, "route-to") {
			return true
		}
	}
	return false
}

type Engine struct {
	Kick      *local.KickPort
	UID       int
	child     *exec.Cmd
	done      chan struct{}
	watchdog  *exec.Cmd
	guardDone chan struct{}
	keep      *os.File
	tunnel    string
	direct    *deliverySession
}

func (e *Engine) Alive() bool {
	if e.child == nil || e.watchdog == nil {
		return false
	}
	select {
	case <-e.done:
		return false
	case <-e.guardDone:
		return false
	default:
		return true
	}
}
func (e *Engine) Active() bool {
	if !e.Alive() {
		return false
	}
	status, err := pf("", "-s", "info")
	if err != nil || !strings.HasPrefix(field(status, "Status"), "Enabled") {
		return false
	}
	out, err := pf("", "-a", anchor, "-s", "rules")
	return err == nil && strings.Contains(out, e.tunnel) && strings.Count(out, "route-to") >= 2
}
func (e *Engine) watch() error {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return err
	}
	key := hex.EncodeToString(id)
	if err := systemPF.mark(key); err != nil {
		return err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	exe, err := os.Executable()
	if err != nil {
		writer.Close()
		return err
	}
	cmd := exec.Command(exe, "guard", key, strconv.Itoa(e.child.Process.Pid))
	cmd.Stdin = reader
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		writer.Close()
		return err
	}
	e.keep = writer
	e.watchdog = cmd
	done := make(chan struct{})
	e.guardDone = done
	go func() { _ = cmd.Wait(); close(done) }()
	return nil
}

// Guard runs in a separate process. EOF on the parent pipe, or the engine
// disappearing, invalidates the PF redirect even if the primary loop is stuck.
func Guard(key string, pid int) error {
	if os.Geteuid() != 0 || pid < 2 || len(key) != 32 {
		return errors.New("invalid guard")
	}
	if !guardNotification(pid) {
		end := make(chan struct{})
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(end) }()
		tick := time.NewTicker(400 * time.Millisecond)
		defer tick.Stop()
		for running := true; running; {
			select {
			case <-end:
				running = false
			case <-tick.C:
				running = syscall.Kill(pid, 0) == nil
			}
		}
	}
	return systemPF.guard(key, func() error {
		// Only signal the exact engine that belonged to this activation.
		if out, err := runCommand("", "/bin/ps", "-p", strconv.Itoa(pid), "-o", "comm="); err == nil && strings.TrimSpace(out) == Base+"/nfqws2" {
			_ = syscall.Kill(pid, syscall.SIGTERM)
		}
		return nil
	})
}
func (e *Engine) Stop() error {
	e.direct.stop()
	e.direct = nil
	err := Recover()
	if e.keep != nil {
		e.keep.Close()
		e.keep = nil
	}
	if e.watchdog != nil {
		guard := e.watchdog
		done := e.guardDone
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			_ = guard.Process.Kill()
			<-done
		}
		e.watchdog = nil
		e.guardDone = nil
	}
	if e.child != nil {
		_ = e.child.Process.Signal(syscall.SIGTERM)
		select {
		case <-e.done:
		case <-time.After(1300 * time.Millisecond):
			_ = e.child.Process.Kill()
			<-e.done
		}
		e.child = nil
		e.done = nil
	}
	_ = os.Remove(readyFile)
	e.tunnel = ""
	return err
}
func freeTunnel() (int, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return 0, err
	}
	used := map[string]bool{}
	for _, it := range ifaces {
		used[it.Name] = true
		addrs, _ := it.Addrs()
		for _, addr := range addrs {
			p, er := netip.ParsePrefix(addr.String())
			if er == nil && p.Bits() >= 8 && (p.Contains(netip.MustParseAddr("10.254.249.2")) || p.Contains(netip.MustParseAddr("10.254.249.1"))) {
				return 0, errors.New("Локальная сеть использует адреса виртуального интерфейса.")
			}
		}
	}
	for i := 87; i < 108; i++ {
		if !used[fmt.Sprintf("utun%d", i)] {
			return i, nil
		}
	}
	return 0, errors.New("Нет свободного интерфейса utun.")
}
func (e *Engine) Start(ctx context.Context, n Network, c core.Config, p core.Plan) (err error) {
	if !n.Ready() || !p.Valid() {
		return errors.New("Сеть или профиль недоступны.")
	}
	if err = e.Stop(); err != nil {
		return err
	}
	if EngineConflict() {
		return errors.New("Остановите ZapretMac или другой активный zapret перед запуском.")
	}
	unit, err := freeTunnel()
	if err != nil {
		return err
	}
	tunnel := fmt.Sprintf("utun%d", unit)
	spec, err := rules(n, tunnel, e.UID, c.Voice)
	if err != nil {
		return err
	}
	if err = WriteLists(Base, c); err != nil {
		return err
	}
	args, err := core.Arguments(c, p, Base)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, e.Stop())
		}
	}()
	// nfqws2 opens BPF and utun first, then drops to nobody before executing Lua.
	// The pid file is only written after all scripts have initialized.
	opts := []string{"--intercept=1", "--port=1", "--user=nobody", "--pidfile=" + readyFile}
	cmd := exec.Command(Base+"/nfqws2", append(opts, args...)...)
	cmd.Env = append(EngineEnv(Base), "ZAPRET_IFACE="+n.Device, "ZAPRET_GATEWAY_MAC="+n.Router, "ZAPRET_UTUN_UNIT="+strconv.Itoa(unit+1))
	cmd.Dir = filepath.Join(Base, "bin")
	// Caller-owned, bounded notifications. The renderer never sees these.
	// stdout is drained even if registration fails or the worker is stopping.
	var observed chan netip.Addr
	if !c.DisableDirect {
		observed = make(chan netip.Addr, 128)
		cmd.Stdout = &edgeNotices{out: observed}
	}
	// The engine and the unprivileged resolver get opposite ends of an
	// anonymous datagram socket. No listener, disk path or packet data.
	var selector *os.File
	if c.UsesMediaSelection(p) {
		if endpoints, pairErr := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0); pairErr == nil {
			for _, fd := range endpoints {
				syscall.CloseOnExec(fd)
			}
			native := os.NewFile(uintptr(endpoints[0]), "engine-media")
			selector = os.NewFile(uintptr(endpoints[1]), "resolver-media")
			defer native.Close()
			defer func() {
				if selector != nil {
					selector.Close()
				}
			}()
			cmd.ExtraFiles = []*os.File{native}
			cmd.Env = append(cmd.Env, "VETRA_MEDIA_FD=3")
		}
	}
	// Never log packets, hostnames or the user's router.
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("Не удалось открыть ядро zapret2. %w", err)
	}
	e.child = cmd
	e.tunnel = tunnel
	terminated := make(chan struct{})
	e.done = terminated
	go func() { _ = cmd.Wait(); close(terminated) }()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
wait:
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-terminated:
			return errors.New("Ядро не смогло открыть utun или BPF. Проверьте конфликты с сетевыми утилитами.")
		case <-timeout.C:
			return errors.New("Ядро не подтвердило запуск за 5 секунд.")
		case <-tick.C:
			ready, _ := os.ReadFile(readyFile)
			if strings.TrimSpace(string(ready)) == strconv.Itoa(cmd.Process.Pid) {
				if _, e := net.InterfaceByName(tunnel); e == nil {
					break wait
				}
			}
		}
	}
	if _, err = runCommand("", "/sbin/ifconfig", tunnel, "10.254.249.1", "10.254.249.2", "netmask", "255.255.255.255", "up"); err != nil {
		return errors.New("Не удалось включить локальный интерфейс.")
	}
	if _, err = pf(spec, "-n", "-a", anchor, "-f", "-"); err != nil {
		return errors.New("Системный фильтр отклонил правила Vetra.")
	}
	if Discover() != n {
		return errors.New("За время запуска сеть изменилась. Повторю автоматически.")
	}
	err = systemPF.locked(func() error {
		if err := e.watch(); err != nil {
			return err
		}
		if err := systemPF.acquire(); err != nil {
			return err
		}
		global, err := pf("", "-s", "rules")
		if err != nil || !strings.Contains(global, `anchor "com.apple/*"`) {
			return errors.New("Нет стандартного раздела com.apple в PF. Системные правила оставлены без изменений.")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !e.Alive() {
			return errors.New("Ядро остановилось до применения правил.")
		}
		if _, err = pf(spec, "-a", anchor, "-f", "-"); err != nil || !e.Active() {
			return errors.New("PF не подтвердил маршрутизацию. Правила Vetra сняты.")
		}
		return nil
	})
	if err != nil {
		return err
	}
	var kick *local.KickPort
	if c.KickAllowed() {
		kick = e.Kick
	}
	e.direct = startDelivery(ctx, e.UID, n, delivery.For(c), observed, selector, kick)
	selector = nil // ownership transferred to the resolver supervisor
	return ctx.Err()
}
