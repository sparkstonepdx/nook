# Server notes

Debian VPS. Caddy (reverse proxy + TLS) is the only thing exposed to the internet. Everything else runs through **nook**: each app is a locked-down user with a folder under `/srv/nook/NAME`, and each folder in its `sites/` becomes a site.

## Dashboard

- `https://<server ip>:8443` always works (self-signed certificate): first setup, and the way in if DNS breaks.
- Its own address is set on its Domains page (e.g. `admin.sparkstonepdx.com`).
- New login link: `nook-admin invite`
- Services: `nook-web` (unprivileged dashboard) and `nook-helper` (root, accepts a fixed set of operations from the dashboard only)

## Commands (root)

- `nook-admin create NAME [--repo owner/name] [--memory 256M] [--cpu 50%] [--tasks 256]`: prints the one `NOOK_TOKEN` secret for the repo and a ready deploy workflow
- `nook-admin delete NAME`
- `nook-admin sync NAME | --all` (runs on its own after every deploy)
- `nook-admin grant list` / `nook-admin grant add|rm APP domain|sub|host NAME`
- `nook-admin env set NAME KEY` (prompts), `nook-admin env list NAME [--values]`, `nook-admin env unset NAME KEY`
- `nook-admin update` / `nook-admin update --check`, `nook-admin version`
- `nook-admin certs [list]`, `nook-admin certs set DOMAIN [--provider cloudflare]` (token on stdin), `nook-admin certs rm DOMAIN`, `nook-admin certs plugin cloudflare`, `nook-admin certs upgrade-caddy`

App users (and their deploy keys) only get `nook site deploy|rm|restart|list|logs`. SSH for `nook-*` users is forced through `nook ssh-gate`: an rsync upload into `builds/` and `nook site …`, nothing else.

## Where things live

| What | Where |
|---|---|
| App folders (700, the app's own) | `/srv/nook/NAME/{sites,builds,data}` |
| Settings | `/etc/nook/config` (default domain, server IP, limits), `/etc/nook/dashboard.env`, `/etc/nook/update.env` |
| Which hostnames each app may use | `/etc/nook/grants` |
| Runtime env per app | `/etc/nook/env/NAME.env` (root-only) |
| Deploy public keys | `/etc/ssh/nook-keys/nook-NAME` |
| Logs of running sites | `/var/log/nook/NAME/SITE.log` (rotated hourly at 10 MB) |
| Static copies Caddy serves | `/var/lib/nook/www/NAME/SITE` |
| Dashboard logins | `/var/lib/nook-web/users.json` |
| Generated Caddy config | `/etc/caddy/nook/*.caddy`, `/etc/caddy/nook-dashboard.caddy` (don't edit) |
| Catch-all 404 page | `/etc/caddy/catchall/index.html` (yours to edit) |
| Wildcard certificates | `/etc/nook/certs.json` (which domains), `/etc/nook/dns.env` (DNS API tokens, root-only), `/etc/caddy/nook-tls.caddy`, `/etc/systemd/system/caddy.service.d/nook-dns.conf` |

## Updates

- `nook-admin update` installs the latest signed release (verifies the ed25519 signature and checksums, swaps both binaries, restarts the dashboard; running sites keep running).
- A daily check shows "update available" on the dashboard and in the login message. Put `UPDATE_NOTIFY_URL=https://ntfy.sh/<topic>` (or a Discord/Slack webhook) in `/etc/nook/update.env` to get pinged.
- Optional: `GITHUB_TOKEN=<any read-only token>` in `/etc/nook/update.env` raises GitHub's limit from 60 to 5,000 requests an hour. One GitHub refuses (expired, revoked) is skipped, with a note in the log, so it can't stop updates.

## Caddy

- Main config: `/etc/caddy/Caddyfile` (imports the generated files). Admin API is on a root-only socket, not `localhost:2019`.
- Check / apply: `sudo bash -c 'set -a; . /etc/nook/dns.env; caddy validate --config /etc/caddy/Caddyfile'` then `systemctl reload caddy`. The DNS tokens have to be loaded or the Cloudflare module refuses the config; nook loads them for every validate it runs.
- **Wildcard certificates** (Domains → Certificates): one `*.domain` certificate by DNS challenge instead of one per hostname, so apps and PR previews don't use up Let's Encrypt's 50 a week per domain. The Cloudflare plugin comes in a Caddy build from caddyserver.com that replaces `/usr/bin/caddy` (the old one is kept as `caddy.nook-old`), and the `caddy` package is held (`apt-mark hold caddy`) so apt can't replace it; nook lists newer versions with the system updates, and updating fetches the current build with the same plugins (the old one comes back if it doesn't work). Caddy 2.10+ uses the wildcard for each app's host blocks by itself (there's no option to set; Caddy removed `auto_https prefer_wildcard`). Until a wildcard is issued, the hostnames under it keep their own certificates (`tls force_automate` in their blocks); the helper moves them onto the wildcard within 2 minutes of it appearing in Caddy's store. When Let's Encrypt's weekly limit is reached (Caddy logs a 429 with "retry after"), nook stores that time in `/var/lib/nook/cert-limits.json`, shows it on the Domains page, and stops hosts that don't have a certificate yet from asking for one, so the wildcard is first in line when the limit lifts. Hosts that already have one keep it. The record goes once the wildcard and the nested ones under it are issued. The dashboard address always has `tls force_automate`, and with a token for its domain two issuers: by DNS first (no open ports needed), then the usual way. Changing a token restarts Caddy, since its environment changed.
- Logs: `journalctl -u caddy -f`

## Subduction (optional)

- Install it from the dashboard's Store (Subduction). Data: `/srv/nook/APP/data/subduction`, key `/srv/nook/APP/data/subduction.key` (**back this up**)
- Keyhive identity: the app's own site shows the address, peer id and contact card apps need, each with a Copy.

## System

- Update everything: `apt update && apt upgrade`
- Swap: `/swapfile` (2 GB), check with `swapon --show`
- Memory per app: `systemctl status nook-NAME.slice`
- Firewall: allow 22, 80, 443 (tcp + udp) and 8443
