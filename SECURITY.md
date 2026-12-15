# Security

## Reporting a vulnerability

Report security problems privately. Never put the details in a GitHub issue, a pull request or a discussion.

If the repository's **Security** tab shows a **Report a vulnerability** button, use it: that report is private.

That button is not turned on yet. Until it is:

1. Open a new issue whose only text is "security report, please contact me". Put no details in it: no description,
   no logs, no steps.
2. The maintainer answers in that issue and sets up a private channel with you.
3. Send the details there: what you found, which build (`syp version` prints it, for example
   `syp rebuild-1a2b3c4`), and how to reproduce it.

Please give us time to fix the problem before you talk about it in public.

Fixes go to the newest build only. To get one, run the install line again (see [Install](docs/install.md#update)).

## How syp protects access

syp is meant for a home or office network. Read this before you put it anywhere else.

### Plain HTTP only

syp serves plain HTTP on port 8484, on every address of the machine. It has no HTTPS of its own. Anyone who can see
the network traffic can read the password, the session cookie and the access token as they pass. Keep syp on a
network you trust, and do not forward port 8484 to the internet.

### Set the password straight away

Until the first-run setup is done, there is no password. Anyone who reaches the page first can set it, and the setup
page can list the server's folders (as the `syp` user sees them). Open the page and set the password as soon as the
install finishes.

### The password

- There is one account. Its password is 8 characters or more and at most 72 bytes.
- It is stored as a PBKDF2-HMAC-SHA256 hash with a random salt and 600,000 rounds. The password itself is never
  stored or logged.
- A wrong password waits about a second. Five wrong tries from one address within a minute lock sign-in from that
  address for a minute. Each refused sign-in leaves a warning in the system log with the address, never the password.
- Changing the password (**Settings**, **Access**) signs out every other device.
- There is no "forgot password". Keep it somewhere safe.

### Sessions

- Signing in gives the browser a session cookie: `HttpOnly`, `SameSite=Lax`, and `Secure` only when the request
  came over HTTPS.
- A session lasts 30 days and is renewed each time it is used. **Sign out** ends it.
- The database keeps only a SHA-256 digest of each session, so a copy of the database holds no usable cookie.
- Requests that change something must come from the page itself: they need the page's own header and a same-origin
  request. Others are refused.

### The access token

The access token lets a script or a link sign in without the password. Find it under **Settings**, **Access**
(or **Account**, **Your access tokens**).

- Send it as a header, `Authorization: Bearer <token>`, or open the page with `?token=<token>` once. The `?token=`
  link signs the browser in and then removes the token from the address bar.
- A wrong token is slowed by half a second (a header) or counts as a failed sign-in (a link or the sign-in form).
- The database keeps a SHA-256 digest of the token, and a copy sealed with AES-256-GCM under the key file
  `/var/lib/syp/secret.key` (mode 600), so the page can show it to you again.
- **Rotate token** makes a new one; the old one stops working at once, and every other device is signed out.
- Treat it like the password: it gives full access.

### Other saved secrets

Network-share passwords, and the addresses of notification targets, are sealed with the same key file. Keep
`secret.key` private. The copies that updates leave in `/var/lib/syp.bak-<time>` contain it too.

### Workers

Workers use their own connection and their own tokens. The browser's session and the access token don't work there,
and a worker's token works nowhere else.

- A machine asks to join with the line from the **Workers** page. It gets nothing until you click **Allow** on that
  page. A machine you **Deny** is refused at once if it asks again, and an address that asks too often is refused
  for a while.
- On **Allow**, the worker gets a token. The server keeps only a SHA-256 digest of it. The worker saves it in
  `worker.json` in its work folder (`/var/lib/syp-worker` by default), mode 600.
- **Remove** on the **Workers** page ends a worker's token; if the worker comes back with it, it is told to join
  again.
- Over plain HTTP the server accepts workers only from loopback, private and link-local addresses, and never through
  a proxy that adds a forwarding header. Anything else must use HTTPS, which syp itself does not serve.
- The worker service runs as root on the worker machine.
- A Linux worker updates itself from the server: it downloads the server's build and checks its SHA-256 against the
  one the server sends. Over plain HTTP that shows the file was not damaged on the way; it does not prove who sent
  it.

### The installer

The install line downloads `install.sh` from the GitHub release, and the installer checks each program it downloads
against the release's `checksums.txt` and ffmpeg against a pinned SHA-256. The checksums come from the same release,
so they show a download is complete and unchanged on the way, not who made it. The builds are not signed.

The mount helper (`syp-mount.service`) runs as root, only while a share is being mounted. Its socket accepts only
root and the `syp` user.
