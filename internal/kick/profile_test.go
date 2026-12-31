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

func TestPrivateRelayEnvironment(t *testing.T) {
	t.Setenv("SESSION_SHOULD_NOT_ESCAPE", "private")
	t.Setenv("SSLKEYLOGFILE", "unused")
	t.Setenv("ALL_PROXY", "unwanted")
	t.Setenv("SSH_AUTH_SOCK", "unwanted")
	script := `set -eu
test "${SESSION_SHOULD_NOT_ESCAPE-unset}" = unset
test "${SSLKEYLOGFILE-unset}" = unset
test "${ALL_PROXY-unset}" = unset
test "${SSH_AUTH_SOCK-unset}" = unset
test "$HOME" -ef .
test "$TMPDIR" -ef .
echo test >"$TMPDIR/temporary-file"
` + waiting
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	root := t.TempDir()
	exe := fixture(t, script)
	if err := withProfile(root, func(dir string) error {
		r, e := startRelay(ctx, exe, dir, time.Second)
		if e != nil {
			return e
		}
		r.close()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if files, e := os.ReadDir(root); e != nil || len(files) > 0 {
		t.Fatal("relay data remained after exit")
	}
}
