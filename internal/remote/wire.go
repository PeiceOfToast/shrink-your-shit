// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// The lease wire's shapes (/api/worker/v2/claim, renew, finish), defined once for both ends: the server writes the
// claim and reads the other two, and a paired machine reads it the same way (L-REM-3).

// ClaimAnswer is the claim's answer: the job this machine may run, or null when there is none for it. A gate the
// worker cannot see (a pause, its hours, its libraries) is an empty answer rather than an error: the same call asks
// again on its next tick.
type ClaimAnswer struct {
	Job *ClaimedJob `json:"job"`
}

// ClaimedJob is one job as the machine gets it: what it runs, the lease it must renew, the file as the scan
// recorded it, and the revision's flow. Path and the library's WorkerPath are this machine's own folders; the
// server translated them, so the worker never carries a mapping of its own.
type ClaimedJob struct {
	ID         string          `json:"id"`
	Attempt    int             `json:"attempt"`
	LeaseID    string          `json:"leaseId"`
	LeaseUntil string          `json:"leaseUntil"`
	Path       string          `json:"path"`
	Library    ClaimedLibrary  `json:"library"`
	Size       int64           `json:"size"`
	MTime      int64           `json:"mtime"` // unix nanoseconds
	FileID     string          `json:"fileId"`
	Workflow   ClaimedWorkflow `json:"workflow"`
}

// ClaimedLibrary is the library a claimed job is in: its name, and the folder on each side of the mapping.
type ClaimedLibrary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	ServerPath string `json:"serverPath"`
	WorkerPath string `json:"workerPath"`
	Mode       string `json:"mode"`
}

// ClaimedWorkflow is the revision a job runs: the flow as the server stored it, resolved for this computer's
// languages, and the revision number the result reports.
type ClaimedWorkflow struct {
	ID       int64     `json:"id"`
	Revision int       `json:"revision"`
	Flow     flow.Flow `json:"flow"`
}

// RenewCall is a renew: which job and lease, what the run has to say, and how far it has got. Progress is accepted
// and not read yet: the stall watch that needs it is PR 5.
type RenewCall struct {
	ID       string  `json:"id"`
	Attempt  int     `json:"attempt"`
	LeaseID  string  `json:"leaseId"`
	Events   []Event `json:"events,omitempty"`
	Progress any     `json:"progress,omitempty"`
}

// RenewAnswer is the renewed lease's expiry.
type RenewAnswer struct {
	LeaseUntil string `json:"leaseUntil"`
}

// FinishCall is the attempt's result and the lines that ended with it.
type FinishCall struct {
	ID      string  `json:"id"`
	Attempt int     `json:"attempt"`
	LeaseID string  `json:"leaseId"`
	Result  Result  `json:"result"`
	Events  []Event `json:"events,omitempty"`
}

// Result is jobs.Result as the wire carries it. A stage-only run adds Staged: the file it left for the server to
// commit, which the server checks and places under its own safety.
type Result struct {
	Verdict    string     `json:"verdict"`
	Outcome    string     `json:"outcome,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	Code       string     `json:"code,omitempty"`
	FailedStep string     `json:"failedStep,omitempty"`
	NextAction string     `json:"nextAction,omitempty"`
	SkipReason string     `json:"skipReason,omitempty"`
	SizeBefore int64      `json:"sizeBefore,omitempty"`
	SizeAfter  int64      `json:"sizeAfter,omitempty"`
	OutputPath string     `json:"outputPath,omitempty"`
	Staged     *StagedRun `json:"staged,omitempty"`
}

// StagedRun is what a stage-only run left on the shared folder, as this machine saw it: the new file and its
// subtitles with their identities, and both sizes.
type StagedRun struct {
	Folder     string       `json:"folder"`
	Path       string       `json:"path"`
	Name       string       `json:"name"`
	Ident      safety.Ident `json:"ident"`
	Sidecars   []StagedPart `json:"sidecars,omitempty"`
	SizeBefore int64        `json:"sizeBefore"`
	SizeAfter  int64        `json:"sizeAfter"`
}

// StagedPart is one extracted subtitle: the name part it takes beside the new file, and its identity.
type StagedPart struct {
	Part  string       `json:"part"`
	Ident safety.Ident `json:"ident"`
}

// Event is one line a worker reports: when it happened on that machine, what sort of line it is, its level and a
// stable code, and the sentence the job page shows. The kind is what the job page lays the log out by — a step's
// start and end, its decision, the command it ran — and the step fields are how the job's own steps are paired. The
// server checks the kind against the kinds a run may send and stores the line at its own time when the worker's is
// not usable (review #1003, 2).
type Event struct {
	TS        time.Time `json:"ts"`
	Level     string    `json:"level"`
	Kind      string    `json:"kind,omitempty"`
	Code      string    `json:"code,omitempty"`
	Message   string    `json:"message"`
	StepID    string    `json:"stepId,omitempty"`
	StepType  string    `json:"stepType,omitempty"`
	StepName  string    `json:"stepName,omitempty"`
	StepIndex int       `json:"stepIndex,omitempty"`
	// Port and PortLabel are a decision's answer ("work" or "nothing") and its words, so the server
	// can say a remote step decided to do nothing without re-reading the database.
	Port       string `json:"port,omitempty"`
	PortLabel  string `json:"portLabel,omitempty"`
	DurationMS int64  `json:"durationMs,omitempty"`
	// Progress is a progress line's numbers, so the server can show a remote job's progress as a local one's.
	Progress *events.Progress `json:"progress,omitempty"`
}
