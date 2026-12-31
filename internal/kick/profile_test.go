package kick

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDisposeOnlyOwnedProfile(t *testing.T) {
	root := t.TempDir()
	keep := filepath.Join(root, "untouched")
	if err := os.WriteFile(keep, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	var path string
	err := withProfile(root, func(dir string) error {
		path = dir
		st, e := os.Stat(dir)
		if e != nil || st.Mode().Perm() != 0700 {
			t.Fatal("unsafe directory")
		}
		if os.Symlink(keep, filepath.Join(dir, "entry")) != nil {
			t.Fatal("fixture")
		}
		return ErrLaunch
	})
	if err != ErrLaunch {
		t.Fatal(err)
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("left profile on error")
	}
	if _, e := os.Stat(keep); e != nil {
		t.Fatal("removed unrelated file")
	}
}
func TestRefuseProfileReplacement(t *testing.T) {
	root := t.TempDir()
	var path string
	err := withProfile(root, func(dir string) error {
		path = dir
		if os.Rename(dir, dir+"-moved") != nil || os.Mkdir(dir, 0700) != nil {
			t.Fatal("fixture")
		}
		return nil
	})
	if err != ErrCleanup {
		t.Fatal("accepted different directory")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("deleted replacement")
	}
}

func TestNoDirectoryRequestBeforeValidation(t *testing.T) {
	root := t.TempDir()
	for _, invalid := range []string{"", "some_name", "kick.com/sample", "https://kick.com/u?ref=test", "https://other.invalid/", "--debug"} {
		err := isolated(context.Background(), root, "unavailable", "unavailable", invalid, nil, func() {
			t.Error("attempted to start a browser")
		})
		if err != ErrChannel {
			t.Fatal("input reached relay setup")
		}
	}
}

func TestPrivateBrowserEnvironment(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SESSION_SHOULD_NOT_ESCAPE", "private")
	t.Setenv("SSLKEYLOGFILE", "should-not-exist")
	t.Setenv("ALL_PROXY", "unwanted")
	t.Setenv("SSH_AUTH_SOCK", "unwanted")
	app := fixture(t, `set -eu
test "${SESSION_SHOULD_NOT_ESCAPE-unset}" = unset
test "${SSLKEYLOGFILE-unset}" = unset
test "${ALL_PROXY-unset}" = unset
test "${SSH_AUTH_SOCK-unset}" = unset
test "$HOME" != "$TMPDIR"
test "$TMPDIR" -ef .
test "$TMPDIR/../browser" -ef "${1#--user-data-dir=}"
test -d "$TMPDIR/../relay"
if test "$HOME" -ef "$TMPDIR/../relay"; then exit 31; fi
test -f "$HOME/home-marker"
echo test >"$TMPDIR/temporary-file"
`)
	if err := os.WriteFile(filepath.Join(home, "home-marker"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	root := t.TempDir()
	err := isolated(ctx, root, fixture(t, waiting), app, "https://kick.com/sample", nil, func() {})
	if err != nil {
		t.Fatal(err)
	}
	if files, e := os.ReadDir(root); e != nil || len(files) > 0 {
		t.Fatal("temporary browser data remained after exit")
	}
}
