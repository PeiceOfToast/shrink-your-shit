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
