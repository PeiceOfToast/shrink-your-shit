// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

// Package api serves the HTTP and SSE routes, decoding requests and encoding responses.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/notify"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
	"github.com/PeiceOfToast/shrink-your-shit/internal/share"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
	"github.com/PeiceOfToast/shrink-your-shit/internal/system"
	"github.com/PeiceOfToast/shrink-your-shit/internal/worker"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

const (
	sessionCookie = "syp_session"
	sessionMaxAge = 30 * 24 * 60 * 60 // seconds; the server renews the session on use
	maxBody       = 64 << 10
)

// Deps is the world behind the routes: each module's API, bound when the store is open and
// migrated. Before that the server answers 503 starting.
type Deps struct {
	Access *system.Access
	Events *events.Bus
	DB     *store.DB
	// AppVersion is the running build, shown read-only on the settings page.
	AppVersion string
	// Workflows and Catalog write setup's one transaction; Jobs and Scanner are what the library
	// routes read and start. They are interfaces so a test can fail one step or record a scan.
	Workflows Workflows
	Catalog   *library.Catalog
	Jobs      *jobs.Queue
	Scanner   Scanner
	// Wake asks the worker to pick up newly queued jobs. Stage 1 has no worker loop; cmd wires a
	// no-op. nil means no wake.
	Wake func()
	// StopJob stops a job this process's worker is running, for Cancel (S3-6a). The row is cancelled
	// before it is called, so the worker's own cancel then finds nothing to do. nil means no worker
	// to stop, as in a test.
	StopJob func(id int64)
	// DiskFree reads the free space of the volume that holds a folder. nil reports 0.
	DiskFree func(path string) (uint64, error)
	// Try is flow.Try with the real media and safety behind it (S2-5): the flow run on one file,
	// bounded, with nothing kept. A test swaps in a double.
	Try func(ctx context.Context, f flow.Flow, file string) (flow.TryResult, error)
	// Commit is flow.Commit: a paired machine's staged file is placed here, by this server, under its
	// own safety (L-REM-3). nil refuses a staged result, which is a server without the commit path.
	Commit func(ctx context.Context, in flow.CommitInput) flow.Result
	// Workers is the built-in worker's stored settings (page 10). nil uses a store over DB.
	Workers *workers.Store
	// Cards is the hardware detector's last finished pass, for the Workers page's card and encoders.
	// nil means no card, as on a machine with none and in most tests.
	Cards CardAnswer
	// Shares is the SMB/NFS share service (stage 3 item 7): the store, validation, and the mount
	// actions behind the Mounter. nil means a server without the shares group.
	Shares *share.Service
	// ShareDown answers whether a share's point is a live mount (S3-7): the reconnect and the resume
	// loop ask it before they clear a pause. nil uses the library package's bounded predicate; a test
	// sets its own, since a fake helper makes a folder rather than a mount.
	ShareDown func(ctx context.Context, point string) bool
	// Now is the server's clock, which decides where "Done today" starts. nil means time.Now.
	Now func() time.Time
	// Doctor is the app's own health check (page 11): GET /doctor serves its last run or runs it again.
	Doctor *system.Doctor
	// Pauser is the worker this process runs: the pause and resume routes and the page's pause state reach it.
	// nil means no worker runs here.
	Pauser *worker.Worker
	// Notify is the notification targets and their settings (page 11). nil leaves the routes unable
	// to answer, which a real server never is.
	Notify *notify.Store
	// NotifySender posts a Test's message. nil means a default sender; a test swaps in one whose
	// client answers without the network.
	NotifySender *notify.Sender
	// Remote is the paired machines: their pairings, join requests, tokens and presence (page 10's
	// Add worker). nil uses a store over DB.
	Remote *remote.Store
	// JoinBase is the host:port the pairing command carries, which the other machine must reach.
	// Empty falls back to the request's Host; cmd/syp sets the listen address's port on a private
	// address of this machine.
	JoinBase string
}

// shareDown asks whether a share's point is a live mount, bounded: a stat on a dead mount can hang
// (risk 2), so even the library package's predicate runs in a goroutine with a limit.
func (d *Deps) shareDown(ctx context.Context, point string) bool {
	if d.ShareDown != nil {
		return d.ShareDown(ctx, point)
	}
	return library.ShareDownWithin(ctx, point, library.ShareProbeTimeout)
}

// now is when the server thinks it is, for the settings that turn on the server's local day.
func (d *Deps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// CardAnswer is the hardware detector as the Workers page reads it: the last finished pass, and the pass a person
// asks for with Test the encoders. *hw.Detector has this shape.
type CardAnswer interface {
	Current() (hw.Answer, bool)
	// TestRun starts a pass for the worker and returns its id at once; its results are probe events. "" means a pass
	// was already going that has no id to hand out (the startup pass).
	TestRun(workerID string) string
	// Test is where the latest run the person asked for stands; ok is false before the first one.
	Test() (hw.TestState, bool)
}

// Workflows is flow.Store as the api uses it.
type Workflows interface {
	CreateFromStarterTx(ctx context.Context, tx *sql.Tx, starterID, name string, answers flow.Answers) (int64, int, error)
	Get(ctx context.Context, id int64) (flow.Workflow, error)
	// S2-3: the list, create, the editor's draft, publish, revisions and restore, duplicate, delete.
	List(ctx context.Context) ([]flow.ListItem, error)
	Create(ctx context.Context, f flow.Flow, madeWith string) (int64, int, error)
	Draft(ctx context.Context, id int64) (flow.DraftInfo, error)
	SaveDraft(ctx context.Context, id int64, f flow.Flow, baseRev int) (int, error)
	// S2-4: the guided page's save. baseRev is the draft revision the page read, when it sends
	// one; the save refuses both a stale revision and a draft the editor changed out from under it.
	SaveGuidedDraft(ctx context.Context, id int64, f flow.Flow, baseRev *int) (int, error)
	Publish(ctx context.Context, id int64, given *flow.Flow, vc flow.ValidateContext) (int, error)
	// ReplaceInUse reports whether a live workflow's published revision replaces originals (K17).
	ReplaceInUse(ctx context.Context) (bool, error)
	Revisions(ctx context.Context, id int64) ([]flow.RevisionInfo, error)
	// Revision reads one saved revision: the Workers page counts a running job's steps from the
	// revision the job ran.
	Revision(ctx context.Context, id int64, rev int) (flow.Revision, error)
	Restore(ctx context.Context, id int64, rev int) (int, error)
	Duplicate(ctx context.Context, id int64) (flow.Workflow, error)
	Delete(ctx context.Context, id int64) error
}

// Scanner is library.Scanner as the api uses it: one scan of one library, and the queueing a
// library's counted files get when it is given its first workflow.
type Scanner interface {
	Scan(ctx context.Context, lib library.Library) (library.ScanResult, error)
	QueueFiles(ctx context.Context, lib library.Library) (int, error)
	Status(libID int64) library.ScanStatus
}

// Server is the api's door: the gate every request passes, and the /api/v2 routes behind it.
type Server struct {
	version string
	ready   atomic.Pointer[Deps]
	ui      fs.FS // the built web interface; nil answers every page with the JSON 404
	csrf    http.CrossOriginProtection
	mux     *http.ServeMux
	exe     exeDigest // this server's own build, for the workers that update to it (worker_binary.go)
	sibling exeDigest // the other Linux processor type's build beside it (siblingBuild)
	// updates is what each worker's hello last said about its self-update, by worker id (worker_binary.go).
	updatesMu sync.Mutex
	updates   map[string]workerUpdateJSON
	jobs      atomic.Pointer[jobDeps]
	// stopped closes when the server shuts down, so open event streams end. pingEvery overrides the 15 s ping in tests.
	stopped   chan struct{}
	closeOnce sync.Once
	pingEvery time.Duration
	restores  restoreBook
	// restoreHook is called before each set-up table in an apply. nil in production; a test sets it to fail a restore.
	restoreHook func(table string) error
	// beforeRestore is called in an apply after the early running-jobs check and before the restore. nil in production;
	// a test sets it to start a job in that gap.
	beforeRestore func()
	// beforeStopRequeue is called before each Stop now requeue. nil in production; a test sets it to finish the
	// job in that gap, which is the race the requeue tolerance is for.
	beforeStopRequeue func()
	// beforeClaim is called in a worker's claim after its token is checked and before the claim is made. nil in
	// production; a test sets it to remove the worker in that gap, which is the race ErrWorkerGone answers.
	beforeClaim func()
	// keepCountErr, when set, is what the keep count read answers in a test; nil in production.
	keepCountErr error
	// pruneErr, when set, is what the backup prune answers in a test; nil in production.
	pruneErr error
	// commitTimeout and recordWait shorten the bounds a finish's commit and the recording of its result get. Zero
	// takes the package constants; a test sets them short to run a commit to its own bound.
	commitTimeout time.Duration
	recordWait    time.Duration
	// progMu guards prog: the position each lease's run last reported, for the stall watch (L-REM-5).
	progMu sync.Mutex
	prog   map[string]leaseProgress
	// holdsMu guards holds: why each paired machine takes no work now, from its last hello (page 10).
	holdsMu sync.Mutex
	holds   map[string]workerHoldingBackJSON
	// testMu guards tests, canTest and testSeq: the encoder test each paired machine runs when the page asks, and
	// what its last hello said about running one (page 10).
	testMu  sync.Mutex
	tests   map[string]*remoteTest
	canTest map[string]bool
	testSeq int
}

// New makes a server that answers 503 starting until Ready is called.
func New(version string) *Server {
	s := &Server{version: version, mux: http.NewServeMux(), stopped: make(chan struct{})}
	s.mux.HandleFunc("GET /api/v2/health", s.health)
	s.mux.HandleFunc("GET /api/v2/setup", s.getSetup)
	s.mux.HandleFunc("POST /api/v2/setup", s.postSetup)
	s.mux.HandleFunc("POST /api/v2/signin", s.signin)
	s.mux.HandleFunc("POST /api/v2/signout", s.signout)
	s.mux.HandleFunc("GET /api/v2/jobs", s.listJobs)
	// Job actions (S3-6a): Retry, Cancel and Move to the top for a list of jobs. Literal, so it wins
	// over the {id} subtree below.
	s.mux.HandleFunc("POST /api/v2/jobs/actions", s.jobActions)
	s.mux.HandleFunc("GET /api/v2/jobs/{id}", s.getJob)
	// Run again (S3-6b): a done or skipped job converts the file at its path again, on the same row.
	s.mux.HandleFunc("POST /api/v2/jobs/{id}/convert-again", s.convertAgain)
	s.mux.HandleFunc("GET /api/v2/jobs/{id}/neighbours", s.neighbours)
	s.mux.HandleFunc("GET /api/v2/jobs/{id}/on-disk", s.onDisk)
	s.mux.HandleFunc("GET /api/v2/jobs/{id}/events", s.jobLog)
	s.mux.HandleFunc("GET /api/v2/jobs/{id}/history", s.jobHistory)
	// The Workers page (S3-4): the built-in worker's list row and its settings.
	s.mux.HandleFunc("GET /api/v2/workers", s.listWorkers)
	// Pairing a second machine (page 10's Add worker): the join command, the join requests a machine makes with
	// no code, Allow or Deny, and Remove. The literal join paths win over the {id} subtree.
	s.mux.HandleFunc("GET /api/v2/workers/join-command", s.joinCommand)
	s.mux.HandleFunc("GET /api/v2/workers/join-requests", s.listJoinRequests)
	s.mux.HandleFunc("POST /api/v2/workers/join-requests/{id}/allow", s.allowJoinRequest)
	s.mux.HandleFunc("POST /api/v2/workers/join-requests/{id}/deny", s.denyJoinRequest)
	s.mux.HandleFunc("GET /api/v2/workers/{id}", s.getWorker)
	s.mux.HandleFunc("PATCH /api/v2/workers/{id}", s.patchWorker)
	s.mux.HandleFunc("DELETE /api/v2/workers/{id}", s.removeWorker)
	s.mux.HandleFunc("POST /api/v2/workers/{id}/pause", s.pauseWorker)
	s.mux.HandleFunc("POST /api/v2/workers/{id}/resume", s.resumeWorker)
	s.mux.HandleFunc("POST /api/v2/workers/all/drain", s.drainWorkers)
	s.mux.HandleFunc("POST /api/v2/workers/all/start", s.startWorkers)
	// The worker wire: the other machine's own calls, with its own token and transport rule.
	s.mux.HandleFunc("POST /api/worker/v2/join", s.workerJoin)
	s.mux.HandleFunc("GET /api/worker/v2/join/{id}", s.workerJoinState)
	s.mux.HandleFunc("POST /api/worker/v2/hello", s.workerHello)
	s.mux.HandleFunc("GET /api/worker/v2/binary", s.workerBinary)
	s.mux.HandleFunc("POST /api/worker/v2/path-test", s.workerPathTest)
	s.mux.HandleFunc("POST /api/worker/v2/probe", s.workerProbe)
	// The lease wire: a paired machine claims a job, renews its lease while it runs, and reports the result.
	s.mux.HandleFunc("POST /api/worker/v2/claim", s.workerClaim)
	s.mux.HandleFunc("POST /api/worker/v2/renew", s.workerRenew)
	s.mux.HandleFunc("POST /api/worker/v2/finish", s.workerFinish)
	// The transfer wire: a no-mount job's original (Range resumes it) and the result's parts (HEAD for the offset,
	// PUT to append at it).
	s.mux.HandleFunc("GET /api/worker/v2/file/{id}/{attempt}/{lease}", s.workerFile)
	s.mux.HandleFunc("HEAD /api/worker/v2/upload/{id}/{attempt}/{lease}", s.workerUpload)
	s.mux.HandleFunc("PUT /api/worker/v2/upload/{id}/{attempt}/{lease}", s.workerUpload)
	// Test the encoders (page 10): a fresh pass over this computer's encoders, reported as probe events.
	s.mux.HandleFunc("POST /api/v2/workers/{id}/capabilities/test", s.testWorkerCapabilities)
	// Test one library's folder on a paired machine (page 10): the worker answers on its next hello.
	s.mux.HandleFunc("POST /api/v2/workers/{id}/paths/test", s.testWorkerPath)
	s.mux.HandleFunc("GET /api/v2/events", s.stream)
	// Access (R1-9a): the first-run page's calls, the languages and the guide.
	s.mux.HandleFunc("GET /api/v2/languages", s.getLanguages)
	s.mux.HandleFunc("GET /api/v2/workflows/starters", s.getStarters)
	s.mux.HandleFunc("GET /api/v2/workflows/starters/{id}", s.getStarter)
	s.mux.HandleFunc("GET /api/v2/workflows/guide", s.getGuide)
	// The flow editor's check (S2-2).
	s.mux.HandleFunc("POST /api/v2/workflows/{id}/validate", s.validateWorkflow)
	// Workflows (S2-3): the list, create, the editor's draft, publish, revisions, duplicate, delete.
	s.mux.HandleFunc("GET /api/v2/workflows", s.listWorkflows)
	s.mux.HandleFunc("POST /api/v2/workflows", s.createWorkflow)
	// The guided builder's "What this does" (S2-4). Literal, so it wins over the {rest...} subtree;
	// the answers themselves are below the subtree, beside the draft they save.
	s.mux.HandleFunc("POST /api/v2/workflows/preview", s.previewWorkflow)
	// Trying a flow on one file (S2-5). Literal beside the preview, for the same reason.
	s.mux.HandleFunc("POST /api/v2/workflows/try", s.tryWorkflow)
	// The workflow file (row 11): import is literal for the same reason; export is in the subtree.
	s.mux.HandleFunc("POST /api/v2/workflows/import", s.importWorkflow)
	// Everything below /workflows/ is the {id} subtree. It is one handler per method because Go's
	// mux cannot rank "{id}/revisions" against the starters' literal "/workflows/starters/{id}"
	// (both match "/workflows/starters/revisions"), and neither is more specific. The trailing
	// wildcard is a subset of the literal routes, so those still win.
	s.mux.HandleFunc("GET /api/v2/workflows/{rest...}", s.workflowSubtree)
	s.mux.HandleFunc("PUT /api/v2/workflows/{rest...}", s.workflowSubtree)
	s.mux.HandleFunc("POST /api/v2/workflows/{rest...}", s.workflowSubtree)
	s.mux.HandleFunc("DELETE /api/v2/workflows/{rest...}", s.workflowSubtree)
	s.mux.HandleFunc("GET /api/v2/folders", s.getFolders)
	s.mux.HandleFunc("POST /api/v2/libraries/check", s.checkLibraryFolder)
	// Libraries (R1-9a).
	s.mux.HandleFunc("GET /api/v2/libraries", s.getLibraries)
	s.mux.HandleFunc("POST /api/v2/libraries", s.postLibrary)
	s.mux.HandleFunc("GET /api/v2/libraries/{id}", s.getLibrary)
	s.mux.HandleFunc("GET /api/v2/libraries/{id}/preview", s.getLibraryPreview)
	// The library panel (page 09): Save is one PATCH of the changed fields, Remove is a DELETE.
	s.mux.HandleFunc("PATCH /api/v2/libraries/{id}", s.patchLibrary)
	s.mux.HandleFunc("DELETE /api/v2/libraries/{id}", s.deleteLibrary)
	s.mux.HandleFunc("POST /api/v2/libraries/{id}/scan", s.scanLibrary)
	s.mux.HandleFunc("POST /api/v2/libraries/scan", s.scanAllLibraries)

	// Shares (stage 3 item 7): page 09's Add. The literal /test wins over the {id} routes.
	s.mux.HandleFunc("GET /api/v2/shares", s.getShares)
	s.mux.HandleFunc("POST /api/v2/shares", s.postShare)
	s.mux.HandleFunc("GET /api/v2/shares/address", s.getShareAddress)
	s.mux.HandleFunc("POST /api/v2/shares/test", s.testShare)
	s.mux.HandleFunc("POST /api/v2/shares/{id}/reconnect", s.reconnectShare)
	s.mux.HandleFunc("DELETE /api/v2/shares/{id}", s.deleteShare)
	// The steps' cards (S2-1): the flow editor's form, from the step registry.
	s.mux.HandleFunc("GET /api/v2/step-definitions", s.getStepDefinitions)
	// The bitrate ladder (S2-6): page 07's recommended numbers and the Quality slider's table.
	s.mux.HandleFunc("GET /api/v2/bitrate-ladder", s.getBitrateLadder)
	// Summary and attention (R1-9a).
	s.mux.HandleFunc("GET /api/v2/summary", s.getSummary)
	s.mux.HandleFunc("GET /api/v2/attention", s.getAttention)
	s.mux.HandleFunc("GET /api/v2/backups", s.getBackups)
	s.mux.HandleFunc("POST /api/v2/backups", s.postBackup)
	s.mux.HandleFunc("POST /api/v2/backups/preview", s.postBackupPreview)
	s.mux.HandleFunc("POST /api/v2/backups/apply", s.postBackupApply)
	s.mux.HandleFunc("DELETE /api/v2/backups/{id}", s.deleteBackup)
	s.mux.HandleFunc("GET /api/v2/backups/{id}/download", s.downloadBackup)
	s.mux.HandleFunc("POST /api/v2/access/password", s.postAccessPassword)
	s.mux.HandleFunc("GET /api/v2/access/token", s.getAccessToken)
	s.mux.HandleFunc("POST /api/v2/access/token/rotate", s.postAccessTokenRotate)
	s.mux.HandleFunc("GET /api/v2/log", s.getLog)
	s.mux.HandleFunc("GET /api/v2/log/stream", s.logStream)
	s.mux.HandleFunc("GET /api/v2/log/sources", s.getLogSources)
	s.mux.HandleFunc("GET /api/v2/log/download", s.logDownload)
	s.mux.HandleFunc("POST /api/v2/log/seen", s.postLogSeen)
	s.mux.HandleFunc("GET /api/v2/trash", s.getTrash)
	s.mux.HandleFunc("GET /api/v2/overview", s.getOverview)
	s.mux.HandleFunc("GET /api/v2/settings", s.getSettings)
	// The health check (S4): page 11's results, run again only when asked.
	s.mux.HandleFunc("GET /api/v2/doctor", s.getDoctor)
	s.mux.HandleFunc("PATCH /api/v2/settings", s.patchSettings)
	// Notifications (page 11): the targets, the summary settings and the test send.
	s.mux.HandleFunc("GET /api/v2/notifications", s.getNotifications)
	s.mux.HandleFunc("PATCH /api/v2/notifications", s.patchNotifications)
	s.mux.HandleFunc("GET /api/v2/notifications/events", s.getNotifyEvents)
	s.mux.HandleFunc("GET /api/v2/integrations", s.getIntegrations)
	s.mux.HandleFunc("POST /api/v2/integrations", s.postIntegration)
	s.mux.HandleFunc("POST /api/v2/integrations/test", s.testIntegration)
	s.mux.HandleFunc("PATCH /api/v2/integrations/{id}", s.patchIntegration)
	s.mux.HandleFunc("DELETE /api/v2/integrations/{id}", s.deleteIntegration)
	s.mux.HandleFunc("POST /api/v2/notifications/targets", s.postNotifyTarget)
	s.mux.HandleFunc("PATCH /api/v2/notifications/targets/{id}", s.patchNotifyTarget)
	s.mux.HandleFunc("DELETE /api/v2/notifications/targets/{id}", s.deleteNotifyTarget)
	s.mux.HandleFunc("POST /api/v2/notifications/test", s.postNotifyTest)
	s.mux.HandleFunc("POST /api/v2/trash/{id}/restore", s.restoreTrash)
	s.mux.HandleFunc("/", s.static)
	return s
}

// Ready lets requests through. Events receives a warning for each refused sign-in; it may be nil.
func (s *Server) Ready(d Deps) {
	s.ready.Store(&d)
}

// ServeHTTP is the gate: starting, setup, the ?token= link, the bearer token, CSRF and the session,
// in that order. Then the route.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	ctx := r.Context()
	apiPath := strings.HasPrefix(r.URL.Path, "/api/")
	unsafe := !(r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions)

	// The worker wire has its own tokens and its own transport rule: the browser's session, the access
	// token and the CSRF header are not part of it, and a worker token works nowhere else.
	if strings.HasPrefix(r.URL.Path, "/api/worker/") {
		s.mux.ServeHTTP(w, r)
		return
	}

	needs, err := rs.Access.NeedsAccount(ctx)
	if err != nil {
		internalError(w)
		return
	}
	if needs {
		// Before setup the pages themselves answer (the first-run page is one of them) and so does the
		// allow-list; every other API route says set up first (backend-plan §12).
		if unsafe && !s.csrfOK(r) {
			writeError(w, http.StatusForbidden, "csrf", "That request came from another site, or is missing its header.", "", 0)
			return
		}
		if !apiPath || setupRouteIsAllowed(r.Method, r.URL.Path) {
			s.mux.ServeHTTP(w, r)
			return
		}
		writeError(w, http.StatusForbidden, "setup_needed", "Set up first.", "", 0)
		return
	}

	if r.Method == http.MethodGet && !apiPath && r.URL.Query().Has("token") {
		s.swapToken(w, r, rs)
		return
	}

	byBearer := false
	if token, ok := bearerToken(r); ok {
		if err := rs.Access.CheckBearer(ctx, token); err != nil {
			if errors.Is(err, system.ErrBadToken) {
				writeError(w, http.StatusUnauthorized, "bad_token", "That token isn't right.", "", 0)
				return
			}
			internalError(w)
			return
		}
		byBearer = true // bearer calls skip the CSRF check (L-ACC-2)
	}

	if unsafe && !byBearer && !s.csrfOK(r) {
		writeError(w, http.StatusForbidden, "csrf", "That request came from another site, or is missing its header.", "", 0)
		return
	}

	authed := byBearer
	if !authed {
		if c, err := r.Cookie(sessionCookie); err == nil {
			live, err := rs.Access.LookupSession(ctx, c.Value)
			if err != nil {
				internalError(w)
				return
			}
			authed = live
		}
	}
	if !authed && apiPath && !publicRoute(r.URL.Path) {
		writeError(w, http.StatusUnauthorized, "signed_out", "Sign in first.", "", 0)
		return
	}
	s.mux.ServeHTTP(w, r.WithContext(context.WithValue(ctx, authedKey{}, authed)))
}

// authedKey marks a request that carries a valid session or bearer token, for handlers that answer more to a signed-in caller.
type authedKey struct{}

func isAuthed(r *http.Request) bool {
	v, _ := r.Context().Value(authedKey{}).(bool)
	return v
}

// publicRoute is what answers without a session once setup is done: health, setup, sign-in, sign-out.
// The pages (everything outside /api) answer too; the data behind them does not.
func publicRoute(path string) bool {
	switch path {
	case "/api/v2/health", "/api/v2/setup", "/api/v2/signin", "/api/v2/signout":
		return true
	}
	return false
}

// setupAllowList is what answers before an account exists, with no cookie: /setup and /health, and
// the first-run page's own calls (page 13). Each is the same trust as POST /setup itself. Once setup
// is done they need a session like every other route.
var setupAllowList = []struct{ method, path string }{
	{http.MethodGet, "/api/v2/setup"},
	{http.MethodPost, "/api/v2/setup"},
	{http.MethodGet, "/api/v2/health"},
	{http.MethodGet, "/api/v2/languages"},
	{http.MethodGet, "/api/v2/workflows/starters"},
	{http.MethodGet, "/api/v2/workflows/guide"},
	{http.MethodGet, "/api/v2/folders"},
	{http.MethodPost, "/api/v2/libraries/check"},
}

// setupRouteIsAllowed reports whether a method and path may answer before setup. The starter detail
// route takes an id, so it matches by prefix.
func setupRouteIsAllowed(method, path string) bool {
	for _, row := range setupAllowList {
		if row.method == method && row.path == path {
			return true
		}
	}
	return method == http.MethodGet && strings.HasPrefix(path, "/api/v2/workflows/starters/")
}

// csrfOK is true for a request the browser sent from this origin with the X-SYP header the UI always sends.
func (s *Server) csrfOK(r *http.Request) bool {
	if r.Header.Get("X-SYP") == "" {
		return false
	}
	return s.csrf.Check(r) == nil
}

// swapToken signs the browser in with a ?token= link and redirects to the same page without the token,
// so the token stays out of the address bar and history (§12). A refused token still redirects; the page
// then shows its sign-in form.
func (s *Server) swapToken(w http.ResponseWriter, r *http.Request, rs *Deps) {
	token := r.URL.Query().Get("token")
	cookie, err := rs.Access.SignInToken(r.Context(), remoteHost(r), token, r.UserAgent())
	if err == nil {
		setSessionCookie(w, r, cookie, sessionMaxAge)
	} else {
		s.refused(rs, r, err)
	}
	u := *r.URL
	q := u.Query()
	q.Del("token")
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.RequestURI(), http.StatusSeeOther)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{"ok": true, "starting": false}
	if isAuthed(r) {
		body["version"] = s.version // the version is for a signed-in caller only (backend-plan §17)
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) getSetup(w http.ResponseWriter, r *http.Request) {
	needs, err := s.ready.Load().Access.NeedsAccount(r.Context())
	if err != nil {
		internalError(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"needsAccount": needs, "starting": false})
}

func (s *Server) signin(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	var body struct {
		Password *string `json:"password"`
		Token    *string `json:"token"`
	}
	if !decode(w, r, &body) {
		return
	}
	if (body.Password == nil) == (body.Token == nil) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Send a password or a token, not both.", "", 0)
		return
	}
	ctx := r.Context()
	var cookie string
	var err error
	if body.Password != nil {
		cookie, err = rs.Access.SignInPassword(ctx, remoteHost(r), *body.Password, r.UserAgent())
	} else {
		cookie, err = rs.Access.SignInToken(ctx, remoteHost(r), *body.Token, r.UserAgent())
	}
	if err != nil {
		s.refusedWrite(w, rs, r, err)
		return
	}
	setSessionCookie(w, r, cookie, sessionMaxAge)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) signout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := s.ready.Load().Access.EndSession(r.Context(), c.Value); err != nil {
			internalError(w)
			return
		}
	}
	setSessionCookie(w, r, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

// refusedWrite answers a failed sign-in with the envelope and its status.
func (s *Server) refusedWrite(w http.ResponseWriter, rs *Deps, r *http.Request, err error) {
	var locked *system.LockedError
	switch {
	case errors.As(err, &locked):
		w.Header().Set("Retry-After", strconv.Itoa(locked.RetryAfter))
		writeError(w, http.StatusTooManyRequests, "too_many_tries", "Too many tries. Wait a minute, then try again.", "", locked.RetryAfter)
	case errors.Is(err, system.ErrBadPassword):
		s.refused(rs, r, err)
		writeError(w, http.StatusUnauthorized, "bad_password", "That password isn't right.", "", 0)
	case errors.Is(err, system.ErrBadToken):
		s.refused(rs, r, err)
		writeError(w, http.StatusUnauthorized, "bad_token", "That token isn't right.", "", 0)
	case errors.Is(err, system.ErrNoAccount):
		writeError(w, http.StatusForbidden, "setup_needed", "Set up first.", "", 0)
	default:
		internalError(w)
	}
}

// refused leaves one warning in the system log. It names the address and the reason, never the secret.
func (s *Server) refused(rs *Deps, r *http.Request, err error) {
	if rs.Events == nil {
		return
	}
	reason := "a wrong password"
	switch {
	case errors.Is(err, system.ErrBadToken):
		reason = "a wrong token"
	case errors.Is(err, system.ErrBadPassword):
	default:
		return // a locked-out attempt is refused without a new warning
	}
	_ = rs.Events.Emit(events.Event{
		Kind:    events.KindWarning,
		Level:   events.LevelWarn,
		Source:  "api",
		Message: "sign-in refused from " + remoteHost(r) + ": " + reason,
	})
}

// bearerToken returns the token from an Authorization: Bearer header.
func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	const scheme = "bearer "
	if len(h) <= len(scheme) || !strings.EqualFold(h[:len(scheme)], scheme) {
		return "", false
	}
	return strings.TrimSpace(h[len(scheme):]), true
}

// setSessionCookie sets the session cookie: HttpOnly, SameSite=Lax, Path /, Secure over TLS (L-ACC-1).
func setSessionCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
		MaxAge:   maxAge,
	})
}

func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// decode reads one JSON body of at most maxBody bytes. It writes the 400 itself and returns false on error.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "The request is not valid JSON.", "", 0)
		return false
	}
	return true
}

func notFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "There is no such page.", "", 0)
}

func internalError(w http.ResponseWriter) {
	writeError(w, http.StatusInternalServerError, "internal", "Something went wrong. Try again.", "", 0)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError writes the error envelope {error:{code, message, field?, retryAfter?}} (page 00).
func writeError(w http.ResponseWriter, status int, code, message, field string, retryAfter int) {
	body := struct {
		Error struct {
			Code       string `json:"code"`
			Message    string `json:"message"`
			Field      string `json:"field,omitempty"`
			RetryAfter int    `json:"retryAfter,omitempty"`
		} `json:"error"`
	}{}
	body.Error.Code = code
	body.Error.Message = message
	body.Error.Field = field
	body.Error.RetryAfter = retryAfter
	writeJSON(w, status, body)
}
