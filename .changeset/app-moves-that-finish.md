---
"nook": minor
---

Moving an app to another server, or its data to another database, now always gets to an end.

- A move of an app goes on when you close the page, when a server restarts and when the servers can't reach each other for a while, however long the backup takes. Before, a move of over 10 minutes could leave the app stopped, or running on both servers.
- The old copy is deleted only when the app works on the new server. If it doesn't, it goes back to where it was.
- The home page shows how far a move is and lets you call it off. If one of the servers is gone, you can finish the move by hand on the other.
- An app that moves can use the new server's default domain. Before, it stayed off there until you allowed that by hand. A server without a default domain refuses the app before anything stops.
- An app with settings for only one of its sites can be moved. Before, the new server refused it.
- While an app's data moves to another database, nothing starts the app: not a deploy, not a changed setting, not its own scheduled job. Before, what it wrote in that time was lost. If nook restarts during the copy, the app starts again on the data it had.
- Deleting an app also stops its scheduled jobs.

Both servers need this version before an app can move between them.
