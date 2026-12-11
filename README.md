# Shrink Your Shit

Being rebuilt on this branch; see ui/ for the interface.

## Install

On a Linux machine, run this as root (a fresh Debian container has no `sudo`), or put `sudo` before the last `sh`. It uses `wget` or `curl`, whichever the machine has:

```sh
if command -v wget >/dev/null 2>&1; then get_syp() { wget -nv -O- "$1"; }; elif command -v curl >/dev/null 2>&1; then get_syp() { curl -fsSL "$1"; }; else echo "install: needs wget or curl; install one with: apt install wget" >&2; false; fi && s=$(get_syp https://github.com/PeiceOfToast/shrink-your-shit/releases/download/rebuild/install.sh) && { [ -n "$s" ] || { echo "install: the download was empty; try again" >&2; false; }; } && sh -c "$s"
```

If the download fails, nothing runs and the line exits with an error.

Run the same command again after you add a graphics card: the install picks it up. On Debian 13 the Intel graphics driver is in
the main section, so the install needs no apt changes; Debian 12 has it in main too. The install never edits apt sources itself.

## Run a worker on another machine

The Workers page shows the line to copy. Run it on the other machine (as root, or with `sudo` as shown on the page):

```sh
if command -v wget >/dev/null 2>&1; then get_syp() { wget -nv -O- "$1"; }; elif command -v curl >/dev/null 2>&1; then get_syp() { curl -fsSL "$1"; }; else echo "install: needs wget or curl; install one with: apt install wget" >&2; false; fi && s=$(get_syp https://github.com/PeiceOfToast/shrink-your-shit/releases/download/rebuild/install.sh) && { [ -n "$s" ] || { echo "install: the download was empty; try again" >&2; false; }; } && sh -c "$s" sh --worker 192.168.1.10:8484
```

This installs syp and ffmpeg on that machine, and makes it a worker of the server at `192.168.1.10:8484`. It sets up no
server there. The worker runs as the `syp-worker` systemd service, which starts on boot and restarts after a failure.
The first start asks the server to join; approve the machine on the server's Workers page, and after that the saved
credential makes each start a plain resume. Run the same line again to update the worker; it keeps its name. To move
it to another server, run the line with the new address.

- Logs: `journalctl -u syp-worker -f`
- Remove it: `sudo syp worker uninstall`. The work folder (`/var/lib/syp-worker` by default) stays, since it holds the
  worker's credential. `sudo syp worker uninstall --purge` deletes what the worker made there (its credential, its
  `encoders` folder and its job folders), and removes the folder only if nothing else is in it. Anything else in the
  folder is kept and named in the report. `--purge` refuses a folder that is not the worker's own (no `worker.json`),
  and refuses `/` and relative paths.
- Updates: when the server runs a newer build, the worker updates itself. It downloads the build for its own OS and
  architecture from the server, checks its sha256 against the one the server sends, replaces its program file, and
  restarts with the same arguments. A normal update waits for the running job to finish. When the server refuses the
  worker's version, it refuses the worker's renew and finish calls too: the running job is stopped at its next renew,
  its lease runs out, and the server puts the job back before the update runs. A build that fails its checksum or
  cannot be written is not used: the worker keeps its current build and says why, in its log, and on its next hello when the server takes one. It
  tries the same version again after an hour, or as soon as the server's version changes. Only Linux is updated this
  way; on other systems, update the worker by hand.
- The download uses the server address the worker joined with. Over plain HTTP, the checksum shows the build was not
  corrupted in transit; it does not show who sent it. Use HTTPS if that matters.
- Exit code 3 is a final stop: the server refused the worker or removed it, the machine has not joined, or the worker
  could not update to the server's build. systemd does not restart it. The worker's log line
  (`journalctl -u syp-worker`) says what to do; once that is done, start the service again with
  `sudo systemctl start syp-worker`.
- Any other failure, such as a dropped network, is restarted after ten seconds.

Only Linux with systemd is supported.

Licensed under the terms in [LICENSE](LICENSE).
