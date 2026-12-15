# Shrink Your Shit

A self-hosted Linux server with a web page that makes your video library smaller with ffmpeg, on the processor, on a
graphics card, or on other machines you add as workers.

![The Dashboard: running jobs, space saved and recent results](docs/images/dashboard.png)

There is a dark theme too: [dashboard-dark.png](docs/images/dashboard-dark.png).

## What it does

- Converts videos to HEVC, H.264 or AV1, with a quality slider and an **Advanced** section for picture size,
  bitrate, **Two passes**, HDR and more.
- Uses a graphics card when there is one: NVIDIA (NVENC), Intel (Quick Sync, VA-API) and AMD (VA-API). Falls back to
  the processor when the card can't do a file, unless you tell it to stop.
- Checks every result before it is kept: it must play, be as long as the original, and look like it (a picture
  comparison). A result that fails is thrown away and the original stays. So
  is one that isn't smaller, unless you chose **Replace anyway**.
- Keeps the original safe: by default the new file goes next to it. If you choose **Replace the original**, the
  original goes to a trash folder for a number of days, and you can put it back.
- Watches folders on the server or on a network share (SMB or NFS) and queues new and changed files.
- Spreads the work over other Linux machines: run one line on each, then **Allow** it on the **Workers** page.
- Shows every job with its log, filters and history, on a desktop or a phone.

## Quick start

On a Debian 12, Debian 13 or Ubuntu 24.04 machine, run this as root (or put `sudo` before the last `sh`):

<!-- release-url: switch to the stable release download -->
```sh
if command -v wget >/dev/null 2>&1; then get_syp() { wget -nv -O- "$1"; }; elif command -v curl >/dev/null 2>&1; then get_syp() { curl -fsSL "$1"; }; else echo "install: needs wget or curl; install one with: apt install wget" >&2; false; fi && s=$(get_syp https://github.com/PeiceOfToast/shrink-your-shit/releases/download/rebuild/install.sh) && { [ -n "$s" ] || { echo "install: the download was empty; try again" >&2; false; }; } && sh -c "$s"
```

Then:

1. Open the address the install prints, for example `http://192.168.1.10:8484`. Do this straight away: until a
   password is set, anyone who can reach the page can set it.
2. On **Set up syp**, choose a **Password** (8 characters or more) and click **Finish**.
3. On the Dashboard, click **Add library**. Pick **On this server** and a **Folder**, or **Network share** and its
   address, then click **Add library**.
4. Go to **Workflows**, click **New workflow**, pick **Shrink videos** and click **Start**. Look it over and click
   **Publish**. It makes a smaller HEVC copy next to each original, with `-shrunk` added to the name.
5. Open the library on **Libraries**, pick the workflow under **Workflow**, and click **Save**. Jobs start.

syp runs as the user `syp`, so that user must be able to read your video folders, and write to them to save results.

## Guides

- [Install, update and uninstall](docs/install.md)
- [Libraries and network shares](docs/libraries-and-shares.md)
- [Workflows](docs/workflows.md)
- [Jobs and the Dashboard](docs/jobs-and-dashboard.md)
- [Workers: converting on other machines](docs/workers.md)
- [Graphics cards](docs/hardware.md)
- [Troubleshooting](docs/troubleshooting.md)
- [Reporting bugs](docs/reporting-bugs.md)
- [Contributing](CONTRIBUTING.md) and [reporting a security problem](SECURITY.md)
- [What's new](CHANGELOG.md)

## Found a bug?

See [Reporting bugs](docs/reporting-bugs.md), then [open an issue](https://github.com/PeiceOfToast/shrink-your-shit/issues/new/choose).
Security problems never go in a public issue: [report them privately](https://github.com/PeiceOfToast/shrink-your-shit/security/advisories/new) on the **Security** tab. See
[SECURITY.md](SECURITY.md).

## Requirements

- Debian 12, Debian 13 or Ubuntu 24.04, on x86_64 (amd64) or ARM (arm64), with systemd.
- Root, or a user with `sudo`, and `wget` or `curl`.
- A web browser on the same network. syp serves plain HTTP on port 8484 and has no HTTPS of its own, so keep it off
  the open internet.
- A graphics card is optional. The install sets up ffmpeg 8 and the card's helper packages; it never installs an
  NVIDIA driver.

## License

GNU Affero General Public License, version 3 or later (AGPL-3.0-or-later). See [LICENSE](LICENSE).
