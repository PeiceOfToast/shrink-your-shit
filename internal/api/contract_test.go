package api

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/PeiceOfToast/shrink-your-shit/internal/worker"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	// The real steps, so the step-definitions golden is the registry the binary serves.
	_ "github.com/PeiceOfToast/shrink-your-shit/internal/flow/steps"
	"github.com/PeiceOfToast/shrink-your-shit/internal/share"
)

// scrubDir replaces each normalize path in a marshalled JSON body with $DIR, in its raw and its
// JSON-escaped form. JSON escapes a Windows path's backslashes, so the raw form does not appear in
// the body; without the escaped form a Windows run cannot scrub the point and rewrites the goldens
// with its local path.
func scrubDir(raw []byte, normalize ...string) []byte {
	for _, n := range normalize {
		raw = bytes.ReplaceAll(raw, []byte(n), []byte("$DIR"))
		esc, err := json.Marshal(n)
		if err != nil {
			continue
		}
		if e := string(esc[1 : len(esc)-1]); e != n {
			raw = bytes.ReplaceAll(raw, []byte(e), []byte("$DIR"))
		}
	}
	return raw
}

// TestScrubDirEscapedPath: a Windows point is JSON-escaped in the body, and the scrub still finds it.
// On its own host the two forms are the same and the first replacement does the work.
func TestScrubDirEscapedPath(t *testing.T) {
	dir := `C:\Users\dev\AppData\Local\Temp\TestContract123\001`
	body, err := json.Marshal(map[string]string{"point": dir, "output": dir + "/1"})
	if err != nil {
		t.Fatal(err)
	}
	got := string(scrubDir(body, dir))
	if strings.Contains(got, "Users") {
		t.Fatalf("the escaped path was not scrubbed: %s", got)
	}
	if !strings.Contains(got, `"point":"$DIR"`) {
		t.Fatalf("body = %s, want the point as $DIR", got)
	}
}

// backupSize matches a backup's byte count in a marshalled body.
var backupSize = regexp.MustCompile(`"sizeBytes":[0-9]+`)

// writeGolden writes internal/api/testdata/contract/<slug>.json from a real response. The UI's `npm run contract`
// checks each golden's body against the exported type named here, so a golden that drifts from types.ts fails CI.
// Each normalize string is replaced with $DIR in the body, so a temp folder does not rewrite the golden on every run.
func writeGolden(t *testing.T, slug, typeName, method, path string, rec *httptest.ResponseRecorder, normalize ...string) {
	t.Helper()
	var body json.RawMessage
	if rec.Body.Len() > 0 {
		var v any
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatalf("%s %s: body is not JSON: %v", method, path, err)
		}
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		// Only the body is normalized: the request path is the same on every run.
		body = scrubDir(raw, normalize...)
		// A backup's size is the database file's, which depends on what the package's earlier tests left in the
		// page cache and WAL, so it would rewrite these goldens on most runs. Its type is what the UI checks.
		if strings.HasPrefix(slug, "backup-") {
			body = backupSize.ReplaceAll(body, []byte(`"sizeBytes":0`))
		}
	} else {
		body = json.RawMessage("null")
	}
	out, err := json.MarshalIndent(map[string]any{
		"type": typeName, "method": method, "path": path, "status": rec.Code, "body": body,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join("testdata", "contract")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, slug+".json"), append(out, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// One golden per route, from the live answer, so the UI sees the real shape.
func TestContractGoldens(t *testing.T) {
	e := newEnv(t, true)
	dir := t.TempDir()
	clips := filepath.Join(dir, "clips")
	if err := os.MkdirAll(filepath.Join(clips, "Family"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clips, "one.mkv"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	more := filepath.Join(dir, "more")
	if err := os.MkdirAll(more, 0o755); err != nil {
		t.Fatal(err)
	}

	writeGolden(t, "setup-get", "Setup", http.MethodGet, "/api/v2/setup",
		e.do(http.MethodGet, "/api/v2/setup", "", nil, false))
	rec := e.do(http.MethodPost, "/api/v2/setup",
		setupWith(t, map[string]any{"name": "Clips", "path": clips}),
		write(nil), false)
	cookie := cookieNamed(t, rec, sessionCookie)
	writeGolden(t, "setup-post", "SetupDone", http.MethodPost, "/api/v2/setup", rec)
	writeGolden(t, "health", "Health", http.MethodGet, "/api/v2/health",
		e.do(http.MethodGet, "/api/v2/health", "", nil, false))
	writeGolden(t, "signin", "none", http.MethodPost, "/api/v2/signin",
		e.do(http.MethodPost, "/api/v2/signin", `{"password":"`+testPassword+`"}`, write(nil), false))
	writeGolden(t, "signout", "none", http.MethodPost, "/api/v2/signout",
		e.do(http.MethodPost, "/api/v2/signout", "", write(nil), false))

	// The first-run page's reads (R1-9a).
	writeGolden(t, "languages", "Language[]", http.MethodGet, "/api/v2/languages",
		e.do(http.MethodGet, "/api/v2/languages", "", withSession(cookie), false))
	writeGolden(t, "starters", "Starter[]", http.MethodGet, "/api/v2/workflows/starters",
		e.do(http.MethodGet, "/api/v2/workflows/starters", "", withSession(cookie), false))
	writeGolden(t, "starter", "StarterDetail", http.MethodGet, "/api/v2/workflows/starters/shrink-videos",
		e.do(http.MethodGet, "/api/v2/workflows/starters/shrink-videos", "", withSession(cookie), false))
	writeGolden(t, "guide", "GuideDoc", http.MethodGet, "/api/v2/workflows/guide",
		e.do(http.MethodGet, "/api/v2/workflows/guide", "", withSession(cookie), false))
	writeGolden(t, "folders", "FolderListing", http.MethodGet, "/api/v2/folders?path=$DIR/clips",
		e.do(http.MethodGet, "/api/v2/folders?path="+clips, "", withSession(cookie), false), dir)
	writeGolden(t, "libraries-check", "FolderCheck", http.MethodPost, "/api/v2/libraries/check",
		e.do(http.MethodPost, "/api/v2/libraries/check", mustJSON(t, map[string]any{"path": clips}), write(withSession(cookie)), false), dir)

	// Libraries (R1-9a).
	writeGolden(t, "libraries", "Library[]", http.MethodGet, "/api/v2/libraries",
		e.do(http.MethodGet, "/api/v2/libraries", "", withSession(cookie), false), dir)
	writeGolden(t, "library", "Library", http.MethodGet, "/api/v2/libraries/1",
		e.do(http.MethodGet, "/api/v2/libraries/1", "", withSession(cookie), false), dir)
	writeGolden(t, "library-post", "Library", http.MethodPost, "/api/v2/libraries",
		e.do(http.MethodPost, "/api/v2/libraries", mustJSON(t, map[string]any{"name": "More", "path": more}), write(withSession(cookie)), false), dir)
	writeGolden(t, "library-scan", "Library", http.MethodPost, "/api/v2/libraries/1/scan",
		e.do(http.MethodPost, "/api/v2/libraries/1/scan", "", write(withSession(cookie)), false), dir)
	writeGolden(t, "libraries-scan", "ScanAllDone", http.MethodPost, "/api/v2/libraries/scan",
		e.do(http.MethodPost, "/api/v2/libraries/scan", "", write(withSession(cookie)), false), dir)
	// The library panel's Save and Remove (S4). Both are library 2, which Remove then takes away, so
	// the goldens after this one still show library 1 as it was.
	writeGolden(t, "library-patch", "LibraryDetail", http.MethodPatch, "/api/v2/libraries/2",
		e.do(http.MethodPatch, "/api/v2/libraries/2", mustJSON(t, map[string]any{"name": "More clips"}), write(withSession(cookie)), false), dir)
	writeGolden(t, "library-delete", "LibraryRemoved", http.MethodDelete, "/api/v2/libraries/2",
		e.do(http.MethodDelete, "/api/v2/libraries/2", "", write(withSession(cookie)), false), dir)

	// Shares (S3-7): Add, the list, Test's two answers, Try again and Remove. The fake mounter is
	// the API tests' stand-in for the root helper, so this golden run needs no privilege. It makes
	// each share's point under its own base, which the golden writes as $DIR.
	shareBody := mustJSON(t, map[string]any{
		"address": "//nas/media", "username": "viewer", "password": "share-password",
	})
	writeGolden(t, "share-post", "Share", http.MethodPost, "/api/v2/shares",
		e.do(http.MethodPost, "/api/v2/shares", shareBody, write(withSession(cookie)), false), e.mounter.base)
	writeGolden(t, "shares", "Shares", http.MethodGet, "/api/v2/shares",
		e.do(http.MethodGet, "/api/v2/shares", "", withSession(cookie), false), e.mounter.base)
	writeGolden(t, "share-test", "ShareTest", http.MethodPost, "/api/v2/shares/test",
		e.do(http.MethodPost, "/api/v2/shares/test", shareBody, write(withSession(cookie)), false))
	e.mounter.failOn("//offline/media", &share.MountError{
		Reason: share.ReasonUnreachable, Message: "The share did not answer.",
	})
	offlineBody := mustJSON(t, map[string]any{
		"address": "//offline/media", "username": "viewer", "password": "share-password",
	})
	writeGolden(t, "share-test-failed", "ShareTest", http.MethodPost, "/api/v2/shares/test",
		e.do(http.MethodPost, "/api/v2/shares/test", offlineBody, write(withSession(cookie)), false))
	// A mount failure whose sentence suggests the other form, built from what was typed (the fake
	// mounter stands in for the helper, whose sentence the helper's own tests pin).
	e.mounter.failOn("//192.168.1.50/SSD", &share.MountError{
		Reason: share.ReasonMountFailed,
		Message: "Couldn't mount //192.168.1.50/SSD as an SMB share. If it's an NFS share, write it as " +
			"192.168.1.50:/<the export path>, e.g. 192.168.1.50:/mnt/<pool>/SSD.",
	})
	ssdBody := mustJSON(t, map[string]any{
		"address": "//192.168.1.50/SSD", "username": "viewer", "password": "share-password",
	})
	writeGolden(t, "share-test-suggestion", "ShareTest", http.MethodPost, "/api/v2/shares/test",
		e.do(http.MethodPost, "/api/v2/shares/test", ssdBody, write(withSession(cookie)), false))
	// The "Read as" line: the server's own rule, a 200 for an address and a 400 for one it refuses.
	writeGolden(t, "share-address", "ShareAddress", http.MethodGet, "/api/v2/shares/address?raw=//nas/media",
		e.do(http.MethodGet, "/api/v2/shares/address?raw=//nas/media", "", withSession(cookie), false))
	writeGolden(t, "share-address-refused", "ErrorReply", http.MethodGet, "/api/v2/shares/address?raw=nope",
		e.do(http.MethodGet, "/api/v2/shares/address?raw=nope", "", withSession(cookie), false))
	e.mounter.heal()
	writeGolden(t, "share-reconnect", "Share", http.MethodPost, "/api/v2/shares/1/reconnect",
		e.do(http.MethodPost, "/api/v2/shares/1/reconnect", "", write(withSession(cookie)), false), e.mounter.base)
	writeGolden(t, "share-delete", "none", http.MethodDelete, "/api/v2/shares/1",
		e.do(http.MethodDelete, "/api/v2/shares/1", "", write(withSession(cookie)), false))

	// The steps' cards (S2-1): page 07's form, from the registry.
	writeGolden(t, "step-definitions", "StepDefinition[]", http.MethodGet, "/api/v2/step-definitions",
		e.do(http.MethodGet, "/api/v2/step-definitions", "", withSession(cookie), false))
	// The bitrate ladder (S2-6): the numbers the editor and the engine both read.
	writeGolden(t, "bitrate-ladder", "BitrateLadder", http.MethodGet, "/api/v2/bitrate-ladder",
		e.do(http.MethodGet, "/api/v2/bitrate-ladder", "", withSession(cookie), false))

	// The flow editor's check (S2-2): the starter's flow as page 07 sends it.
	starter, ok := flow.StarterByID("shrink-videos")
	if !ok {
		t.Fatal("no shrink-videos starter")
	}
	// Read the guided starter's answers before the editor's flow below shares and edits its steps.
	starterGuided, fits := flow.ToAnswers(starter.Flow)
	if !fits {
		t.Fatal("the guided starter's answers do not rebuild it")
	}
	writeGolden(t, "workflow-validate", "FlowCheck", http.MethodPost, "/api/v2/workflows/1/validate",
		e.do(http.MethodPost, "/api/v2/workflows/1/validate",
			mustJSON(t, map[string]any{"flow": starter.Flow}), write(withSession(cookie)), false))
	// The same check with Advanced's bitrate set: the closed Video card names the number, in the editor
	// mock's words, instead of the quality.
	bitrateFlow := starter.Flow
	bitrateFlow.Steps = append([]flow.StepRef(nil), starter.Flow.Steps...)
	var videoSet map[string]any
	if err := json.Unmarshal(bitrateFlow.Steps[0].Settings, &videoSet); err != nil {
		t.Fatalf("the starter's video settings: %v", err)
	}
	videoSet["rateControl"] = "vbr"
	videoSet["bitrateLevel"] = "custom"
	videoSet["avgMbps"] = 3.6
	bitrateFlow.Steps[0].Settings = json.RawMessage(mustJSON(t, videoSet))
	writeGolden(t, "workflow-validate-bitrate", "FlowCheck", http.MethodPost, "/api/v2/workflows/1/validate",
		e.do(http.MethodPost, "/api/v2/workflows/1/validate",
			mustJSON(t, map[string]any{"flow": bitrateFlow}), write(withSession(cookie)), false))

	// Workflows (S2-3): the list, the editor's document, create, save, publish, the history, restore,
	// duplicate, and delete refused while a library uses the workflow.
	editorFlow := starter.Flow
	editorFlow.Name = "Holidays"
	writeGolden(t, "workflows", "WorkflowRow[]", http.MethodGet, "/api/v2/workflows",
		e.do(http.MethodGet, "/api/v2/workflows", "", withSession(cookie), false))
	writeGolden(t, "workflow", "WorkflowDraft", http.MethodGet, "/api/v2/workflows/1",
		e.do(http.MethodGet, "/api/v2/workflows/1", "", withSession(cookie), false))
	rec = e.do(http.MethodPost, "/api/v2/workflows",
		mustJSON(t, map[string]any{"name": "Holidays", "flow": editorFlow}), write(withSession(cookie)), false)
	writeGolden(t, "workflow-create", "WorkflowCreated", http.MethodPost, "/api/v2/workflows", rec)
	editorFlow.Steps[0].Settings = json.RawMessage(`{"format":"hevc","quality":4,"useGpu":false,"ifGpuFails":"cpu"}`)
	writeGolden(t, "workflow-draft", "DraftSaved", http.MethodPut, "/api/v2/workflows/2/draft",
		e.do(http.MethodPut, "/api/v2/workflows/2/draft",
			mustJSON(t, map[string]any{"flow": editorFlow, "baseRev": 1}), write(withSession(cookie)), false))
	writeGolden(t, "workflow-publish", "WorkflowPublished", http.MethodPost, "/api/v2/workflows/2/publish",
		e.do(http.MethodPost, "/api/v2/workflows/2/publish",
			mustJSON(t, map[string]any{"flow": editorFlow}), write(withSession(cookie)), false))
	// The workflow file (row 11): the published flow exported. The import comes after the duplicate so
	// its new workflow does not shift the ids the goldens below name.
	exported := e.do(http.MethodGet, "/api/v2/workflows/2/export", "", withSession(cookie), false)
	writeGolden(t, "workflow-export", "WorkflowFile", http.MethodGet, "/api/v2/workflows/2/export", exported)
	writeGolden(t, "workflow-revisions", "WorkflowRevision[]", http.MethodGet, "/api/v2/workflows/2/revisions",
		e.do(http.MethodGet, "/api/v2/workflows/2/revisions", "", withSession(cookie), false))
	writeGolden(t, "workflow-restore", "WorkflowRestored", http.MethodPost, "/api/v2/workflows/2/revisions/1/restore",
		e.do(http.MethodPost, "/api/v2/workflows/2/revisions/1/restore", "", write(withSession(cookie)), false))
	writeGolden(t, "workflow-duplicate", "WorkflowRow", http.MethodPost, "/api/v2/workflows/2/duplicate",
		e.do(http.MethodPost, "/api/v2/workflows/2/duplicate", "", write(withSession(cookie)), false))
	writeGolden(t, "workflow-import", "WorkflowImported", http.MethodPost, "/api/v2/workflows/import",
		e.do(http.MethodPost, "/api/v2/workflows/import", exported.Body.String(), write(withSession(cookie)), false))
	// The guided builder (S2-4): the answers a workflow opens on, "new" for the defaults, the save
	// that turns them into the draft, and "What this does" from the starter's answers.
	writeGolden(t, "workflow-answers", "GuideAnswers", http.MethodGet, "/api/v2/workflows/1/answers",
		e.do(http.MethodGet, "/api/v2/workflows/1/answers", "", withSession(cookie), false))
	writeGolden(t, "workflow-answers-new", "GuideAnswers", http.MethodGet, "/api/v2/workflows/new/answers",
		e.do(http.MethodGet, "/api/v2/workflows/new/answers", "", withSession(cookie), false))
	guidedAnswers := flow.DefaultAnswers()
	guidedAnswers["quality"] = 4
	writeGolden(t, "workflow-answers-put", "AnswersSaved", http.MethodPut, "/api/v2/workflows/2/answers",
		e.do(http.MethodPut, "/api/v2/workflows/2/answers",
			mustJSON(t, map[string]any{"answers": guidedAnswers}), write(withSession(cookie)), false))
	writeGolden(t, "workflow-preview", "GuidePreview", http.MethodPost, "/api/v2/workflows/preview",
		e.do(http.MethodPost, "/api/v2/workflows/preview",
			mustJSON(t, map[string]any{"answers": starterGuided}), write(withSession(cookie)), false))
	writeGolden(t, "workflow-delete", "WorkflowDeleted", http.MethodDelete, "/api/v2/workflows/1",
		e.do(http.MethodDelete, "/api/v2/workflows/1", "", write(withSession(cookie)), false))

	// Summary (R1-9a). Attention's golden is in attention_test.go, beside the failed job and event it shows.
	writeGolden(t, "summary", "Summary", http.MethodGet, "/api/v2/summary",
		e.do(http.MethodGet, "/api/v2/summary", "", withSession(cookie), false), dir)
	// The health check (page 11): the checks over the test's clock, at a library folder the golden normalizes. The
	// first pass is run here because the route only answers once there is a result.
	if e.doctor != nil {
		e.doctor.Run(context.Background())
	}
	writeGolden(t, "doctor", "Doctor", http.MethodGet, "/api/v2/doctor",
		e.do(http.MethodGet, "/api/v2/doctor", "", withSession(cookie), false), dir)

	// Notifications (page 11): the opening page, the events a target can be subscribed to, a target
	// made and read back masked, the summary and link base saved, and a Test the env's stub answers
	// without a network.
	writeGolden(t, "notifications", "Notifications", http.MethodGet, "/api/v2/notifications",
		e.do(http.MethodGet, "/api/v2/notifications", "", withSession(cookie), false))
	writeGolden(t, "notifications-events", "NotifyEvent[]", http.MethodGet, "/api/v2/notifications/events",
		e.do(http.MethodGet, "/api/v2/notifications/events", "", withSession(cookie), false))
	writeGolden(t, "notification-target", "NotifyTarget", http.MethodPost, "/api/v2/notifications/targets",
		e.do(http.MethodPost, "/api/v2/notifications/targets",
			mustJSON(t, map[string]any{"kind": "discord", "url": "https://discord.com/api/webhooks/1234/tok3n",
				"events": []string{"job.failed", "health.failed"}}),
			write(withSession(cookie)), false))
	writeGolden(t, "notifications-patch", "Notifications", http.MethodPatch, "/api/v2/notifications",
		e.do(http.MethodPatch, "/api/v2/notifications",
			mustJSON(t, map[string]any{"summary": map[string]any{"mode": "daily", "at": "08:00"}, "linkBase": "http://nas:8484"}),
			write(withSession(cookie)), false))
	writeGolden(t, "notification-test", "NotifyTest", http.MethodPost, "/api/v2/notifications/test",
		e.do(http.MethodPost, "/api/v2/notifications/test",
			mustJSON(t, map[string]any{"id": "target-1"}), write(withSession(cookie)), false))

	// The Workers page's goldens come from an env whose detector found an Intel card, so the detail
	// carries the card and its encoders rather than the empty-answer shape.
	w := newEnv(t, false)
	w.cards = qsvCards()
	w.pauser = worker.New(worker.Config{WorkerID: "local", DB: w.db, Tick: time.Millisecond})
	w.ready()
	wcookie := w.setup()
	writeGolden(t, "workers", "Worker[]", http.MethodGet, "/api/v2/workers",
		w.do(http.MethodGet, "/api/v2/workers", "", withSession(wcookie), false))
	writeGolden(t, "worker", "WorkerDetail", http.MethodGet, "/api/v2/workers/local",
		w.do(http.MethodGet, "/api/v2/workers/local", "", withSession(wcookie), false))
	writeGolden(t, "worker-patch", "WorkerDetail", http.MethodPatch, "/api/v2/workers/local",
		w.do(http.MethodPatch, "/api/v2/workers/local",
			`{"encoders":[{"family":"qsv","slots":2},{"family":"cpu","slots":0}],"hours":{"from":"22:00","to":"06:00"}}`,
			write(withSession(wcookie)), false))
	// Test the encoders (page 10): the run's id. Its results arrive as probe events on /api/v2/events.
	writeGolden(t, "worker-capabilities-test", "WorkerTest", http.MethodPost, "/api/v2/workers/local/capabilities/test",
		w.do(http.MethodPost, "/api/v2/workers/local/capabilities/test", "", write(withSession(wcookie)), false))
	// Connections (page 11): one instance in the list, and a test by kind and URL against a fake Sonarr.
	app := fakeSonarr(t)
	made := w.do(http.MethodPost, "/api/v2/integrations",
		`{"kind":"sonarr","url":"`+app.URL+`","apiKey":"good","pathMappings":[{"theirPath":"/tv","ourPath":"/mnt/tv"}]}`,
		write(withSession(wcookie)), false)
	var madeItem struct {
		ID string `json:"id"`
	}
	decodeInto(t, made, &madeItem)
	writeGolden(t, "integrations", "Integration[]", http.MethodGet, "/api/v2/integrations",
		w.do(http.MethodGet, "/api/v2/integrations", "", withSession(wcookie), false), madeItem.ID, app.URL)
	writeGolden(t, "integrations-test", "IntegrationTest", http.MethodPost, "/api/v2/integrations/test",
		w.do(http.MethodPost, "/api/v2/integrations/test", `{"kind":"sonarr","url":"`+app.URL+`","apiKey":"good"}`,
			write(withSession(wcookie)), false), app.URL)
	// The pause routes (page 10): a Stop now, a resume, pause for all, and start for all. Each answers the worker's row.
	writeGolden(t, "worker-pause", "Worker", http.MethodPost, "/api/v2/workers/local/pause",
		w.do(http.MethodPost, "/api/v2/workers/local/pause", `{"finish":false}`, write(withSession(wcookie)), false))
	writeGolden(t, "worker-resume", "Worker", http.MethodPost, "/api/v2/workers/local/resume",
		w.do(http.MethodPost, "/api/v2/workers/local/resume", "", write(withSession(wcookie)), false))
	writeGolden(t, "workers-drain", "Worker[]", http.MethodPost, "/api/v2/workers/all/drain",
		w.do(http.MethodPost, "/api/v2/workers/all/drain", "", write(withSession(wcookie)), false))
	writeGolden(t, "workers-start", "Worker[]", http.MethodPost, "/api/v2/workers/all/start",
		w.do(http.MethodPost, "/api/v2/workers/all/start", "", write(withSession(wcookie)), false))
}
