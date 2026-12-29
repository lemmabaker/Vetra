package core

import (
	"slices"
	"strings"
)

// Order matters: the first six cover different approaches. Full search is only
// offered on demand. Automatic searches take successive short batches.
var priority = []string{"general", "general-alt14", "general-simple-fake", "general-fake-tls-auto-alt4", "general-alt13", "general-alt12", "general-alt9", "general-fake-tls-auto", "general-alt3", "general-alt6", "general-exp"}

// Failures on the independent delivery routes must not trigger a profile
// search, invalidate a good candidate or count as a profile improvement.
func (c Check) Independent() bool { return c.ID == "roblox" || c.ID == "places" || c.ID == "twitch" }
func (r Report) DeliveryFault() bool {
	return slices.ContainsFunc(r.Checks, func(c Check) bool { return c.Independent() && !c.Ignored && !c.OK })
}
func (r Report) Result(id string) (Check, bool) {
	for _, c := range r.Checks {
		if c.ID == id {
			return c, true
		}
	}
	return Check{}, false
}
func (r Report) Online() bool { c, ok := r.Result("control"); return ok && c.OK }
func (r Report) Healthy() bool {
	if !r.Online() {
		return false
	}
	count := 0
	for _, c := range r.Checks {
		if c.ID == "control" || c.Independent() || c.Ignored {
			continue
		}
		count++
		if !c.OK {
			return false
		}
	}
	return count > 0
}
func (r Report) Faults() (video, other bool) {
	for _, c := range r.Checks {
		if c.Ignored || c.OK || c.ID == "control" || c.Independent() {
			continue
		}
		if c.ID == "youtube" || c.ID == "image" || c.ID == "video" {
			video = true
		} else {
			other = true
		}
	}
	return
}

// Improvement requires a strict superset of confirmed successes. A transient
// latency difference cannot displace an otherwise working plan.
func (r Report) Improves(previous Report) bool {
	if !r.Online() || !previous.Online() {
		return false
	}
	gained := false
	for _, old := range previous.Checks {
		if old.Ignored || old.ID == "control" || old.Independent() {
			continue
		}
		now, ok := r.Result(old.ID)
		if !ok || now.Ignored || (old.OK && !now.OK) {
			return false
		}
		if now.OK && !old.OK {
			gained = true
		}
	}
	return gained
}

// Confirms requires that the same endpoints still work on the second try.
// A success on a different service cannot confirm a transient first result.
func (r Report) Confirms(first Report) bool {
	if !r.Online() || !first.Online() || r.Plan != first.Plan {
		return false
	}
	for _, old := range first.Checks {
		if old.Ignored || !old.OK || old.Independent() {
			continue
		}
		now, ok := r.Result(old.ID)
		if !ok || !now.OK || now.Ignored {
			return false
		}
	}
	return true
}
func (c Check) retryable() bool {
	if c.Ignored || c.OK || c.ID == "control" || c.Independent() {
		return false
	}
	switch c.Issue {
	case "dns", "cancelled", "certificate", "url":
		return false
	case "http":
		return c.Code != 429 && c.Code != 404 && c.Code < 500
	}
	return true
}

func (r Report) HasRetryableFailure() bool {
	return r.Online() && slices.ContainsFunc(r.Checks, Check.retryable)
}

// RepeatFailure avoids churning profiles on a single timeout, on unrelated
// transient errors, or on failures that changing a packet strategy cannot fix.
func (r Report) RepeatFailure(previous Report) bool {
	if !r.Online() || !previous.Online() || previous.Plan != r.Plan {
		return false
	}
	for _, now := range r.Checks {
		if !now.retryable() {
			continue
		}
		if old, found := previous.Result(now.ID); found && old.retryable() {
			return true
		}
	}
	return false
}

// Candidates preserves priority but skips repeated effective rules. A
// separate video override can entirely replace a stream variant's custom
// behaviour. Different named profiles may also share identical video groups.
func (cfg Config) Candidates(current Plan, last Report, full bool) []Plan {
	video, other := last.Faults()
	if !last.Online() || (!video && !other) {
		return nil
	}
	var ids []string
	if video && !other {
		ids = []string{"stream-9", "general-alt14", "stream-10", "stream-11", "stream-1", "stream-12"}
	} else if !video && slices.ContainsFunc(last.Checks, func(c Check) bool {
		return !c.OK && !c.Ignored && (c.ID == "discord" || c.ID == "gateway" || c.ID == "media")
	}) {
		ids = []string{"chat-1", "general", "chat-2", "general-alt14", "chat-3", "chat-4"}
	}
	for _, id := range priority {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, p := range All {
		if !slices.Contains(ids, p.ID) {
			ids = append(ids, p.ID)
		}
	}
	// Direct rules do not vary with the plan. Omit them from the comparison
	// to avoid consulting any user lists. Honour IPSet and Voice as selected.
	cfg.DisableDirect = true
	seen := make(map[string]bool)
	first := func(p Plan) bool {
		args, err := Arguments(cfg, p, "")
		if err != nil {
			return false
		}
		key := strings.Join(args, "\x00")
		if seen[key] {
			return false
		}
		seen[key] = true
		return true
	}
	first(current)
	var plans []Plan
	add := func(p Plan) {
		p = p.Normal()
		if first(p) {
			plans = append(plans, p)
		}
	}
	for _, id := range ids {
		switch {
		case video && !other:
			if supportsVideo(id) {
				add(Plan{current.Main, id})
			}
		case !video && other && supportsVideo(current.Youtube()):
			add(Plan{id, current.Youtube()})
		default:
			add(Plan{Main: id})
		}
	}
	// A combined group such as ALT5 cannot be split. Try whole profiles too
	// when the user explicitly asks for a full search.
	if full {
		for _, id := range ids {
			add(Plan{Main: id})
		}
	} else if len(plans) > 6 {
		plans = plans[:6]
	}
	return plans
}

// NextBatch advances across the full list and wraps only when it is exhausted.
func (cfg Config) NextBatch(current Plan, last Report, offset int) ([]Plan, int) {
	pool := cfg.Candidates(current, last, true)
	if offset < 0 || offset >= len(pool) {
		offset = 0
	}
	end := min(len(pool), offset+6)
	if end == len(pool) {
		return pool[offset:end], 0
	}
	return pool[offset:end], end
}
