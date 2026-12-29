package packet

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"vetra/internal/core"
)

func EngineEnv(base string) []string {
	return []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=C", "HOME=/var/empty", "EXEDIR=" + base}
}
func checkInvocation(root, exe string, plan core.Plan, c core.Config, interpreter bool) error {
	args, err := core.Arguments(c, plan, root)
	if err != nil {
		return err
	}
	flags := []string{"--dry-run", "--intercept=0"}
	if interpreter {
		flags = []string{"--intercept=0"}
		if runtime.GOOS == "linux" {
			flags = append(flags, "--interpreter")
		} // Linux dry initialization in an unprivileged process.
	}
	if runtime.GOOS == "darwin" {
		flags = append(flags, "--port=1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, append(flags, args...)...)
	cmd.Dir = filepath.Join(root, "bin")
	cmd.Env = EngineEnv(root)
	out, err := cmd.CombinedOutput()
	// Engine diagnostics can contain absolute file names, including the
	// user's home directory. Only print a fixed failure and a known profile.
	if ctx.Err() != nil {
		return fmt.Errorf("%s (init=%t): engine timeout", plan.Title(), interpreter)
	}
	if err != nil {
		return fmt.Errorf("%s (init=%t): engine check failed", plan.Title(), interpreter)
	}
	if strings.Contains(string(out), "Everything after this profile is unreachable") {
		return fmt.Errorf("%s (init=%t): unreachable group", plan.Title(), interpreter)
	}
	return nil
}

// Selfcheck deliberately runs with interception disabled and without admin rights.
func Selfcheck(exe string, exhaustive bool) error {
	if os.Geteuid() == 0 {
		return fmt.Errorf("run selfcheck as a normal user")
	}
	root, err := os.MkdirTemp("", "Vetra test ")
	if err != nil {
		return fmt.Errorf("cannot create temporary selfcheck directory")
	}
	defer os.RemoveAll(root)
	if exe == "" {
		err = Extract(root)
		exe = filepath.Join(root, "nfqws2")
	} else {
		err = extractAssets(root)
	}
	if err != nil {
		return fmt.Errorf("cannot prepare embedded engine for selfcheck")
	}
	c := core.Defaults()
	c.Include = []string{"example.org"}
	c.Exclude = []string{"www.example.org"}
	if err = WriteLists(root, c); err != nil {
		return fmt.Errorf("cannot prepare test lists")
	}
	if !exhaustive {
		if err = checkInvocation(root, exe, c.Plan, c, true); err != nil {
			return err
		}
		fmt.Println("OK engine initialization, interception off")
		return nil
	}
	count := 0
	for _, p := range core.All {
		for combo := range 4 {
			c.IPSet = combo&1 != 0
			c.Voice = combo&2 != 0
			plan := core.Plan{Main: p.ID}
			if err = checkInvocation(root, exe, plan, c, false); err != nil {
				return err
			}
			count++
		}
		c.IPSet = false
		c.Voice = true
		if err = checkInvocation(root, exe, core.Plan{Main: p.ID}, c, true); err != nil {
			return err
		}
		count++
		for _, video := range core.All {
			if !video.Video || p.ID == video.ID {
				continue
			}
			for _, init := range []bool{false, true} {
				if err = checkInvocation(root, exe, core.Plan{Main: p.ID, Video: video.ID}, c, init); err != nil {
					return err
				}
				count++
			}
		}
	}
	fmt.Printf("OK %d engine checks, %d profiles, interception off (%s/%s)\n", count, len(core.All), runtime.GOOS, runtime.GOARCH)
	return nil
}
