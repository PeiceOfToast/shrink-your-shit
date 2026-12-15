#!/bin/sh
# Stop 1's proof: the one-line install on a brand-new machine, then a clip converted through the real UI.
#
#   deploy/test/install-test.sh <vmid> <template>
#
# <vmid> must be inside the lab's test range (SYP_LAB_VMID_FIRST-SYP_LAB_VMID_LAST); anything else is refused, so
# containers outside it can never be touched. <template> is debian12, debian13, ubuntu24 — or a full
# local:vztmpl/... volume id. The lab's node, API wrapper, addresses and key are read from deploy/test/lab.env
# (git-ignored; copy deploy/test/lab.env.example and fill it in).
#
# By default it runs the EXACT published one-liner, with no SYP_BASE_URL:
#
#   wget -qO- https://github.com/PeiceOfToast/shrink-your-shit/releases/download/rebuild/install.sh | sh
#
# on a fresh unprivileged container on the lab node tagged syp-test, then checks the whole stop-1 path. With
# SYP_ARTIFACTS holding syp-linux-amd64, syp-linux-arm64, install.sh and checksums.txt, the same one-liner shape runs
# against that folder served over the container's loopback instead (for a build not published yet, and for the
# wrong-checksum check). The installer needs both processor types' builds, so the folder must hold both.
# Every check prints PASS or FAIL; the container is destroyed at the end unless KEEP=1. The run's log is written,
# with tokens redacted, to slices/15-rebuild/install-test-<template>-<vmid>-<UTC stamp>.log (SYP_SLICES
# overrides). The vmid keeps two runs started in the same second from writing over each other's log.
#
# Needs: ssh, curl, tar, sha256sum, python3 and the Proxmox API wrapper (SYP_LAB_API) that holds the token. The
# published path also needs the container to reach github.com. The token itself is never printed.
set -eu

VMID="${1:-}"
TEMPLATE="${2:-}"
PASSWORD="${SYP_TEST_PASSWORD:-install-test-password-1}"
LIBRARY=/srv/syp-clips
KEEP="${KEEP:-0}"
# The installer's own documented command, word for word. Its get_syp and $s are the remote shell's, not this script's.
# shellcheck disable=SC2016
ONE_LINER='if command -v wget >/dev/null 2>&1; then get_syp() { wget -nv -O- "$1"; }; elif command -v curl >/dev/null 2>&1; then get_syp() { curl -fsSL "$1"; }; else echo "install: needs wget or curl; install one with: apt install wget" >&2; false; fi && s=$(get_syp https://github.com/PeiceOfToast/shrink-your-shit/releases/download/rebuild/install.sh) && { [ -n "$s" ] || { echo "install: the download was empty; try again" >&2; false; }; } && sh -c "$s"'
RELEASE_BASE=https://github.com/PeiceOfToast/shrink-your-shit/releases/download/rebuild

if [ -z "$VMID" ] || [ -z "$TEMPLATE" ]; then
  echo "usage: $0 <vmid> <debian12|debian13|ubuntu24|local:vztmpl/...>" >&2
  exit 2
fi
case "$VMID" in
  *[!0-9]*) echo "install-test: vmid must be a number, got '$VMID'" >&2; exit 2 ;;
esac
# The lab's own names, addresses and paths (lab.env.example's lines keep a value already set in the environment).
LAB_ENV="$(dirname "$0")/lab.env"
if [ -f "$LAB_ENV" ]; then
  # shellcheck disable=SC1090
  . "$LAB_ENV"
fi
for v in SYP_LAB_NODE SYP_LAB_API SYP_LAB_VMID_FIRST SYP_LAB_VMID_LAST SYP_LAB_IP_FIRST SYP_LAB_PREFIX \
  SYP_LAB_GATEWAY SYP_SSH_KEY SYP_SLICES; do
  eval "val=\${$v:-}"
  [ -n "$val" ] || { echo "install-test: $v is not set; put it in $LAB_ENV (see deploy/test/lab.env.example)" >&2; exit 2; }
done
NODE=$SYP_LAB_NODE
API=$SYP_LAB_API
KEY=$SYP_SSH_KEY
SLICES=$SYP_SLICES
for n in "$VMID" "$SYP_LAB_VMID_FIRST" "$SYP_LAB_VMID_LAST"; do
  case "$n" in ''|*[!0-9]*) echo "install-test: vmid and the test range must be numbers; got '$n'" >&2; exit 2 ;; esac
done
if [ "$VMID" -lt "$SYP_LAB_VMID_FIRST" ] || [ "$VMID" -gt "$SYP_LAB_VMID_LAST" ]; then
  echo "install-test: refusing vmid $VMID; the test range on $NODE is $SYP_LAB_VMID_FIRST-$SYP_LAB_VMID_LAST" >&2
  exit 2
fi
case "$TEMPLATE" in
  debian12|debian-12) VOLID=local:vztmpl/debian-12-standard_12.12-1_amd64.tar.zst ;;
  debian13|debian-13) VOLID=local:vztmpl/debian-13-standard_13.6-1_amd64.tar.zst ;;
  ubuntu24|ubuntu-24.04) VOLID=local:vztmpl/ubuntu-24.04-standard_24.04-2_amd64.tar.zst ;;
  local:vztmpl/*) VOLID=$TEMPLATE ;;
  *) echo "install-test: unknown template '$TEMPLATE'; use debian12, debian13, ubuntu24, or local:vztmpl/..." >&2; exit 2 ;;
esac

STAMP=$(date -u +%Y%m%dT%H%M%SZ)
SAFE_TPL=$(printf '%s' "$TEMPLATE" | tr -c 'A-Za-z0-9._-' '-')
LOG_TMP=$(mktemp /tmp/syp-install-test.XXXXXX)
LOG="$SLICES/install-test-$SAFE_TPL-$VMID-$STAMP.log"
WORK=$(mktemp -d /tmp/syp-install-test-work.XXXXXX)
IP="${SYP_LAB_IP_FIRST%.*}.$((${SYP_LAB_IP_FIRST##*.} + VMID - SYP_LAB_VMID_FIRST))"
BASE=http://$IP:8484
JAR=$WORK/cookies.txt
FAILURES=0
CREATED=0
# One hostname per vmid: two test CTs that share a hostname would both join as the same machine name.
CT_HOSTNAME="syp-test-$VMID"

say() { printf '%s\n' "$*" | tee -a "$LOG_TMP"; }
pass() { say "PASS  $*"; }
fail() { say "FAIL  $*"; FAILURES=$((FAILURES + 1)); }
step() { say ""; say "== $*"; }
SSH_OPTS="-i $KEY -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o ConnectTimeout=5 -o LogLevel=ERROR"
# The options are separate words on purpose.
# shellcheck disable=SC2029,SC2086
ct() { ssh $SSH_OPTS "root@$IP" "$@"; }
# -f: the local ssh returns once the remote process is started, so a server left running in the container does
# not hold this script; without it sshd keeps the session open until that process exits.
# shellcheck disable=SC2086
ctf() { ssh -f $SSH_OPTS "root@$IP" "$@"; }

finish() {
  rc=$?
  if [ "$CREATED" = 1 ]; then
    if [ "$KEEP" = 1 ]; then
      say "KEEP=1: container $VMID is still there; delete it with: $API DELETE '/nodes/$NODE/lxc/$VMID?purge=1'"
    else
      say "Deleting container $VMID"
      "$API" POST "/nodes/$NODE/lxc/$VMID/status/stop" >/dev/null 2>&1 || true
      i=0
      while [ "$i" -lt 120 ]; do
        "$API" GET "/nodes/$NODE/lxc/$VMID/status/current" 2>/dev/null | grep -q '"status":"running"' || break
        i=$((i + 1))
        sleep 1
      done
      # The DELETE can still lose a race with the shutdown: Ubuntu 24.04 was once still stopping when it was
      # tried, the call errored, and the container was left behind. Retry it, and make a surviving container a
      # failure of this run rather than a note, so a green run never hides a container someone has to delete.
      i=0
      while [ "$i" -lt 3 ]; do
        "$API" DELETE "/nodes/$NODE/lxc/$VMID?purge=1" >/dev/null 2>&1 && break
        i=$((i + 1))
        sleep 5
      done
      if [ "$i" -ge 3 ]; then
        fail "container $VMID could not be deleted; delete it with: $API DELETE '/nodes/$NODE/lxc/$VMID?purge=1'"
      fi
    fi
  fi
  if [ -d "$SLICES" ]; then LOGDEST=$LOG; else LOGDEST=$LOG_TMP; fi
  # A nonzero exit with no FAIL line is an abort (set -e) the checks never named; count it. When a FAIL was
  # already recorded, the exit is that failure leaving, not a second one.
  if [ "$rc" -ne 0 ] && [ "$FAILURES" -eq 0 ]; then FAILURES=1; fi
  say "log: $LOGDEST"
  say "$FAILURES check(s) failed"
  # The log must never carry a sign-in token or a session cookie. It is written last, so the saved copy
  # carries the verdict printed just above.
  if [ "$LOGDEST" = "$LOG_TMP" ]; then
    echo "note: $SLICES is not a folder; the log is $LOG_TMP (not redacted, so do not share it)" >&2
  else
    sed -E -e 's/([?&]token=)[^"& ]+/\1REDACTED/g' -e 's/(syp_session=)[^; ]+/\1REDACTED/g' "$LOG_TMP" >"$LOGDEST"
  fi
  [ "$FAILURES" -eq 0 ]
}
trap finish EXIT
trap 'exit 130' INT TERM

# --- what the container installs ------------------------------------------------------------------
step "The installer to test"
# The code this log proves: the commit the script itself is checked out at, and the version stamped
# into the binary being installed. A log without them cannot be matched to a diff later.
COMMIT=$(git -C "$(dirname "$0")/../.." rev-parse HEAD 2>/dev/null || echo unknown)
say "commit: $COMMIT"
ART="${SYP_ARTIFACTS:-}"
if [ -n "$ART" ]; then
  say "using the prepared folder $ART"
  missing=""
  for f in syp-linux-amd64 syp-linux-arm64 install.sh checksums.txt; do
    [ -f "$ART/$f" ] || missing="$missing $f"
  done
  if [ -n "$missing" ]; then
    fail "the artifacts folder is missing:$missing"
    exit 1
  fi
  pass "artifacts have syp-linux-amd64, syp-linux-arm64, install.sh and checksums.txt"
  say "syp-linux-amd64 sha256: $(sha256sum "$ART/syp-linux-amd64" | cut -d' ' -f1)"
  # The binary's own -X main.version, so the log names what the installer installed. A copy built for
  # another architecture (or not runnable here) still leaves the commit line above.
  say "binary version: $("$ART/syp-linux-amd64" version 2>/dev/null || echo unknown)"
else
  say "the published release, the exact one-liner with no SYP_BASE_URL:"
  say "  $ONE_LINER"
fi

# --- the container ---------------------------------------------------------------------------------
step "Container $VMID from $VOLID"
# The trap deletes the container, so it must only ever run for one this script created. The existence probe
# decides that: a clear "does not exist" (the API's 22 with that message) means create; anything else — an
# existing container, or an answer we cannot read — aborts before anything is touched. CREATED=1 is set only
# after the create call itself succeeds.
probe_rc=0
probe=$("$API" GET "/nodes/$NODE/lxc/$VMID" 2>&1) || probe_rc=$?
if [ "$probe_rc" -eq 0 ]; then
  fail "container $VMID already exists on $NODE; refusing to reuse it"
  exit 1
fi
case "$probe" in
  *"does not exist"*)
    [ "$probe_rc" -eq 22 ] || { fail "the API's not-found answer came with status $probe_rc, not 22: $probe"; exit 1; } ;;
  *)
    fail "could not ask the API whether $VMID exists (its answer: $probe); nothing was touched"
    exit 1 ;;
esac
# The values with "=" or spaces go as --data-urlencode: a bare -d for net0 makes Proxmox read only the first
# key=value pair ("invalid format - value without key").
if ! "$API" POST "/nodes/$NODE/lxc" \
  -d vmid="$VMID" -d ostemplate="$VOLID" -d hostname="$CT_HOSTNAME" \
  -d memory=2048 -d cores=2 -d swap=512 -d rootfs=local-lvm:20 \
  --data-urlencode "net0=name=eth0,bridge=vmbr0,ip=$IP/$SYP_LAB_PREFIX,gw=$SYP_LAB_GATEWAY" \
  -d unprivileged=1 -d start=1 -d tags=syp-test -d pool=syp-test \
  --data-urlencode "description=R1-11 install test; deleted by deploy/test/install-test.sh" \
  --data-urlencode "ssh-public-keys=$(cat "$KEY.pub")" >>"$LOG_TMP" 2>&1; then
  fail "the create call failed (the API's answer is in $LOG_TMP); if container $VMID exists now, it was not deleted — remove it with: $API DELETE '/nodes/$NODE/lxc/$VMID?purge=1'"
  exit 1
fi
CREATED=1
# The API's answer has no trailing newline; without one the first PASS lands on the same line in the log.
printf '\n' >>"$LOG_TMP"
i=0
while [ "$i" -lt 60 ]; do
  if ct true >/dev/null 2>&1; then break; fi
  i=$((i + 1))
  sleep 2
done
if ct true >/dev/null 2>&1; then
  pass "container answers ssh at $IP"
else
  fail "container did not answer ssh at $IP within 2 minutes"
  exit 1
fi
if ct 'command -v wget >/dev/null'; then
  pass "wget is on the fresh template (the one-liner's tool)"
else
  fail "wget is not on the fresh template; the documented one-liner cannot run"
fi
# The expansion happens in the container, not here.
# shellcheck disable=SC2016
say "inside: $(ct '. /etc/os-release && echo "$PRETTY_NAME"')"

if [ -n "$ART" ]; then
  step "Copying install.sh, checksums.txt and both syp-linux builds in"
  tar -C "$ART" -cf - install.sh checksums.txt syp-linux-amd64 syp-linux-arm64 \
    | ct 'mkdir -p /srv/syp-test && tar -C /srv/syp-test -xf -' 2>>"$LOG_TMP" \
    || { fail "copying the artifacts in failed"; exit 1; }
  remote_sha=$(ct 'sha256sum /srv/syp-test/syp-linux-amd64' | cut -d' ' -f1)
  local_sha=$(sha256sum "$ART/syp-linux-amd64" | cut -d' ' -f1)
  if [ "$remote_sha" = "$local_sha" ]; then
    pass "the artifact arrived byte for byte"
  else
    fail "the artifact did not arrive byte for byte ($local_sha vs $remote_sha)"
  fi
  remote_arm=$(ct 'sha256sum /srv/syp-test/syp-linux-arm64' | cut -d' ' -f1)
  local_arm=$(sha256sum "$ART/syp-linux-arm64" | cut -d' ' -f1)
  if [ "$remote_arm" = "$local_arm" ]; then
    pass "the arm64 artifact arrived byte for byte"
  else
    fail "the arm64 artifact did not arrive byte for byte ($local_arm vs $remote_arm)"
  fi
fi

if [ -n "$ART" ]; then
  # wget does not read file://, so the folder goes over HTTP on the container's own loopback: the one-liner is
  # then the documented `wget -qO- <url> | sh` shape.
  step "Serving the artifacts inside the container"
  ctf 'cd /srv/syp-test && exec python3 -m http.server 18080 --bind 127.0.0.1 >/dev/null 2>&1' >/dev/null 2>&1 || true
  i=0
  while [ "$i" -lt 15 ]; do
    if ct 'wget -qO- http://127.0.0.1:18080/install.sh' 2>/dev/null | head -n 1 | grep -q '^#!/bin/sh'; then break; fi
    i=$((i + 1))
    sleep 1
  done
  if ct 'wget -qO- http://127.0.0.1:18080/install.sh' 2>/dev/null | head -n 1 | grep -q '^#!/bin/sh'; then
    pass "the container serves install.sh on 127.0.0.1:18080"
  else
    fail "the artifact server did not answer inside the container"
    exit 1
  fi
fi

# install_once runs the one-liner itself: the published URL, or the prepared folder on loopback.
install_once() {
  if [ -n "$ART" ]; then
    # The same one-liner, its URL pointed at the container's loopback server: SYP_BASE_URL sends install.sh's own
    # downloads there too.
    # shellcheck disable=SC2016
    ct "SYP_BASE_URL=http://127.0.0.1:18080; export SYP_BASE_URL; $(printf '%s' "$ONE_LINER" | sed "s#$RELEASE_BASE#http://127.0.0.1:18080#")"
  else
    ct "$ONE_LINER"
  fi
}

# run_installer prints the install's output and sets INSTALL_RC to its real status. A plain
# `install_once | tee` would report tee's status (dash has no pipefail), so a failing installer would look like
# a success and the checks after it would pass on whatever the previous install left behind.
run_installer() {
  INSTALL_RC=0
  install_once >"$WORK/install.out" 2>&1 || INSTALL_RC=$?
  tee -a "$LOG_TMP" <"$WORK/install.out"
}

# --- the one-line install ---------------------------------------------------------------------------
step "The one-line install"
run_installer
if [ "$INSTALL_RC" -eq 0 ] && ct 'test -x /usr/local/bin/syp && test -f /etc/systemd/system/syp.service'; then
  pass "the one-line install exited 0 and put syp in place"
else
  fail "the one-line install exited $INSTALL_RC without putting syp in place (its output above is the record)"
  exit 1
fi

# The other processor type's build, beside the server (#1105): root's, mode 0755, and the bytes the release lists for it.
# shellcheck disable=SC2016
OTHER=$(ct 'case "$(uname -m)" in x86_64) echo arm64 ;; *) echo amd64 ;; esac')
OTHER_PATH="/usr/local/lib/syp/syp-linux-$OTHER"
other_sha=$(ct "f=$OTHER_PATH; test -f \"\$f\" && [ \"\$(stat -c %U:%G:%a \"\$f\")\" = root:root:755 ] && sha256sum \"\$f\"" 2>/dev/null | cut -d' ' -f1)
if [ -n "$ART" ]; then
  want_sha=$(sha256sum "$ART/syp-linux-$OTHER" | cut -d' ' -f1)
else
  want_sha=$(ct "wget -qO- $RELEASE_BASE/checksums.txt | awk -v n=syp-linux-$OTHER '\$2 == n { print \$1 }'" 2>/dev/null)
fi
if [ -n "$other_sha" ] && [ "$other_sha" = "$want_sha" ]; then
  pass "$OTHER_PATH is root 0755 and matches its checksum"
else
  fail "$OTHER_PATH is missing, not root 0755, or does not match its checksum (got '${other_sha:-nothing}', want '${want_sha:-unknown}')"
fi
# The server serves that build only while its version file equals the installed syp's version (#1105 r2).
other_version=$(ct "cat $OTHER_PATH.version" 2>/dev/null)
installed_version=$(ct '/usr/local/bin/syp version' 2>/dev/null | awk '{ print $2 }')
if [ -n "$installed_version" ] && [ "$other_version" = "$installed_version" ]; then
  pass "$OTHER_PATH.version is the installed syp's version ($installed_version)"
else
  fail "$OTHER_PATH.version is '${other_version:-nothing}' but the installed syp is '${installed_version:-nothing}'"
fi
if curl -fsS -o /dev/null "$BASE/api/v2/health"; then
  pass "health answers from outside the container"
else
  fail "health does not answer from outside the container"
  exit 1
fi
if ct 'systemctl is-active --quiet syp' >/dev/null 2>&1 && ct 'systemctl is-enabled --quiet syp' >/dev/null 2>&1; then
  pass "the syp service is active and enabled"
else
  fail "the syp service is not active and enabled"
fi
ff=$(ct '/opt/syp/ffmpeg/ffmpeg -version' 2>/dev/null | head -n 1)
case "$ff" in
  "ffmpeg version n8.0.1"*) pass "the installed ffmpeg is the pinned 8 build ($ff)" ;;
  *) fail "the installed ffmpeg is not the pinned 8 build (got: ${ff:-nothing})" ;;
esac

# --- the root mount helper (S3-7) -------------------------------------------------------------------
MOUNT_SOCKET=/run/syp/mount.sock
step "The mount helper's units, folders and socket"
if ct "test -S $MOUNT_SOCKET"; then
  pass "the helper socket $MOUNT_SOCKET exists"
else
  fail "the helper socket $MOUNT_SOCKET is missing after the install"
fi
if ct 'systemctl is-active --quiet syp-mount.socket' && ct 'systemctl is-enabled --quiet syp-mount.socket'; then
  pass "syp-mount.socket is active and enabled"
else
  fail "syp-mount.socket is not active and enabled"
fi
sock=$(ct "stat -c '%a %U %G' $MOUNT_SOCKET" 2>/dev/null || true)
if [ "$sock" = "660 root syp" ]; then
  pass "the socket is root:syp, mode 0660"
else
  fail "the socket's mode and owner are '$sock', not '660 root syp'"
fi
# The shares folder is root's to write and the syp user's to read, and it lives outside the app's
# data folder: the app's user owns that one and could swap anything inside it.
shares=$(ct "stat -c '%a %U %G' /var/lib/syp-shares" 2>/dev/null || true)
if [ "$shares" = "750 root syp" ]; then
  pass "/var/lib/syp-shares is mode 0750, root:syp"
else
  fail "/var/lib/syp-shares is '$shares', not '750 root syp'"
fi
if ct 'test ! -e /var/lib/syp/shares'; then
  pass "the shares folder is not under the app's data folder"
else
  fail "the shares folder is still under /var/lib/syp"
fi
rec=$(ct "stat -c '%a %U %G' /var/lib/syp-helper" 2>/dev/null || true)
if [ "$rec" = "700 root root" ]; then
  pass "/var/lib/syp-helper is root's alone (0700 root root)"
else
  fail "/var/lib/syp-helper is '$rec', not '700 root root'"
fi
# cifs and nfs need internet sockets to resolve a share's host name (AF_UNIX alone measurably fails
# at getent hosts inside this unit).
raf=$(ct 'systemctl show -p RestrictAddressFamilies --value syp-mount.service' 2>/dev/null || true)
case " $raf " in
  *' AF_INET '*)
    case " $raf " in
      *' AF_UNIX '*) pass "the unit keeps unix sockets and may use internet sockets ($raf)" ;;
      *) fail "RestrictAddressFamilies leaves out AF_UNIX: '$raf'" ;;
    esac ;;
  *) fail "RestrictAddressFamilies has no AF_INET, so a share's host name cannot be resolved: '$raf'" ;;
esac
# The hardening that narrows the helper without giving it a namespace. The namespace equality below is
# what fails if someone adds an option that makes one.
for prop in ProtectHostname RestrictRealtime LockPersonality ProtectClock; do
  val=$(ct "systemctl show -p $prop --value syp-mount.service" 2>/dev/null || true)
  if [ "$val" = yes ]; then
    pass "the unit sets $prop=yes"
  else
    fail "the unit's $prop is '$val', wanted 'yes'"
  fi
done
# The helper must refuse a shares folder under the app's data folder: /var/lib/syp belongs to syp, so
# syp could swap a folder inside it between the helper's check and its mkdir, chown or mount.
ct '/usr/local/bin/syp helper -shares /var/lib/syp/shares' >"$WORK/refuse.out" 2>&1 && refuse_rc=0 || refuse_rc=$?
if [ "$refuse_rc" -ne 0 ]; then
  pass "the helper refuses to start on /var/lib/syp/shares (exit $refuse_rc)"
else
  fail "the helper started with -shares /var/lib/syp/shares"
fi
if grep -q 'not root' "$WORK/refuse.out"; then
  pass "the refusal names the folder's owner: $(head -n 1 "$WORK/refuse.out")"
else
  fail "the refusal does not name the owner: $(head -n 1 "$WORK/refuse.out")"
fi

# The request client is the test's tool, not part of the install.
if ! ct 'command -v python3 >/dev/null 2>&1'; then
  ct 'DEBIAN_FRONTEND=noninteractive apt-get install -y -qq python3' >>"$LOG_TMP" 2>&1 \
    || fail "python3 could not be installed in the container for the request client"
fi
ct 'cat > /usr/local/bin/syp-ask <<"PY"
#!/usr/bin/env python3
# One request over the helper socket: JSON on stdin, the answer on stdout.
import socket, sys
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.settimeout(10)
s.connect("/run/syp/mount.sock")
s.sendall(sys.stdin.buffer.read())
s.shutdown(socket.SHUT_WR)
out = b""
while True:
    b = s.recv(4096)
    if not b:
        break
    out += b
sys.stdout.write(out.decode())
PY
chmod 755 /usr/local/bin/syp-ask' >>"$LOG_TMP" 2>&1 || fail "the request client could not be written in the container"

# The first request also proves the unit starts and passes its sandbox: the answer can only come from
# a helper that opened the record and run folders and read the mount table.
step "The helper starts on a request and answers the syp user"
answer=$(ct 'printf %s "{\"action\":\"probe\",\"id\":1}" | setpriv --reuid=syp --regid=syp --clear-groups /usr/local/bin/syp-ask' 2>/dev/null || true)
case "$answer" in
  *'"reason":"not_mounted"'*)
    pass "the helper answered syp's probe (not_mounted: nothing is mounted)" ;;
  *)
    fail "the helper did not answer syp's probe (got: ${answer:-no answer})" ;;
esac
if ct 'systemctl is-active --quiet syp-mount.service'; then
  pass "syp-mount.service is active after the request"
else
  fail "syp-mount.service is not active after the request"
fi
HELPER_STARTED=$(ct 'systemctl show -p ExecMainStartTimestamp --value syp-mount.service' 2>/dev/null || true)
# The helper's start chowns its run folder to root:syp and tightens it to 0750. It must not be
# group-writable: the socket and the temporary credentials files live there.
run=$(ct "stat -c '%a %U %G' /run/syp" 2>/dev/null || true)
if [ "$run" = "750 root syp" ]; then
  pass "/run/syp is 0750 root:syp after the helper's start"
else
  fail "/run/syp is '$run', not '750 root syp'"
fi
# The helper must act in the host's mount namespace. systemd gives a unit a private one as soon as it
# has ProtectSystem=, ProtectHome= or ReadWritePaths=, with / a slave of the host's, so a mount made
# there would stay there. This check is the guard against one being added back.
# The expansion happens in the container, not here.
# shellcheck disable=SC2016
helper_ns=$(ct 'readlink /proc/$(systemctl show -p MainPID --value syp-mount.service)/ns/mnt' 2>/dev/null || true)
host_ns=$(ct 'readlink /proc/1/ns/mnt' 2>/dev/null || true)
if [ -n "$helper_ns" ] && [ "$helper_ns" = "$host_ns" ]; then
  pass "the helper shares the host's mount namespace ($helper_ns)"
else
  fail "the helper's mount namespace is '$helper_ns', the host's is '$host_ns'"
fi

step "The helper refuses an unprivileged uid that is not syp"
# The socket is group syp, so the client can reach the helper; the helper's own SO_PEERCRED check is
# what must refuse it. A mount request is used because an accepted one would leave a point behind.
if ct 'id -u nobody >/dev/null 2>&1'; then
  unpriv=$(ct 'printf %s "{\"action\":\"mount\",\"id\":7,\"type\":\"smb\",\"source\":\"//127.0.0.1/s7\",\"username\":\"u\",\"password\":\"p\"}" | setpriv --reuid=nobody --regid=syp --clear-groups /usr/local/bin/syp-ask' 2>/dev/null || true)
  case "$unpriv" in
    *'"ok":true'*|*'"ok": true'*)
      fail "the helper answered an unprivileged uid's mount request: $(printf '%s' "$unpriv" | head -c 160)" ;;
    *)
      pass "an unprivileged uid's request was refused (no ok:true answer): $(printf '%s' "${unpriv:-no answer}" | head -c 120)" ;;
  esac
  if ct 'test ! -e /var/lib/syp-shares/7'; then
    pass "the refused request created no mount point"
  else
    fail "the refused request created /var/lib/syp-shares/7"
  fi
  if ct 'systemctl is-active --quiet syp-mount.service'; then
    pass "the helper is still active after the refused request"
  else
    fail "the helper is not active after the refused request"
  fi
else
  fail "the container has no nobody user to test the refusal with"
fi

# --- the setup page, before there is an account -----------------------------------------------------
step "The setup page before an account exists"
page=$WORK/page.html
code=$(curl -sS -o "$page" -w '%{http_code}' "$BASE/")
if [ "$code" = 200 ] && grep -q 'id="root"' "$page"; then
  pass "GET / answers 200 with the web interface before setup"
else
  fail "GET / before setup answered $code without the interface (first 200 bytes: $(head -c 200 "$page" | tr '\n' ' '))"
fi

# --- a library of three clips, and setup ------------------------------------------------------------
step "A library of three clips and POST /setup"
ct "install -d -o syp -g syp -m 0750 $LIBRARY" || fail "the library folder could not be made"
i=1
while [ "$i" -le 3 ]; do
  # crf 6: a high-bitrate source so the HEVC result is really smaller and the job converts instead of keeping it.
  ct "/opt/syp/ffmpeg/ffmpeg -hide_banner -loglevel error -y -f lavfi -i testsrc2=size=1280x720:rate=30 -t 3 -c:v libx264 -preset veryfast -crf 6 -pix_fmt yuv420p $LIBRARY/clip$i.mp4" \
    >>"$LOG_TMP" 2>&1 || fail "generating clip$i failed"
  i=$((i + 1))
done
ct "sha256sum $LIBRARY/clip*.mp4 > /root/originals.sha256 && chown -R syp:syp $LIBRARY"
PROBED=$(ct "/opt/syp/ffmpeg/ffprobe -v error -select_streams v:0 -show_entries stream=codec_name -of csv=p=0 $LIBRARY/clip1.mp4")
if [ "$PROBED" = h264 ]; then
  pass "three clips exist in $LIBRARY, generated by the installed ffmpeg (clip1 is $PROBED)"
else
  fail "clip1 does not probe as h264 (got: ${PROBED:-nothing})"
fi

setup_code=$(curl -sS -o "$WORK/setup.json" -w '%{http_code}' -c "$JAR" -b "$JAR" \
  -H 'X-SYP: 1' -H 'Content-Type: application/json' \
  -d "{\"account\":{\"password\":\"$PASSWORD\"},\"library\":{\"path\":\"$LIBRARY\"},\"starter\":{\"id\":\"shrink-videos\",\"answers\":{}}}" \
  "$BASE/api/v2/setup")
if [ "$setup_code" = 200 ]; then
  pass "POST /setup answered 200"
else
  fail "POST /setup answered $setup_code: $(head -c 300 "$WORK/setup.json" | tr '\n' ' ')"
  exit 1
fi
# syp picks helper or host mode once, at start, from the helper's socket: right after a fresh install it
# must already be in helper mode, or the person can't add a share until syp restarts.
mode=$(curl -sS -b "$JAR" -c "$JAR" "$BASE/api/v2/shares" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("mode",""))' 2>/dev/null || true)
if [ "$mode" = helper ]; then
  pass "right after the install the app is in helper mode (GET /shares mode=helper)"
else
  fail "right after the install GET /shares says mode '$mode', not helper"
fi
boot_after=$(ct 'systemctl show -p After --value syp' 2>/dev/null || true)
case " $boot_after " in
  *' syp-mount.socket '*) pass "syp.service starts after syp-mount.socket (boot order)" ;;
  *) fail "syp.service is not ordered after syp-mount.socket: '$boot_after'" ;;
esac
LIBID=$(curl -sS -b "$JAR" -c "$JAR" "$BASE/api/v2/libraries" | LIBRARY="$LIBRARY" python3 -c '
import json, os, sys
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(0)
if isinstance(d, dict):
    d = d.get("items") or []
for lib in d:
    if lib.get("path") == os.environ["LIBRARY"] and lib.get("id"):
        print(lib["id"])
        break
' || true)
if [ -n "$LIBID" ]; then
  pass "the library is saved (id $LIBID)"
else
  fail "the library is not in GET /libraries"
fi

# --- one job, done, with its output ----------------------------------------------------------------
step "The disk and the health check before a job"
# Evidence for a job that waits: the free space the app sees, what its log says about it, and what Health answers.
say "df: $(ct 'df -h /var/lib/syp /srv/syp-clips 2>&1' | tr '\n' ' ')"
say "journal (free space): $(ct 'journalctl -u syp --no-pager | grep -i free | tail -n 5' | tr '\n' ' ')"
say "health: $(curl -sS -b "$JAR" -c "$JAR" "$BASE/api/v2/doctor?retest=1" | head -c 900)"

step "One job reaches done (up to 3 minutes)"
DEADLINE=$(( $(date +%s) + 180 ))
JOB=""
while [ "$(date +%s)" -lt "$DEADLINE" ]; do
  JOB=$(curl -sS -b "$JAR" -c "$JAR" "$BASE/api/v2/jobs?state=done&limit=50" | python3 -c '
import json, sys
clips = {"clip1.mp4", "clip2.mp4", "clip3.mp4"}
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(0)
for it in d.get("items") or []:
    if it.get("state") == "done" and it.get("file") in clips:
        print(it["id"])
        break
' || true)
  [ -n "$JOB" ] && break
  if [ -n "$LIBID" ]; then
    # A first scan can pass over a file whose size was still settling; ask again.
    curl -sS -b "$JAR" -c "$JAR" -H 'X-SYP: 1' -H 'Content-Type: application/json' -d '{}' \
      "$BASE/api/v2/libraries/$LIBID/scan" >/dev/null 2>&1 || true
  fi
  sleep 10
done
if [ -n "$JOB" ]; then
  pass "job $JOB is done"
else
  fail "no clip job reached done within 3 minutes"
  say "the job list: $(curl -sS -b "$JAR" "$BASE/api/v2/jobs?limit=20" | head -c 600)"
  exit 1
fi

# The detail wraps the job: outputPath is where its result went, file is the source's name.
JOBFILE=$(curl -sS -b "$JAR" -c "$JAR" "$BASE/api/v2/jobs/$JOB" | python3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(0)
job = d.get("job") or d
print(d.get("outputPath") or "")
print(job.get("file") or "")
')
OUT=$(printf '%s\n' "$JOBFILE" | head -n 1)
NAME=$(printf '%s\n' "$JOBFILE" | sed -n 2p)
[ -n "$OUT" ] || OUT="$LIBRARY/${NAME%.*}-shrunk.mkv"
CODEC=$(ct "/opt/syp/ffmpeg/ffprobe -v error -select_streams v:0 -show_entries stream=codec_name -of csv=p=0 '$OUT'" 2>/dev/null || true)
if [ -n "$NAME" ] && [ "$CODEC" = hevc ]; then
  pass "$OUT is next to its clip and probes as hevc"
else
  fail "$OUT does not exist next to ${NAME:-its clip} or is not hevc (got: ${CODEC:-missing})"
fi
if ct 'sha256sum -c /root/originals.sha256' >/dev/null 2>&1; then
  pass "the originals' sha256 is unchanged"
else
  fail "an original's sha256 changed"
fi
KINDS=$(curl -sS -b "$JAR" -c "$JAR" "$BASE/api/v2/jobs/$JOB/events" | python3 -c '
import json, sys
try:
    evs = json.load(sys.stdin)
except Exception:
    sys.exit(0)
print(" ".join(e.get("kind", "") for e in evs))
')
case "$KINDS" in
  *run_start*run_end*) pass "the Job log has run_start and run_end" ;;
  *) fail "the Job log has no run_start and run_end (kinds: ${KINDS:-none})" ;;
esac

# --- a re-run keeps the account and the library ------------------------------------------------------
step "Running the one-liner again"
run_installer
if [ "$INSTALL_RC" -eq 0 ] && ct 'test -x /usr/local/bin/syp && test -d /var/lib/syp'; then
  pass "the re-run exited 0 and kept the data folder"
else
  fail "the re-run exited $INSTALL_RC (its output above is the record)"
fi
signin_code=$(curl -sS -o "$WORK/signin.json" -w '%{http_code}' -c "$JAR" -b "$JAR" \
  -H 'X-SYP: 1' -H 'Content-Type: application/json' -d "{\"password\":\"$PASSWORD\"}" "$BASE/api/v2/signin")
if [ "$signin_code" = 204 ] || [ "$signin_code" = 200 ]; then
  pass "the account still signs in after the re-run"
else
  fail "signing in after the re-run answered $signin_code"
fi
if curl -sS -b "$JAR" -c "$JAR" "$BASE/api/v2/libraries" | grep -q "$LIBRARY"; then
  pass "the library is still there after the re-run"
else
  fail "the library is gone after the re-run"
fi
# The backup copies the app's data; the shares' points are outside it, so no live mount is copied.
# shellcheck disable=SC2016
if ct 'b=$(ls -d /var/lib/syp.bak-* 2>/dev/null | tail -n 1); [ -n "$b" ] && [ ! -e "$b/shares" ]'; then
  pass "the update backed up the data without a share point inside it"
else
  fail "the update's backup is missing or holds a shares folder"
fi
after=$(ct "stat -c '%a %U %G' /var/lib/syp-shares" 2>/dev/null || true)
if [ "$after" = "750 root syp" ]; then
  pass "the shares folder is still root:syp 0750 after the update"
else
  fail "the shares folder is '$after' after the update, not '750 root syp'"
fi

# --- the update path restarts the helper's units ------------------------------------------------------
step "The mount helper after the re-run"
if ct "test -S $MOUNT_SOCKET"; then
  pass "the helper socket is present again after the re-run"
else
  fail "the helper socket is missing after the re-run"
fi
if ct 'systemctl is-active --quiet syp-mount.socket'; then
  pass "syp-mount.socket is active after the re-run"
else
  fail "syp-mount.socket is not active after the re-run"
fi
if ct 'systemctl is-failed --quiet syp-mount.socket' || ct 'systemctl is-failed --quiet syp-mount.service'; then
  fail "a mount unit is in a failed state after the re-run"
else
  pass "neither mount unit is failed after the re-run"
fi
answer2=$(ct 'printf %s "{\"action\":\"probe\",\"id\":1}" | setpriv --reuid=syp --regid=syp --clear-groups /usr/local/bin/syp-ask' 2>/dev/null || true)
case "$answer2" in
  *'"reason":"not_mounted"'*)
    pass "the helper answers the syp user again after the re-run" ;;
  *)
    fail "the helper did not answer syp after the re-run (got: ${answer2:-no answer})" ;;
esac
HELPER_STARTED2=$(ct 'systemctl show -p ExecMainStartTimestamp --value syp-mount.service' 2>/dev/null || true)
if [ -n "$HELPER_STARTED" ] && [ -n "$HELPER_STARTED2" ] && [ "$HELPER_STARTED" != "$HELPER_STARTED2" ]; then
  pass "the helper was restarted by the re-run ($HELPER_STARTED -> $HELPER_STARTED2)"
else
  fail "the helper was not restarted by the re-run (start time was '$HELPER_STARTED', now '$HELPER_STARTED2')"
fi

# disk_check prints the data disk check from a doctor answer on stdin: its status, a space, and its detail.
disk_check() {
  python3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(0)
for c in d.get("checks") or []:
    if c.get("id") == "disk":
        print(c.get("status", "") + " " + c.get("detail", ""))
        break
'
}

step "Health says so when the disk is below the limit (the low-space check)"
# Fill the data disk until it has 9 GB free, under the 10 GB default, and ask Health for a fresh run. The check is bad
# with the same sentence the gate uses. The filler is removed afterwards, and Health is ok again.
FILLER=/var/lib/syp/.install-test-filler
FREE_BYTES=$(ct "df -B1 --output=avail /var/lib/syp | tail -n 1" 2>/dev/null | tr -d ' ' || true)
case "$FREE_BYTES" in
  ''|*[!0-9]*) fail "could not read the free space of /var/lib/syp (got: ${FREE_BYTES:-nothing})" ;;
  *)
    FILL=$(( FREE_BYTES - 9 * 1024 * 1024 * 1024 ))
    if [ "$FILL" -le 0 ]; then
      fail "the disk has less than 9 GB free before the filler ($FREE_BYTES bytes): the check cannot be made on this guest"
    else
      ct "fallocate -l $FILL $FILLER" >/dev/null 2>&1 || fail "could not fill the disk for the low-space check"
      LOW=$(curl -sS -b "$JAR" -c "$JAR" "$BASE/api/v2/doctor?retest=1")
      say "health under the limit: $(printf %s "$LOW" | head -c 900)"
      DISK=$(printf %s "$LOW" | disk_check)
      case "$DISK" in
        bad*'new jobs wait until there is 10 GB.'*)
          pass "Health shows the low-space check as bad with the gate's sentence" ;;
        *)
          fail "Health did not show the low-space sentence under the limit (disk check: ${DISK:-none})" ;;
      esac
      ct "rm -f $FILLER" >/dev/null 2>&1 || fail "could not remove the filler $FILLER"
      BACK=$(curl -sS -b "$JAR" -c "$JAR" "$BASE/api/v2/doctor?retest=1")
      DISK_BACK=$(printf %s "$BACK" | disk_check)
      case "$DISK_BACK" in
        ok*) pass "Health is ok again once the filler is removed" ;;
        *) fail "Health is not ok after the filler is removed (disk check: ${DISK_BACK:-none})" ;;
      esac
    fi
    ;;
esac
