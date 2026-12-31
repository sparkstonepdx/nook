// Builds nook's website into dist-site/: the pages in site/pages (HTML for landing pages, markdown for guides), the
// docs (README.md) and the changelog (CHANGELOG.md), with the screenshots and logo from docs/. `npm run site` builds
// it; the site workflow deploys it.
import { cpSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { Marked } from "marked";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const out = join(root, "dist-site");
const repo = "https://github.com/sparkstonepdx/nook";
const origin = "https://nook.sparkstonepdx.com";
const catalog = "https://catalog.sparkstonepdx.com";
const defaultImage = "/assets/screens/home-desktop.png";

rmSync(out, { recursive: true, force: true });
mkdirSync(out, { recursive: true });
cpSync(join(root, "site/src"), out, { recursive: true });
for (const p of ["screens", "logo", "how-it-works.svg"]) cpSync(join(root, "docs", p), join(out, "assets", p), { recursive: true });

const slug = (s) => s.toLowerCase().replace(/<[^>]+>|&#?\w+;/g, "").replace(/[^\w\s-]/g, "").trim().replace(/\s+/g, "-");

const escapeAttribute = (text) => text.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;");

const useCases = [
  ["/small-business/", "Small business"],
  ["/managed-server/", "Managed for you"],
  ["/home-server/", "Home server"],
  ["/software-studio/", "Software studio"],
];
const guides = [
  ["/getting-started/", "Getting started"],
  ["/how-to/", "How to"],
  ["/faq/", "FAQ"],
  ["/docs/", "Docs"],
];

// The frame every page shares: head, top bar and footer. path is the page's address, "/faq/".
function layout({ path, title, description, image = defaultImage }, content) {
  const link = ([href, label]) => `<a href="${href}"${path === href ? ' aria-current="page"' : ""}>${label}</a>`;
  const list = (heading, links) => `<div><h2>${heading}</h2><ul>${links.map((l) => `<li>${link(l)}</li>`).join("")}</ul></div>`;
  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>${escapeAttribute(title)}</title>
  <meta name="description" content="${escapeAttribute(description)}">
  <link rel="canonical" href="${origin}${path}">
  <meta property="og:type" content="website">
  <meta property="og:url" content="${origin}${path}">
  <meta property="og:title" content="${escapeAttribute(title)}">
  <meta property="og:description" content="${escapeAttribute(description)}">
  <meta property="og:image" content="${origin}${image}">
  <meta name="theme-color" content="#3b4f9a">
  <link rel="icon" href="/assets/logo/icon.svg" type="image/svg+xml">
  <link rel="stylesheet" href="/style.css">
</head>
<body>
  <header class="bar"><div class="bar-in">
    <a class="brand" href="/"><img src="/assets/logo/icon.svg" alt="">nook</a>
    <nav aria-label="Site">${[["/#uses", "Uses"], ...guides, [catalog, "Apps"], [repo, "GitHub"]].map(link).join("")}</nav>
  </div></header>
${content}
  <footer><div class="wrap">
    ${list("Use it for", useCases)}
    ${list("Learn", guides)}
    ${list("Project", [[catalog, "Apps"], ["/changelog/", "Changelog"], [repo, "GitHub"]])}
    <p>nook, by <a href="https://sparkstonepdx.com">Sparkstone</a></p>
  </div></footer>
</body>
</html>
`;
}

// "key: value" lines between --- lines at the top of a page, then the page.
function readPage(file) {
  const [, head, body] = readFileSync(file, "utf8").match(/^---\n([\s\S]*?)\n---\n([\s\S]*)$/);
  const meta = Object.fromEntries(head.split("\n").map((line) => [line.slice(0, line.indexOf(":")), line.slice(line.indexOf(":") + 1).trim()]));
  return { meta, body };
}

// Markdown as a page with its contents beside it: headings get ids (GitHub's, so #install links keep working) and h2/h3 make the
// contents; links into the repo go to GitHub, and docs/ images to the copies in /assets/.
function guide(meta, src) {
  const toc = [];
  const seen = new Map();
  const md = new Marked({
    renderer: {
      heading({ tokens, depth }) {
        const text = this.parser.parseInline(tokens);
        let id = slug(text);
        const n = seen.get(id) ?? 0;
        seen.set(id, n + 1);
        if (n) id += `-${n}`;
        if (depth === 2 || depth === 3) toc.push({ depth, id, text });
        return `<h${depth} id="${id}">${text}</h${depth}>\n`;
      },
    },
    walkTokens(t) {
      if ((t.type === "image" || t.type === "link") && t.href && !/^(https?:|#|mailto:|\/)/.test(t.href)) {
        t.href = t.href.startsWith("docs/") && t.type === "image" ? "/assets/" + t.href.slice(5) : `${repo}/blob/main/${t.href}`;
      }
    },
  });
  src = src.replace(/src="docs\//g, 'src="/assets/'); // raw <img> tags
  const body = md.parse(src);
  const items = [];
  let open = false;
  for (const h of toc) {
    if (h.depth === 2) {
      if (open) items.push("</ul></li>");
      items.push(`<li><a href="#${h.id}">${h.text}</a><ul>`);
      open = true;
    } else items.push(`<li><a href="#${h.id}">${h.text}</a></li>`);
  }
  if (open) items.push("</ul></li>");
  return layout(meta, `  <div class="docs">
    <details class="toc" open><summary>Contents</summary><ul>${items.join("")}</ul></details>
    <main class="prose">${body}</main>
  </div>
  <script>
    // on a phone the contents start closed; a tap on one closes them again
    const toc = document.querySelector(".toc");
    if (matchMedia("(max-width: 900px)").matches) toc.open = false;
    toc.addEventListener("click", (e) => { if (e.target.closest("a") && matchMedia("(max-width: 900px)").matches) toc.open = false; });
  </script>`);
}

const paths = [];
function write(path, html) {
  mkdirSync(join(out, path), { recursive: true });
  writeFileSync(join(out, path, "index.html"), html);
  paths.push(path);
}

for (const file of readdirSync(join(root, "site/pages"))) {
  const { meta, body } = readPage(join(root, "site/pages", file));
  const [name, extension] = file.split(".");
  const path = name === "index" ? "/" : `/${name}/`;
  const page = { ...meta, path };
  write(path, extension === "md" ? guide(page, body) : layout(page, `  <main>\n${body}  </main>`));
}

// the README's opening (pitch, screenshots, diagram) is for GitHub; the docs start where the reference does
const readme = readFileSync(join(root, "README.md"), "utf8");
const reference = readme.slice(readme.indexOf("\n## Sites and apps"));
write("/docs/", guide({ path: "/docs/", title: "nook docs", description: "The full reference for nook: sites and apps, deploying, services, domains, backups, linked servers and the security model." }, `# nook docs\n${reference}`));
write("/changelog/", guide({ path: "/changelog/", title: "nook changelog", description: "What changed in each release of nook." }, readFileSync(join(root, "CHANGELOG.md"), "utf8")));

writeFileSync(join(out, "404.html"), readFileSync(join(out, "index.html"), "utf8"));
writeFileSync(join(out, "sitemap.xml"), `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
${paths.map((path) => `  <url><loc>${origin}${path}</loc></url>`).join("\n")}
</urlset>
`);
writeFileSync(join(out, "robots.txt"), `User-agent: *\nAllow: /\nSitemap: ${origin}/sitemap.xml\n`);
console.log("built", out);
