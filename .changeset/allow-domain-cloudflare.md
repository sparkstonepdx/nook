---
"nook": minor
---

Allow a domain sets it up through Cloudflare when a token saved on the server can see the domain's zone: a wildcard certificate for a domain or its subdomains, and A records pointing at the server (DNS only, never replacing a record already there). On by default; `nook-admin grant add --no-cloudflare` or the switch in the sheet leaves it to you.
