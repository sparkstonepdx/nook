---
"nook": minor
---

PR previews of a plain site now sit one level under it: `pr-12.blog.example.com` for `blog`, not `blog-pr-12.example.com` (hostname sites already worked this way: `pr-12.client.com`). Previews made before keep their old name until their PR's next deploy or its close, which removes them. With wildcard certificates on, each site with previews gets a `*.blog.example.com` wildcard by itself. The name needs DNS: a wildcard record for the default domain covers it unless the site's own name has a record of its own, and with own DNS records on nook adds it.
