---
"nook": patch
---

Own DNS records and logins between linked servers no longer poll: own DNS looks at names when they change and when nook starts, and retries only a name that failed; logins go to linked servers on each change or new link, and a server that couldn't be reached is retried after a minute, backing off to half an hour.
