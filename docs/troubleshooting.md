# Troubleshooting

Each entry starts with what you see, then says why it happens and what to do. The words in quotes are the
exact text syp shows.

Two places help with most problems:

- **Settings**, **Health check** checks the disk, ffmpeg, the graphics card and every library folder.
- **Settings**, **System log** shows what syp did, line by line.

On the server, `journalctl -u syp -n 50` shows the service's own log, and `journalctl -u syp-mount.service`
shows the mount helper's.

- [Network shares](#network-shares)
  - [An NFS share written as an SMB address](#an-nfs-share-written-as-an-smb-address)
  - [Mount tools are missing](#mount-tools-are-missing)
  - [Unprivileged containers can't mount shares](#unprivileged-containers-cant-mount-shares)
  - [The username and password are refused](#the-username-and-password-are-refused)
  - [A library says Share not connected](#a-library-says-share-not-connected)
  - [No share helper on this computer](#no-share-helper-on-this-computer)
- [Folders](#folders)
  - [syp can't write in a folder](#syp-cant-write-in-a-folder)
- [Workers](#workers)
  - [A worker is not allowed yet](#a-worker-is-not-allowed-yet)
  - [A worker outside your network can't join](#a-worker-outside-your-network-cant-join)
  - [A worker's folder test fails](#a-workers-folder-test-fails)
- [The graphics card is not used](#the-graphics-card-is-not-used)
- [Sign-in and setup](#sign-in-and-setup)

## Network shares

How to add a share, and every message it can show, is in
[Libraries and network shares](libraries-and-shares.md).

### An NFS share written as an SMB address

**What you see.** You typed an NFS export like `//192.168.1.50/mnt/tank/media`, and **Test connection** says:

> The server refused the connection for //192.168.1.50/mnt as an SMB share. If it's an NFS share, write it as 192.168.1.50:/<the export path>, e.g. 192.168.1.50:/mnt/<pool>/mnt.

or "Couldn't mount //192.168.1.50/mnt as an SMB share." with the same hint.

**Why.** An address that starts with `//`, `\\` or `smb://` is always read as SMB. syp tries an SMB mount of the
share `mnt`, and a NAS that only serves NFS refuses it. The line under the address field already started with "Read as
an SMB share."

**Fix.** Write NFS exports as `server:/path` with the full export path: `192.168.1.50:/mnt/tank/media`. The line
under the field should then start with "Read as an NFS share." Leave **User name** and **Password** empty: "An NFS
share takes no username or password."

The opposite mix-up, an SMB share written as `192.168.1.50:/media`, ends with "If it's an SMB (Windows) share,
write it as //192.168.1.50/<share name>."

### Mount tools are missing

**What you see.**

> This server can't mount SMB shares yet: mount.cifs is missing. Install it with: sudo apt install cifs-utils

or

> This server can't mount NFS shares yet: mount.nfs is missing. Install it with: sudo apt install nfs-common

**Why.** The install script does not install the mount tools, and minimal systems and container images rarely
have them.

**Fix.** On the syp server, run the command from the message, then press **Test connection** again. No restart
is needed.

### Unprivileged containers can't mount shares

**What you see.** In an unprivileged container (for example an unprivileged Proxmox LXC), **Test connection**
fails even though the address, the sign-in and the mount tools are right. The message is usually
"Couldn't mount *address* as *type*.", followed by a hint to try the other form. The hint is wrong here; the
address is fine.

**Why.** The kernel does not let an unprivileged container mount SMB or NFS shares. syp's helper runs as root
inside the container, but that root may not mount network file systems.

**Fix.** Pick one:

- Mount the share on the host, pass the folder into the container as a bind mount, and add it in syp as a
  folder **On this server**. On Proxmox that is a mount point in the container's settings
  (`pct set <id> -mp0 /mnt/media,mp=/mnt/media`).
- Run syp in a virtual machine or a privileged container, where share mounts work.

With a bind mount, check that the syp user in the container can write the folder. Unprivileged containers
shift user numbers, so files that belong to a user on the host may look like `nobody` inside. See
[syp can't write in a folder](#syp-cant-write-in-a-folder).

### The username and password are refused

**What you see.** "The server did not accept the username and password for //192.168.1.50/media as an SMB
share."

**Fix.** Check the user name and password on the NAS. A Windows domain account goes in **User name** as
`DOMAIN\user`. Make sure the account may use this share. If the share allows guests, tick
**Guest (no user name or password)** instead.

### A library says Share not connected

**What you see.** The library's **Status** is **Share not connected**, its panel says
"Share not connected since *time*.", and its jobs wait. **Settings**, **Network shares** shows the share as
**Not connected** with the reason.

**Why.** The share went away: the NAS restarted, the network dropped, or the share was unmounted.

**Fix.** Usually nothing. syp tries to mount the share again every minute and carries on by itself when it
answers. Press **Try again** to try at once. If it stays down, the reason under the share says why; the
[mount errors](libraries-and-shares.md#mount-errors) table explains each one.

### No share helper on this computer

**What you see.**

> This computer has no share helper, so syp can't mount shares here. Mount the share on this computer and add its folder instead.

**Why.** syp couldn't find its root mount helper's socket, `/run/syp/mount.sock`. This happens when syp was
started by hand rather than installed with the install script, or when `syp-mount.socket` is not running.

**Fix.** Run the install script, which sets the helper up (see [Install](install.md)), or check
`systemctl status syp-mount.socket`. syp decides whether it has a helper when it starts, so restart it after
fixing the helper: `sudo systemctl restart syp`. You can also mount the share yourself and add its folder as
**On this server**.

## Folders

### syp can't write in a folder

**What you see.** **Check** in **Add library** says:

> The app can't write in this folder, so converted videos couldn't be saved here. It runs as the user syp: give syp access (for example add syp to this folder's group), or choose a folder outside your home.

or **Settings**, **Health check** says "The folder *path* can't be written: ..." for a library.

**Why.** syp runs as the system user `syp`. It saves converted videos in the library's folders, so it needs
to write there as well as read.

**Fix.** Give the `syp` user access. If the folder belongs to the group `media`:

```sh
sudo usermod -aG media syp
sudo systemctl restart syp
```

Folders inside home folders are often closed to other users; a folder such as `/srv/media` is easier. For a
network share, see [Permissions](libraries-and-shares.md#permissions).

## Workers

How to add and set up workers is in [Workers](workers.md).

### A worker is not allowed yet

**What you see.** On the worker, the install script ends with these two lines (`<server>` is your server's
address):

> Installed. Approve this machine on the server's Workers page. Logs: journalctl -u syp-worker -f. Remove with: sudo syp worker uninstall
>
> Waiting for approval: open http://<server> > Workers > Waiting to join

and its log (`journalctl -u syp-worker -f`) says "join: waiting for this computer to allow it". The worker gets
no work.

**Why.** A new machine can't take work until you allow it on the server.

**Fix.** On the server's web page, open **Workers**. Under **Waiting to join**, press **Allow** next to the
machine. The worker picks this up on its own.

If you pressed **Deny**, the worker is told "This computer was not allowed to join." syp remembers that machine
and refuses it again if it asks again. There is no button to undo a **Deny** yet.

If the server says "Too many machines are waiting to join. Answer one, then try again.", allow or deny the
machines already waiting first.

### A worker outside your network can't join

**What you see.** "This computer only takes workers from its own network over plain HTTP. Use an HTTPS address
from anywhere else."

**Why.** syp serves plain HTTP only, and it takes a worker only from a private address (such as
`192.168.x.x`, `10.x.x.x` or `172.16.x.x` to `172.31.x.x`) that reaches it directly. It also refuses a worker
whose requests come through a proxy, so putting syp behind an HTTPS reverse proxy does not help.

**Fix.** Today a worker can join only from the same local network as the server. The message mentions an HTTPS
address, but syp has no way to serve one yet.

### A worker's folder test fails

**What you see.** On the worker's page, under **Libraries**, the library shows **Failed** and:

> The worker's test file didn't appear in /srv/media. The mapping doesn't point to the same folder.

The **Workers** page says "Not taking work: no library has passed its folder test."

**Why.** When you give a path on the worker for a library, syp checks that it is really the same folder. The
server writes a small test file in the library's folder, and the worker looks for it at its own path. A copy
of the videos on the worker, or a different folder, fails the test. For a library with a path on the worker, the
worker takes its jobs only after that test passed.

Other messages from the same test: "This worker can't open *path*." (the path is missing on the worker),
"This worker can't write *path*.", and "This computer can't write *path*." (the server could not write its
test file).

**Fix.** Pick one:

- Give the worker the same storage: mount the same NAS share on the worker, then type that mount's path in
  **Path on this worker**, press **Save**, then **Test**.
- No shared storage: clear **Path on this worker** and press **Save**. The worker then gets each file sent to it:
  "This computer sends each file to the worker and gets the result back; the worker doesn't need your shares."

## The graphics card is not used

**What you see.** One of these in **Settings**, **Health check**, under **Graphics card**:

- "No graphics card found." The files convert on the processor.
- "The graphics card did not pass the encoder test."
- "The graphics card has not been tested yet."

Or, at the end of the install script: "note: no Intel, AMD or NVIDIA display device was found; syp will use the
processor. A graphics card added later needs this install command run again." An encoder that fails its test
may say "the driver refused".

**Why.** syp uses a card only after a short test encode passes on it. The usual causes:

- In a container, the card's device (`/dev/dri/renderD128`, plus `/dev/nvidia*` for NVIDIA) was not passed in.
- The card was added after the install, so the driver helpers and the `render` and `video` groups were not set
  up for it.
- The driver is missing. The install script never installs an NVIDIA driver, and on Debian 13 the Intel driver
  needs the `non-free` package source.

**Fix.**

1. Make sure the device is there: `ls /dev/dri`. In a container, pass it in first. See
   [Hardware](hardware.md#containers-on-proxmox).
2. Run the install command again. It finds the card, installs what it can, and adds `syp` to the `render` and
   `video` groups. It also restarts syp, which looks for cards when it starts.
3. Press **Test the encoders** (in **Health check**, or on the server's own page under **Workers**).

[Hardware](hardware.md) lists the cards that were tested and what each needs.

## Sign-in and setup

**The page doesn't open.** The install script prints the address when it finishes, for example
`http://192.168.1.10:8484`. syp listens on port 8484 on all addresses. Check that the service runs
(`systemctl status syp`) and that no firewall blocks port 8484. If the install script said "syp did not answer
within 30 seconds", it also printed the last log lines. See [Install](install.md).

**Setup.** The first visit shows **Set up syp**. Choose a **Password** and press **Finish**. The password needs
8 characters or more: "A password needs at least 8 characters and at most 72 bytes." The first person to open
the page sets the password, so finish setup right after you install.

**"That password isn't right."** Type it again. Check the keyboard layout.

**"Too many tries. Wait a minute, then try again."** After 5 wrong passwords within a minute, syp stops
accepting tries from that address for a minute.

**A sign-in link opens the plain Sign in page.** The link's `?token=` is wrong or the token was rotated. syp
takes the token out of the address and shows the **Sign in** page with no message. Make a new token in
**Settings**, **Access**, under **Access token**. A script that sends the token in a header gets
"That token isn't right." instead.

**Signed out on every device.** Changing the password, or pressing **Rotate token**, signs out every other
device. Sign in again.

**Forgotten password.** There is no password reset yet. If you made an access token earlier, open
`http://192.168.1.10:8484/?token=<your token>` to sign in, then set a new password in **Settings**, **Access**,
**Change password**.
