package kick

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"vetra/internal/local"
)

// The UI process leases an already-bound loopback listener from the active
// session. An engine restart or a closed control connection revokes the lease.
func Run(ctx context.Context, notify func(Status)) error {
	if !Available || os.Geteuid() == 0 || os.Getuid() != os.Geteuid() {
		return ErrLaunch
	}
	exe, e := os.Executable()
	if e != nil || !filepath.IsAbs(exe) {
		return ErrLaunch
	}
	lease, err := local.OpenKick(ctx)
	if err != nil {
		return ErrLease
	}
	defer lease.Close()
	p := &pool{ctx: ctx, parent: "/private/tmp", notify: notify, empty: 30 * time.Second, idle: 90 * time.Second, cooldown: 15 * time.Second,
		start: func(ctx context.Context, dir string, attempt func(int)) (*relay, error) {
			return connect(ctx, exe, dir, attempt)
		},
	}
	notify(Status{})
	p.serve(lease.Listener)
	return nil
}
