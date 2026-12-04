---
"nook": patch
---

Setting up a server with its own domain no longer stops at "adding Cloudflare to its Caddy": that restart drops the link's connection, so setup now waits for the new server to answer again with the plugin, and skips adding it when it's there already.
