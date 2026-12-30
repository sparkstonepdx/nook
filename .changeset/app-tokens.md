---
"nook": minor
---

Tokens page: nook makes, checks and revokes tokens for apps that ask with `"tokens"` in `nook.json` or a catalog entry. The app says what a token can be for (`app`, `name`, `all`) and names its own scopes, and gets `X-Nook-Token-For` and `X-Nook-Token-Scopes` instead of the token. Reserved names cover things that aren't apps on the server, and no app can be created with one.
