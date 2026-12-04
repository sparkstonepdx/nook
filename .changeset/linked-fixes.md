---
"nook": patch
---

Fixes for working across linked servers: live views of another server now work (the dashboard's own process can't reach the network, so the helper relays them; site logs that follow were refused too); requests alike in the same second no longer look like replays to the other server and get it throttled; the server being acted on is in the address, so back, reload and links keep it instead of a blank page; New app asks which server it goes on; the footer no longer says "installed, not running yet" for another server.
