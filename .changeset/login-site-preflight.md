---
"nook": minor
---

Web pages on another site can send a token to an app behind Nook's login, when the app takes tokens of its own (`"tokens"` or `"ownTokens"`): the browser's CORS preflight now reaches the app instead of getting a 401.
