#!/bin/sh
# shrink-your-shit installer for Debian 12, Debian 13 and Ubuntu 24.04 on 64-bit x86 (amd64) only, with systemd.
#
#   wget -nv -O- https://github.com/PeiceOfToast/shrink-your-shit/releases/download/dev-build/install.sh | sudo sh
#   (already root, for example in a fresh Debian container with no sudo: drop sudo; or use curl -fsSL in place of wget -nv -O-)
#
# A worker, not a server: add --join <host:port> (and optionally --work <folder>); --worker is the same option. The
# machine gets the program and ffmpeg, then asks that server to join as a worker; no server is set up here:
#   wget -nv -O- <the same URL> | sudo sh -s -- --join 192.168.1.10:8484
# The whole script is the function main, called on its last line with the marker --end-of-installer after the person's
# arguments: a download cut off anywhere defines at most part of main and runs nothing, and a cut inside the last line
# reaches main without the marker, which refuses.
#
# SYP_BASE_URL (optional) overrides the default address; it must hold checksums.txt and syp-linux-amd64 (amd64 only). Each download is checked against
# checksums.txt before it is put in place. ffmpeg 8 is the pinned BtbN static build below; the distro ffmpeg is
# never installed. This script never edits apt sources and never installs an NVIDIA driver. A re-run updates
# the program and keeps /var/lib/syp, after a backup copy.
main() {
# main's body is not indented, so the unit files' here-documents below keep their bytes.
set -eu

# ffmpeg 8: BtbN's static build n8.0.1 (the same build as the CI pin in .github/workflows/ci.yml); the hash is the CI
# pin. BtbN prunes old autobuild releases, so this URL may go away around 2027-11-30; if it does, pin a newer build
# here and in CI together.
FFMPEG_AMD64_URL="https://github.com/BtbN/FFmpeg-Builds/releases/download/autobuild-2025-11-30-12-53/ffmpeg-n8.0.1-17-g27a297f186-linux64-gpl-8.0.tar.xz"
FFMPEG_AMD64_SHA256="cab6b5dd9cede8a8db8891e28f2fec2ddfd6401785328d139cbcfd23af9f691e"

# libva 2.22, shipped beside ffmpeg (S3-1c). The pinned static ffmpeg 8 needs libva 2.22 at run time; Ubuntu 24.04
# ships 2.20, which aborts every VAAPI and QSV encoder. These are Debian trixie's libva2 and libva-drm2 2.22.0-3
# packages, from snapshot.debian.org by content hash (the live pool can move; the bytes cannot). The .deb is checked;
# its libraries are extracted, not installed.
LIBVA2_AMD64_URL="https://snapshot.debian.org/file/c5b976a61cf1857d1fde4c8efbf67e9fd7e2aed4"
LIBVA2_AMD64_SHA256="b76bdd330de47a826698aaed10f53435b703e9a7d4415dd68269c97709f46a9b"
LIBVADRM_AMD64_URL="https://snapshot.debian.org/file/2a6e89bd7812649824f83a53385a3dbeb0ff54f1"
LIBVADRM_AMD64_SHA256="5dce5007ddc0ce87a61db4d71476ce1a5a135737b5185ce2e8b7067342fcafc6"

MAX_BYTES=536870912 # 512 MiB: no download may be larger
FFMPEG_DIR=/opt/syp/ffmpeg
DATA_DIR=/var/lib/syp
BIN=/usr/local/bin/syp
UNIT=/etc/systemd/system/syp.service
# The worker unit `syp worker install` writes (cmd/syp/worker_service.go).
WORKER_UNIT=/etc/systemd/system/syp-worker.service
# The root mount helper (S3-7): socket-activated, so it runs only while a share is being mounted.
MOUNT_SOCKET=/run/syp/mount.sock
MOUNT_SERVICE=/etc/systemd/system/syp-mount.service
MOUNT_SOCKET_UNIT=/etc/systemd/system/syp-mount.socket
HELPER_DIR=/var/lib/syp-helper
# Outside $DATA_DIR on purpose: the app's user owns that folder and could swap anything inside it.
SHARES_DIR=/var/lib/syp-shares
PORT=8484

say() { printf '%s\n' "$*"; }
die() { printf 'install: %s\n' "$*" >&2; exit 1; }

# The marker comes first: main runs only when the last line arrived whole. It is then taken off the arguments.
end_marker=""
for end_marker do :; done
[ "$end_marker" = --end-of-installer ] || die "the installer download was cut off; nothing was changed. Run the line again."
end_i=0
end_n=$#
for end_arg do
  end_i=$((end_i + 1))
  if [ "$end_i" -eq 1 ]; then set --; fi
  if [ "$end_i" -lt "$end_n" ]; then set -- "$@" "$end_arg"; fi
done

# The processor comes next, before the options, the root check or anything that writes: Shrink Your Shit runs on
# 64-bit x86 (amd64) only, and any other machine is refused with nothing changed. --join goes through here too.
case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  *) die "Shrink Your Shit needs a 64-bit x86 (amd64) system" ;;
esac

# Options. --join <host:port> (or --worker, the same option) makes this machine a worker of that server; --work
# <folder> is where the worker keeps its files. Each may be given once. An empty or malformed value is refused here, before anything else runs, so a
# script that passes an unset variable can never fall through to the server install.
WORKER_MODE=no
WORKER_JOIN=""
WORK_MODE=no
WORKER_FOLDER=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --join|--worker)
      [ "$#" -ge 2 ] || die "--join needs the server's address, for example --join 192.168.1.10:8484"
      [ "$WORKER_MODE" = no ] || die "--join was given twice; give the server's address once"
      WORKER_MODE=yes; WORKER_JOIN="$2"; shift 2 ;;
    --work)
      [ "$#" -ge 2 ] || die "--work needs a folder"
      [ "$WORK_MODE" = no ] || die "--work was given twice; give the folder once"
      WORK_MODE=yes; WORKER_FOLDER="$2"; shift 2 ;;
    *) die "unknown option: $1" ;;
  esac
done
if [ "$WORKER_MODE" = yes ]; then
  # The same rule as remote.plainJoinAddress: a host that starts with a letter or digit, then letters, digits, dot, dash
  # and underscore; a port of digits only.
  join_host="${WORKER_JOIN%%:*}"; join_port="${WORKER_JOIN#*:}"
  case "$WORKER_JOIN" in *:*) ;; *) join_port="" ;; esac
  case "$join_host" in ""|[!A-Za-z0-9]*|*[!A-Za-z0-9._-]*) join_port="" ;; esac
  case "$join_port" in ""|*[!0-9]*) die "--join wants host:port, for example 192.168.1.10:8484; got '$WORKER_JOIN'" ;; esac
fi
if [ "$WORK_MODE" = yes ]; then
  [ "$WORKER_MODE" = yes ] || die "--work goes with --join"
  case "$WORKER_FOLDER" in
    /*) ;;
    *) die "--work needs an absolute folder, such as /var/lib/syp-worker" ;;
  esac
fi

# Where the binaries come from: the rolling dev-build pre-release (built from the dev branch), or in a release's own
# install.sh that release (release.yml rewrites the line below). SYP_BASE_URL overrides it (a test folder, a mirror).
BASE="${SYP_BASE_URL:-https://github.com/PeiceOfToast/shrink-your-shit/releases/download/dev-build}"
BASE="${BASE%/}"

# shell_word: a value as a person can paste it into a shell: left bare when it is plain, quoted otherwise.
shell_word() {
  case "$1" in
    ""|*[!A-Za-z0-9._:/=@%+,-]*) printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")" ;;
    *) printf '%s' "$1" ;;
  esac
}

# need_root: the installer writes to system folders. The hint repeats the line the person ran, in the same form as the
# header, with sudo: the same URL, the same arguments, and SYP_BASE_URL only when it was set. A hint without --join
# would install a server here.
if [ "$(id -u)" -ne 0 ]; then
  hint="wget -nv -O- $(shell_word "$BASE/install.sh") | sudo"
  if [ -n "${SYP_BASE_URL:-}" ]; then
    hint="$hint SYP_BASE_URL=$(shell_word "$SYP_BASE_URL")"
  fi
  hint="$hint sh"
  if [ "$WORKER_MODE" = yes ]; then
    hint="$hint -s -- --join $(shell_word "$WORKER_JOIN")"
    if [ "$WORK_MODE" = yes ]; then
      hint="$hint --work $(shell_word "$WORKER_FOLDER")"
    fi
  fi
  die "run this with sudo, for example: $hint"
fi

# Which system is this?
[ -r /etc/os-release ] || die "this system has no /etc/os-release; supported: Debian 12, Debian 13, Ubuntu 24.04"
# shellcheck disable=SC1091
. /etc/os-release
case "${ID:-}:${VERSION_ID:-}" in
  debian:12|debian:13|ubuntu:24.04) ;;
  *) die "unsupported system: ${PRETTY_NAME:-${ID:-unknown} ${VERSION_ID:-}}. Supported: Debian 12, Debian 13, Ubuntu 24.04." ;;
esac

[ -d /run/systemd/system ] || die "systemd is not running here. This installer needs systemd."

# Shrink Your Shit v0.1 (November 2026) was a different program. It also uses port 8484 and mounts network shares
# under /var/lib/syp/shares, so installing over it would clash on the port and could re-own or copy the person's
# media. Refuse before anything changes; docs/install.md says how to remove v0.1 first.
if [ -f /etc/systemd/system/shrink-your-shit.service ] || [ -e /usr/local/bin/shrink-your-shit ]; then
  die "this machine has Shrink Your Shit v0.1 (shrink-your-shit.service). This is a new program that does not upgrade it, and both use port 8484. Remove v0.1 first: https://github.com/PeiceOfToast/shrink-your-shit/blob/main/docs/install.md#coming-from-v01. Nothing was changed."
fi
# A machine that is a server stays one: --join must not turn it into a worker. Checked before anything changes.
if [ "$WORKER_MODE" = yes ] && [ -f "$UNIT" ]; then
  die "this machine is already a syp server, so it cannot also be a worker; nothing was changed."
fi

FF_URL="$FFMPEG_AMD64_URL"; FF_SHA="$FFMPEG_AMD64_SHA256"

UPDATE=no
if [ -x "$BIN" ] || [ -f "$UNIT" ]; then
  UPDATE=yes
fi
# A first install finds nothing of ours in the data folder, so a mount inside it is someone else's (v0.1 mounted
# shares in /var/lib/syp/shares). Refuse rather than take it over. An update goes on: this program mounts its shares
# in $SHARES_DIR, and the owner change and the backup below never cross into another file system.
if [ "$UPDATE" = no ] && [ "$WORKER_MODE" = no ] && [ -r /proc/self/mounts ] &&
  awk -v d="$DATA_DIR/" 'index($2, d) == 1 { found = 1 } END { exit !found }' /proc/self/mounts; then
  die "something is mounted inside $DATA_DIR (see: grep ' $DATA_DIR/' /proc/self/mounts). Unmount it first: the install would take that folder over. Nothing was changed."
fi
# A first server install needs the port free; something else on it (v0.1 under Docker, say) would leave syp failing.
if [ "$UPDATE" = no ] && [ "$WORKER_MODE" = no ] && command -v ss >/dev/null 2>&1 &&
  [ -n "$(ss -Hltn "sport = :$PORT" 2>/dev/null)" ]; then
  die "port $PORT is already in use here (see: ss -ltnp 'sport = :$PORT'). Stop what uses it first; if that is Shrink Your Shit v0.1 in Docker, see https://github.com/PeiceOfToast/shrink-your-shit/blob/main/docs/install.md#coming-from-v01. Nothing was changed."
fi

say "shrink-your-shit installer: $PRETTY_NAME, $ARCH"
if [ "$WORKER_MODE" = yes ]; then
  say "This machine becomes a worker of $WORKER_JOIN: the program and ffmpeg are installed here, and no server is set up."
elif [ "$UPDATE" = yes ]; then
  say "This is an update: the services stop, $DATA_DIR is copied to $DATA_DIR.bak-<time>, then the program and units are replaced. Data is kept."
else
  say "This is a first install: a user 'syp', $DATA_DIR, $BIN, the units, the root mount helper's folders, and ffmpeg 8 in $FFMPEG_DIR."
fi
say "Downloads come from $BASE. Each one is checked against checksums.txt before it is used."

# A tool the script needs may be missing on a minimal install. Install only those, never change sources.
need_pkgs=""
for cmd in curl xz tar sha256sum; do
  command -v "$cmd" >/dev/null 2>&1 || case "$cmd" in
    curl) need_pkgs="$need_pkgs curl" ;;
    xz) need_pkgs="$need_pkgs xz-utils" ;;
    *) ;;
  esac
done
if [ -n "$need_pkgs" ]; then
  say "Installing:$need_pkgs"
  command -v apt-get >/dev/null 2>&1 || die "this system needs$need_pkgs and has no apt-get to install it; install it by hand, then run again"
  apt-get update -qq || die "apt-get update failed; nothing was installed"
  # shellcheck disable=SC2086
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq $need_pkgs ca-certificates || die "could not install$need_pkgs with apt-get; nothing was installed"
fi

WORK="$(mktemp -d /tmp/syp-install.XXXXXX)"
trap 'rm -rf "$WORK"' EXIT

# fetch URL OUT: download with a size cap, to a temp file that is only renamed after the checks pass.
fetch() {
  curl -fsSL --max-filesize "$MAX_BYTES" -o "$2" "$1" || die "download failed: $1"
}

# verify FILE SHA256 NAME: stops the install with the checksum message when the hash differs.
verify() {
  got="$(sha256sum "$1" | cut -d' ' -f1)"
  if [ "$got" != "$2" ]; then
    rm -f "$1"
    die "checksum does not match for $3; nothing was installed. Expected $2, got $got."
  fi
}

say "Fetching checksums.txt"
fetch "$BASE/checksums.txt" "$WORK/checksums.txt"
expect="$(awk -v n="syp-linux-$ARCH" '$2 == n { print $1 }' "$WORK/checksums.txt")"
[ -n "$expect" ] || die "checksums.txt has no entry for syp-linux-$ARCH"

say "Fetching syp-linux-$ARCH"
fetch "$BASE/syp-linux-$ARCH" "$WORK/syp"
verify "$WORK/syp" "$expect" "syp-linux-$ARCH"

# ffmpeg: left alone when the installed copy was made from the pinned archive.
MARK="$FFMPEG_DIR/.archive-sha256"
if [ -x "$FFMPEG_DIR/ffmpeg" ] && [ -x "$FFMPEG_DIR/ffprobe" ] && [ -f "$MARK" ] && [ "$(cat "$MARK")" = "$FF_SHA" ]; then
  say "ffmpeg 8 is already at the pinned build; leaving it alone."
else
  say "Fetching ffmpeg 8 (pinned build)"
  fetch "$FF_URL" "$WORK/ffmpeg.tar.xz"
  verify "$WORK/ffmpeg.tar.xz" "$FF_SHA" "the ffmpeg archive"
  mkdir "$WORK/ff"
  tar -xJf "$WORK/ffmpeg.tar.xz" -C "$WORK/ff"
  ffdir="$(find "$WORK/ff" -maxdepth 2 -type d -name bin | head -n 1)"
  if [ -z "$ffdir" ] || [ ! -x "$ffdir/ffmpeg" ] || [ ! -x "$ffdir/ffprobe" ]; then
    die "the ffmpeg archive has no ffmpeg and ffprobe"
  fi
  install -d -m 0755 "$FFMPEG_DIR"
  install -m 0755 "$ffdir/ffmpeg" "$FFMPEG_DIR/ffmpeg.new"
  install -m 0755 "$ffdir/ffprobe" "$FFMPEG_DIR/ffprobe.new"
  mv -f "$FFMPEG_DIR/ffmpeg.new" "$FFMPEG_DIR/ffmpeg"
  mv -f "$FFMPEG_DIR/ffprobe.new" "$FFMPEG_DIR/ffprobe"
  printf '%s\n' "$FF_SHA" > "$MARK"
fi

# libva 2.22 beside ffmpeg. Media starts ffmpeg and ffprobe with this folder on LD_LIBRARY_PATH, never the service.
# The copies keep their symlinks, and the copyright notice goes with them. A re-run leaves them alone when the pins match.
L2_URL="$LIBVA2_AMD64_URL"; L2_SHA="$LIBVA2_AMD64_SHA256"
LD_URL="$LIBVADRM_AMD64_URL"; LD_SHA="$LIBVADRM_AMD64_SHA256"
LIBDIR="$FFMPEG_DIR/lib"
LIBMARK="$LIBDIR/.libva-sha256"
LIBSET="$L2_SHA $LD_SHA"
if [ -f "$LIBMARK" ] && [ "$(cat "$LIBMARK")" = "$LIBSET" ] && [ -e "$LIBDIR/libva.so.2" ] && [ -e "$LIBDIR/libva-drm.so.2" ]; then
  say "libva 2.22 is already at the pinned build; leaving it alone."
else
  say "Fetching libva 2.22 (pinned Debian packages)"
  fetch "$L2_URL" "$WORK/libva2.deb"
  verify "$WORK/libva2.deb" "$L2_SHA" "libva2 2.22"
  fetch "$LD_URL" "$WORK/libva-drm2.deb"
  verify "$WORK/libva-drm2.deb" "$LD_SHA" "libva-drm2 2.22"
  mkdir "$WORK/libva"
  dpkg-deb -x "$WORK/libva2.deb" "$WORK/libva"
  dpkg-deb -x "$WORK/libva-drm2.deb" "$WORK/libva"
  install -d -m 0755 "$LIBDIR"
  find "$WORK/libva/usr/lib" -name 'libva*.so*' -exec cp -P {} "$LIBDIR/" \;
  if [ ! -e "$LIBDIR/libva.so.2" ] || [ ! -e "$LIBDIR/libva-drm.so.2" ]; then
    die "the libva packages have no libva.so.2 and libva-drm.so.2"
  fi
  if [ -f "$WORK/libva/usr/share/doc/libva2/copyright" ]; then
    cp "$WORK/libva/usr/share/doc/libva2/copyright" "$LIBDIR/LICENSE-libva"
  fi
  printf '%s\n' "$LIBSET" > "$LIBMARK"
fi

# What cards this machine has, from the device nodes it was given: inside a container /sys shows the host's PCI
# devices, so /sys is only read to name the driver behind a render node. NVIDIA's driver makes /dev/nvidia*, and
# /dev/dri/renderD* is Intel or AMD by its DRM driver (i915/xe, amdgpu/radeon) or, when that is unreadable, its
# vendor id. The probe decides later what actually works; these notes only say what is here and what a person can
# do about it.
gpu_vendors=""
add_gpu() { case " $gpu_vendors " in *" $1 "*) ;; *) gpu_vendors="$gpu_vendors $1" ;; esac; }
for n in /dev/nvidia0 /dev/nvidiactl; do
  [ -e "$n" ] && add_gpu nvidia
done
for r in /dev/dri/renderD*; do
  [ -e "$r" ] || continue
  node="$(basename "$r")"
  drv="$(sed -n 's/^DRIVER=//p' "/sys/class/drm/$node/device/uevent" 2>/dev/null)"
  vendor="$(cat "/sys/class/drm/$node/device/vendor" 2>/dev/null)"
  case "$drv:$vendor" in
    i915:*|xe:*|*:0x8086) add_gpu intel ;;
    amdgpu:*|radeon:*|*:0x1002) add_gpu amd ;;
  esac
done
# An NVIDIA card is only usable once its driver is installed, and this script never installs one. The PCI bus is
# how a card with no driver is still found, so the person is told there is one to give a driver to.
pci_nvidia=no
for d in /sys/bus/pci/devices/*; do
  case "$(cat "$d/class" 2>/dev/null)" in 0x030*) ;; *) continue ;; esac
  [ "$(cat "$d/vendor" 2>/dev/null)" = 0x10de ] && pci_nvidia=yes
done
# In a container the PCI bus shows the host's cards, which this machine cannot be given by a driver; that note is
# only for a machine of its own.
in_container=no
if [ -e /.dockerenv ] || [ -e /run/systemd/container ]; then in_container=yes; fi
has_gpu() { case " $gpu_vendors " in *" $1 "*) return 0 ;; esac; return 1; }

# Intel's generation from its Core name: i7-1165G7 is 11th, i7-6700K is 6th. A name the numbering does not read
# (Xeon, Celeron) answers nothing, and then nothing is claimed about Quick Sync.
intel_generation() {
  name="$(sed -n 's/^model name[[:space:]]*: //p' /proc/cpuinfo 2>/dev/null | head -n 1)"
  case "$name" in
    *"i3-"*|*"i5-"*|*"i7-"*|*"i9-"*) ;;
    *) return 1 ;;
  esac
  num="$(printf '%s\n' "$name" | sed -n 's/.*i[3579]-\([0-9][0-9]*\).*/\1/p')"
  [ -n "$num" ] || return 1
  case "$(printf '%s' "$num" | cut -c1-2)" in
    1[0-9]) printf '%s\n' "$(printf '%s' "$num" | cut -c1-2)" ;;
    *) printf '%s\n' "$(printf '%s' "$num" | cut -c1)" ;;
  esac
}

# GPU helpers: only packages the enabled sources already offer, and only for a card this machine has. An AMD-only
# machine is never asked for the Intel driver (L-HW-22). Each is installed in its own call, so one that cannot
# install (a conflict, a missing source) is a note and never takes the others with it. The free and the non-free
# Intel iHD drivers conflict, so the free one is left out when the non-free one is offered. QSV on Ubuntu needs
# libmfx1 with the non-free driver (L-HW-21).
gpu_pkgs=""
offer() {
  if apt-cache policy "$1" 2>/dev/null | grep -q 'Candidate: [^ (]'; then
    gpu_pkgs="$gpu_pkgs $1"
  fi
}
if has_gpu intel; then
  offer intel-media-va-driver
  offer intel-media-va-driver-non-free
  offer libmfx1
  # Debian 12 and 13 keep the Intel driver and the oneVPL runtime for Quick Sync in their main sections (L-HW-21).
  if [ "${ID:-}" = debian ] && { [ "${VERSION_ID:-}" = 12 ] || [ "${VERSION_ID:-}" = 13 ]; }; then
    offer libvpl2
    offer libmfx-gen1.2
  fi
fi
if has_gpu intel || has_gpu amd; then
  offer mesa-va-drivers
  offer vainfo
fi
case "$gpu_pkgs" in
  *intel-media-va-driver-non-free*)
    kept=""
    # shellcheck disable=SC2086
    for p in $gpu_pkgs; do
      [ "$p" = intel-media-va-driver ] || kept="$kept $p"
    done
    gpu_pkgs="$kept" ;;
esac
if [ -n "$gpu_pkgs" ]; then
  for p in $gpu_pkgs; do
    if DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "$p" >/dev/null 2>&1; then
      continue
    fi
    say "note: $p did not install; syp will use the processor for that card."
    # The free Intel driver was left out for the non-free one. When that fails, the free one is the fallback, so a
    # failure never leaves the Intel chip with no VA-API driver at all.
    if [ "$p" = intel-media-va-driver-non-free ] && apt-cache policy intel-media-va-driver 2>/dev/null | grep -q 'Candidate: [^ (]'; then
      DEBIAN_FRONTEND=noninteractive apt-get install -y -qq intel-media-va-driver >/dev/null 2>&1 || say "note: intel-media-va-driver did not install either; syp will use the processor for Intel."
    fi
  done
elif [ -z "$gpu_vendors" ]; then
  say "note: no Intel, AMD or NVIDIA display device was found; syp will use the processor. A graphics card added later needs this install command run again."
else
  say "note: no GPU helper packages are offered by this system's enabled sources; syp will use the processor for the card."
fi

# The notes a person can act on, per vendor. Nothing here installs or enables anything beyond the helpers above:
# the script never edits apt sources and never installs an NVIDIA driver (L-INST-8).
if has_gpu intel && [ "${ID:-}" = debian ] && [ "${VERSION_ID:-}" = 13 ]; then
  if gen="$(intel_generation)" && [ "$gen" -lt 11 ]; then
    say "note: this Intel chip is older than Tiger Lake, and Debian 13 has no Quick Sync runtime for it; syp uses the"
    say "      card through VA-API instead (L-HW-21)."
  fi
fi
if has_gpu nvidia; then
  nv=""
  if [ -r /proc/driver/nvidia/version ]; then
    nv="$(sed -n 's/.*[[:space:]]\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9.]*\)[[:space:]].*/\1/p' /proc/driver/nvidia/version | head -n 1)"
  fi
  if [ -z "$nv" ] && command -v nvidia-smi >/dev/null 2>&1; then
    nv="$(nvidia-smi --query-gpu=driver_version --format=csv,noheader 2>/dev/null | head -n 1)"
  fi
  if [ -n "$nv" ]; then
    say "note: NVIDIA card found; driver $nv is loaded, and syp will use the card's encoder through it."
    say "      This script never installs a driver."
  else
    say "note: NVIDIA card found and its driver is loaded; syp will use the card's encoder through it. This script"
    say "      never installs a driver."
  fi
elif [ "$pci_nvidia" = yes ] && [ "$in_container" = no ]; then
  say "note: an NVIDIA card is present but no driver is loaded; syp will use the processor for it. This script never"
  say "      installs a driver; install one from your distribution's driver packages if you want the card used."
fi
if has_gpu amd; then
  say "note: AMD card found; its encoder comes through mesa (mesa-va-drivers), and the Intel media driver is not"
  say "      needed on this machine (L-HW-22)."
fi

if [ "$WORKER_MODE" = no ]; then
  # The system user and the data folder.
  if ! id -u syp >/dev/null 2>&1; then
    useradd --system --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin syp
  fi
  for g in render video; do
    if getent group "$g" >/dev/null 2>&1; then
      usermod -aG "$g" syp
    fi
  done

  if [ "$UPDATE" = yes ]; then
    if systemctl is-active --quiet syp 2>/dev/null; then
      say "Stopping syp"
      systemctl stop syp
    fi
    # The helper is socket-activated, so it is often not running; stop it when an old copy is.
    if systemctl is-active --quiet syp-mount.service 2>/dev/null; then
      say "Stopping the mount helper"
      systemctl stop syp-mount.service
    fi
    if [ -d "$DATA_DIR" ]; then
      stamp="$(date -u +%Y%m%dT%H%M%SZ)"
      say "Backing up $DATA_DIR to $DATA_DIR.bak-$stamp"
      # The shares' mount points are not under here; --one-file-system also keeps the copy out of anything mounted
      # inside it, so a backup never copies a network folder.
      cp -a --one-file-system "$DATA_DIR" "$DATA_DIR.bak-$stamp"
    fi
  fi

  install -d -m 0750 -o syp -g syp "$DATA_DIR"
  # The owner change stays on the data folder's own file system: -xdev keeps out of anything mounted inside it, a mount
  # point itself is skipped (a share's root may refuse a chown), and -h changes a link, never what it points to.
  find "$DATA_DIR" -xdev \( ! -path "$DATA_DIR" -type d -exec mountpoint -q {} \; -prune \) -o -exec chown -h syp:syp {} +
  # The mount helper's folders. The shares' points are root's to write and the syp user's to read: kept
  # outside $DATA_DIR, whose owner can swap anything inside it, so the helper can trust the folder.
  install -d -m 0750 -o root -g syp "$SHARES_DIR"
  # The helper's own record folder, root's alone: a stale record can never unmount a hand mount.
  install -d -m 0700 -o root -g root "$HELPER_DIR"
fi

install -m 0755 -o root -g root "$WORK/syp" "$BIN.new"
mv -f "$BIN.new" "$BIN"

if [ "$WORKER_MODE" = yes ]; then
  # A re-run without --work keeps the work folder the worker already uses. The saved credential lives in that folder, so
  # a default folder here would make the worker ask to join again as a new Worker-NNN. The unit records the folder in a
  # comment line that `syp worker install` writes unescaped.
  if [ "$WORK_MODE" = no ] && [ -f "$WORKER_UNIT" ]; then
    existing="$(sed -n 's/^# work folder: //p' "$WORKER_UNIT" | head -n 1)"
    if [ -n "$existing" ]; then
      WORKER_FOLDER="$existing"
      WORK_MODE=yes
      say "Keeping this worker's work folder: $existing"
    fi
  fi
  # `syp worker install` writes the worker's own unit and starts it, or restarts it when it is already there.
  if [ "$WORK_MODE" = yes ]; then
    "$BIN" worker install --join "$WORKER_JOIN" --work "$WORKER_FOLDER"
  else
    "$BIN" worker install --join "$WORKER_JOIN"
  fi
  exit 0
fi

cat > "$UNIT.new" <<EOF
[Unit]
Description=shrink-your-shit
# The helper's socket before the app, at boot too: the app picks helper or host mode when it starts.
After=network-online.target syp-mount.socket
Wants=network-online.target syp-mount.socket

[Service]
User=syp
Group=syp
Environment=SYP_FFMPEG_DIR=$FFMPEG_DIR
ExecStart=$BIN -data $DATA_DIR -listen 0.0.0.0:$PORT
Restart=on-failure
NoNewPrivileges=yes
ProtectSystem=full

[Install]
WantedBy=multi-user.target
EOF
mv -f "$UNIT.new" "$UNIT"

# The root mount helper. systemd owns the socket (root:syp 0660), so the app's user can ask and nobody
# else can; the service is socket-activated and runs as root because mounting is a privileged call. The
# helper's own checks are the second gate (SO_PEERCRED: root or syp). No PrivateNetwork: cifs and nfs
# are kernel mounts whose network belongs to the machine's namespace.
cat > "$MOUNT_SOCKET_UNIT.new" <<EOF
[Unit]
Description=shrink-your-shit mount helper socket

[Socket]
ListenStream=$MOUNT_SOCKET
SocketMode=0660
SocketUser=root
SocketGroup=syp
RuntimeDirectory=syp
# The app's user must be able to traverse /run/syp to reach the socket; the socket itself is 0660 root:syp.
RuntimeDirectoryMode=0755
RemoveOnStop=yes

[Install]
WantedBy=sockets.target
EOF
mv -f "$MOUNT_SOCKET_UNIT.new" "$MOUNT_SOCKET_UNIT"

cat > "$MOUNT_SERVICE.new" <<EOF
[Unit]
Description=shrink-your-shit mount helper
Requires=syp-mount.socket
After=syp-mount.socket

[Service]
# No User=: root is the default, and mounting is a privileged call.
ExecStart=$BIN helper
# The mount programs resolve a share's host name over ordinary internet sockets (measured: with
# AF_UNIX alone, getent hosts fails inside this unit); raw and packet sockets stay out.
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
NoNewPrivileges=yes
# Hardening that narrows the helper without a mount namespace of its own: ProtectHostname (a UTS
# namespace with a fixed host name), RestrictRealtime and LockPersonality (seccomp) and ProtectClock
# (which takes CAP_SYS_TIME away). Measured on Debian 12 (systemd 252), all four set: the unit's
# /proc/self/ns/mnt is PID 1's, and its SMB and NFS mounts reach the app.
ProtectHostname=yes
RestrictRealtime=yes
LockPersonality=yes
ProtectClock=yes
# No ProtectSystem=/ProtectHome=/ReadWritePaths= here. Each of them makes systemd give this unit a
# private mount namespace whose / is a slave of the host's, and a mount made there stays in it: the
# host, syp.service and every other reader of the share would not see it. A mount helper must act in
# the host's mount namespace, so path protection is not available to it.
EOF
mv -f "$MOUNT_SERVICE.new" "$MOUNT_SERVICE"

systemctl daemon-reload
# The socket first: syp decides helper or host mode once, when it starts, by whether the socket is
# there. Restarting the socket also restarts a running helper (the service Requires it), so an update
# never leaves an old helper answering on a replaced socket.
systemctl enable syp-mount.socket >/dev/null
systemctl restart syp-mount.socket
# A socket unit that did not come up would otherwise install "successfully", and only the app's share
# error would show it. The socket listens, so the service itself is started by its first request.
if ! systemctl is-active --quiet syp-mount.socket; then
  say "syp-mount.socket did not come up. The last 30 log lines:"
  journalctl -u syp-mount.socket -n 30 --no-pager || true
  exit 1
fi
systemctl enable syp >/dev/null
systemctl restart syp

say "Waiting for syp to answer"
ok=no
i=0
while [ "$i" -lt 30 ]; do
  if curl -fsS -o /dev/null "http://127.0.0.1:$PORT/api/v2/health" 2>/dev/null; then
    ok=yes
    break
  fi
  i=$((i + 1))
  sleep 1
done
if [ "$ok" != yes ]; then
  say "syp did not answer within 30 seconds. The last 30 log lines:"
  journalctl -u syp -n 30 --no-pager || true
  exit 1
fi

ip="$(hostname -I 2>/dev/null | awk '{ print $1 }')"
[ -n "$ip" ] || ip="<this machine's address>"
say "syp is running. Open http://$ip:$PORT to finish setting up."
say "syp runs as user syp: give it access to your video folders (e.g. add syp to your group, or use a folder outside your home)"
}

main "$@" --end-of-installer
