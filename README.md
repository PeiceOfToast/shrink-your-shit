# Shrink Your Shit

Being rebuilt on this branch; see ui/ for the interface.

## Install

On a Linux machine, run this as root (a fresh Debian container has no `sudo`), or put `sudo` before `sh`:

```sh
wget -qO- https://github.com/PeiceOfToast/shrink-your-shit/releases/download/rebuild/install.sh | sh
```

Run the same command again after you add a graphics card: the install picks it up. On Debian 13 the Intel graphics driver is in
the main section, so the install needs no apt changes; on Debian 12 it needs non-free enabled first. The install never edits apt sources itself.

Licensed under the terms in [LICENSE](LICENSE).
