package daemon

import (
	"testing"
	"time"
	"vetra/internal/core"
)

func beginTrial(t *testing.T, auto bool) *harness {
	t.Helper()
	h := setup(t, auto)
	if h.apply(h.ctx, core.Request{Op: "try-video"}) == nil {
		t.Fatal("trial while off")
	}
	h.do("enable")
	if h.apply(h.ctx, core.Request{Op: "try-video"}) == nil {
		t.Fatal("trial during health check")
	}
	h.reply(report())
	h.do("try-video")
	if h.state.Stage != "preview" || h.state.TrialUntil != h.now.Add(previewDuration).UnixMilli() || h.state.Current.Video != "stream-9" || len(h.state.Report.Checks) != 0 {
		t.Fatal(h.state)
	}
	return h
}

func TestTemporaryProfileTimesOutAndCannotPersist(t *testing.T) {
	h := beginTrial(t, true)
	for _, op := range []string{"enable", "configure", "search", "check", "forget"} {
		if h.apply(h.ctx, core.Request{Op: op}) == nil {
			t.Fatal("allowed concurrent operation", op)
		}
	}
	h.tick(89 * time.Second)
	if h.state.Stage != "preview" || h.cancel != nil || h.saved.For(h.n).Video != "" {
		t.Fatal("premature save or background probe")
	}
	h.tick(time.Second)
	if h.state.Stage != "" || h.state.TrialUntil != 0 || h.state.Current.Video != "" || !h.state.Report.Healthy() || h.saved.For(h.n).Video != "" || !h.engine.Active() {
		t.Fatal("timeout rollback", h.state)
	}
	if h.apply(h.ctx, core.Request{Op: "keep-video"}) == nil {
		t.Fatal("accepted a stale confirmation")
	}
	h.do("try-video")
	h.now = h.now.Add(91 * time.Second)
	if h.apply(h.ctx, core.Request{Op: "keep-video"}) == nil || h.state.Current.Video != "" {
		t.Fatal("accepted after expiration")
	}
}

func TestPlaybackKeepAndCancel(t *testing.T) {
	for _, auto := range []bool{false, true} {
		h := beginTrial(t, auto)
		first := h.state.Current
		h.tick(45 * time.Second)
		h.do("try-video")
		if h.state.Current == first || h.state.Current.Video != "stream-10" {
			t.Fatal("did not switch")
		}
		h.tick(60 * time.Second)
		h.do("keep-video")
		if h.saved.For(h.n) != h.state.Current || h.state.Stage != "" || h.state.Current.Video != "stream-10" || (h.saved.Config.Plan == h.state.Current) == auto {
			t.Fatal("selection not saved in correct scope")
		}
		kept := h.state.Current
		for i := 0; i < 10; i++ {
			h.do("try-video")
			if h.state.Current == kept {
				t.Fatal("offered original profile")
			}
		}
		h.do("cancel")
		if h.state.Current != kept || h.saved.For(h.n) != kept || h.playback != nil {
			t.Fatal("cancel")
		}
		h.do("try-video")
		h.do("stop")
		if h.engine.Active() || h.saved.For(h.n) != kept || h.state.Stage != "" || h.playback != nil {
			t.Fatal("stop")
		}
	}
}

func TestPlaybackRollbackOnFailureAndNetworkChange(t *testing.T) {
	h := beginTrial(t, true)
	h.failSave = true
	if h.apply(h.ctx, core.Request{Op: "keep-video"}) == nil || h.state.Current.Video != "" || !h.engine.Active() {
		t.Fatal("failed save")
	}
	h.failSave = false
	h.engine.failNext = true
	if h.apply(h.ctx, core.Request{Op: "try-video"}) == nil || h.playback != nil || h.state.Current.Video != "" || !h.engine.Active() {
		t.Fatal("engine failure")
	}
	h.do("try-video")
	h.n.Device = "en3"
	if h.apply(h.ctx, core.Request{Op: "keep-video"}) == nil || h.playback != nil || h.engine.Active() || h.saved.For(h.n).Video != "" {
		t.Fatal("switched network")
	}
}
