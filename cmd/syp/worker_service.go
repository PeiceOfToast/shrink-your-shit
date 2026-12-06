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
	work := flags.String("work", defaultWorkDir, "where a job from a library this machine does not see waits while it runs")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: sudo syp worker install --join <host:port> [--work <dir>]")
	}
	if strings.TrimSpace(*join) == "" {
		return errors.New("install needs the server's address: sudo syp worker install --join <host:port>")
	}
	if err := remote.CheckJoinAddress(*join); err != nil {
		return err
	}
	workDir, err := filepath.Abs(*work)
	if err != nil {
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
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return fmt.Errorf("the work folder %s could not be made: %w", workDir, err)
	}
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
	fmt.Fprintf(out, "Installed. Approve this machine on the server's Workers page. Logs: journalctl -u %s -f. Remove with: sudo syp worker uninstall\n", serviceName)
	return nil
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
	if *purge && workDir == "" {
		return fmt.Errorf("%s does not name a work folder, so --purge will not guess one; delete the folder by hand", serviceUnitPath)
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
		if err := os.RemoveAll(workDir); err != nil {
			return fmt.Errorf("delete the work folder %s: %w", workDir, err)
		}
		fmt.Fprintf(out, "Deleted the work folder %s.\n", workDir)
	case workDir != "":
		fmt.Fprintf(out, "Kept the work folder %s (it holds the worker's credential). Delete it with --purge, or by hand.\n", workDir)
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
