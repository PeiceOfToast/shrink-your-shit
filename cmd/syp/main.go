// Command syp is the shrink-your-shit program.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/api"
	encode "github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	_ "github.com/PeiceOfToast/shrink-your-shit/internal/flow/steps"
	"github.com/PeiceOfToast/shrink-your-shit/internal/fsx"
	// The hardware detector's migration (7) is registered by this package's init; the detector
	// itself is wired below to choose a card for a job.
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/notify"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
	"github.com/PeiceOfToast/shrink-your-shit/internal/settings"
	"github.com/PeiceOfToast/shrink-your-shit/internal/share"
	"github.com/PeiceOfToast/shrink-your-shit/internal/share/helper"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
	"github.com/PeiceOfToast/shrink-your-shit/internal/system"
	"github.com/PeiceOfToast/shrink-your-shit/internal/ui"
	"github.com/PeiceOfToast/shrink-your-shit/internal/worker"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println("syp", version)
		return
	}
	// The root helper is the same binary, run as root by syp-mount.service (S3-7).
	if len(os.Args) >= 2 && os.Args[1] == "helper" {
		os.Exit(helper.Main(os.Args[2:]))
	}
	// A second machine joins with the command page 10 shows, then heartbeats (page 10's Add worker). It finds ffmpeg
	// and ffprobe the way the server does: $SYP_FFMPEG_DIR, then the install location, then PATH.
	if len(os.Args) >= 2 && os.Args[1] == "worker" {
		media.SetToolDir(media.ResolveToolDir(""))
		if err := runWorker(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "syp:", err)
			os.Exit(1)
		}
		return
	}
	fs := flag.NewFlagSet("syp", flag.ContinueOnError)
	dataDir := fs.String("data", "", "the data folder (required)")
	listen := fs.String("listen", "127.0.0.1:8484", "the address to serve on")
	ffmpegDir := fs.String("ffmpeg", "", "the folder with ffmpeg and ffprobe (default: $SYP_FFMPEG_DIR, then "+media.InstallToolDir+", then PATH)")
	if err := fs.Parse(os.Args[1:]); err != nil || *dataDir == "" {
		fmt.Fprintln(os.Stderr, "usage: syp version | syp helper [-socket <path>] | syp worker [--join <address>] [--work <dir>] | syp -data <dir> [-listen <addr>] [-ffmpeg <dir>]")
		os.Exit(2)
	}
	media.SetToolDir(media.ResolveToolDir(*ffmpegDir))
	if err := run(*dataDir, *listen); err != nil {
		fmt.Fprintln(os.Stderr, "syp:", err)
		os.Exit(1)
	}
}

// runWorker is `syp worker --join <address>`: join this machine to the server (or, with no --join, resume the
// credential it saved in its work folder), then say hello every 10 s and run the jobs the server claims to it until
// Ctrl-C. It keeps its token in its work folder, and it stages what it makes: the server commits the staged file.
func runWorker(args []string) error {
	if len(args) > 0 && args[0] == "install" {
		return errors.New("`syp worker install` is not in this build yet. To join now, run: syp worker --join <server>")
	}
	address, work, err := remote.ParseJoinArgs(args)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := &remote.Client{Address: address, Version: version, WorkDir: work}
	if err := c.Run(ctx); err != nil {
		if ctx.Err() != nil {
			return nil // Ctrl-C while waiting is how a person stops it
		}
		return err
	}
	return nil
}

// run serves the api while the store opens, so a request during startup gets 503 starting. Once the store is
// ready, jobs left running by a previous stop are recovered, then the worker starts. It stops on Ctrl-C or
// SIGTERM: the worker finishes or requeues its job before the store closes.
func run(dataDir, listen string) error {
	started := time.Now()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := api.New(version)
	srv.SetUI(ui.Files()) // the built interface, embedded; a build without it serves the page that says so
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", listen, err)
	}
	httpSrv := &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second}
	serveErr := make(chan error, 1)
	go func() { serveErr <- httpSrv.Serve(ln) }()

	db, err := store.Open(dataDir)
	if err != nil {
		httpSrv.Close()
		return err
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		httpSrv.Close()
		return err
	}
	// A copy a stopped process left behind is only a file taking up room: remove it at start-up.
	if err := db.SweepBackupTemps(); err != nil {
		fmt.Fprintln(os.Stderr, "syp: could not clear the old backup copies:", err)
	}
	bus, err := events.New(events.Options{DataDir: dataDir, DB: db, Stderr: os.Stderr})
	if err != nil {
		httpSrv.Close()
		return err
	}
	access, err := system.Open(db, dataDir, system.Options{})
	if err != nil {
		httpSrv.Close()
		bus.Close(context.Background())
		return err
	}
	// Notification targets (page 11): their addresses are sealed under secret.key like a share's
	// password, and one goroutine sends the bus's events to the targets that list them. It reads the
	// bus, so a target that does not answer never holds a job. A send records its result in the
	// database, so a stop cancels it and waits for it to return before the store closes.
	notifyStore := notify.Open(db, access)
	notifyCtx, stopNotify := context.WithCancel(ctx)
	notifyDone := make(chan struct{})
	go func() {
		(&notify.Deliverer{Store: notifyStore, Bus: bus}).Run(notifyCtx)
		close(notifyDone)
	}()
	// A start-up failure returns before the shutdown block below; the deliverer must still be gone
	// before the deferred store close. The shutdown block stops it earlier, and this wait then finds
	// it done.
	defer func() {
		stopNotify()
		<-notifyDone
	}()
	// The apps are told about a file a job replaced; best effort, beside the job, never in it.
	// The refresher has its own cancel: shutdown can stop it even when the server failed and ctx is still live.
	refreshCtx, stopRefresher := context.WithCancel(ctx)
	refresherDone := make(chan struct{})
	go func() {
		notify.NewRefresher(notifyStore, bus).Run(refreshCtx)
		close(refresherDone)
	}()
	// As for the deliverer: a start-up failure still stops it and waits before the deferred store close.
	defer func() {
		stopRefresher()
		<-refresherDone
	}()
	flows := flow.Open(db)
	// A replace that a crash left unsettled is settled from the files' identity before any job runs (L-SAFE-9).
	journal := safety.NewJournal(db)
	if rep, err := safety.Recover(ctx, journal); err != nil {
		_ = bus.Emit(events.Event{Level: events.LevelWarn, Kind: events.KindWarning,
			Source: "safety", Code: "replace.recover_failed", Message: err.Error()})
	} else {
		// A restore a crash left was finished now: its job's History says so (page 03), as a live restore does.
		for _, ev := range recoveredRestoreEvents(rep.Restored) {
			_ = bus.Emit(ev)
		}
		if rep.Attention > 0 {
			_ = bus.Emit(events.Event{Level: events.LevelWarn, Kind: events.KindWarning,
				Source: "safety", Code: "replace.attention",
				Message: fmt.Sprintf("%d replaced original(s) need a look: the original is in the library's %s folder, and nothing was removed.", rep.Attention, safety.TrashDir)})
		}
	}
	// The trash is emptied once a day: copies past keepOriginalsDays go, and nothing else (S2-10c).
	go trashSweepLoop(ctx, journal, bus)
	// Anything left in the app's temp folder came from a process that stopped without tidying
	// up: a try's sample and staging both live there. Only entries older than this start are
	// removed, so a try already running in another process is left alone.
	sweepTryFolder(ctx, filepath.Join(dataDir, "tmp"), started, func(message string) {
		_ = bus.Emit(events.Event{Level: events.LevelWarn, Kind: events.KindWarning,
			Source: "safety", Code: "sweep.try_left", Message: message})
	})
	// The low-space gate (page 11): the worker reads it before every claim, and the Jobs list reads the same
	// instance to say why a waiting job has not started.
	space := &worker.Space{Free: fsx.FreeBytes, DataDir: dataDir, WorkerID: workers.LocalID, Events: bus}
	q := jobs.New(jobs.Options{DB: db, Bus: bus})
	srv.Jobs(q, library.NewCatalog(db), flows, bus, space)
	if err := q.Recover(ctx, sweepLeftovers(bus)); err != nil {
		httpSrv.Close()
		bus.Close(context.Background())
		return fmt.Errorf("recover jobs: %w", err)
	}
	// A file whose job was skipped because the file had changed keeps its row as queued with no
	// job to run it. A remount of a network library changes none of the facts a scan compares, so
	// the row would stay stuck; the next scan is what looks again, and those rows are marked for
	// it before the worker starts.
	if n, err := library.NewCatalog(db).ReconcileQueued(ctx); err != nil {
		_ = bus.Emit(events.Event{Level: events.LevelWarn, Kind: events.KindWarning,
			Source: "library", Code: "library.reconcile_failed", Message: err.Error()})
	} else if n > 0 {
		word := "files"
		if n == 1 {
			word = "file"
		}
		_ = bus.Emit(events.Event{Level: events.LevelInfo, Kind: events.KindNote,
			Source:  "library",
			Message: fmt.Sprintf("%d %s whose job stopped because the file had changed will be looked at again by the next scan.", n, word)})
	}
	// A stop between placing a file's .srt subtitles and the file itself leaves records: each .srt
	// of ours whose new file is not in place goes, so a retry finds no name taken by our own file.
	for _, said := range safety.RecoverSidecars(jobs.SidecarJournal{DB: db}) {
		_ = bus.Emit(events.Event{Level: events.LevelWarn, Kind: events.KindWarning,
			Source: "safety", Code: "sidecar.recovered", Message: said})
	}
	// The worker's own settings (page 10): the files it runs at once are its setting at start, its
	// graphics slots are read per job, and its hours decide whether a slot may take a new job. The
	// migration created the built-in row, so a read that fails is a real problem worth stopping for.
	// The worker's row is the authority for files at once (the brief's reading): page 11's
	// processing.parallelJobs is only the default a new worker row is created with.
	media.SetLowPriority(settings.Get(ctx, db, "processing.lowPriority", true))
	workerStore := workers.Open(db)
	local, err := workerStore.Get(ctx, workers.LocalID)
	if err != nil {
		httpSrv.Close()
		bus.Close(context.Background())
		return fmt.Errorf("read the worker's settings: %w", err)
	}
	// The card detector: one background pass over the encoders this machine lists, with a device
	// probe for each one it finds, so a job can choose a card rung only for the tests the card
	// passed (L-HW-3, L-HW-9). A job that starts before the pass ends converts on the processor and
	// says so in its log.
	scratch := filepath.Join(dataDir, "tmp")
	var cards *hw.Detector
	var pauses *hw.Pauses
	var pick func(flow.Want) (flow.Attempt, error)
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		_ = bus.Emit(events.Event{Level: events.LevelWarn, Kind: events.KindWarning,
			Source: "hw", Code: "hw.no_temp",
			Message: "The graphics card cannot be tested, so every job runs on the processor: " + err.Error()})
	} else {
		// A test the person asks for (page 10) records each encoder that works with the pause rules, so an encoder
		// that now works starts counting failures again from zero.
		pauses = hw.NewPauses(db, nil, bus)
		cards = hw.NewDetector(
			media.MediaFuncs{ProbeFunc: media.Probe, RunFunc: media.Run, CaptureFunc: media.Capture},
			scratch,
			hw.Candidates(hw.ReadRenderNodes("/sys/class/drm", "/dev/dri"), hw.ReadNVIDIA("/dev")),
			bus,
		).WithDevices().WithPauses(pauses)
		cards.Start(ctx)
		pick = cardPicker(cards.Current, pauses.Reader(workers.LocalID),
			func() ([]workers.Family, error) { return localFamilies(workerStore, cards) })
	}
	// The library catalog is where a share's pause lives (S3-7): the worker marks a library down when
	// its share drops, the scanner and the resume loop clear it, and its events go on the log.
	catalog := library.NewCatalog(db)
	catalog.Bus = bus
	env := workerEnv(flows, bus, db, pick)
	env.GPUSlots = familySlots(workerStore, cards)
	// Every look at a share runs in a bounded goroutine: a stat on a dead mount can hang (risk 2).
	env.ShareDown = func(ctx context.Context, point string) bool {
		return library.ShareDownWithin(ctx, point, library.ShareProbeTimeout)
	}
	reports := func() []hw.FamilyReport { return reportsOf(cards) }
	startSlots := configuredSlots(local, reports())
	wk := worker.New(worker.Config{
		Slots: startSlots, SlotsNow: liveSlots(workerStore, reports, startSlots),
		WorkerID: local.ID, DataDir: dataDir, Bus: bus, DB: db,
		MayClaim:   mayClaim(workerStore),
		SharePause: catalog,
		Source:     worker.Builtin{Queue: q, DB: db, Flows: flows, Space: space, Leave: srv.LocalLeave()},
		Run:        flow.Run, Env: env,
	})
	// The detector's pass decides the families the worker's files at once is the sum of, so a pass that finds a card
	// changes the count. Wake the idle slots when a pass ends: a file queued during the startup pass must start then,
	// not at the supervisor's next tick. Wired before Run so a pass that already finished is read by the first look.
	wakeOnPass(cards, wk)
	// The summary (page 11's Summary) reads the clock and the queue on its own tick: it reports the quiet
	// after the work, which no single bus event says. A tick reads the database, so a stop waits for Run to
	// return before the store closes.
	digestCtx, stopDigest := context.WithCancel(ctx)
	digestDone := make(chan struct{})
	go func() {
		(&notify.Digest{Store: notifyStore, DB: db}).Run(digestCtx)
		close(digestDone)
	}()
	wctx, stopWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() {
		wk.Run(wctx)
		close(workerDone)
	}()

	// Each job a scan enqueues wakes the worker, so the first encode starts before the scan has
	// finished; the same Wake is what the api's setup uses after the first scan.
	reportLibraryOverlaps(ctx, catalog, bus)
	// The health check (page 11): the app's checks on itself, run at start and then every few minutes. A change of
	// a check's status is one event in the system log, which is what the attention row reads.
	doctor := system.NewDoctor(system.Sources{
		DataDir:  dataDir,
		DiskFree: fsx.FreeBytes,
		LowSpaceGB: func() int {
			return settings.Get(ctx, db, "processing.lowSpaceGB", system.LowSpaceDefault)
		},
		Tools: func(ctx context.Context) (string, string, error) {
			ffmpeg, err := media.ToolVersion(ctx, "ffmpeg")
			if err != nil {
				return "", "", err
			}
			ffprobe, err := media.ToolVersion(ctx, "ffprobe")
			return ffmpeg, ffprobe, err
		},
		Libraries: func(ctx context.Context) ([]system.Library, error) {
			libs, err := catalog.ListLibraries(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]system.Library, 0, len(libs))
			for _, l := range libs {
				out = append(out, system.Library{ID: l.ID, Name: l.Name, Path: l.Path})
			}
			return out, nil
		},
		Cards: func() (ready []string, found, tested bool) {
			if cards == nil {
				return nil, false, false
			}
			ans, ok := cards.Current()
			if !ok {
				return nil, false, false
			}
			seen := map[encode.Family]bool{}
			for _, v := range ans.Inventory.Verdicts {
				if !v.Available || seen[v.Family] {
					continue
				}
				seen[v.Family] = true
				ready = append(ready, hw.ProductName(v.Family))
			}
			return ready, ans.Inventory.CardFound(), true
		},
		Emit: bus,
		// A check's status changed: the page showing the health section refetches it (live-events-api.md v4).
		Changed: func() { bus.Changed(events.KindHealthChanged, "") },
	})
	doctor.Start(ctx)
	// A detector that could not be built leaves the card answers nil, not a nil pointer behind the
	// interface: the Workers page then shows no card.
	var cardAnswer api.CardAnswer
	if cards != nil {
		cardAnswer = cards
	}
	srv.Ready(api.Deps{
		Access:     access,
		Events:     bus,
		DB:         db,
		AppVersion: version,
		Workflows:  flows,
		Catalog:    catalog,
		Jobs:       q,
		Scanner:    newScanner(catalog, flows, q, bus, wk.Wake),
		Wake:       wk.Wake,
		Workers:    workerStore,
		Cards:      cardAnswer,
		// Cancel of a running job (S3-6a): the api marks the row cancelled, then this ends the run's
		// context, which kills ffmpeg and lets the flow remove its staging.
		StopJob:  func(id int64) { wk.CancelJob(id) },
		DiskFree: fsx.FreeBytes,
		Doctor:   doctor,
		Pauser:   wk,
		Notify:   notifyStore,
		// Paired machines (page 10's Add worker): the code the page shows carries this machine's
		// reachable address, not the browser's host, which may be localhost.
		Remote:   remote.Open(db),
		JoinBase: remote.JoinAddress(listen),
		// Try on one file (S2-5): the same engine as a job, with its own events that answer the
		// page rather than going to the log.
		// Shares (stage 3 item 7): the root helper's socket decides whether this computer mounts
		// shares itself or the person does; GET /shares tells the page which.
		Shares: shareService(share.Open(db, access), helper.SocketPath),
		Try: func(ctx context.Context, f flow.Flow, file string) (flow.TryResult, error) {
			// A sample is a real copy of the video (a 4K minute can be hundreds of MB), so it goes
			// in the app's own data folder rather than the system temp, which is often a small
			// memory-backed one. The engine's staging goes there too, so a try never writes in the
			// library. Each folder is removed when the try ends, and whatever a killed process
			// leaves is swept at the next start.
			scratch := filepath.Join(dataDir, "tmp")
			if err := os.MkdirAll(scratch, 0o700); err != nil {
				return flow.TryResult{}, fmt.Errorf("make the try folder: %w", err)
			}
			return flow.Try(ctx, f, file, engineEnv(pick), scratch)
		},
		// A paired machine's staged file is committed here, with the safety and the journal a local run
		// places with (L-REM-3). The machine checked the file's quality on its side; the server re-reads
		// its identity and applies the size rule itself, so no worker ever renames an original.
		Commit: func(ctx context.Context, in flow.CommitInput) flow.Result {
			return flow.Commit(ctx, in, workerEnv(flows, bus, db, pick))
		},
	})
	// A share that comes back is noticed without the person pressing anything (S3-7 §5): the loop
	// remounts in helper mode, asks the point, and resumes the libraries waiting for it.
	go srv.ResumeSharesLoop(ctx)
	// A paired machine's lease that runs out puts its job back to waiting, even when the worker is gone and
	// nobody is looking at a page (page 10).
	go srv.RemoteLeasesLoop(ctx)
	// A paired machine that goes quiet crosses to offline (and back when it says hello again): the
	// Workers page refetches that row without the person pressing anything (live-events-api.md v4).
	go srv.PresenceLoop(ctx)
	fmt.Fprintln(os.Stderr, "syp serving on", ln.Addr())

	var runErr error
	select {
	case <-ctx.Done():
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			runErr = err
		}
	}
	// The worker must finish or requeue its job before the store closes (deferred above).
	stopWorker()
	<-workerDone
	// A summary tick that started before the stop finishes now, before the store closes.
	stopDigest()
	<-digestDone
	// The refresher's calls use the store and the apps, so it stops and finishes before the store closes (deferred above).
	stopRefresher()
	<-refresherDone
	// A delivery that started before the stop ends with the cancellation, and is recorded or dropped
	// before the store closes.
	stopNotify()
	<-notifyDone
	srv.CloseStreams() // event streams never end on their own
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	httpSrv.Shutdown(shutdown)
	if err := bus.Close(shutdown); err != nil && runErr == nil {
		runErr = err
	}
	return runErr
}

// reportLibraryOverlaps writes one System log warning for each pair of stored libraries that watch
// one folder or nested folders. An install that predates the one-real-folder rule can hold such a
// pair; start-up carries on, and the folder checks refuse further edits that keep the overlap, so
// the person can move a library. Failing to read the libraries is reported the same way and does not
// stop start-up either: the first request that needs them says more.
func reportLibraryOverlaps(ctx context.Context, catalog *library.Catalog, bus *events.Bus) {
	overlaps, err := catalog.Overlaps(ctx)
	if err != nil {
		_ = bus.Emit(events.Event{Level: events.LevelWarn, Kind: events.KindWarning, Source: "library",
			Code: "library.overlap_unknown", Message: "The library folders could not be compared: " + err.Error()})
		return
	}
	for _, o := range overlaps {
		_ = bus.Emit(events.Event{Level: events.LevelWarn, Kind: events.KindWarning, Source: "library",
			Code: "library.overlap", Message: o.Message()})
	}
}

// loadRevisionFor is the flow a run starts from: the saved revision, with "my languages" looked up now (page 07), so a
// change applies to the next run. The run and its Try both use it.
func loadRevisionFor(flows *flow.Store, db *store.DB) func(ctx context.Context, id int64, rev int) (flow.Flow, error) {
	return func(ctx context.Context, id int64, rev int) (flow.Flow, error) {
		r, err := flows.Revision(ctx, id, rev)
		if err != nil {
			return r.Flow, err
		}
		return flow.ResolveMyLanguages(r.Flow, settings.Languages(ctx, db)), nil
	}
}

// trashSweepLoop runs the trash sweep at start and then every day until the app stops.
func trashSweepLoop(ctx context.Context, j *safety.Journal, bus *events.Bus) {
	tick := time.NewTicker(24 * time.Hour)
	defer tick.Stop()
	for {
		sweepTrashOnce(ctx, j, bus)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func sweepTrashOnce(ctx context.Context, j *safety.Journal, bus *events.Bus) {
	days, err := j.KeepDays(ctx)
	if err == nil {
		var rep safety.TrashSweepReport
		rep, err = safety.SweepTrash(ctx, j, time.Now(), days)
		if rep.Purged > 0 {
			// The Trash page refetches the list without the purged originals (live-events-api.md v4).
			bus.Changed(events.KindTrashChanged, "")
			_ = bus.Emit(events.Event{Level: events.LevelInfo, Kind: events.KindWarning,
				Source: "safety", Code: "trash.swept",
				Message: fmt.Sprintf("%d original(s) left the trash after %d days.", rep.Purged, days)})
		}
	}
	if err != nil && ctx.Err() == nil {
		_ = bus.Emit(events.Event{Level: events.LevelWarn, Kind: events.KindWarning,
			Source: "safety", Code: "trash.sweep_failed", Message: err.Error()})
	}
}

// sweepLeftovers is the startup hook for a job that was running when the app stopped. It removes that job's
// staging folder leftovers that are certainly ours before the job goes back to waiting. A folder it cannot clear
// is reported and the job still requeues; the next run tries again. Only a cancelled startup stops recovery.
func sweepLeftovers(bus *events.Bus) func(context.Context, jobs.Job) error {
	return func(ctx context.Context, j jobs.Job) error {
		rep, err := safety.Sweep(ctx, []string{filepath.Dir(j.Path)})
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			_ = bus.Emit(events.Event{JobID: j.ID, Level: events.LevelWarn, Kind: events.KindWarning,
				Source: "safety", Code: "sweep.failed", Message: err.Error()})
		}
		for _, l := range rep.Left {
			_ = bus.Emit(events.Event{JobID: j.ID, Level: events.LevelWarn, Kind: events.KindWarning,
				Source: "safety", Code: "sweep.left", Message: l.Path + ": " + l.Reason})
		}
		return nil
	}
}

// sweepTryFolder clears the app's temp folder at startup. Everything in it is ours (a try's sample
// and its staging folder), but only what is older than a second before this start is removed: a
// newer entry may belong to a try another process is running. (The second leaves room for the file
// system's coarse timestamps.) What it cannot clear is passed to warn, and start-up carries on.
func sweepTryFolder(ctx context.Context, dir string, started time.Time, warn func(string)) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		warn("The app's temp folder could not be read: " + err.Error())
		return
	}
	cutoff := started.Add(-time.Second)
	for _, e := range entries {
		if ctx.Err() != nil {
			return
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if err := os.RemoveAll(path); err != nil {
			warn(path + ": " + err.Error())
		}
	}
}

// engineEnv is the world the flow engine runs in: the real media tools, the real safety check, the
// card picker and the clock. The worker adds its log and revision loader; a try adds neither, so
// its events answer the page and nothing reaches a job's log. A nil pick runs every job on the
// processor, which is what a machine with no detector has.
func engineEnv(pick func(flow.Want) (flow.Attempt, error)) flow.Env {
	return flow.Env{
		Media:  media.MediaFuncs{ProbeFunc: media.Probe, RunFunc: media.Run, CaptureFunc: media.Capture},
		Safety: flow.RealSafety{}, Pick: pick,
		Now: time.Now, Sleep: time.Sleep, AppVersion: version,
	}
}

// localFamilies is the built-in worker's encoder families as the Workers page lists them: the person's setting
// resolved against what the card detector found, in the person's order. A read that fails is the caller's to
// report; a worker that never ran a test lists the processor alone.
func localFamilies(store *workers.Store, cards *hw.Detector) ([]workers.Family, error) {
	w, err := store.Get(context.Background(), workers.LocalID)
	if err != nil {
		return nil, err
	}
	return workers.Resolve(w.Encoders, reportsOf(cards), w.Slots), nil
}

// cardPicker answers a job from the detector's last finished pass and the worker's encoder order: the first family
// in the person's order that has a free place and a rung this job may use (the encoders API doc). A full family is
// passed over while a later one has a place; when every family with a rung is full, the first in order is used and
// the flow waits for its place. The processor's place means the job runs on the processor. Before the first pass it
// answers "not yet", so the job converts on the processor and its log says why. A family pause.go has paused after
// repeated failures is passed over like a card that cannot take the job; paused is pause.go's Reader, which counts
// an unreadable pause as "not paused" and says so once in the log.
func cardPicker(current func() (hw.Answer, bool), paused func(encode.Family) (time.Time, bool),
	families func() ([]workers.Family, error)) func(flow.Want) (flow.Attempt, error) {
	return func(want flow.Want) (flow.Attempt, error) {
		asked := want // the job's own ask, before the order narrows it to one family
		ans, ok := current()
		if !ok {
			return flow.Attempt{Reason: "the graphics card has not been tested yet"}, nil
		}
		fams, err := families()
		if err != nil {
			// The setting could not be read: the card's tests still say what it can do, and the job's log has the
			// database's problem, so the card's own order picks.
			return flow.PickFromAnswer(ans, want, paused), nil
		}
		free := map[string]bool{}
		for _, f := range fams {
			free[f.Family] = f.Slots > 0 && f.Slots > hw.Running(f.Family)
		}
		// A family with a place first, then one without: the job waits for the place rather than the processor
		// taking work a card family was given (the family's slots say how many it may run at once). A card family's
		// place is taken in the same step as the choice, so a second job picked in the same window is passed over a
		// family whose last place this one has taken; the second pass only names a full family, and the flow waits in
		// TakeSlot for its place, as before.
		for _, wantFree := range []bool{true, false} {
			for _, f := range fams {
				if f.Status != hw.FamilyOK || f.Slots <= 0 {
					continue
				}
				if f.Family == string(encode.FamilyCPU) {
					if free[f.Family] != wantFree {
						continue
					}
					// The processor's place: no card rung, so the engine converts on the processor.
					return flow.Attempt{}, nil
				}
				want.Family = encode.Family(f.Family)
				got := flow.PickFromAnswer(ans, want, paused)
				if len(got.Rungs) == 0 {
					continue
				}
				if !wantFree {
					return got, nil
				}
				slot, ok := hw.TryTakeSlot(f.Family, f.Slots)
				if !ok {
					continue
				}
				got.Slot = slot
				return got, nil
			}
		}
		// No family in the person's list can take this job: the card's own order answers, but only with its reason.
		// A rung names a family the person turned off, or one whose test failed, and those get no job whatever
		// their slots (the encoders API doc); the processor converts the file and the log keeps the card's reason.
		got := flow.PickFromAnswer(ans, asked, paused)
		return flow.Attempt{Reason: got.Reason}, nil
	}
}

// familySlots is the built-in worker's slots for one encoder family, read before each job's first card encode
// (L-HW-8): the same resolved setting the picker chose from.
func familySlots(store *workers.Store, cards *hw.Detector) func(encode.Family) int {
	return familySlotsFrom(func() ([]workers.Family, error) { return localFamilies(store, cards) })
}

// familySlotsFrom is familySlots over the families a read gives. Three rules keep a card job from running with no
// limit, which would let two jobs on one card both run (field-test check b):
//   - a family the read does not list gets one place, never no limit;
//   - a read that fails keeps the family's last slots, and a family never read gets one place (cold start);
//   - a family the person set to 0 gets 0 when the read works, and the picker skips it, so no job waits on it.
//
// Why one place and not 0 on a cold start: 0 makes TakeSlot wait forever (running >= 0) for a job the picker already
// sent there, while one place at worst runs one job on a family the person turned off, and only while the setting
// cannot be read (with the read working the picker never sends a job to a family at 0).
func familySlotsFrom(read func() ([]workers.Family, error)) func(encode.Family) int {
	var mu sync.Mutex
	last := map[encode.Family]int{}
	return func(family encode.Family) int {
		mu.Lock()
		defer mu.Unlock()
		fams, err := read()
		if err != nil {
			if n, ok := last[family]; ok {
				return n
			}
			return 1
		}
		for _, f := range fams {
			if f.Family == string(family) {
				last[family] = f.Slots
				return f.Slots
			}
		}
		return 1
	}
}

// configuredSlots is how many jobs the built-in worker runs at once: the number the Workers page shows, the sum of
// its families' slots resolved from the same saved setting and the same detector pass the page reads. A person's own
// list is the sum of what they set; a worker from before per-family settings keeps its legacy files at once; and a
// worker with neither takes the doc's defaults, which is what a default install with two working card families runs.
func configuredSlots(w workers.Worker, reports []hw.FamilyReport) int {
	return workers.SumSlots(workers.Resolve(w.Encoders, reports, w.Slots))
}

// reportsOf is the card detector's families as the page resolves them: the last finished pass, or none before it
// finishes, when the page lists the processor alone.
func reportsOf(cards *hw.Detector) []hw.FamilyReport {
	if cards == nil {
		return nil
	}
	if ans, ok := cards.Current(); ok {
		return hw.Reports(ans.Inventory)
	}
	return nil
}

// liveSlots is configuredSlots read as the running worker looks at its count, so a saved encoder change takes effect
// without a restart (the review of the encoders server half). A read that fails keeps the last count: the schedule
// was working a moment ago, and the database's problem is already said in the job log.
func liveSlots(store *workers.Store, reports func() []hw.FamilyReport, start int) func() int {
	last := start
	return func() int {
		w, err := store.Get(context.Background(), workers.LocalID)
		if err != nil {
			return last
		}
		last = configuredSlots(w, reports())
		return last
	}
}

// mayClaim says whether the built-in worker's hours allow a new job now (page 10). A read that fails
// allows it, for the same reason as gpuSlots.
func mayClaim(store *workers.Store) func() bool {
	return func() bool {
		w, err := store.Get(context.Background(), workers.LocalID)
		return err != nil || w.AllowsWork(time.Now())
	}
}

// workerEnv is what a real job runs with: engineEnv and the job's own events on the bus.
func workerEnv(flows *flow.Store, bus *events.Bus, db *store.DB, pick func(flow.Want) (flow.Attempt, error)) flow.Env {
	env := engineEnv(pick)
	env.Replacer = flow.RealReplacer{Journal: safety.NewJournal(db)}
	env.LoadRevision = loadRevisionFor(flows, db)
	env.Bus = bus
	// A replace that put an original in the trash folder: the Settings > Trash page refetches it
	// (live-events-api.md v4).
	env.Trashed = func() { bus.Changed(events.KindTrashChanged, "") }
	env.Sidecars = jobs.SidecarJournal{DB: db}
	return env
}

// newScanner is the library scanner wired to the real world: ffprobe for the probe, the library's
// workflow to decide, and the job queue to enqueue what should convert. A file is queued only when
// the workflow has work for it; the reasons it is left alone are stored on the file's row. Each
// queued job wakes the worker, so it starts before the scan has finished.
// wakeOnPass wires a card detector's finished pass to the worker: a pass that finds a card changes the count the worker's
// files may start at, so the idle slots wake when a pass ends. Nothing is wired when there is no detector.
func wakeOnPass(cards *hw.Detector, wk *worker.Worker) {
	if cards != nil {
		cards.WithWake(wk.Wake)
	}
}

func newScanner(catalog *library.Catalog, flows *flow.Store, queue *jobs.Queue, bus *events.Bus, wake func()) *library.Scanner {
	var unplanned unplannedLog
	return &library.Scanner{
		Catalog: catalog,
		Bus:     bus,
		Prober:  media.MediaFuncs{ProbeFunc: media.Probe},
		Decide: func(f library.File, info media.Info) (bool, string) {
			ctx := context.Background()
			lib, err := catalog.GetLibrary(ctx, f.LibraryID)
			if err != nil || lib.WorkflowID == nil {
				return false, "needs_workflow"
			}
			workflow, err := flows.Get(ctx, *lib.WorkflowID)
			if err != nil || workflow.CurrentRev == 0 {
				return false, "workflow_missing"
			}
			rev, err := flows.Revision(ctx, *lib.WorkflowID, workflow.CurrentRev)
			if err != nil {
				return false, "workflow_missing"
			}
			queue, reason, planErr := flow.DecideFileErr(rev, info)
			// The reason code stays plan_failed; the Log says why, once per file, so a person can act on it.
			unplanned.observe(bus, f.LibraryID, f.RelPath, planErr)
			return queue, reason
		},
		Enqueue: func(ctx context.Context, lib library.Library, f library.File) error {
			if lib.WorkflowID == nil {
				return errors.New("the library has no workflow")
			}
			fileID, err := catalog.SaveFile(ctx, f, library.Queued, "", f.Probe)
			if err != nil {
				return err
			}
			path := filepath.Join(lib.Path, filepath.FromSlash(f.RelPath))
			// The published revision at this moment: the job keeps it even if the workflow is
			// published again before the job runs.
			rev := 0
			if wf, err := flows.Get(ctx, *lib.WorkflowID); err == nil {
				rev = wf.CurrentRev
			}
			_, open, err := queue.Enqueue(ctx, fileID, lib.ID, *lib.WorkflowID, rev, path, "scan")
			if err != nil {
				return err
			}
			if open {
				return library.ErrAlreadyQueued
			}
			if wake != nil {
				wake()
			}
			return nil
		},
	}
}
