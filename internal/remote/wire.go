// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"strconv"
	"strings"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// APILevel is the api number in a worker's X-SYP-Worker line, "<version>; api=<n>". A line that names none, or
// names one that is not a number, is 0: a build this wire cannot take (L-REM-2).
func APILevel(line string) int {
	for _, part := range strings.Split(line, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || key != "api" {
			continue
		}
		n, _ := strconv.Atoi(strings.TrimSpace(value))
		return n
	}
	return 0
}

// The lease wire's shapes (/api/worker/v2/claim, renew, finish), defined once for both ends: the server writes the
// claim and reads the other two, and a paired machine reads it the same way (L-REM-3).

// HelloCall is a hello's body: what this machine's detector found, one entry per encoder family (the encoders API
// doc), and whether this build can run an encoder test the server asks for. An older worker sends no body, and the
// server keeps the report it already has.
type HelloCall struct {
	Encoders []hw.FamilyReport `json:"encoders,omitempty"`
	CanTest  bool              `json:"canTest,omitempty"`
}

// TestAsk is a hello's answer asking this machine to run an encoder test: the run's id. A build that does not know
// the field runs its jobs as ever, which is why CanTest in its hello is what the server checks before asking.
type TestAsk struct {
	RunID string `json:"runId"`
}

// ProbeCall is one encoder test result a paired machine sends back: a verdict, or the pass's end. Done carries the
// families the finished pass found, as a hello does; without it the server keeps the report it has.
type ProbeCall struct {
	RunID     string            `json:"runId"`
	Encoder   string            `json:"encoder,omitempty"`
	Family    string            `json:"family,omitempty"`
	Available bool              `json:"available,omitempty"`
	Reason    string            `json:"reason,omitempty"`
	Done      bool              `json:"done,omitempty"`
	Encoders  []hw.FamilyReport `json:"encoders,omitempty"`
}

// ClaimAnswer is the claim's answer: the job this machine may run, or null when there is none for it. A gate the
// worker cannot see (a pause, its hours, its libraries) is an empty answer rather than an error: the same call asks
// again on its next tick.
type ClaimAnswer struct {
	Job *ClaimedJob `json:"job"`
}

// ClaimedJob is one job as the machine gets it: what it runs, the lease it must renew, the file as the scan
// recorded it, and the revision's flow. Path and the library's WorkerPath are this machine's own folders; the
// server translated them, so the worker never carries a mapping of its own.
//
// A job in a library this machine does not see has no Path: Transfer carries the calls that fetch the original
// and send the result back instead, and Name is the original's own name, so the downloaded copy keeps its type.
type ClaimedJob struct {
	ID         string          `json:"id"`
	Attempt    int             `json:"attempt"`
	LeaseID    string          `json:"leaseId"`
	LeaseUntil string          `json:"leaseUntil"`
	Path       string          `json:"path"`
	Name       string          `json:"name,omitempty"`
	Transfer   *Transfer       `json:"transfer,omitempty"`
	Library    ClaimedLibrary  `json:"library"`
	Size       int64           `json:"size"`
	MTime      int64           `json:"mtime"` // unix nanoseconds
	FileID     string          `json:"fileId"`
	Workflow   ClaimedWorkflow `json:"workflow"`
	// Family is the encoder family the server gave this job a place on (the encoders API doc): the worker uses that
	// family's encoder when its tests allow, and "cpu" means the processor. Empty from a server that predates it.
	Family string `json:"family,omitempty"`
}

// Transfer is a no-mount job's two calls: File answers the original's bytes (a GET that resumes with Range),
// and Upload takes the result's parts (a HEAD for the bytes already there, then a PUT at that offset). Both are
// paths on the server, and both carry the lease they belong to.
type Transfer struct {
	File   string `json:"file"`
	Upload string `json:"upload"`
}

// TransferFile is the download path for a lease's job.
func TransferFile(id string, attempt int, lease string) string {
	return "/api/worker/v2/file/" + id + "/" + strconv.Itoa(attempt) + "/" + lease
}

// TransferUpload is the upload path for a lease's job.
func TransferUpload(id string, attempt int, lease string) string {
	return "/api/worker/v2/upload/" + id + "/" + strconv.Itoa(attempt) + "/" + lease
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

// RenewCall is a renew: which job and lease, what the run has to say, and how far it has got. A renew with no
// Progress is a run that is not encoding (between rungs, or between files); the stall watch judges only a run that
// says where it is.
type RenewCall struct {
	ID       string    `json:"id"`
	Attempt  int       `json:"attempt"`
	LeaseID  string    `json:"leaseId"`
	Events   []Event   `json:"events,omitempty"`
	Progress *Progress `json:"progress,omitempty"`
}

// Progress is where an encode has got to, as the flow engine reports it: the output's position and its size so far.
// The stall watch reads it: a run whose position does not move for StallAfter is frozen, and the server stops it
// and puts the job back (L-REM-5).
type Progress struct {
	OutTimeUs int64 `json:"outTimeUs"`
	Size      int64 `json:"size"`
}

// StallAfter is how long a run may hold one progress position before the server takes it for frozen. The old worker
// judged a silent encode after ten minutes; the worker now cites the position every renew (10 s), so the watch sees
// the same run under the same patience.
const StallAfter = 10 * time.Minute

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
	// Data is a probe line's own numbers: its side and the file summary the job page's Before and after table reads.
	// Only a probe line carries it, and a server that does not know the field ignores it, so an older build on either
	// end still works.
	Data map[string]any `json:"data,omitempty"`
}

// holdingWire is why this machine takes no work now, sent with every hello: the code the server knows and the
// sentence the Workers page shows. nil, in the hello's holdingBack, takes work.
type holdingWire struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
