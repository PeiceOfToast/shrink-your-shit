# Changelog

## v0.2.1 (2026-12-16)

### Changed

- arm64 builds are dropped: Shrink Your Shit runs on 64-bit x86 (amd64) only. The installer refuses any other
  processor before it changes anything. The v0.2.0 arm64 build stays available on the v0.2.0 release.
- One-line install: `wget -nv -O- <URL> | sudo sh`, or `curl -fsSL <URL> | sudo sh`. The installer runs only once it
  has downloaded completely. A worker joins with `| sudo sh -s -- --join <server>`; `--worker` is the same option,
  and the Workers page shows the new line.

### Fixed

- Converted files get their original's permissions and group (and owner, when syp runs as root). v0.2.0 saved every
  converted video as `600` owned by `syp`, so a media server running as another user could not read it. Where the group
  can't be given, the job log names the group to add the `syp` user to. Files converted by v0.2.0 keep their mode
  until you change them; the release notes show `find` lines for one library.

## v0.2.0 (2026-12-15)

A rebuild: a new program and a new web page, written from scratch. It replaces v0.1.0 and v0.1.1 and doesn't upgrade
them; nothing from v0.1 is carried over. The installer refuses to run over v0.1: remove v0.1 first, as
[docs/install.md](docs/install.md#coming-from-v01) says.

### Install

- One install line for Debian 12, Debian 13 and Ubuntu 24.04, on amd64 and arm64, with `wget` or `curl`. Run it
  again to update; each update first copies the data folder to `/var/lib/syp.bak-<time>`.
- Every download is checked by SHA-256 before it is used. ffmpeg 8 comes as a pinned static build in
  `/opt/syp/ffmpeg`, with the libva libraries it needs.
- Graphics-card helpers are installed for the cards the machine has, from your enabled apt sources only.

### Libraries and shares

- Libraries in a folder on the server, picked with a folder browser, or on an SMB or NFS network share with a user
  name and password or as a guest. A small root helper does the mounting, only while it mounts.
- **Check** counts a folder's videos and their size before you add it.
- Libraries look for new and changed files hourly, daily or weekly, or on **Scan now**. A file must stop changing
  before it is queued.

### Workflows

- A workflow is three steps: **Video**, **Audio** and **Save the result**. Start from **Shrink videos**, change what
  you like, and **Publish**. The editor flags problems before you publish.
- Video: HEVC, H.264 or AV1; a quality slider from **Smallest file** to **Best quality**; graphics card or processor,
  and what to do if the card can't do a file. **Advanced** adds picture size, bitrate (variable or constant, with
  **Two passes**), speed, frame rate, colour depth, HDR (keep, convert to SDR, or leave HDR files alone) and Dolby
  Vision.
- Audio: keep or convert tracks (AAC, Opus and more), keep only chosen languages, make stereo from surround, even out
  loudness.
- Save: MKV, MP4, WebM or the same type; next to the original or replacing it; a suffix for the name; and what to do
  when the new file is bigger.

### Safety

- The original is decoded before converting. Every result must play, match the original's length, and pass a
  picture comparison (SSIM) before it is kept.
- A replaced original goes to the library's `.syp-trash` folder for the days set in **Settings**, **Trash**, and can
  be put back. A replace that a crash interrupted is settled when syp starts again.

### Graphics cards

- NVIDIA (NVENC), Intel (Quick Sync and VA-API) and AMD (VA-API). An encoder counts only after a real test encode on
  that machine.
- AV1 on a card uses each card's own quality scale. See [Graphics cards](docs/hardware.md) for what has been tested.

### Workers

- Add another Linux machine with one line from the **Workers** page, then **Allow** or **Deny** it under waiting to
  join.
- Each worker shows its encoders, and has its own settings: how many files it runs at once, the hours it may work,
  the encoder it prefers, and where your library folders are on that machine.
- Linux workers update themselves to the server's build, including workers with the other processor type.

### Jobs and the Dashboard

- The Dashboard shows what is converting now, files converted, space freed, your libraries, and what needs
  attention.
- The Jobs list has filters (state, library, workflow, worker, date) kept in the address, and columns you can hide.
- Each job has its steps, its log (copy it, or download it as a `.txt` file), a live progress line ("Pass 1 of 2" for two-pass jobs),
  **Retry**, convert again, and putting the original back.

### Settings

- Processing, trash days, network shares, appearance (light and dark), backup and restore of the set-up, a health
  check, and the system log.
- Notifications to a webhook or a chat channel, when the queue empties or as a daily or weekly digest.
- Connections that tell your media apps when a file was replaced, with path mapping.
- One password, an access token for scripts and sign-in links, and sign-out of other devices.

### Phones

- The pages work at phone width, with a bottom bar and job cards instead of the table.
