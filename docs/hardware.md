# Graphics cards

syp can convert on a graphics card instead of the processor. It is usually much faster. It uses three kinds of
encoder, all through ffmpeg:

| Card | Encoder family | Shown on the page as |
|---|---|---|
| NVIDIA | NVENC | **NVIDIA NVENC** |
| Intel | Quick Sync, or VA-API | **Intel Quick Sync**, **Intel VA-API** |
| AMD | VA-API | **AMD VA-API** |

The processor is always there as well, shown as **CPU (x265)**. A machine with no usable card converts on the
processor.

This works the same on the server and on each worker. Each machine finds its own cards. See [workers.md](workers.md)
for adding workers, and [install.md](install.md) for the install line.

## How syp decides a card works

A card counts only when a real test encode on it works. When syp starts, and when you press **Test the encoders**, it
encodes a short test clip with each encoder it might use. An encoder is listed as working only when the result really
was written by that encoder. Nothing is assumed from the card's name or driver.

A card that can't write a format is skipped for that format. If a card fails a real job three times in a row, syp
stops using that card's family on that machine for an hour. In a workflow, **If the graphics card can't do it**
chooses what happens to a file then: **Use the processor** (the default) or **Stop and tell me**.

## What the installer does for each card

The installer finds cards from the machine's device nodes: `/dev/nvidia0` for NVIDIA, and `/dev/dri/renderD*` for
Intel and AMD. It then installs only the helper packages your enabled apt sources already offer, for the cards it
found. It never edits apt sources and never installs an NVIDIA driver. If a package can't install, it says so and
syp uses the processor for that card.

On every machine it also puts libva 2.22 beside its own ffmpeg, in `/opt/syp/ffmpeg/lib`. The pinned ffmpeg 8 needs
it, and Ubuntu 24.04's own libva is too old. Only ffmpeg uses this copy; the rest of the system is not changed.

### NVIDIA (NVENC)

- The NVIDIA driver must already be installed and loaded. In a container, install the same driver version as the
  host, without its kernel module.
- The installer installs nothing for NVIDIA. It prints "NVIDIA card found; driver … is loaded, and syp will use the
  card's encoder through it."
- On a machine of its own (not a container) with an NVIDIA card but no driver loaded, it says so and uses the
  processor. Install a driver from your distribution, then run the install line again.

### Intel (Quick Sync and VA-API)

The installer offers:

- the Intel media driver: `intel-media-va-driver`, or `intel-media-va-driver-non-free` where the sources have it
  (Ubuntu's multiverse, enabled by default). If the non-free one fails, it tries the free one;
- `libmfx1` (the Quick Sync runtime for older chips), where offered;
- on Debian 12 and 13, `libvpl2` and `libmfx-gen1.2` (the Quick Sync runtime for newer chips);
- `mesa-va-drivers` and `vainfo`.

What Quick Sync needs, by release:

- **Debian 13**: `intel-media-va-driver`, and `libvpl2` with `libmfx-gen1.2` for Tiger Lake (11th gen) and newer.
  Older chips have no Quick Sync on Debian 13; syp uses them through VA-API. The installer says so.
- **Debian 12**: `intel-media-va-driver`, and `libvpl2` with `libmfx1` below 11th gen, or `libmfx-gen1.2` from 11th
  gen on.
- **Ubuntu 24.04**: `intel-media-va-driver-non-free`, and `libvpl2` with `libmfx1` below 11th gen, or
  `libmfx-gen1.2` from 11th gen on (universe). The installer does not offer `libvpl2` here: install it yourself.

When Quick Sync fails but VA-API works on the same chip, the worker's page names the packages to install and says
"This card still converts through VA-API."

### AMD (VA-API)

- The installer offers `mesa-va-drivers` and `vainfo`. It does not install the Intel driver on an AMD-only machine.
- Check the card with `vainfo --display drm --device /dev/dri/renderD128`.

## Check that a card is seen

**On the page.** Open **Workers**. The **Encoders** column lists, for each machine, the families that passed their test and
how many files each takes at once, such as "NVENC 1 · CPU 1". It says **Off** when no family takes files. Click a worker (the server's own is **This computer**) to see each family with:

- **Works**, **Failing** or **Not tested**;
- the device it uses, such as `/dev/nvidia0`;
- the formats it can write, such as "HEVC ✓ · H.264 ✓ · AV1 ✗";
- when it fails, the reason, such as a package to install.

Press **Test the encoders** after you change drivers or packages. A family that is **Not tested** gets no files until
a test passes.

![A worker's page with its encoders](images/worker-detail.png)

**In the server's journal.** After each test of its own cards, the server writes one line from `hw`:

```sh
journalctl -u syp | grep ' hw '
```

```
… INFO  hw       available: hevc_nvenc, h264_nvenc; av1_nvenc not available: this card has no AV1 encoder; …
```

The line lists each encoder that works, then each one that doesn't, with why. When a worker runs **Test the
encoders**, the server's journal gets one line per encoder, such as `hevc_nvenc: passed its test`.

**When a job runs.** A job's log names the encoder, for example "Encoding on NVIDIA (hevc_nvenc)".

If a card is missing, see [troubleshooting.md](troubleshooting.md).

## Two passes on each card

A workflow's video step can set a bitrate instead of the quality slider (under **Advanced**). With **Variable
bitrate**, the **Two passes** box appears. Its hint says: "Slower, but the size stays closer to the average. An Intel
or AMD card makes one pass."

What each encoder does with it:

| Encoder | Two passes |
|---|---|
| Processor | Two runs over the file. The job shows "Pass 1 of 2", then "Pass 2 of 2". |
| NVIDIA NVENC | Two passes inside one run, so the job shows no pass count. |
| Intel Quick Sync, Intel or AMD VA-API | One pass. These encoders have no second pass. The job's log says the file was encoded in one pass. |

## Cards we have tested

These are test results on real machines. Each was run inside a fresh Proxmox container with the card passed
through. It encoded a 1080p H.264 test clip to 8-bit HEVC with ffmpeg. The output had to read back as HEVC written
by that card's encoder, decode with no errors and give back its pictures.

**A blank cell means that combination hasn't been tested yet. It does not mean it fails.**

| Card | Method | Ubuntu 24.04 | Debian 13 | H.264 | HEVC | HEVC 10-bit | AV1 |
|---|---|---|---|---|---|---|---|
| AMD Radeon Vega (Ryzen 9 5900HX built-in, "Renoir/Cezanne") | VA-API (Mesa radeonsi) | | works | | yes | | |
| Intel UHD 630 (Core i9-9900, 9th gen) | Quick Sync | works | not available | | yes | | |
| Intel UHD 630 (Core i9-9900, 9th gen) | VA-API | | works | | yes | | |
| NVIDIA RTX 2070 SUPER (Turing) | NVENC | | works | | yes | | |

None of these cards has a hardware AV1 encoder. Renoir/Cezanne, Turing and 9th-gen Intel all predate AV1, so an AV1
job runs on the processor.

*Last tested 2026-11-28.*

On 2026-12-14 the NVIDIA RTX 2070 SUPER was checked again, with syp installed by the published install line on
Debian 13. A real job on the card shrank an H.264 file to HEVC; the output file's encoder tag was `hevc_nvenc`. On an
Ubuntu 24.04 worker with the same card, **Test the encoders** showed NVENC working for HEVC and H.264, but no job ran
on that worker, so that cell stays blank.

## Containers on Proxmox

Pass the card's render node (`/dev/dri/renderD128`) into the container, plus the `/dev/nvidia*` nodes for NVIDIA. An
unprivileged container works when the device is passed with `mode=0666`.

Inside a container, the installer finds cards only from the device nodes it was given. Run the install line again
after you pass a new card in.

The server runs as the `syp` user, which the installer adds to the `render` and `video` groups. A worker runs as
root.
