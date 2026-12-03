---
"nook": minor
---

A server's own domain and records: setting up a server under this dashboard's address can give it its own wildcard (`*.ADDRESS` pointing at it, a wildcard certificate with this server's Cloudflare token, ADDRESS as its default domain). Any server can add Cloudflare records for the names it serves that don't point at it yet (Domains → Records through Cloudflare, or `nook-admin own-dns on`), never replacing one that's there. The link audit log no longer records a token sent with a request.
