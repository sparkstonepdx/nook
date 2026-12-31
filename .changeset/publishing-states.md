---
"nook": minor
---

Publishing keeps track of how far each site is, so nook says "live" only when it is.

- A change that arrives while nook is publishing the same app is no longer forgotten, and a burst of deploys no longer stops nook from watching the app. "Check now" brings a stopped watcher back.
- When the web server doesn't load a change, nook tries again with the next change, or when you press Check now. The dashboard says it isn't live until it is.
- A deploy says it's live after the web server has loaded it, and tells "not yet", "refused" and "failed" apart: `state` in the deploy API, and exit codes 3 (not yet), 2 (refused) and 4 (failed) from `nook site deploy`. The deploy action warns, and doesn't fail, when a site is only waiting its turn.
- The Store keeps an app or an update that's only waiting its turn, instead of deleting it or rolling it back. An update that failed isn't tried again every night when the rollback fails too.
