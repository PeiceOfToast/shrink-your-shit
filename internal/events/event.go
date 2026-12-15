package events

import (
	"fmt"
	"time"
)

// Level is how loud an event is. Debug is hidden unless the bus is opened with Debug.
type Level string

const (
	LevelDebug Level = "debug"
	LevelInfo  Level = "info"
	LevelWarn  Level = "warn"
	LevelError Level = "error"
)

// rank orders levels for filters. An unknown level ranks below every known one.
func (l Level) rank() int {
	switch l {
	case LevelDebug:
		return 0
	case LevelInfo:
		return 1
	case LevelWarn:
		return 2
	case LevelError:
		return 3
	}
	return -1
}

// Kind is what sort of event it is. The UI picks its layout from this.
type Kind string

const (
	KindRunStart  Kind = "run_start"
	KindRunEnd    Kind = "run_end"
	KindStepStart Kind = "step_start"
	KindStepEnd   Kind = "step_end"
	KindDecision  Kind = "decision"
	KindCommand   Kind = "command"
	KindProbe     Kind = "probe"
	KindProgress  Kind = "progress"
	KindSize      Kind = "size"
	KindVariable  Kind = "variable"
	KindMove      Kind = "move"
	KindWarning   Kind = "warning"
	KindError     Kind = "error"
	KindNote      Kind = "note"
	// The app-wide events the pages read: a scan's start, its periodic progress, its end with the
	// counts. They carry no job id and are kept in the log, not a job's record.
	KindScanStart    Kind = "scan.start"
	KindScanProgress Kind = "scan.progress"
	KindScanEnd      Kind = "scan.end"
	// KindLibraryChanged is a library's settings saved, or the library removed (page 09): the pages
	// refetch the library list when the stream carries it.
	KindLibraryChanged Kind = "library.changed"
	// KindShareDown and KindShareUp are a library's share: it dropped, so the library waits for it
	// (its status is share_down), and it answered again, so the pause is cleared (S3-7 slice 5).
	KindShareDown Kind = "share.down"
	KindShareUp   Kind = "share.up"
	// History kinds (logging.md §6.1): a job's life as the app saw it.
	KindQueued    Kind = "queued"
	KindPicked    Kind = "picked"
	KindRetry     Kind = "retry"
	KindRequeued  Kind = "requeued"
	KindCancelled Kind = "cancelled"
	// Outcome kinds: a job's finish as the app saw it. Finish emits one after its commit.
	KindDone    Kind = "done"
	KindSkipped Kind = "skipped"
	KindFailed  Kind = "failed"
	// KindRestored is a replaced original put back from the trash (S2-10c); History shows it as "Original restored".
	KindRestored Kind = "restored"
	// KindWorkerJoined is a paired machine the person allowed (page 10): the Workers list refetches.
	KindWorkerJoined Kind = "worker.joined"
	// KindWorkerPathTest is a folder test ending on a paired machine (page 10): the worker's page
	// refetches that library's test.
	KindWorkerPathTest Kind = "worker.path_test"
	// KindWorkerEncoders is a test run that changed what a worker's encoders list would show (the encoders API
	// doc): the page re-reads the worker.
	KindWorkerEncoders Kind = "worker.encoders"
	// The live "changed" frames (live-events-api.md v3): a page refetches what it shows. One names a thing (its id)
	// or the whole page (null). They are live only — never stored — so a reconnect refetches everything instead of
	// replaying them, and the System log keeps only the lines a person reads.
	KindWorkerChanged   Kind = "worker.changed"
	KindHealthChanged   Kind = "health.changed"
	KindSettingsChanged Kind = "settings.changed"
	KindSummary         Kind = "summary"
	KindWorkflowChanged Kind = "workflow.changed"
	KindNotifyChanged   Kind = "notify.changed"
	KindPairingChanged  Kind = "pairing.changed"
	KindTrashChanged    Kind = "trash.changed"
	KindLogCounts       Kind = "log.counts"
)

var knownKinds = map[Kind]bool{
	KindRestored: true,
	KindRunStart: true, KindRunEnd: true, KindStepStart: true, KindStepEnd: true,
	KindDecision: true, KindCommand: true, KindProbe: true, KindProgress: true,
	KindSize: true, KindVariable: true, KindMove: true, KindWarning: true,
	KindError: true, KindNote: true,
	KindScanStart: true, KindScanProgress: true, KindScanEnd: true, KindLibraryChanged: true,
	KindShareDown: true, KindShareUp: true,
	KindQueued: true, KindPicked: true, KindRetry: true, KindRequeued: true, KindCancelled: true,
	KindDone: true, KindSkipped: true, KindFailed: true,
	KindWorkerJoined:   true,
	KindWorkerPathTest: true,
	KindWorkerEncoders: true,
	KindWorkerChanged:  true, KindHealthChanged: true, KindSettingsChanged: true, KindSummary: true,
	KindWorkflowChanged: true, KindNotifyChanged: true, KindPairingChanged: true, KindTrashChanged: true,
	KindLogCounts: true,
}

// jobKinds are kept in the job's own record (keep "job") rather than only in the log.
var jobKinds = map[Kind]bool{
	KindRunStart: true, KindRunEnd: true, KindStepEnd: true, KindProbe: true,
}

// historyKinds are the kinds that belong to a job's history. They keep "job" like jobKinds.
var historyKinds = map[Kind]bool{
	KindQueued: true, KindPicked: true, KindRetry: true, KindRequeued: true, KindCancelled: true,
	KindDone: true, KindSkipped: true, KindFailed: true, KindRestored: true,
}

// Keep says where an event is kept long-term. Emit sets it from the kind.
type Keep string

const (
	KeepLog Keep = "log"
	KeepJob Keep = "job"
)

func keepFor(k Kind) Keep {
	if jobKinds[k] || historyKinds[k] {
		return KeepJob
	}
	return KeepLog
}

// Command is a copyable command line for a step: argv for the machine, line for the person.
type Command struct {
	Argv []string `json:"argv,omitempty"`
	Line string   `json:"line,omitempty"`
}

// Event is one row of the job record or the app-wide log. Field names are the JSON names in logging.md §3.
type Event struct {
	Seq        int64     `json:"seq"`
	TS         time.Time `json:"ts"`
	JobID      int64     `json:"jobId,omitempty"`
	Attempt    int       `json:"attempt,omitempty"`
	Level      Level     `json:"level"`
	Kind       Kind      `json:"kind"`
	Code       string    `json:"code,omitempty"`
	Source     string    `json:"source,omitempty"`
	StepID     string    `json:"stepId,omitempty"`
	StepType   string    `json:"stepType,omitempty"`
	StepName   string    `json:"stepName,omitempty"`
	StepIndex  int       `json:"stepIndex,omitempty"`
	LibraryID  string    `json:"libraryId,omitempty"`
	WorkerID   string    `json:"workerId,omitempty"`
	Message    string    `json:"message,omitempty"`
	Port       string    `json:"port,omitempty"`
	PortLabel  string    `json:"portLabel,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	DurationMS int64     `json:"durationMs,omitempty"`
	Command    *Command  `json:"command,omitempty"`
	SizeBefore int64     `json:"sizeBefore,omitempty"`
	// Progress is a KindProgress event's numbers. It is live only: the bus keeps the latest per job, never stores it.
	Progress   *Progress      `json:"progress,omitempty"`
	SizeAfter  int64          `json:"sizeAfter,omitempty"`
	NextAction string         `json:"nextAction,omitempty"`
	Data       map[string]any `json:"data,omitempty"`
	Keep       Keep           `json:"keep"`
	// RowID is the row's id in the events table. Query sets it; an event not yet stored has 0.
	RowID int64 `json:"-"`
}

// validate refuses an unknown kind or level. Emit calls it before anything is stored or sent.
func (e Event) validate() error {
	if !knownKinds[e.Kind] {
		return fmt.Errorf("events: unknown kind %q", e.Kind)
	}
	if e.Level.rank() < 0 {
		return fmt.Errorf("events: unknown level %q", e.Level)
	}
	return nil
}

// Filter selects events for a subscriber or a Query. Each zero field matches everything: JobID 0 is every job
// and the app, Attempt 0 every attempt, MinLevel "" every level, and a zero Since or Until is no bound. Since
// and Until are inclusive, compared at millisecond precision as the table stores them. AfterSeq keeps only
// events whose seq is greater. Kind "" is every kind. An unknown MinLevel matches nothing, as Query refuses it.
type Filter struct {
	JobID    int64
	Kind     Kind
	Attempt  int
	MinLevel Level
	Source   string
	StepID   string
	Since    time.Time
	Until    time.Time
	AfterSeq int64
	// The fields below are for Query and Counts only (the System log page). AppOnly keeps the app-wide events, the
	// ones with no job. AfterRowID keeps rows whose id is greater: app-wide seq restarts with each process, so the row
	// id is the stable cursor there. Library and Worker match the ids; Text is a substring of the message.
	AppOnly    bool
	AfterRowID int64
	Library    string
	Worker     string
	Text       string
	// Level is an exact level (the page's Warnings tab lists only warnings). Sources, when set, matches any of the
	// stored source values, so one display name can cover several.
	Level   Level
	Sources []string
}

func (f Filter) match(e Event) bool {
	if f.JobID != 0 && e.JobID != f.JobID {
		return false
	}
	if f.Kind != "" && e.Kind != f.Kind {
		return false
	}
	if f.Attempt != 0 && e.Attempt != f.Attempt {
		return false
	}
	if f.MinLevel != "" && (f.MinLevel.rank() < 0 || e.Level.rank() < f.MinLevel.rank()) {
		return false
	}
	if f.Source != "" && e.Source != f.Source {
		return false
	}
	if f.StepID != "" && e.StepID != f.StepID {
		return false
	}
	if !f.Since.IsZero() && e.TS.UnixMilli() < f.Since.UnixMilli() {
		return false
	}
	if !f.Until.IsZero() && e.TS.UnixMilli() > f.Until.UnixMilli() {
		return false
	}
	if f.AfterSeq > 0 && e.Seq <= f.AfterSeq {
		return false
	}
	return true
}

// Progress is a running encode's latest numbers. A zero field is not known: Pct is set only when the source's
// length is, and ETAms is zero when the speed is not known.
type Progress struct {
	Pct     float64 `json:"pct,omitempty"`
	Speed   float64 `json:"speed,omitempty"`
	ETAms   int64   `json:"etaMs,omitempty"`
	FPS     float64 `json:"fps,omitempty"`
	Encoder string  `json:"encoder,omitempty"`
	// Steps is the workflow's step count for the step this progress belongs to.
	Steps int `json:"steps,omitempty"`
	// Pass and Passes say which pass of a two-pass encode is running ("Pass 1 of 2"); both are
	// zero for a one-pass encode. Pct and ETAms already cover every pass, so the bar never moves back.
	Pass   int `json:"pass,omitempty"`
	Passes int `json:"passes,omitempty"`
}
