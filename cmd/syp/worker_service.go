package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// exitStopForGood is the exit code of a worker's final stop (see remote.StopsForGood). The unit lists it in
// RestartPreventExitStatus, so systemd does not restart a removed, denied or unjoined worker into the same answer.
const exitStopForGood = 3

const (
	serviceName    = "syp-worker"
	defaultWorkDir = "/var/lib/syp-worker"
	workFolderLine = "# work folder: "
	// workerCredential is the file remote keeps the worker's credential in, directly in the work folder. --purge
	// deletes a folder only when it holds this file, so a unit that names some other folder deletes nothing.
	workerCredential = "worker.json"
)

// The machine-touching parts of the service commands. Tests replace them, so nothing touches /etc or runs systemctl.
var (
	serviceUnitPath   = "/etc/systemd/system/syp-worker.service"
	serviceGeteuid    = os.Geteuid
	serviceExecutable = os.Executable
	systemctl         = func(args ...string) error {
		out, err := exec.Command("systemctl", args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
)

// workerExitCode is the exit code for a worker that stopped with err.
func workerExitCode(err error) int {
	if remote.StopsForGood(err) {
		return exitStopForGood
	}
	return 1
}

// runService is `syp worker install ...` or `syp worker uninstall ...`: the worker as a systemd service.
func runService(args []string, out io.Writer) error {
	if runtime.GOOS != "linux" {
		return errors.New("syp worker install and uninstall set up a systemd service, which only Linux has")
	}
	if args[0] == "install" {
		return runServiceInstall(args[1:], out)
	}
	return runServiceUninstall(args[1:], out)
}

// runServiceInstall writes the unit and starts it. The unit joins with --join every time it starts: the first start
// asks to join, and once the request is allowed the saved credential makes every later start a plain resume.
func runServiceInstall(args []string, out io.Writer) error {
	if serviceGeteuid() != 0 {
		return fmt.Errorf("syp worker install needs root to write %s. Run it with sudo.", serviceUnitPath)
	}
	flags := flag.NewFlagSet("syp worker install", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	join := flags.String("join", "", "the server's address, e.g. 192.168.1.10:8484")
	work := flags.String("work", "", "where a job from a library this machine does not see waits while it runs")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: sudo syp worker install --join <host:port> [--work <dir>]")
	}
	if strings.TrimSpace(*join) == "" {
		return errors.New("install needs the server's address: sudo syp worker install --join <host:port>")
	}
	if err := remote.CheckJoinAddress(*join); err != nil {
		return err
	}
	if err := checkUnitText("the server's address", *join); err != nil {
		return err
	}
	// A re-run without --work keeps the folder the worker already uses: its saved credential is in that folder, so a
	// default here would make the worker ask to join again as a new Worker-NNN. A first install gets the default.
	workFolder := workFolderFor(flagGiven(flags, "work"), *work, recordedWorkFolder())
	if !filepath.IsAbs(workFolder) {
		return fmt.Errorf("--work must be an absolute folder, such as %s; got %q", defaultWorkDir, workFolder)
	}
	workDir := filepath.Clean(workFolder)
	if workDir == string(filepath.Separator) {
		return errors.New("--work cannot be the root folder /: the worker keeps its files in its work folder")
	}
	if err := checkUnitText("--work", workDir); err != nil {
		return err
	}
	bin, err := serviceExecutable()
	if err != nil {
		return fmt.Errorf("find this program: %w", err)
	}
	if bin, err = filepath.EvalSymlinks(bin); err != nil {
		return fmt.Errorf("find this program: %w", err)
	}
	if bin, err = filepath.Abs(bin); err != nil {
		return err
	}
	if err := checkUnitText("this program's path", bin); err != nil {
		return err
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return fmt.Errorf("the work folder %s could not be made: %w", workDir, err)
	}
	// The last line follows the worker's own rule: a saved credential for this same server resumes as that worker; any
	// other (none, still pending, another server's) asks to join, so the person is told to approve it. An unreadable one
	// stops the install here, before the service is written: the worker could not start with it either. It is read
	// before the service (re)starts, because the restarted worker may rewrite or delete it.
	cred, _, err := remote.LoadCredential(workDir)
	if err != nil {
		return err
	}
	resumes := cred.Resumes(*join)
	_, statErr := os.Stat(serviceUnitPath)
	existed := statErr == nil
	if err := os.WriteFile(serviceUnitPath, []byte(unitText(bin, *join, workDir)), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", serviceUnitPath, err)
	}
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	if err := systemctl("enable", "--now", serviceName); err != nil {
		return err
	}
	if existed {
		// A running worker keeps its old server until it restarts; --now does not restart one that is already up.
		if err := systemctl("restart", serviceName); err != nil {
			return err
		}
		fmt.Fprintf(out, "Replacing the existing %s service: it now runs with server %s and work folder %s.\n", serviceName, *join, workDir)
	}
	if resumes {
		fmt.Fprintf(out, "Installed. This machine was joined as %s on %s and is updated; check it is running with: journalctl -u %s -f. Remove with: sudo syp worker uninstall\n", cred.Name, *join, serviceName)
		return nil
	}
	fmt.Fprintf(out, "Installed. Approve this machine on the server's Workers page. Logs: journalctl -u %s -f. Remove with: sudo syp worker uninstall\n", serviceName)
	fmt.Fprintf(out, "Waiting for approval: open http://%s > Workers > Waiting to join\n", *join)
	return nil
}

// workFolderFor is the work folder an install uses: the one --work names; else the folder the installed unit already
// records (a re-run keeps the saved credential there); else the default for a first install.
func workFolderFor(given bool, flagValue, recorded string) string {
	if given {
		return flagValue
	}
	if recorded != "" {
		return recorded
	}
	return defaultWorkDir
}

// flagGiven reports whether the flag was written on the command line, as opposed to left at its default.
func flagGiven(fs *flag.FlagSet, name string) bool {
	given := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			given = true
		}
	})
	return given
}

// recordedWorkFolder is the work folder the installed worker unit already uses, or "" when there is no unit or it
// records none.
func recordedWorkFolder() string {
	text, err := os.ReadFile(serviceUnitPath)
	if err != nil {
		return ""
	}
	return unitWorkFolder(string(text))
}

// runServiceUninstall stops and removes the unit. The work folder stays (it holds the worker's credential) unless
// --purge asks for it.
func runServiceUninstall(args []string, out io.Writer) error {
	if serviceGeteuid() != 0 {
		return errors.New("syp worker uninstall needs root. Run it with sudo.")
	}
	flags := flag.NewFlagSet("syp worker uninstall", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	purge := flags.Bool("purge", false, "also delete the work folder, with the worker's credential")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: sudo syp worker uninstall [--purge]")
	}
	text, err := os.ReadFile(serviceUnitPath)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(out, "No syp-worker service is installed.")
		return nil
	}
	if err != nil {
		return err
	}
	workDir := unitWorkFolder(string(text))
	if *purge {
		// Checked before the service is touched, so a refused purge leaves the worker running and the folder alone.
		if err := checkPurgeFolder(workDir); err != nil {
			return err
		}
	}
	if err := systemctl("disable", "--now", serviceName); err != nil {
		return err
	}
	if err := os.Remove(serviceUnitPath); err != nil {
		return err
	}
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	fmt.Fprintf(out, "Removed the %s service.\n", serviceName)
	switch {
	case *purge:
		return purgeWorkFolder(workDir, out)
	case workDir != "":
		fmt.Fprintf(out, "Kept the work folder %s (it holds the worker's credential). Delete it with --purge, or by hand.\n", workDir)
	}
	return nil
}

// purgeWorkFolder deletes what the worker itself keeps in its work folder: its credential, the encoder test folder and
// its job folders (named by lease id). The folder goes only when nothing else is left in it; anything else the folder
// holds is kept, and the report says what it was.
func purgeWorkFolder(dir string, out io.Writer) error {
	for _, name := range []string{workerCredential, workerCredential + ".tmp", "encoders"} {
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("delete %s in the work folder %s: %w", name, dir, err)
		}
	}
	if err := remote.SweepWork(dir); err != nil {
		return fmt.Errorf("delete the job folders in %s: %w", dir, err)
	}
	if err := os.Remove(dir); err != nil {
		left, readErr := os.ReadDir(dir)
		if readErr != nil || len(left) == 0 {
			return fmt.Errorf("delete the work folder %s: %w", dir, err)
		}
		names := make([]string, 0, len(left))
		for _, e := range left {
			names = append(names, e.Name())
		}
		fmt.Fprintf(out, "Kept the work folder %s: it holds %s, which the worker did not make.\n", dir, strings.Join(names, ", "))
		return nil
	}
	fmt.Fprintf(out, "Deleted the work folder %s.\n", dir)
	return nil
}

// checkPurgeFolder says whether --purge may delete dir. It must be the unit's own work folder: absolute, not the root,
// a real folder rather than a link, holding the worker's credential directly. Anything else, such as a unit edited to
// name / or a relative folder, is refused, and nothing is deleted.
func checkPurgeFolder(dir string) error {
	if dir == "" {
		return fmt.Errorf("%s does not name a work folder, so --purge will not guess one; delete the folder by hand", serviceUnitPath)
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) == string(filepath.Separator) {
		return fmt.Errorf("--purge will not delete %q: the unit does not name an absolute folder of its own; delete it by hand", dir)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("--purge will not delete %s: %w", dir, err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("--purge will not delete %s: it is not a folder of its own (it is a link or a file)", dir)
	}
	cred, err := os.Lstat(filepath.Join(dir, workerCredential))
	if err != nil || !cred.Mode().IsRegular() {
		return fmt.Errorf("--purge will not delete %s: it holds no %s, so it is not the worker's folder", dir, workerCredential)
	}
	return nil
}

// checkUnitText refuses a value that cannot sit on one line of the unit: a control character would split the line.
func checkUnitText(what, s string) error {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%s has a control character, which the service unit cannot hold: %q", what, s)
		}
	}
	return nil
}

// unitText is the systemd unit for a worker: it runs the worker with the server and work folder given, restarts it
// after a failure, and leaves a final stop alone.
func unitText(bin, join, work string) string {
	return fmt.Sprintf(`[Unit]
Description=shrink-your-shit worker
Wants=network-online.target
After=network-online.target

[Service]
%s%s
ExecStart=%s worker --join %s --work %s
Restart=on-failure
RestartSec=10
RestartPreventExitStatus=%d

[Install]
WantedBy=multi-user.target
`, workFolderLine, work, unitArg(bin), unitArg(join), unitArg(work), exitStopForGood)
}

// unitArg writes one ExecStart argument: systemd expands % and $ and splits on spaces, so those are escaped and an
// argument with a space or quote is quoted.
func unitArg(s string) string {
	s = strings.NewReplacer("%", "%%", "$", "$$").Replace(s)
	if !strings.ContainsAny(s, " \t\"'\\") {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// unitWorkFolder reads the work folder unitText recorded, or "" when the unit has none.
func unitWorkFolder(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if rest, ok := strings.CutPrefix(line, workFolderLine); ok {
			return strings.TrimSpace(rest)
		}
	}
	return ""
}
