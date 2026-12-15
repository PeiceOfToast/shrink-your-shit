# Install, update and uninstall

This page covers the server: the machine that runs the web page and keeps the job list. To add other machines that
convert for it, see [Workers](workers.md). For graphics cards, see [Graphics cards](hardware.md).

## What you need

- Debian 12, Debian 13 or Ubuntu 24.04.
- An x86_64 (amd64) or ARM (arm64) processor.
- systemd running. A container works if it runs systemd.
- Root, or a user with `sudo`.
- `wget` or `curl`. A fresh Debian container may have neither: run `apt install wget` first.

The installer stops with a message, and changes nothing, on any other system.

## Install the server

Run this line as root:

```sh
if command -v wget >/dev/null 2>&1; then get_syp() { wget -nv -O- "$1"; }; elif command -v curl >/dev/null 2>&1; then get_syp() { curl -fsSL "$1"; }; else echo "install: needs wget or curl; install one with: apt install wget" >&2; false; fi && s=$(get_syp https://github.com/PeiceOfToast/shrink-your-shit/releases/latest/download/install.sh) && { [ -n "$s" ] || { echo "install: the download was empty; try again" >&2; false; }; } && sh -c "$s"
```

From a user with `sudo`, put `sudo` before the last `sh`, so the line ends in `&& sudo sh -c "$s"`. If you run it
without root, the installer prints the exact line to use instead.

The line downloads the installer into a variable first. If the download fails or is empty, nothing runs and the line
exits with an error.

The installer:

- downloads syp for your processor, and the build for the other processor type (so workers of that type can update
  from this server). Each file is checked against the release's `checksums.txt` before it is used;
- installs ffmpeg 8 (a pinned static build, checked by its sha256) in `/opt/syp/ffmpeg`. It never installs your
  distribution's ffmpeg;
- installs `curl` or `xz-utils` with apt only if the machine lacks them;
- looks for Intel, AMD and NVIDIA graphics cards and installs their helper packages, if your enabled apt sources
  offer them. It never edits apt sources and never installs an NVIDIA driver. See [Graphics cards](hardware.md);
- makes a system user `syp`, and adds it to the `render` and `video` groups when they exist;
- sets up three systemd units: `syp` (the server), and `syp-mount.socket` with `syp-mount.service` (a small helper
  that runs as root only while it mounts a network share);
- starts syp and waits up to 30 seconds for it to answer.

When it is done it prints the address to open, such as:

```text
syp is running. Open http://192.168.1.10:8484 to finish setting up.
```

If syp does not answer in time, the installer prints the last 30 lines of its log and exits with an error.

### Give syp access to your videos

syp runs as the user `syp`. That user must be able to read your video folders, and to write to them if a workflow
saves its results there (the default is next to the original). For example, add `syp` to a group that owns the
folders, or use folders outside your home folder. Network shares you add in the page are mounted for syp, so they
need no change here. See [Libraries and network shares](libraries-and-shares.md).

## First-run setup

![The Set up syp page with its password field](images/setup.png)

Open the address the installer printed. The first page is **Set up syp**. Enter a **Password** (8 characters or more)
and click **Finish**. You land on the Dashboard, signed in.

Do this as soon as the install finishes. Until a password is set, anyone who can reach port 8484 can set it.

There is one account and one password. To change it later, go to **Settings**, **Access**, **New password**. Changing
it signs out every other device.

**Settings**, in the menu, holds everything else: **General**, **Appearance**, **Processing**, **Trash**,
**Connections**, **Network shares**, **Notifications**, **Backup**, **Health check** and **Access**, with a link to the
**System log**.

![The Settings page](images/settings.png)

Next: [add a library](libraries-and-shares.md) and [give it a workflow](workflows.md).

## Update

Run the same install line again. The installer sees syp is already there and:

1. stops `syp` (and the mount helper, if it is running);
2. copies the whole data folder, `/var/lib/syp`, to `/var/lib/syp.bak-<time>`, where `<time>` is the UTC time, for
   example `/var/lib/syp.bak-20261215T093000Z`;
3. replaces the program and the units, and starts syp again.

Your settings, libraries, workflows and job history are kept.

The copy is a full copy of the data folder, including the database and the key that protects your saved share
passwords and access token. syp never deletes these copies. Each update adds one, so remove old ones yourself once
the new version works, for example `rm -r /var/lib/syp.bak-20261215T093000Z`.

syp also keeps a copy of its database before it upgrades the database's layout, as
`/var/lib/syp/syp.db.bak-v<number>`. It keeps the newest 3 of those on its own.

Run the install line again after you add a graphics card too: the installer then sets up that card's helpers.

The install line fetches the newest release. To install an older one, use the same line with
`releases/download/<version>/install.sh` in place of `releases/latest/download/install.sh`, for example
`releases/download/v0.2.0/install.sh`.

## Uninstall

There is no uninstall command for the server yet. To remove it by hand, as root:

1. Stop and disable the services:

   ```sh
   systemctl disable --now syp syp-mount.socket
   systemctl stop syp-mount.service
   ```

2. Make sure no network share is still mounted under `/var/lib/syp-shares`. This lists any that are:

   ```sh
   findmnt -rn -o TARGET | grep '^/var/lib/syp-shares/'
   ```

   Unmount each path it lists with `umount <path>`, and run it again until it prints nothing. Do not delete the folder
   while a share is mounted in it: that would delete files on the share.

3. Remove the units and the program:

   ```sh
   rm /etc/systemd/system/syp.service /etc/systemd/system/syp-mount.service /etc/systemd/system/syp-mount.socket
   systemctl daemon-reload
   rm /usr/local/bin/syp
   rm -r /usr/local/lib/syp /opt/syp
   ```

4. If you want your data gone too (settings, job history, backups, the key):

   ```sh
   rm -r /var/lib/syp /var/lib/syp-helper /var/lib/syp-shares
   userdel syp
   ```

   Also remove any `/var/lib/syp.bak-<time>` copies that updates left.

Converted files, and originals in a library's `.syp-trash` folder, stay in your libraries. Delete them yourself if you
want them gone.

To remove a worker, see [Workers](workers.md).

## Ports

| Port | What | Who connects |
|---|---|---|
| 8484/tcp | The web page, its API, and the workers' connection | Browsers and workers |

syp listens on all addresses (`0.0.0.0:8484`). Its log says `syp serving on [::]:8484`: that is the same thing,
written the way Go names "every address". It serves plain HTTP; it has no HTTPS of its own. Workers connect to
the server; they open no port of their own.

The installer always sets port 8484. It has no option to change it.

## Where things live

| Path | What |
|---|---|
| `/usr/local/bin/syp` | The program |
| `/usr/local/lib/syp` | The other processor type's build, for workers to update from |
| `/opt/syp/ffmpeg` | ffmpeg 8, ffprobe and the libva libraries they use |
| `/var/lib/syp` | The data folder, owned by `syp` (see below) |
| `/var/lib/syp.bak-<time>` | A copy of the data folder made by each update |
| `/var/lib/syp-shares` | Where network shares are mounted |
| `/var/lib/syp-helper` | The mount helper's own records (root only) |
| `/etc/systemd/system/syp.service` | The server's unit |
| `/etc/systemd/system/syp-mount.socket`, `syp-mount.service` | The mount helper's units |
| `.syp-trash` in each library | Originals that a replace moved aside, kept for the days set in **Settings › Processing** (**Keep originals (days)**) |

Inside `/var/lib/syp`:

| Path | What |
|---|---|
| `syp.db` | The database: settings, libraries, workflows, jobs, workers |
| `secret.key` | The key that seals saved secrets (the access token, share passwords, notification addresses). Mode 600 |
| `logs/system.log` | The system log. It rotates at 10 MB and keeps 5 old files |
| `jobs/` | One numbered folder per job (owner `syp`, mode 700), with the job's log for each attempt |
| `backups/` | Backups made on **Settings**, **Backup**. The folder appears with the first backup |
| `tmp/` | Work in progress. Leftovers from a stopped run are removed when syp starts |

## Logs

```sh
journalctl -u syp -f                # the server
journalctl -u syp-mount.service     # the network-share mount helper
journalctl -u syp-mount.socket      # the helper's socket
journalctl -u syp-worker -f         # on a worker machine
```

The page has its own system log too: **Settings**, then **System log**. A job's own log is on
its page; see [Jobs and the Dashboard](jobs-and-dashboard.md).

## What isn't supported

- Other Linux distributions, other versions, or machines without systemd. The installer refuses them.
- Windows and macOS as a server. There is no installer for them.
- Windows and macOS workers have no installer or download, and they do not update themselves. See
  [Workers](workers.md).
- HTTPS. syp serves plain HTTP. Keep it on your own network; do not forward port 8484 to the internet.
- More than one account.
- Picking a version to install. The line installs the newest build.
- A different port from the installer.
- Installing a server and a worker on the same machine. The installer refuses `--worker` on a server.
