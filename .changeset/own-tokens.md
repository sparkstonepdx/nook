---
"nook": minor
---

`"ownTokens": true` (with `"auth"`, in nook.json or a catalog entry): a request whose Authorization isn't one of nook's tokens goes on to the app with it, for apps that hand out tokens of their own, like a registry's install-only tokens. nook's own tokens still never reach the app.
