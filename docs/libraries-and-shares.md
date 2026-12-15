# Libraries and network shares

A library is a folder that syp watches for videos. It can be a folder on the server itself, or a folder on a
network share (SMB or NFS) that syp mounts for you.

Each library has its own workflow. Until you pick one, syp finds and counts the videos but converts nothing.
See [Workflows](workflows.md) for that part.

![The Libraries page with two libraries](images/libraries.png)

## Add a library

1. Open **Libraries** and press **Add library**. The **Add library** panel opens on the right.
2. Under **Where the videos are**, pick **On this server** or **Network share**.
3. Say where the folder is:
   - **On this server**: type the path in **Folder**, for example `/srv/media/movies`. Or press **Browse**, open
     folders in the tree (it opens at the folder you typed, or at `/media` when **Folder** is empty), and press **Use this folder**.
   - **Network share**: type the share's address, fill in the sign-in, and press **Test connection**. See
     [Network shares](#network-shares) below.
4. Type a **Name**. For a folder on this server it is filled in from the folder's name, and you can change
   it. For a network share it stays empty, so type one.
5. Optional, for a folder on this server: under **Check this folder**, press **Check**. syp counts the
   videos and their size, and lists anything that would stop the library from working. See
   [The folder check](#the-folder-check).
6. Optional: open **More options · watching** and set **Look for new and changed files** to **Hourly**,
   **Daily** (the default) or **Weekly**.
7. Press **Add library**.

![The Add library panel with a folder on this server](images/library-add.png)

syp starts the first scan at once. The library's own panel then opens, showing **No workflow yet.** Pick one
under **Workflow**, then press **Save**. Until the first scan ends, a few seconds later, the library shows
0 videos and **Last scan** reads **Never**.

If a folder you typed differs from a real one only in capital letters, for example `/srv/Media` for
`/srv/media`, **Add library** offers **Did you mean** *path*? Press it to use that folder. Other typos get no suggestion, and
**Check** only says the folder isn't there.

### What a library's panel shows

Click a library on the **Libraries** page to open its panel:

- the number of **videos**, how many are **waiting**, and how much space was **saved**. Like the **Saved** column
  on the **Libraries** page, it counts only jobs that replaced their original, not files saved next to
  it;
- **Scan now**, which looks for new and changed files at once;
- **Workflow**, with **Edit this workflow** and **New workflow** links;
- **Folder**, with **Change** to pick another folder;
- **Name**;
- **Watching**: **Watch for new files** (turn it off to pause the library) and **Look for new and changed files**;
- **Show its lines in the system log**;
- **Remove library**. syp asks "Stop watching *name*? Files already converted stay as they are." Removing a
  library never deletes videos.

Edits are kept only when you press **Save**.

The **Status** column on the **Libraries** page shows one of: **Watching**, **Scanning**, **Paused**,
**Needs a workflow** or **Share not connected**.

### Rules for a library folder

- Two libraries can't watch the same folder, and one library's folder can't sit inside another's. A file
  belongs to one library only. syp also catches the same folder reached a second way, such as through a link
  or a second mount.
- The folder can't be inside syp's own data folder (`/var/lib/syp`).
- The folder must exist and be a folder, not a file.

## Folders on this server or network shares

| | On this server | Network share |
|---|---|---|
| What you give syp | A path, e.g. `/srv/media` | An address, e.g. `192.168.1.50:/mnt/tank/media` |
| Who mounts it | Nobody, or you, if it is a disk or share you mounted yourself | syp's mount helper |
| Where syp sees it | At that path | Under `/var/lib/syp-shares/<number>` |
| Folder check | Yes | No (the connection test stands in for it) |

A share you already mount yourself, for example in `/etc/fstab`, works as a folder **On this server**. syp
then treats it like any other folder and does not manage the mount.

## Network shares

syp can mount SMB shares (Windows shared folders, and SMB shares on a NAS) and NFS exports. It does this
through a small helper that runs as root, `syp-mount.service`. The install script sets the helper up. See
[Install](install.md).

The server needs the mount tools for the kind of share you use:

- SMB: `mount.cifs`, from the `cifs-utils` package.
- NFS: `mount.nfs`, from the `nfs-common` package.

The install script does not install them. Install the one you need:

```sh
sudo apt install cifs-utils    # for SMB shares
sudo apt install nfs-common    # for NFS shares
```

### Add a library on a share

1. In **Add library**, pick **Network share**.
2. Type the share's address. Below the field, syp says how it reads the address, for example a
   line that starts with "Read as an NFS share." Press **How to write the address** for the forms and where to find the path on a NAS.
3. Fill in the sign-in:
   - SMB with an account: type **User name** and **Password**. For a Windows domain account, type the user
     name as `DOMAIN\user`.
   - SMB without an account: tick **Guest (no user name or password)**.
   - NFS: leave **User name** and **Password** empty. NFS takes neither.
4. Press **Test connection**. syp mounts the share for a moment, checks that its folder answers, and unmounts
   it again. When it works, **Connected** shows beside the button. If it fails, the reason shows at the top of
   the panel. See [Mount errors](#mount-errors).
5. Type a **Name**; it is not filled in for a share. Then press **Add library**.

![The Add library panel with an SMB share address (//192.168.1.50/media)](images/library-share.png)

**Add library** saves the share, mounts it, and adds the library on its folder. If you change the address or
the sign-in after the test, test again. syp refuses with "Test the connection first."

Saved shares are listed in **Settings**, **Network shares**, as **Connected** or **Not connected**, with the
reason. There you can press **Try again** or **Remove**. Removing a share never touches the files on it. A
share that a library still uses can't be removed: "A library uses this share. Remove the library first."

### Address forms

syp reads the address and decides the type from it. These are all the forms it accepts:

| Form | Type | Example |
|---|---|---|
| `//server/share` | SMB | `//192.168.1.50/media` |
| `\\server\share` | SMB | `\\192.168.1.50\media` |
| `smb://server/share` | SMB | `smb://192.168.1.50/media` |
| `server:/export/path` | NFS | `192.168.1.50:/mnt/tank/media` |
| `nfs://server/export/path` | NFS | `nfs://192.168.1.50/mnt/tank/media` |

- A folder inside an SMB share goes at the end: `//192.168.1.50/media/movies`. syp mounts the share
  `//192.168.1.50/media` and the library watches `movies` inside it.
- For NFS, the whole path is mounted, so write the full export path, for example `/mnt/tank/media`, not
  `/mnt`. A folder below it goes at the end: `192.168.1.50:/mnt/tank/media/movies`.
- `server` is an IPv4 address or a host name. IPv6 addresses and port numbers are not supported.
- Folder names can't be `.` or `..`, can't start or end with a space, and can't hold `:` or `\`.

The address alone decides the type. An address with `//`, `\\` or `smb://` is always SMB, so an NFS export
typed as `//192.168.1.50/mnt/tank/media` is tried as an SMB share and fails. Watch the line under the
field.

### Example: an NFS share on TrueNAS

Say a TrueNAS box at `192.168.1.50` has a dataset `tank/media` and syp runs at `192.168.1.10`.

1. On TrueNAS, open **Shares**, then **NFS**, and add a share for the path `/mnt/tank/media`. Allow the
   syp server's address (`192.168.1.10`) to reach it.
2. Decide which user syp writes as. NFS does not map users for syp, so files are read and written as the syp
   user's number (run `id syp` on the server to see it). Either give that number write access to the dataset,
   or, in the NFS share's options on TrueNAS, map all users to an account that may write the dataset.
3. On the syp server, install the NFS tools: `sudo apt install nfs-common`.
4. In syp, open **Add library**, pick **Network share**, and type `192.168.1.50:/mnt/tank/media`. The line under
   the field starts with "Read as an NFS share."
5. Leave **User name** and **Password** empty. Press **Test connection**.
6. Type a **Name**, for example `Media`, then press **Add library**.

To watch only one folder in the dataset, type it at the end: `192.168.1.50:/mnt/tank/media/movies`.

### How syp mounts a share

- The helper mounts each share under `/var/lib/syp-shares/<number>`. The library's folder is that path, or a
  folder inside it.
- Every mount gets `nosuid`, `nodev` and `noexec`. NFS mounts are also `tcp`, `soft`, `timeo=100` and
  `retrans=2`, so a NAS that goes away makes a job fail or wait instead of hanging forever.
- SMB mounts belong to the syp user (files `0660`, folders `0770`).
- The helper only unmounts what it mounted itself. It never touches a mount you made by hand.
- There is no field for other mount options, such as the SMB or NFS version. The mount tools pick them.

When a share drops, its libraries show **Share not connected** and their jobs wait. syp tries to mount it
again every minute and goes on by itself when the share is back. Press **Try again** in the library's panel to
try at once.

### Without the mount helper

When the helper's socket (`/run/syp/mount.sock`) is missing, syp can't mount shares on that computer. This
happens when syp was started by hand instead of by the install script. **Test connection** then says:

> This computer has no share helper, so syp can't mount shares here. Mount the share on this computer and add its folder instead.

Mount the share yourself (for example in `/etc/fstab`) and add its folder with **On this server**.

### Credentials

- The share's password is stored in syp's database, encrypted with AES-256-GCM. The key is
  `/var/lib/syp/secret.key`, readable only by the syp user (mode `0600`). It is the same key that protects the
  access token.
- The password never comes back to the web page. The page only knows whether one is saved.
- To mount, syp hands the password to the root helper over its socket, which only root and the syp user can
  use. The helper writes it to a temporary file in `/run/syp` that only root can read (mode `0600`), passes the
  file's name to `mount.cifs`, and deletes the file when the mount returns. The password never appears on a
  command line.
- A password can't contain line breaks or other control characters, and can be up to 4096 bytes.
- NFS shares have no password. The NAS decides who may mount, usually by the client's address.
- Backups of the database keep the share's password encrypted. The key is not in the backup.

To change a saved share's password, there is no edit field yet. Open **Add library**, type the same address
and **User name** with the new password, press **Test connection**, type any **Name**, and press **Add library**. syp updates the
saved share instead of adding a second one. If a library already uses it, the add itself is then refused with
"Another library already watches this folder. Choose a different folder.", but the new password is kept. If the share
shows **Not connected** in **Settings**, **Network shares**, press **Try again** there; the button shows only
on a share that is not connected.

## Permissions

The install script runs syp as a system user called `syp`, with no home folder and no login. It also adds
`syp` to the `render` and `video` groups, for the graphics card.

syp needs to:

- **read** every folder and video in a library, to scan it;
- **write** in the library's folders, because converted videos are saved there.

The root mount helper does the mounting. Nothing else in syp runs as root.

For a folder on this server, give the syp user access. For example, if your videos belong to the group
`media`:

```sh
sudo usermod -aG media syp
sudo systemctl restart syp
```

Or change the folder's group or permissions to let `syp` read and write it. Folders inside a home folder are
often closed to other users. A folder such as `/srv/media` is easier.

For network shares:

- SMB: the account you give must be able to read and write the share. On the server, the mount belongs to
  the syp user.
- NFS: the NAS must let the syp user's number (`id syp`) read and write, or map all users to an account that
  can. See the [TrueNAS example](#example-an-nfs-share-on-truenas).

## The folder check

**Check** (under **Check this folder**) is for folders on this server. It reads the folder and changes
nothing: "Checking reads the folder only; nothing is queued."

It shows:

- **videos found**: the files with a video extension, in the folder and all folders below it. syp skips
  links, names that start with a dot, and NAS system folders such as `#recycle`, `#snapshot`, `@eaDir`,
  `$RECYCLE.BIN` and `lost+found`.
- **in total**: their combined size.
- any problems, in red:
  - "Another library already watches this folder. Choose a different folder."
  - "This folder is inside the library "*name*". A file can belong to one library only."
  - "This folder contains the library "*name*". A file can belong to one library only."
  - "The app can't write in this folder, so converted videos couldn't be saved here. It runs as the user syp:
    give syp access (for example add syp to this folder's group), or choose a folder outside your home."
    syp tests this by creating a small file and removing it again.
  - "Part of this folder could not be read: *path*."

The check is optional. **Add library** refuses the first three problems on its own. A folder syp can't write
in can still be added, but conversions in it will fail, and **Settings**, **Health check** shows it as a problem.

**Add library** can also answer:

- "The folder *path* does not exist. Choose the folder your videos are in."
- "*path* is a file, not a folder. Choose the folder your videos are in."
- "*path* is inside the app's data folder. Choose a folder for your videos."
- "Give the library a name."

## Mount errors

These are the messages **Test connection**, **Add library** and the **Network shares** list can show. In
them, *address* is the address as syp read it, and *type* is "an SMB share" or "an NFS share".

| Message | What it means |
|---|---|
| "The server did not accept the username and password for *address* as *type*." | Wrong user name or password, or the account may not use this share. |
| "The server has no share at *address* as *type*." | The server answered, but there is no share by that name or path. Check the share name, or the full NFS export path. |
| "The server did not answer for *address* as *type*." | The server can't be reached: wrong address, the NAS is off, a firewall, or the name doesn't resolve. |
| "The server refused the connection for *address* as *type*." | The server is up, but doesn't offer this kind of share. Often an NFS export typed as an SMB address, or the other way round. |
| "Couldn't mount *address* as *type*." | The mount failed for another reason. In a container, see [Troubleshooting](troubleshooting.md#unprivileged-containers-cant-mount-shares). |
| "This server can't mount SMB shares yet: mount.cifs is missing. Install it with: sudo apt install cifs-utils" | Install `cifs-utils` on the syp server. |
| "This server can't mount NFS shares yet: mount.nfs is missing. Install it with: sudo apt install nfs-common" | Install `nfs-common` on the syp server. |
| "The share's mount service did not answer in time." | The mount took longer than the test allows (10 seconds). This is what you usually see, after about 12 seconds, when nothing answers at the address: wrong address, the NAS is off, or a firewall. |
| "The share's mount service is not answering. Try again in a moment." | The mount helper didn't answer. Check `systemctl status syp-mount.socket`. |
| "The share mounted, but its folder did not answer." | The mount worked, but the folder could not be read. |
| "The share worked, but it could not be unmounted. Try again." | The test mount stayed busy. Try again. |
| "The share has no folder named *folder*." | The folder you added after the share's name isn't on the share. |
| "The share did not mount." | The mount command finished, but the share did not show up where syp mounted it. Try again. |
| "The share did not answer in time." | The share took too long to answer. Check the server and the network. |
| "The share could not be mounted: ..." | Another error; the rest of the message gives the detail. |
| "Something this app did not mount is at the share's point, so it was left alone." | Something else is mounted where syp wants to mount the share. syp won't touch it. |
| "This computer has no share helper, so syp can't mount shares here. ..." | See [Without the mount helper](#without-the-mount-helper). |

"no share", "refused" and "Couldn't mount" messages end with a hint to try the other form, for example:

> The server refused the connection for //192.168.1.50/media as an SMB share. If it's an NFS share, write it as 192.168.1.50:/<the export path>, e.g. 192.168.1.50:/mnt/<pool>/media.

Mistakes in the form itself:

| Message | Fix |
|---|---|
| "Type the share's address." | The address is empty. |
| "A share's address looks like //server/share or server:/export." | The address has none of the forms above. |
| "An SMB address looks like //server/share." | The share name is missing. |
| "An NFS address looks like server:/export." | The export path is missing. |
| "The server name in that address can't be used." | The server must be an IPv4 address or a host name. |
| "The folder names in that address can't be used." | See the folder name rules under [Address forms](#address-forms). |
| "The share's address has a character that can't be used." | Remove control characters, such as a pasted line break. |
| "Type the share's password, or tick Guest." | SMB needs a password, or **Guest**. |
| "An NFS share takes no username or password." | Clear **User name** and **Password** for NFS. |
| "That username can't be used." / "That password can't be used." | Remove line breaks or other control characters. |

More fixes for common problems are in [Troubleshooting](troubleshooting.md). For libraries on
[workers](workers.md), each worker needs its own path to the same folder, or syp sends the files to it.
