package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"vetra/internal/core"
	"vetra/internal/update"
)

type testChannel struct {
	checks, downloads int
	version           string
	err               error
}

func (s *testChannel) Latest(ctx context.Context, version string) (update.Release, error) {
	s.checks++
	if version != core.Version {
		return update.Release{}, update.ErrRelease
	}
	if s.err != nil {
		return update.Release{}, s.err
	}
	return update.Release{Version: s.version}, nil
}

func (s *testChannel) Download(ctx context.Context, installed string, r update.Release, progress func(int)) (update.Package, error) {
	s.downloads++
	return update.Package{}, update.ErrSignature
}

func TestUpdateSchedule(t *testing.T) {
	now := time.Now()
	p := updatePreferences{}
	if p.due(now) {
		t.Fatal("background network before opt-in")
	}
	p.Automatic = true
	if !p.due(now) {
		t.Fatal("initial check")
	}
	p.Attempt = now.Unix()
	if p.due(now.Add(23*time.Hour+59*time.Minute)) || !p.due(now.Add(24*time.Hour)) || !p.due(now.Add(-time.Hour)) {
		t.Fatal("clock or cadence")
	}
	for _, v := range []string{"1.0.0", core.Version, "3.0.-1", "9999999.1.1", "1.12.0-alpha", "bad"} {
		if (updatePreferences{Latest: v}).sanitized().Latest != "" {
			t.Error("untrusted version", v)
		}
	}
	for _, input := range []string{
		`{"op":"update-check","value":"x"}`, `{"op":"update-auto","value":"maybe"}`, `{"op":"update-install","path":"somewhere"}`,
		`{"op":"update-access"}`, `{"op":"update-forget"}`, `{"op":"update-check","token":"x"}`, `{"op":"update-download","telegram":{}}`, `{"op":"update-install","config":{}}`, `{"op":"update-forget","token":"x"}`,
	} {
		if _, e := decode(input); e == nil {
			t.Error("payload accepted", input)
		}
	}
	for _, input := range []string{`{"op":"update-check"}`, `{"op":"update-auto","value":"on"}`, `{"op":"update-install"}`} {
		if _, e := decode(input); e != nil {
			t.Error(input, e)
		}
	}
}
func TestPublicUpdates(t *testing.T) {
	b := createBridge(t.TempDir(), "")
	v := &memoryVault{items: map[string]string{"unrelated": "test-value"}, denyRead: true, denyWrite: true}
	b.vault = v
	s := &testChannel{version: "2.0.0"}
	run := func(op string) error {
		t.Helper()
		p, _, err := b.runUpdate(t.Context(), s, b.prefs.Updates, updateJob{op: op}, nil)
		if p != b.prefs.Updates {
			t.Fatal("stored and displayed policy disagree")
		}
		return err
	}
	for _, op := range []string{"update-access", "update-forget"} {
		if run(op) != errUpdateCommand || s.checks != 0 || b.localSettingsExist() {
			t.Fatal("legacy operation accepted")
		}
	}
	s.err = update.ErrUnavailable
	if run("update-check") != s.err || s.checks != 1 || b.prefs.Updates.Checked != 0 || b.prefs.Updates.Attempt == 0 {
		t.Fatal("failed check retried or marked successful")
	}
	s.err = nil
	if run("update-check") != nil || s.checks != 2 || b.prefs.Updates.Latest != "2.0.0" || b.prefs.Updates.Checked == 0 || s.downloads != 0 {
		t.Fatal("metadata-only check")
	}
	if next := createBridge(b.folder, ""); next.prefs.Updates != b.prefs.Updates {
		t.Fatal("state after relaunch")
	}
	s.version = "2.0.1"
	if run("update-download") != errUpdateMoved || s.downloads != 0 {
		t.Fatal("downloaded a changed release")
	}
	if run("update-download") != update.ErrSignature || s.downloads != 1 {
		t.Fatal("manual action not isolated")
	}
	if v.reads != 0 || v.writes != 0 || len(v.items) != 1 {
		t.Fatal("update touched SSH storage")
	}
}

func TestMigrationPreservesOptIn(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		b := createBridge(t.TempDir(), "")
		old, err := json.Marshal(b.prefs)
		if err != nil {
			t.Fatal(err)
		}
		var obj map[string]any
		if err = json.Unmarshal(old, &obj); err != nil {
			t.Fatal(err)
		}
		obj["updates"] = map[string]any{"automatic": automatic, "authorized": true, "checked": 123}
		old, err = json.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(b.folder, preferenceFile)
		if err = os.WriteFile(path, old, 0600); err != nil {
			t.Fatal(err)
		}
		b = createBridge(b.folder, "")
		if b.prefs.Updates.Automatic != automatic || b.prefs.Updates.Checked != 123 {
			t.Fatal("lost update settings")
		}
		if _, _, err = b.runUpdate(t.Context(), &testChannel{}, b.prefs.Updates, updateJob{op: "update-check"}, nil); err != nil {
			t.Fatal(err)
		}
		disk, err := os.ReadFile(path)
		ui, e := json.Marshal(b.status())
		if err != nil || e != nil || bytes.Contains(disk, []byte("authorized")) || bytes.Contains(ui, []byte("authorized")) || bytes.Contains(ui, []byte("needsAccess")) {
			t.Fatal("obsolete access flag exposed")
		}
	}
}

func TestUpdateFailClosed(t *testing.T) {
	b := createBridge(t.TempDir(), "")
	s := &testChannel{version: "2.0.0"}
	job := updateJob{op: "update-check"}
	if e := os.Symlink(filepath.Join(t.TempDir(), "other"), filepath.Join(b.folder, preferenceFile)); e != nil {
		t.Fatal(e)
	}
	if _, _, e := b.runUpdate(t.Context(), s, b.prefs.Updates, job, nil); !errors.Is(e, errSettings) || b.prefs.Updates != (updatePreferences{}) {
		t.Fatal("rollback after unsafe settings")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, e := b.runUpdate(ctx, s, b.prefs.Updates, job, nil); e != context.Canceled || b.prefs.Updates != (updatePreferences{}) {
		t.Fatal("cancel")
	}
}
