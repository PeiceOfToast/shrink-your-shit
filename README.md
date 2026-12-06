# Shrink Your Shit

Being rebuilt on this branch; see ui/ for the interface.

## Install

On a Linux machine, run this as root (a fresh Debian container has no `sudo`), or put `sudo` before `sh`:

```sh
wget -qO- https://github.com/PeiceOfToast/shrink-your-shit/releases/download/rebuild/install.sh | sh
```

Run the same command again after you add a graphics card: the install picks it up. On Debian 13 the Intel graphics driver is in
the main section, so the install needs no apt changes; Debian 12 has it in main too. The install never edits apt sources itself.

## Run a worker on another machine

The Workers page shows the line to copy: `syp worker install --join <host:port>`. Run it on the other machine, as root (`sudo`):

```sh
sudo syp worker install --join 192.168.1.10:8484
```

This writes a systemd service (`syp-worker`) that starts on boot and restarts after a failure. The first start asks the
server to join; approve the machine on the server's Workers page, and after that the saved credential makes each start a
plain resume. Run the install again with a new server address to move the worker; the service restarts with it.

- Logs: `journalctl -u syp-worker -f`
- Remove it: `sudo syp worker uninstall`. The work folder (`/var/lib/syp-worker` by default) stays, since it holds the
  worker's credential; `sudo syp worker uninstall --purge` deletes it too.
- Exit code 3 is a final stop: the server refused the worker, removed it, or wants an update, or the machine has not
  joined. systemd does not restart it. The worker's log line (`journalctl -u syp-worker`) says what to do; once that is
  done, start the service again with `sudo systemctl start syp-worker`.
- Any other failure, such as a dropped network, is restarted after ten seconds.

Only Linux with systemd is supported.

Licensed under the terms in [LICENSE](LICENSE).
