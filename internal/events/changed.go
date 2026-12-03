package events

import "time"

// changedKinds are the live "changed" frames (live-events-api.md v3). They are given to subscribers only: every
// sink refuses them, so a reconnect cannot replay one and the page refetches everything it shows instead.
var changedKinds = map[Kind]bool{
	KindWorkerChanged: true, KindHealthChanged: true, KindSettingsChanged: true, KindSummary: true,
	KindWorkflowChanged: true, KindNotifyChanged: true, KindPairingChanged: true, KindTrashChanged: true,
	KindLogCounts: true,
}

// IsChanged says whether kind is a live "changed" frame: a page refetches on one and it is never stored.
func IsChanged(k Kind) bool { return changedKinds[k] }

// The windows a frame of each kind is coalesced in: at most 2 a second per (kind, id), and summary and log.counts at
// most 1 a second. They are Bus fields so a test can shorten them.
const (
	changedEvery = 500 * time.Millisecond
	countsEvery  = time.Second
)

// changedKey names one thing a frame is about. An empty id is a frame about the page as a whole (null in its data).
type changedKey struct {
	kind Kind
	id   string
}

// changedState is one (kind, id)'s last frame and the one waiting in a burst. A burst sends the first frame at once
// and the newest one when the window ends, so the last change is always delivered.
type changedState struct {
	sent  time.Time
	id    string
	timer *time.Timer
}

// coalescedEvery is how often one frame of kind may be sent.
func (b *Bus) coalescedEvery(kind Kind) time.Duration {
	if kind == KindSummary || kind == KindLogCounts {
		if b.countEvery > 0 {
			return b.countEvery
		}
		return countsEvery
	}
	if b.changeEvery > 0 {
		return b.changeEvery
	}
	return changedEvery
}

// Changed sends one "changed" frame for kind and id (an empty id is null in the frame's data), after the write that
// caused it has committed. Frames for the same (kind, id) are coalesced: the first goes at once, at most one more
// after the window, carrying the newest id. It does nothing for a kind that is not a changed frame.
func (b *Bus) Changed(kind Kind, id string) {
	if !changedKinds[kind] {
		return
	}
	every := b.coalescedEvery(kind)
	key := changedKey{kind: kind, id: id}

	b.cMu.Lock()
	st := b.changed[key]
	if st == nil {
		st = &changedState{}
		b.changed[key] = st
	}
	st.id = id
	now := b.clock()
	if now.Sub(st.sent) >= every {
		st.sent = now
		b.cMu.Unlock()
		b.emitChanged(kind, id)
		return
	}
	if st.timer == nil {
		st.timer = time.AfterFunc(every-now.Sub(st.sent), func() { b.flushChanged(key) })
	}
	b.cMu.Unlock()
}

// flushChanged sends the newest id a burst left behind, once. It runs on the key's timer.
func (b *Bus) flushChanged(key changedKey) {
	b.cMu.Lock()
	st := b.changed[key]
	if st == nil {
		b.cMu.Unlock()
		return
	}
	st.timer = nil
	st.sent = b.clock()
	id := st.id
	b.cMu.Unlock()
	b.emitChanged(key.kind, id)
}

// emitChanged gives subscribers one changed frame: its kind names it, and its data carries only the thing's id (null
// when the frame is about the whole page). Both sinks refuse it, so it is never stored.
func (b *Bus) emitChanged(kind Kind, id string) {
	var data map[string]any
	if id == "" {
		data = map[string]any{"id": nil}
	} else {
		data = map[string]any{"id": id}
	}
	_ = b.Emit(Event{Kind: kind, Level: LevelInfo, Source: "live", Data: data})
}

// stopChanged ends every window a burst left open, so a closed bus starts no new frame.
func (b *Bus) stopChanged() {
	b.cMu.Lock()
	defer b.cMu.Unlock()
	for _, st := range b.changed {
		if st.timer != nil {
			st.timer.Stop()
		}
	}
	b.changed = map[changedKey]*changedState{}
}

// linesCommitted sends log.counts once a committed batch carried an app-wide warn or error line. The frame comes
// after the commit, so a page that refetches the counts on it sees the line.
func (b *Bus) linesCommitted(rows []Event) {
	for _, e := range rows {
		if e.JobID == 0 && (e.Level == LevelWarn || e.Level == LevelError) && !changedKinds[e.Kind] {
			b.Changed(KindLogCounts, "")
			return
		}
	}
}
