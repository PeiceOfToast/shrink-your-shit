# Workers

A worker is another computer that converts files for your server. Each worker runs its own jobs, so more workers get
more done at once. A worker with a graphics card can use it; see [hardware.md](hardware.md).

The server always has one worker of its own, **This computer**. It takes every library at the same paths as the
server. Every other worker joins over the network, as described below.

![The Workers page with the server and one worker](images/workers.png)

## What a worker needs

- Linux with systemd: Debian 12, Debian 13 or Ubuntu 24.04, on 64-bit x86 (amd64) only. The installer refuses
  anything else, before it changes anything.
- Root, or `sudo`.
- To reach the server over your own network. The server takes workers over plain HTTP only from a private address
  (such as 192.168.x.x or 10.x.x.x) or the same machine. A worker outside your network is not supported; see
  [Not supported yet](#not-supported-yet).
- A machine that is not already a syp server. The installer stops, and changes nothing, on a machine that is one.

## Add a worker

1. On the server's page, open **Workers** and press **Add worker**.
2. The **Add worker** card says "Run this on the new machine. It installs syp and asks to join this server." Under
   it are the line, with a **Copy command** button, and a curl version of it, with **Copy curl command**.
3. Run the line on the other machine. It looks like this, with your server's address at the end. The card's line names
   the server's own version (`releases/download/v0.2.1/...`), so the worker installs the same version as the server:

```sh
wget -nv -O- https://github.com/PeiceOfToast/shrink-your-shit/releases/download/v0.2.1/install.sh | sudo sh -s -- --join 192.168.1.10:8484
```

Already root (a fresh Debian container has no sudo)? Drop sudo: `wget -nv -O- https://github.com/PeiceOfToast/shrink-your-shit/releases/download/v0.2.1/install.sh | sh -s -- --join 192.168.1.10:8484`.
Prefer curl? `curl -fsSL https://github.com/PeiceOfToast/shrink-your-shit/releases/download/v0.2.1/install.sh | sudo sh -s -- --join 192.168.1.10:8484`.
`--worker` is the same option as `--join`.

![The Add worker card with its wget and curl lines and their Copy buttons](images/worker-add.png)

The installer runs only once it has downloaded completely, so a failed download runs nothing. It then:

- installs the `syp` program, checked against the release's published `checksums.txt`;
- installs a pinned build of ffmpeg 8 and the libva it needs, each checked against a hash written into the installer
  itself;
- installs the graphics helper packages for the cards it finds (see [hardware.md](hardware.md));
- sets up the `syp-worker` service, which starts on boot and asks the server to join.

It sets up no server on that machine.

Some things to know about the line:

- **Copy command** needs a secure page. If the browser can't copy (common over plain HTTP), the card says "Can't copy
  here. Select the command and copy it."
- The address in the line is the server's own private address, found from its network cards. On a server with more
  than one network (for example a Docker bridge), check that it is the address the worker can reach, and change it
  if not.
- Over plain HTTP the card warns: "This server is reached over plain HTTP, so the request travels unencrypted. Only
  join on a network you trust."
- If the server listens on an IPv6 address, the card shows no line and explains why. Workers join over IPv4: start
  the server with `-listen 0.0.0.0:8484`, which is what the installer sets.

When the installer finishes, it prints:

```
Installed. Approve this machine on the server's Workers page. Logs: journalctl -u syp-worker -f. Remove with: sudo syp worker uninstall
Waiting for approval: open http://192.168.1.10:8484 > Workers > Waiting to join
```

## Waiting to join: Allow or Deny

The machine's request shows on the **Workers** page, under **Waiting to join**, above the list of workers. It shows
whether or not the **Add worker** card is open. Each request shows:

- the machine's own name (its hostname);
- its system and processor, such as `linux/amd64`;
- the graphics encoders it found, such as "NVIDIA NVENC, Processor";
- its syp version, and when it asked.

![Waiting to join, with Allow and Deny](images/worker-waiting.png)

Press **Allow** to add it. The worker gets the next free name, **Worker-001**, **Worker-002** and so on, and starts
taking work once it has a library (see [Libraries on a worker](#libraries-on-a-worker)). Each Allow makes a new
worker; it never takes over an existing one, even one with the same hostname.

Press **Deny** to refuse it. The worker stops, and its log says "This computer was not allowed to join." That machine
stays refused: asking again from it is refused at once. To let it ask again, run
`sudo syp worker uninstall --purge` on it, then run the line again. That gives it a new identity.

Some limits:

- A request that nobody answers goes away after 24 hours. The worker then stops; start it again with
  `sudo systemctl start syp-worker` to send a new request.
- At most 50 requests can wait at once, and one address may send at most 10 in 15 minutes.

## Run the line again

Running the same line again on a worker:

- updates the program, ffmpeg and the graphics helpers, and restarts the service;
- keeps the worker's name and its work folder, so it does not ask to join again. The installer prints "This machine
  was joined as Worker-001 on 192.168.1.10:8484 and is updated";
- picks up a graphics card added since the last run.

To move a worker to another server, run that server's line. It asks the new server to join.

## A worker's page

Click a worker on the **Workers** page to open its page. The list shows each worker's **State** (**Converting**,
**Idle**, **Paused** or **Offline**), **Files at once**, **Encoders**, what it is doing **Now** and **Done today**.

![A worker's page with its encoders](images/worker-detail.png)

On its page:

- **Hours it may work**: tick **Any time**, or set a time range. A range such as 22:00 to 06:00 runs overnight.
- **Encoders**: each encoder family the worker found, with **Works**, **Failing** or **Not tested**, and the formats it
  can write (for example "HEVC ✓ · H.264 ✓ · AV1 ✗"). **Move up** and **Move down** set which one it tries first.
  **Test the encoders** runs the test again. A network worker converts one file at a time.
- **Pause** asks "Finish the files it's on first?": **Finish them** or **Stop now**. **Resume** undoes it.
- **Recent jobs** lists its last jobs, and **System log** opens the server's log for this worker.

Press **Save** after a change.

## Pause every worker

The switch at the top of every page, **Workers on** (on a phone, **On**), pauses all workers at once, **This
computer** and every joined worker. There is no question first.

- Press it to pause: no new job starts anywhere, and the files already running finish. While they finish, it says
  **Workers paused · 2 finishing**, then **Workers paused** (on a phone, **Paused**). Waiting jobs stay waiting.
- Press it again to start them. A worker you paused on its own page stays paused until you press its **Resume**.

The pause is kept by the server, so it still holds after a restart.

## Libraries on a worker

A worker only takes jobs from the libraries you tick for it. Until you tick one, the worker says "Not taking work: no
libraries yet." and the **Workers** page offers **Add a library**.

The **Libraries** section of the worker's page lists every library. For each one you tick, there are two ways for the
worker to get the files.

### Send files (no shared storage)

Leave **Path on this worker** empty. The server sends each file to the worker and gets the result back; the worker
doesn't need your shares. The page says so under the library.

The file waits in the worker's work folder (`/var/lib/syp-worker` by default) while it runs. The worker keeps 2 GiB
free there: below that it says "Not taking work: … free on …, below the … it keeps free." until there is room.

### A shared folder

If the worker can see the library's folder too, for example the same NAS share mounted on both machines, give the
folder's path as the worker sees it in **Path on this worker**. Then:

1. Press **Save**.
2. Press **Test**. The pill shows **Testing…**, then **Works** or **Failed**.

The test checks that both machines see the same folder. The server writes a test file in its folder, and the worker
must find it at the path you gave. The worker then writes a file of its own there, and the server must find that
one. Both files are removed afterwards.

A library with a path takes no jobs until its test passes. If none of the worker's libraries has passed, it says "Not
taking work: no library has passed its folder test." and the page offers **Check its libraries**.

When the test fails, the page says why:

- "This worker can't open /mnt/media." The path does not exist on the worker, or it can't read it.
- "The worker's test file didn't appear in /mnt/tank/media. The mapping doesn't point to the same folder." Both
  folders exist, but they are not the same storage. Copying the files to the same path on the worker is not enough.
- "This worker can't write /mnt/media." The worker can read the folder but not write to it.

Mounting a share on the worker is up to you; syp does not do it there. See
[libraries-and-shares.md](libraries-and-shares.md) for adding shares on the server.

## Updates

When the server runs a different build, the worker updates itself to it:

1. The worker downloads the server's build for its own system and processor, from the server it joined.
2. It checks the build's sha256 against the one the server sends.
3. It replaces its program file and restarts with the same settings.

A normal update waits for the running job to finish. While it waits, the worker's row says "Will update to … after
its job", then "Updating to …".

The update replaces only the `syp` program. To update ffmpeg and the graphics helpers too, run the line again.

A worker whose build is not the server's shows "Not the server's version (…; server is …): update this worker." If
the update fails, the row says "Update failed:" and why, for example when the server has no build for the worker's
system. The worker keeps its current build and tries the same version again after an hour, or as soon as the
server's version changes. When it can't update itself, update it by hand: run the line again.

A server serves its own build: 64-bit x86 (amd64) Linux, the only system Shrink Your Shit runs on. A worker on
anything else gets "Shrink Your Shit runs on 64-bit x86 (amd64) only; this worker is <system>."

A worker built for an older version of the worker protocol is refused by the server. Its running job is stopped and
goes back to the queue, and the worker then updates.

Over plain HTTP, the checksum shows the build was not damaged on the way. It does not show who sent it. syp has no HTTPS
of its own yet, so only join workers on a network you trust.

## Remove a worker

On the **Workers** page or the worker's page, press **Remove**. It asks "Remove Worker-001? It can join again later."
A running job goes back in the queue. You can't remove **This computer**.

The removed worker hears about it on its next call to the server. It deletes its saved credential and stops. To let
it join again, run `sudo systemctl start syp-worker` on it (or run the line again); it sends a new request.

## Uninstall a worker

Choose one of the two commands below and run it on the worker machine. Run only one: `--purge` works only while the
service is still installed.

To remove the worker and everything it made:

```sh
sudo syp worker uninstall --purge
```

This stops and removes the `syp-worker` service, then deletes what the worker made in its work folder: its
credential (`worker.json`), its `encoders` folder and its job folders. The folder itself goes only if nothing else is
in it; anything else is kept and named in the report. `--purge` refuses a folder that is not the worker's own (one
with no `worker.json`), a link, `/`, and relative paths. When it refuses, nothing is removed and the worker keeps
running.

To remove the service but keep the work folder (it holds the worker's credential):

```sh
sudo syp worker uninstall
```

It prints "Kept the work folder /var/lib/syp-worker (it holds the worker's credential). Delete it with --purge, or by
hand." Don't follow the `--purge` part of that hint: the service is gone now, so `sudo syp worker uninstall --purge`
only prints "No syp-worker service is installed." and deletes nothing. Delete the folder by hand instead:

```sh
sudo rm -r /var/lib/syp-worker
```

`/var/lib/syp-worker` is the default. If the worker was installed with `--work <folder>`, delete that folder; the
"Kept the work folder" line names it.

Neither command removes the `syp` program or ffmpeg. Remove the worker on the server's **Workers** page too.

## Logs and exit codes

The worker writes to the system journal:

```sh
journalctl -u syp-worker -f
```

It says when it asks to join, waits, is allowed, resumes, and why it stopped.

Exit code 3 is a final stop. systemd does not restart the worker after it. It means one of these:

- the request was denied, or ran out after 24 hours;
- the server removed the worker, or refused its saved credential;
- the machine has not joined a server;
- the worker could not update to the server's build;
- the server refused plain HTTP from the worker's address.

The log line says what to do. Once it is done, start the worker again:

```sh
sudo systemctl start syp-worker
```

Any other failure, such as a dropped network, restarts the worker after ten seconds.

More fixes are in [troubleshooting.md](troubleshooting.md).

## Not supported yet

- **Linux with systemd only.** The installer and `syp worker install` need systemd, and only Linux builds are
  published. A worker on any other system is not supported. If you build and run one yourself, it does not update
  itself; update it by hand.
- **Workers outside your network.** The server takes workers only over plain HTTP from a private address or the
  same machine. It serves no HTTPS of its own, and it refuses worker calls that come through a proxy (any that adds
  `X-Forwarded-For`, `Forwarded`, `X-Real-IP` or `X-Forwarded-Proto`). The install line also takes only a plain
  `host:port`. Today a worker joins only from the same local network as the server.
- **More than one file at a time on a network worker.** Only **This computer** can run several.
- **A machine that is both a server and a worker.**
