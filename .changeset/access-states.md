---
"nook": patch
---

Taking access away now takes effect at once, and changes that stop half way can be finished.

- When you remove someone, or take away their access to the dashboard, the dashboard pages they have open go to the login page right away, or to their own apps if they keep some. The same happens when a login runs out. A password change they had already sent can't bring their login back, and invites and server link codes they made stop working.
- When you unlink a server, what's open between the two closes right away, and a request that was already on its way can't bring the link back.
- If changing the default domain stops half way, the Server page says so, and you can press Change to finish it. If the web server refuses a new dashboard address, nook keeps the old one.
- Linked servers hear about a new dashboard address however long its certificate takes, and always get the latest one.
- If moving sites to a new wildcard certificate fails, nook tries again.
- People who only have some apps see their apps again. Since 1.73.0 their page was blank.
