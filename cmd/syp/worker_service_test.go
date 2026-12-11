package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// fakeService points the service commands at a temp unit file, a fake systemctl that records its calls, and a fake
// root check, so no test touches /etc or runs systemctl.
type fakeService struct {
	unit  string
	calls [][]string
}

func stubService(t *testing.T, uid int) *fakeService {
	t.Helper()
	f := &fakeService{unit: filepath.Join(t.TempDir(), "syp-worker.service")}
	oldUnit, oldUID, oldSys, oldExe := serviceUnitPath, serviceGeteuid, systemctl, serviceExecutable
	serviceUnitPath = f.unit
	serviceGeteuid = func() int { return uid }
	systemctl = func(args ...string) error {
		f.calls = append(f.calls, args)
		return nil
	}
	// install resolves this program's path, so the stub is a real file.
	exe := filepath.Join(t.TempDir(), "syp")
	if err := os.WriteFile(exe, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	serviceExecutable = func() (string, error) { return exe, nil }
	t.Cleanup(func() {
		serviceUnitPath, serviceGeteuid, systemctl, serviceExecutable = oldUnit, oldUID, oldSys, oldExe
	})
	return f
}

func TestTheUnitRunsTheWorkerAndSaysWhenNotToRestart(t *testing.T) {
	text := unitText("/usr/local/bin/syp", "10.0.0.5:8484", "/var/lib/syp-worker")
	for _, want := range []string{
		"ExecStart=/usr/local/bin/syp worker --join 10.0.0.5:8484 --work /var/lib/syp-worker",
		"Restart=on-failure",
		"RestartSec=10",
		"RestartPreventExitStatus=3",
		"After=network-online.target",
		"Wants=network-online.target",
		"WantedBy=multi-user.target",
		"# work folder: /var/lib/syp-worker",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("unit is missing %q:\n%s", want, text)
		}
	}
}

func TestInstallNeedsRoot(t *testing.T) {
	f := stubService(t, 1000)
	err := runServiceInstall([]string{"--join", "10.0.0.5:8484"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "sudo") {
		t.Fatalf("install as a normal user: err = %v; want a message that says to run it with sudo", err)
	}
	if _, statErr := os.Stat(f.unit); !os.IsNotExist(statErr) {
		t.Errorf("a refused install wrote the unit anyway (stat err %v)", statErr)
	}
	if len(f.calls) != 0 {
		t.Errorf("a refused install ran systemctl: %v", f.calls)
	}
}

func TestInstallNeedsAServer(t *testing.T) {
	stubService(t, 0)
	if err := runServiceInstall(nil, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "--join") {
		t.Errorf("install without --join: err = %v; want a message that names --join", err)
	}
	if err := runServiceInstall([]string{"--join", "ftp://10.0.0.5"}, &bytes.Buffer{}); err == nil {
		t.Errorf("install with a non-http address was accepted")
	}
}

func TestInstallWritesTheUnitAndStartsIt(t *testing.T) {
	f := stubService(t, 0)
	work := filepath.Join(t.TempDir(), "work")
	var out bytes.Buffer
	if err := runServiceInstall([]string{"--join", "10.0.0.5:8484", "--work", work}, &out); err != nil {
		t.Fatalf("install: %v", err)
	}
	unit, err := os.ReadFile(f.unit)
	if err != nil {
		t.Fatalf("the unit was not written: %v", err)
	}
	if !strings.Contains(string(unit), "worker --join 10.0.0.5:8484 --work") {
		t.Errorf("unit does not run the worker with the join and work folder:\n%s", unit)
	}
	if fi, err := os.Stat(work); err != nil || !fi.IsDir() {
		t.Errorf("the work folder was not made: %v", err)
	}
	want := [][]string{{"daemon-reload"}, {"enable", "--now", "syp-worker"}}
	if !sameCalls(f.calls, want) {
		t.Errorf("systemctl calls = %v; want %v", f.calls, want)
	}
	for _, line := range []string{"Approve this machine on the server's Workers page", "journalctl -u syp-worker -f", "sudo syp worker uninstall"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("install output is missing %q:\n%s", line, out.String())
		}
	}
}

func TestInstallOverwritesAnExistingUnitAndRestartsIt(t *testing.T) {
	f := stubService(t, 0)
	if err := os.WriteFile(f.unit, []byte("old unit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	work := t.TempDir()
	if err := runServiceInstall([]string{"--join", "10.9.9.9:8484", "--work", work}, &out); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	unit, _ := os.ReadFile(f.unit)
	if strings.Contains(string(unit), "old unit") || !strings.Contains(string(unit), "10.9.9.9:8484") {
		t.Errorf("the existing unit was not replaced:\n%s", unit)
	}
	want := [][]string{{"daemon-reload"}, {"enable", "--now", "syp-worker"}, {"restart", "syp-worker"}}
	if !sameCalls(f.calls, want) {
		t.Errorf("systemctl calls = %v; want %v (a running worker must restart to pick up a new server)", f.calls, want)
	}
	if !strings.Contains(out.String(), "Replacing the existing") {
		t.Errorf("reinstall output does not say the unit was replaced:\n%s", out.String())
	}
}

func TestUninstallKeepsTheWorkFolderUnlessPurged(t *testing.T) {
	f := stubService(t, 0)
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "worker.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.unit, []byte(unitText("/usr/local/bin/syp", "10.0.0.5:8484", work)), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runServiceUninstall(nil, &out); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := os.Stat(f.unit); !os.IsNotExist(err) {
		t.Errorf("the unit file is still there (%v)", err)
	}
	want := [][]string{{"disable", "--now", "syp-worker"}, {"daemon-reload"}}
	if !sameCalls(f.calls, want) {
		t.Errorf("systemctl calls = %v; want %v", f.calls, want)
	}
	if _, err := os.Stat(filepath.Join(work, "worker.json")); err != nil {
		t.Errorf("uninstall without --purge removed the work folder: %v", err)
	}
	if !strings.Contains(out.String(), work) {
		t.Errorf("uninstall output does not say where the work folder is:\n%s", out.String())
	}
}

func TestUninstallPurgeDeletesTheWorkFolder(t *testing.T) {
	f := stubService(t, 0)
	work := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "worker.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.unit, []byte(unitText("/usr/local/bin/syp", "10.0.0.5:8484", work)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runServiceUninstall([]string{"--purge"}, &bytes.Buffer{}); err != nil {
		t.Fatalf("uninstall --purge: %v", err)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Errorf("--purge left the work folder (%v); it holds worker.json", err)
	}
}

func TestUninstallWithNothingInstalledSaysSoAndSucceeds(t *testing.T) {
	f := stubService(t, 0)
	var out bytes.Buffer
	if err := runServiceUninstall(nil, &out); err != nil {
		t.Fatalf("uninstall with nothing installed: %v", err)
	}
	if !strings.Contains(out.String(), "No syp-worker service is installed") {
		t.Errorf("output = %q; want it to say nothing is installed", out.String())
	}
	if len(f.calls) != 0 {
		t.Errorf("uninstall with nothing installed ran systemctl: %v", f.calls)
	}
}

func TestUninstallNeedsRoot(t *testing.T) {
	f := stubService(t, 1000)
	if err := os.WriteFile(f.unit, []byte(unitText("/usr/local/bin/syp", "10.0.0.5:8484", t.TempDir())), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runServiceUninstall(nil, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "sudo") {
		t.Fatalf("uninstall as a normal user: err = %v; want a message that says to run it with sudo", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("a refused uninstall ran systemctl: %v", f.calls)
	}
}

func TestTheWorkerExitCodeMarksAFinalStop(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"denied", &remote.ErrJoinRefused{Message: "denied", Code: "join_denied"}, exitStopForGood},
		{"not joined", remote.ErrNotJoined, exitStopForGood},
		{"network hiccup", errors.New("dial tcp 10.0.0.5:8484: connection refused"), 1},
	}
	for _, c := range cases {
		if got := workerExitCode(c.err); got != c.want {
			t.Errorf("%s: exit code %d; want %d", c.name, got, c.want)
		}
	}
}

func TestTheOldInstallMessageIsGone(t *testing.T) {
	stubService(t, 1000)
	err := runWorker([]string{"install", "--join", "10.0.0.5:8484"})
	if err != nil && strings.Contains(err.Error(), "not in this build yet") {
		t.Errorf("install still answers with the old refusal: %v", err)
	}
}

func sameCalls(got, want [][]string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if strings.Join(got[i], " ") != strings.Join(want[i], " ") {
			return false
		}
	}
	return true
}

// Install refuses a work folder that is relative, is the root, or has a control character in it, before it writes
// anything: no unit, no folder, no systemctl.
func TestInstallRefusesAWorkFolderThatCannotBeTheWorkersOwn(t *testing.T) {
	cases := map[string]string{
		"empty":    "",
		"relative": "data/worker",
		"root":     string(filepath.Separator),
		"newline":  filepath.Join(t.TempDir(), "a\nb"),
	}
	for name, work := range cases {
		t.Run(name, func(t *testing.T) {
			f := stubService(t, 0)
			err := runServiceInstall([]string{"--join", "10.0.0.5:8484", "--work", work}, &bytes.Buffer{})
			if err == nil {
				t.Fatalf("install --work %q = nil; want a refusal", work)
			}
			if _, statErr := os.Stat(f.unit); !os.IsNotExist(statErr) {
				t.Errorf("the refused install wrote the unit (%v)", statErr)
			}
			if len(f.calls) != 0 {
				t.Errorf("the refused install ran systemctl: %v", f.calls)
			}
		})
	}
}

// The unit quotes a path with a space and escapes % and $, so systemd reads each as one argument.
func TestUnitQuotesPathsWithSpacesAndSigns(t *testing.T) {
	text := unitText("/opt/my dir/syp", "10.0.0.5:8484", "/srv/a b%c$d")
	want := `ExecStart="/opt/my dir/syp" worker --join 10.0.0.5:8484 --work "/srv/a b%%c$$d"`
	if !strings.Contains(text, want) {
		t.Fatalf("the unit's ExecStart is not quoted as systemd reads it.\nwant line: %s\nunit:\n%s", want, text)
	}
}

// --purge deletes only the worker's own folder: absolute, not the root, a real folder, holding worker.json directly.
func TestCheckPurgeFolderAcceptsOnlyTheWorkersFolder(t *testing.T) {
	own := t.TempDir()
	if err := os.WriteFile(filepath.Join(own, "worker.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkPurgeFolder(own); err != nil {
		t.Fatalf("checkPurgeFolder(%q) = %v; want the worker's folder accepted", own, err)
	}
	refused := map[string]string{
		"empty":          "",
		"root":           string(filepath.Separator),
		"relative":       "data/worker",
		"no worker.json": t.TempDir(),
		"a file":         filepath.Join(own, "worker.json"),
	}
	for name, dir := range refused {
		if err := checkPurgeFolder(dir); err == nil {
			t.Errorf("%s: checkPurgeFolder(%q) = nil; want a refusal", name, dir)
		}
	}
}

// A folder the unit names as a link is refused, even when the link leads to the worker's folder: --purge must not
// follow a link out of the folder the unit names.
func TestCheckPurgeFolderRefusesALink(t *testing.T) {
	own := t.TempDir()
	if err := os.WriteFile(filepath.Join(own, "worker.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(own, link); err != nil {
		t.Skipf("symlinks are not available here: %v", err)
	}
	if err := checkPurgeFolder(link); err == nil {
		t.Fatalf("checkPurgeFolder(link to the worker's folder) = nil; want a refusal")
	}
}

// A unit that names a folder with no worker.json in it is refused by uninstall --purge, which leaves the service and
// the folder as they were. (The root and relative cases are checked on checkPurgeFolder alone, so no test relies on
// the guard holding to keep a delete from reaching /.)
func TestUninstallPurgeLeavesAFolderThatIsNotTheWorkers(t *testing.T) {
	f := stubService(t, 0)
	bystander := t.TempDir()
	if err := os.WriteFile(filepath.Join(bystander, "keep.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.unit, []byte(unitText("/usr/local/bin/syp", "10.0.0.5:8484", bystander)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runServiceUninstall([]string{"--purge"}, &bytes.Buffer{}); err == nil {
		t.Fatal("uninstall --purge of a folder with no worker.json = nil; want a refusal")
	}
	if len(f.calls) != 0 {
		t.Errorf("the refused purge ran systemctl: %v", f.calls)
	}
	if _, err := os.Stat(f.unit); err != nil {
		t.Errorf("the refused purge removed the unit (%v)", err)
	}
	if _, err := os.Stat(filepath.Join(bystander, "keep.txt")); err != nil {
		t.Errorf("the refused purge deleted the folder's file (%v)", err)
	}
}

// --purge removes only what the worker made in its folder. A file the person put there is kept, and so is the folder
// that holds it; the report says what was left.
func TestUninstallPurgeKeepsAnUnrelatedFile(t *testing.T) {
	f := stubService(t, 0)
	work := t.TempDir()
	for _, name := range []string{"worker.json", "family-photos.jpg"} {
		if err := os.WriteFile(filepath.Join(work, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(work, "encoders"), 0o700); err != nil {
		t.Fatal(err)
	}
	jobFolder := filepath.Join(work, "0123456789abcdef01234567")
	if err := os.MkdirAll(jobFolder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.unit, []byte(unitText("/usr/local/bin/syp", "10.0.0.5:8484", work)), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runServiceUninstall([]string{"--purge"}, &out); err != nil {
		t.Fatalf("uninstall --purge: %v", err)
	}
	for _, gone := range []string{"worker.json", "encoders", "0123456789abcdef01234567"} {
		if _, err := os.Stat(filepath.Join(work, gone)); !os.IsNotExist(err) {
			t.Errorf("--purge left %s, which the worker made (%v)", gone, err)
		}
	}
	if _, err := os.Stat(filepath.Join(work, "family-photos.jpg")); err != nil {
		t.Errorf("--purge deleted the person's file (%v)", err)
	}
	if _, err := os.Stat(work); err != nil {
		t.Errorf("--purge deleted the folder that still holds the file (%v)", err)
	}
	if !strings.Contains(out.String(), "Kept the work folder") || !strings.Contains(out.String(), "family-photos.jpg") {
		t.Errorf("the purge report does not say what was kept: %q", out.String())
	}
}

// TestAReRunWithoutWorkKeepsTheWorkFolder: the saved credential lives in the work folder, so a re-run that names no
// folder must keep the one the unit already records, not move the worker to the default and make it join again.
func TestAReRunWithoutWorkKeepsTheWorkFolder(t *testing.T) {
	f := stubService(t, 0)
	kept := t.TempDir()
	if err := os.WriteFile(f.unit, []byte(unitText("/usr/local/bin/syp", "10.9.9.9:8484", kept)), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runServiceInstall([]string{"--join", "10.9.9.9:8484"}, &out); err != nil {
		t.Fatalf("re-run without --work: %v", err)
	}
	unit, _ := os.ReadFile(f.unit)
	// The folder is compared as the unit writes it (unitArg quotes a Windows path and doubles its backslashes).
	if unitWorkFolder(string(unit)) != kept || !strings.Contains(string(unit), "--work "+unitArg(kept)) ||
		strings.Contains(string(unit), defaultWorkDir) {
		t.Errorf("a re-run without --work moved the worker; the unit is:\n%s", unit)
	}
}

// A re-run on a machine the server already approved says so: it was updated, not left waiting to be approved.
func TestInstallSaysTheWorkerIsAlreadyJoined(t *testing.T) {
	stubService(t, 0)
	work := t.TempDir()
	if err := remote.SaveCredential(work, remote.Credential{Server: "http://10.9.9.9:8484", WorkerID: "0ea837d2f8c5e83b", Name: "Worker-001", Token: "t", MachineID: "m"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runServiceInstall([]string{"--join", "10.9.9.9:8484", "--work", work}, &out); err != nil {
		t.Fatalf("re-run: %v", err)
	}
	if !strings.Contains(out.String(), "joined as Worker-001 on 10.9.9.9:8484 and is updated") {
		t.Errorf("a joined worker's re-run does not say so:\n%s", out.String())
	}
	if strings.Contains(out.String(), "Waiting for approval") {
		t.Errorf("a joined worker's re-run still says it is waiting:\n%s", out.String())
	}
}

// A worker moved to another server asks that server to join, so the install says to approve it there and does not name
// the old server's worker.
func TestInstallToAnotherServerSaysWaiting(t *testing.T) {
	stubService(t, 0)
	work := t.TempDir()
	if err := remote.SaveCredential(work, remote.Credential{Server: "http://10.1.1.1:8484", WorkerID: "0ea837d2f8c5e83b", Name: "Worker-007", Token: "t", MachineID: "m"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runServiceInstall([]string{"--join", "10.9.9.9:8484", "--work", work}, &out); err != nil {
		t.Fatalf("install: %v", err)
	}
	if strings.Contains(out.String(), "Worker-007") || !strings.Contains(out.String(), "Waiting for approval: open http://10.9.9.9:8484 > Workers > Waiting to join") {
		t.Errorf("a worker moved to another server is not told to wait for approval:\n%s", out.String())
	}
}

// An unreadable credential stops the install before the service is written, with the worker's own message: the worker
// could not start with it, so telling the person to approve a request would leave them waiting for nothing.
func TestInstallWithAnUnreadableCredentialStops(t *testing.T) {
	f := stubService(t, 0)
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "worker.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := runServiceInstall([]string{"--join", "10.9.9.9:8484", "--work", work}, &out)
	if err == nil {
		t.Fatalf("an unreadable credential installed anyway:\n%s", out.String())
	}
	if strings.Contains(out.String(), "Waiting for approval") {
		t.Errorf("an unreadable credential says it is waiting:\n%s", out.String())
	}
	if _, statErr := os.Stat(f.unit); statErr == nil {
		t.Errorf("the service was written though its credential is unreadable")
	}
}

// Until the server allows the request, the install keeps saying it is waiting.
func TestInstallSaysWaitingWhileApprovalIsPending(t *testing.T) {
	stubService(t, 0)
	work := t.TempDir()
	if err := remote.SaveCredential(work, remote.Credential{Server: "10.9.9.9:8484", PendingID: "req1", PendingSecret: "s", MachineID: "m"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runServiceInstall([]string{"--join", "10.9.9.9:8484", "--work", work}, &out); err != nil {
		t.Fatalf("install: %v", err)
	}
	if !strings.Contains(out.String(), "Waiting for approval: open http://10.9.9.9:8484 > Workers > Waiting to join") {
		t.Errorf("a pending worker does not say it is waiting:\n%s", out.String())
	}
}

// A first install with no --work and no unit runs from the default folder, pinned to its literal path.
func TestFirstInstallDefaultsToTheWorkerFolder(t *testing.T) {
	folder := workFolderFor(false, "", "")
	if folder != "/var/lib/syp-worker" {
		t.Fatalf("a first install's folder = %q; want /var/lib/syp-worker", folder)
	}
	text := unitText("/usr/local/bin/syp", "10.0.0.5:8484", folder)
	if !strings.Contains(text, "--work "+unitArg(folder)) || unitWorkFolder(text) != folder {
		t.Errorf("the unit does not run from %s:\n%s", folder, text)
	}
	if got := workFolderFor(true, "/srv/w", "/var/lib/other"); got != "/srv/w" {
		t.Errorf("--work did not win: %q", got)
	}
	if got := workFolderFor(false, "", "/srv/kept"); got != "/srv/kept" {
		t.Errorf("a re-run did not keep its folder: %q", got)
	}
}
