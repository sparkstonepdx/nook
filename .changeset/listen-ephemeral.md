---
"nook": patch
---

Sites with `"listen": "any"` (CI runners) can listen on port 0 again, so test servers that let the kernel pick a port (`go test`'s `httptest`, `listen :0`) no longer fail with "bind: operation not permitted". systemd's `SocketBindDeny=any` also matched port 0 and an allow rule can't name it, so those units now deny privileged ports and nook's app range instead. Updating nook rewrites the units.
