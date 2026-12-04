---
"nook": minor
---

Install tokens: a token that only reads (GET and HEAD) one app's token or login sites, for installing from a registry on a laptop or in another project's CI without a deploy token. Make them on the app's Deploy page or with `nook-admin token create APP --read`. The site gets `X-Nook-Reader`. Token sites' Caddy config now names their app, so the next sync rewrites it.
