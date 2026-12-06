---
"nook": patch
---

Server packages an installed app lists are put in place if they're missing, when nook starts and in the nightly store check, so an app updated before nook knew about `serverPackages` gets them without waiting for its next version. apt waits for another apt run to finish instead of failing.
