// Command vetra-service runs the authorized session helper and its short-lived
// unprivileged probes. A session ends when the menu bar application exits.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"vetra/internal/core"
	"vetra/internal/daemon"
	"vetra/internal/delivery"
	"vetra/internal/local"
	"vetra/internal/netcheck"
	"vetra/internal/packet"
)

// Set only for the explicit local Kick build. The service never loads Nym.
var kickLab string

func main() {
	// Neither the helper nor its child processes need memory dumps of
	// packets, network configuration or user lists on disk.
	if err := syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{}); err != nil {
		fmt.Fprintln(os.Stderr, "Не удалось отключить запись дампов памяти для службы.")
		os.Exit(1)
	}
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(a []string) error {
	if len(a) == 1 && (a[0] == "selfcheck" || a[0] == "preflight") {
		return packet.Selfcheck("", a[0] == "selfcheck")
	}
	if len(a) == 1 && a[0] == "delivery" && os.Geteuid() != 0 {
		return delivery.Worker()
	}
	if len(a) == 1 && a[0] == "check" && os.Geteuid() != 0 {
		options, err := probeOptions(os.Stdin)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(netcheck.Run(context.Background(), options))
	}
	if runtime.GOOS != "darwin" || os.Geteuid() != 0 {
		return errors.New("требуется macOS и системная авторизация")
	}
	if len(a) == 3 && a[0] == "guard" {
		pid, err := strconv.Atoi(a[2])
		if err != nil {
			return err
		}
		return packet.Guard(a[1], pid)
	}
	if len(a) != 2 && len(a) != 4 {
		return errors.New("invalid arguments")
	}
	uid, err := strconv.Atoi(a[1])
	if err != nil || uid < 501 || uid > 2147483647 {
		return errors.New("invalid owner")
	}
	switch a[0] {
	case "remove":
		if len(a) == 2 {
			return daemon.Remove(uid)
		}
	case "session":
		if len(a) != 4 {
			return errors.New("invalid session")
		}
		parent, err := strconv.Atoi(a[2])
		started, stampErr := strconv.ParseInt(a[3], 10, 64)
		p := local.Panel{PID: parent, UID: uid, Started: started}
		if err != nil || stampErr != nil || !p.Alive() {
			return errors.New("панель Vetra уже закрыта")
		}
		return serve(uid, p)
	}
	return errors.New("invalid operation")
}

// Fail before doing any DNS or HTTPS work. Do not copy the offending
// field, domain or arbitrary bytes from stdin into stderr.
func probeOptions(in io.Reader) (core.ProbeOptions, error) {
	invalid := errors.New("invalid probe parameters")
	data, err := io.ReadAll(io.LimitReader(in, core.MaxRequest+1))
	if err != nil || len(data) > core.MaxRequest {
		return core.ProbeOptions{}, invalid
	}
	var o *core.ProbeOptions
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&o) != nil || o == nil || dec.Decode(new(any)) != io.EOF || !o.Valid() {
		return core.ProbeOptions{}, invalid
	}
	return *o, nil
}

func serve(uid int, panel local.Panel) error {
	file, err := daemon.SessionLock(uid, true)
	if err != nil {
		return err
	}
	defer file.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	// Quitting the panel (including a force-quit) closes the authorized session.
	// The presence check never signals or terminates another user process.
	go func() {
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if !panel.Alive() {
					stop()
					return
				}
			}
		}
	}()
	prefs, err := daemon.Prepare(uid)
	if err != nil {
		return err
	}
	var kickPort *local.KickPort
	if kickLab == "1" {
		kickPort = &local.KickPort{}
	}
	controller := daemon.New(prefs, daemon.Deps{
		Engine: &packet.Engine{UID: uid, Kick: kickPort}, Route: packet.Discover, Save: daemon.SessionSave,
		Changes: packet.WatchPath(ctx),
		Probe: func(ctx context.Context, options core.ProbeOptions) (core.Report, error) {
			var report core.Report
			input, err := json.Marshal(options)
			if err != nil {
				return report, err
			}
			cmd := exec.CommandContext(ctx, exe, "check")
			cmd.Stdin = bytes.NewReader(input)
			cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=/var/empty", "LANG=C"}
			cmd.Dir = "/"
			// This process must use the owner's socket credentials, or PF
			// would test a direct connection rather than the candidate.
			cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: 20}}
			out, err := cmd.Output()
			if err != nil {
				return report, err
			}
			err = json.Unmarshal(out, &report)
			return report, err
		},
	})
	l, err := local.Listen(core.Socket, uid)
	if err != nil {
		return err
	}
	defer l.Close()
	complete := make(chan error, 1)
	var purge atomic.Bool
	handle := func(job context.Context, req core.Request) core.Response {
		if req.Op != "end" && req.Op != "purge" {
			return controller.Handle(job, req)
		}
		reply := controller.Handle(job, core.Request{Op: "stop"})
		if reply.Error == "" {
			if req.Op == "purge" {
				purge.Store(true)
			}
			// Allow the local response to leave the socket before closing it.
			time.AfterFunc(100*time.Millisecond, stop)
		}
		return reply
	}
	go func() { complete <- local.ServeWithKick(ctx, l, uid, panel, handle, kickPort); stop() }()
	runErr := controller.Run(ctx)
	stop()
	serveErr := errors.Join(runErr, <-complete)
	_ = l.Close()
	if serveErr != nil {
		return serveErr
	}
	if purge.Load() {
		return daemon.ClearSession(uid)
	}
	// No executable, capture files, or host lists need to persist between sessions.
	return os.RemoveAll(packet.Base)
}
