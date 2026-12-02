# Graphics cards we have tested

Test results for hardware encoding on real machines. Each was run inside a fresh Proxmox container with the GPU
passed through, encoding a 1080p H.264 test clip to 8-bit HEVC with ffmpeg; the output had to read back as HEVC
written by that card's encoder, decode with no errors and give back its pictures. A blank cell means that
combination hasn't been tested yet; nothing here says a blank one fails.

| GPU | Method | Ubuntu 24.04 | Debian 13 | H.264 | HEVC | HEVC 10-bit | AV1 |
|---|---|---|---|---|---|---|---|
| AMD Radeon Vega (Ryzen 9 5900HX iGPU, "Renoir/Cezanne") | VAAPI (Mesa radeonsi) | | works | | yes | | |
| Intel UHD 630 (Core i9-9900, gen9) | QSV | works | not available | | yes | | |
| Intel UHD 630 (Core i9-9900, gen9) | VAAPI | | works | | yes | | |
| NVIDIA RTX 2070 SUPER (Turing) | NVENC | | works | | yes | | |

None of these cards has a hardware AV1 encoder — Renoir/Cezanne and Turing both predate AV1, and so does gen9 —
so an AV1 job runs on the processor. A card that can't encode a format is skipped the same way.

## What each needs inside the machine

- **AMD (VAAPI):** `ffmpeg`, `vainfo`, `mesa-va-drivers`. Tested on Debian 13 with Mesa 25.0. Check with
  `vainfo --display drm --device /dev/dri/renderD128`.
- **Intel QSV:** the packages the advice names, per release:
  - Debian 13 (main section): `intel-media-va-driver`, and `libvpl2` with `libmfx-gen1.2` for Tiger Lake (11th gen)
    and newer. Older chips like gen9 have no Quick Sync there; use VAAPI.
  - Debian 12 (main section): `intel-media-va-driver`, and `libvpl2` with `libmfx1` below gen 11 or `libmfx-gen1.2`
    from gen 11 on.
  - Ubuntu 24.04: `intel-media-va-driver-non-free` (multiverse, enabled by default), and `libvpl2` with `libmfx1`
    below gen 11 or `libmfx-gen1.2` from gen 11 on (universe).
  The installer offers the driver and `libmfx1` on every release, and the oneVPL runtime on Debian 12 and 13. On
  Ubuntu, install `libvpl2` yourself. The installer never edits the apt sources itself.
- **NVIDIA (NVENC):** the NVIDIA driver must already be installed on the machine (in a container, the same
  version as the host, without its kernel module). The app never installs it.

## Containers on Proxmox

Pass the GPU's render node (`/dev/dri/renderD128`) into the container, plus the `/dev/nvidia*` nodes for NVIDIA.
An unprivileged container works when the device is passed with `mode=0666`.

*Last tested 2026-11-28.*
