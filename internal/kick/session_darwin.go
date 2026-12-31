package kick

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// Only launch a signed, installed browser from its fixed application bundle.
// LaunchServices might reuse a running browser and ignore the profile flags.
func browser(parent context.Context) string {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	for _, app := range []struct{ name, identifier, team string }{
		{"Yandex", "ru.yandex.desktop.yandex-browser", "477EAT77S3"},
		{"Google Chrome", "com.google.Chrome", "EQHXZ8M8AV"},
	} {
		root := "/Applications/" + app.name + ".app"
		path := filepath.Join(root, "Contents", "MacOS", app.name)
		if real, err := filepath.EvalSymlinks(path); err != nil || real != path {
			continue
		}
		requirement := `-R=anchor apple generic and identifier "` + app.identifier + `" and certificate leaf[subject.OU] = "` + app.team + `"`
		if exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", "--all-architectures", requirement, root).Run() == nil {
			return path
		}
	}
	return ""
}

// Run owns only this process and this private directory. No browser output,
// URLs or credentials are collected, including on startup failure.
func Run(ctx context.Context, start string, retry func(int), started func()) error {
	if !Available {
		return ErrRelay
	}
	path := browser(ctx)
	if path == "" {
		return ErrBrowser
	}
	exe, e := os.Executable()
	if e != nil || !filepath.IsAbs(exe) {
		return ErrLaunch
	}
	return isolated(ctx, "/private/tmp", exe, path, start, retry, started)
}
