# Reporting bugs

Bugs go to GitHub Issues: [open a new issue](https://github.com/PeiceOfToast/shrink-your-shit/issues/new/choose) and
pick **Bug report**. The form asks for everything below. (The forms are served from the repository's default
branch; if you don't see them, open a plain issue with the same details.)

**Security problems never go in a public issue.** Report them privately on the **Security** tab, with
**Report a vulnerability** ([direct link](https://github.com/PeiceOfToast/shrink-your-shit/security/advisories/new)). See [SECURITY.md](../SECURITY.md).

## 1. Search first

Search the [existing issues](https://github.com/PeiceOfToast/shrink-your-shit/issues?q=is%3Aissue), open and closed.
If yours is already there, add a comment with anything new, or a thumbs-up, instead of filing it again.

## 2. What to include

- **The version.** In the page: **Settings**, **General**, the line that starts with **Version**. On a machine:
  `syp version`, which prints for example `syp rebuild-1a2b3c4`. For a worker problem, run it on the worker too.
- **How you installed it.** The server install line, or the worker line from the **Workers** page.
- **The machine.**
  - Distribution and version, for example Debian 13 or Ubuntu 24.04.
  - Bare metal, a virtual machine, or a container. For a container, say if it is privileged or unprivileged.
  - The graphics card model and its driver version, if a card is involved. `nvidia-smi` shows an NVIDIA driver's;
    `vainfo` shows what Intel and AMD offer.
- **Steps to reproduce.** What you did, click by click, starting from a page you name.
- **What you expected, and what happened instead.**
- **Logs**, with secrets taken out (see below).

## 3. Get the logs

The server runs as the systemd service `syp`. On the server:

```sh
journalctl -u syp --since "1 hour ago" --no-pager
```

For a network share that won't mount, add the mount helper's log:

```sh
journalctl -u syp-mount.service -u syp-mount.socket --since "1 hour ago" --no-pager
```

On a worker machine, the worker runs as `syp-worker`:

```sh
journalctl -u syp-worker --since "1 hour ago" --no-pager
```

Change `"1 hour ago"` to cover when the problem happened.

For a job that went wrong, open the job on the **Jobs** page and go to its **Log** tab. **Copy all** copies the whole
log, and **Download log**, then **.txt**, saves it as a file.

The page also has a system log: **Settings**, then **System log**.

## 4. Take out secrets

Read the logs before you post them, and replace these with `REDACTED`:

- the access token (from **Settings**, **Access**), and any sign-in link with `?token=` in it;
- network-share passwords;
- worker credentials: the `token` in a worker's `worker.json`. Never post that file;
- public IP addresses and host names, if you'd rather not share them. Local addresses such as 192.168.x.x are fine.

## 5. Screenshots

Drag and drop a screenshot into the issue box, or paste it there. Crop out anything private first.

Paste logs as text, not as a picture: text can be searched and copied.

## Ideas

For a new feature, pick **Feature request** on the
[new issue page](https://github.com/PeiceOfToast/shrink-your-shit/issues/new/choose) instead.
