package packet

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func bootID() string {
	value, _ := unix.Sysctl("kern.bootsessionuuid")
	return value
}

// Listen for routing events without sending probes or reading traffic.
// Ignore per-host clones, which can be created by normal web browsing.
// Nothing from a route message ever becomes an argument to pfctl.
func routeEvent(b []byte) bool {
	if len(b) < 4 || b[2] != unix.RTM_VERSION {
		return false
	}
	switch b[3] {
	case unix.RTM_IFINFO, unix.RTM_IFINFO2, unix.RTM_NEWADDR, unix.RTM_DELADDR:
		return true
	case unix.RTM_ADD, unix.RTM_DELETE, unix.RTM_CHANGE:
		if len(b) < 12 {
			return true
		}
		flags := binary.NativeEndian.Uint32(b[8:12])
		return flags&(unix.RTF_HOST|unix.RTF_WASCLONED|unix.RTF_LLINFO) == 0
	}
	return false
}

func WatchPath(ctx context.Context) <-chan struct{} {
	fd, err := unix.Socket(unix.AF_ROUTE, unix.SOCK_RAW, unix.AF_UNSPEC)
	if err != nil {
		return nil
	}
	unix.CloseOnExec(fd)
	if unix.SetNonblock(fd, true) != nil {
		unix.Close(fd)
		return nil
	}
	stream := os.NewFile(uintptr(fd), "routing events")
	if stream == nil {
		unix.Close(fd)
		return nil
	}
	events := make(chan struct{}, 1)
	stop := context.AfterFunc(ctx, func() { _ = stream.Close() })
	go func() {
		defer close(events)
		defer stop()
		defer stream.Close()
		buf := make([]byte, 16384)
		for {
			n, err := stream.Read(buf)
			if err != nil && !errors.Is(err, unix.ENOBUFS) {
				return
			}
			if err != nil || routeEvent(buf[:n]) {
				select {
				case events <- struct{}{}:
				default:
				}
			}
		}
	}()
	return events
}

// Sleep in the kernel until the supervisor's pipe closes or nfqws2 exits.
// Fall back to the portable watcher if process notifications are unavailable.
func guardNotification(pid int) bool {
	q, err := unix.Kqueue()
	if err != nil {
		return false
	}
	defer unix.Close(q)
	changes := []unix.Kevent_t{
		{Ident: 0, Filter: unix.EVFILT_READ, Flags: unix.EV_ADD | unix.EV_ONESHOT},
		{Ident: uint64(pid), Filter: unix.EVFILT_PROC, Flags: unix.EV_ADD | unix.EV_ONESHOT, Fflags: unix.NOTE_EXIT},
	}
	if _, err = unix.Kevent(q, changes, nil, nil); err != nil {
		return errors.Is(err, unix.ESRCH) && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	}
	result := make([]unix.Kevent_t, 1)
	for {
		n, err := unix.Kevent(q, nil, result, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return err == nil && n > 0 && result[0].Flags&unix.EV_ERROR == 0
	}
}
