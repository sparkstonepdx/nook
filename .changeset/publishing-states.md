---
"nook": minor
---

Publishing keeps track of how far each site is, so nook says "live" only when it is.

- A change that arrives while nook is publishing the same app is no longer forgotten, and a burst of deploys no longer stops nook from watching the app. "Check now" brings a stopped watcher back.
- When the web server doesn't load a change, nook tries again with the next change, or when you press Check now. The dashboard says it isn't live until it is.
- When nook is stopped in the middle of publishing, by an update or a restart of the server for example, it finishes when it starts again. Before, a site or scheduled job could stay down, or keep running the old version or old settings, until its next change.
- A deploy says it's live after the web server has loaded it, and tells "not yet", "refused" and "failed" apart: `state` in the deploy API, and exit codes 3 (not yet), 2 (refused) and 4 (failed) from `nook site deploy`. The deploy action warns, and doesn't fail, when a site is only waiting its turn.
- A Store update isn't finished until the new version is live and has passed its check, however long nook's earlier changes take, and it goes back if it doesn't work. A restart of nook or the server doesn't lose it. The Store shows it in progress until then. One app that waits doesn't hold up the others.
- An app you install stays installed while it waits its turn, instead of being deleted. A Store update that failed isn't tried again every night when going back fails too.
