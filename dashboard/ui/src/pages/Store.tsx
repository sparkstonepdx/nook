import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import { createResource } from "../resource";
import { useLocation, useNavigate, useParams, useSearchParams } from "@solidjs/router";
import { api, attempt, say, type PublicPort } from "../api";
import { capitalized, memoryText } from "../apps";
import { AppNameInput, Field, PageHead, Sheet, StatusBadge, Confirm, useLeave } from "../components";
import { listOf } from "../format";
import { serviceName } from "../services";
import { shownPhase, type Phase } from "../store-phase";
import { JobProgress, jobFor, jobLine, jobs, running, watchJobs } from "../storejobs";

// Requests this page has in flight, so polling runs every second from the click, before the job file exists.
const [busy, setBusy] = createSignal(0);

type EnvField = { key: string; desc?: string; default?: string; secret?: boolean; required?: boolean };
type Image = { path: string; sha256: string; alt?: string; width?: number; height?: number };
type CatalogApp = { versions?: string[]; apt?: { packages: string[] }; serverPackages?: string[]; id: string; name: string; description: string; homepage?: string; repo?: string; license?: string; version: string; kind?: string; site?: string; memory?: string; needs?: string[]; provides?: Record<string, { desc?: string }>; ports?: PublicPort[]; env?: EnvField[]; icon?: Image; screenshots?: Image[]; artifacts?: Record<string, unknown>; catalog: string; catalogName: string; official?: boolean; experimental?: boolean; nook?: string; needsNewerNook?: boolean };
type Row = { app: string; id: string; name: string; version: string; latest: string; available: boolean; experimental?: boolean; needsNook?: string; site: string; policy: string; url?: string; lastError?: string; catalog?: string; catalogName: string; official: boolean; serverPackages?: { name: string; installed: boolean }[] };
type CatalogInfo = { id: string; name: string; repo?: string; url: string; official: boolean; fingerprint: string; apps: number; fetchedAt?: string; error?: string };
type View = { catalog: CatalogApp[]; catalogs: CatalogInfo[]; fetchedAt: string; error?: string; installed: Row[]; taken?: string[] };

function Experimental() {
  return <span class="badge badge-warning" title="It's new, or hasn't been tested much">Experimental</span>;
}

// Where an app comes from: a green check for the official catalog, the catalog's name for any other.
export function Origin(props: { official?: boolean; name: string }) {
  return (
    <Show when={props.official} fallback={<span class="badge badge-warning" title={`From ${props.name}. nook doesn't check its apps.`}>{props.name}</span>}>
      <span class="badge badge-success verified" title="Checked by the people who make nook"><span aria-hidden="true">✓</span> Verified</span>
    </Show>
  );
}

// Catalog images come through the helper, which checks them against the hash the signed index pins.
const imageURL = (a: CatalogApp, i: Image) => `/api/store/image/${encodeURIComponent(a.catalog)}/${i.sha256}`;
const appPath = (a: CatalogApp) => `/store/apps/${encodeURIComponent(a.catalog)}/${encodeURIComponent(a.id)}`;

function AppIcon(props: { app: CatalogApp; big?: boolean }) {
  return (
    <Show when={props.app.icon} fallback={<span class={["app-coin", { big: props.big }]} aria-hidden="true">{props.app.name.slice(0, 1)}</span>}>
      {(i) => <img class={["app-coin", { big: props.big }]} src={imageURL(props.app, i())} alt="" width={props.big ? 64 : 44} height={props.big ? 64 : 44} />}
    </Show>
  );
}

const policyLabel: Record<string, string> = {
  off: "Don't update",
  notify: "Tell me first",
  patch: "Install fixes",
  minor: "Install fixes and features",
  all: "Install everything",
};
const policyHint: Record<string, string> = {
  off: "nook won't look for new versions.",
  notify: "You get a notification when there's a new version, and update it here.",
  patch: "nook installs bug fixes by itself, like 1.2.3 to 1.2.4.",
  minor: "nook installs new versions by itself, except big ones, like 1.9 to 2.0.",
  all: "nook installs every new version by itself. Big ones can change how the app works.",
};

const updatesText: Record<string, string> = {
  off: "doesn't update",
  notify: "tells you about updates",
  patch: "fixes install by themselves",
  minor: "fixes and features install by themselves",
  all: "every update installs by itself",
};

export default function Store() {
  const [refresh, setRefresh] = createSignal(false);
  // the source must be truthy or Solid never fetches: wrap the flag in an object
  const [data, { refetch }] = createResource(() => ({ refresh: refresh() }), (s) => api<View>(`/api/store${s.refresh ? "?refresh=1" : ""}`));
  const [picked, setPicked] = createSignal<CatalogApp | null>(null);
  const [open, setOpen] = createSignal<string | null>(null);
  const installedIDs = () => new Set((data()?.installed ?? []).map((r) => `${r.catalog || "official"}/${r.id}`));
  const loc = useLocation();
  const browsing = () => loc.pathname.startsWith("/store/install");
  const route = useParams();
  const detail = () => loc.pathname.startsWith("/store/apps/") ? data()?.catalog.find((a) => a.catalog === route.catalog && a.id === route.id) : undefined;
  const managing = () => loc.pathname.startsWith("/store/catalogs");
  const [adding, setAdding] = createSignal(false);
  const navigate = useNavigate();
  const leave = useLeave();
  const row = () => data()?.installed.find((r) => r.app === open());
  const pollNow = watchJobs();
  // a job that just finished changes versions and the list: read it again
  const finished = createMemo(() => jobs().filter((j) => j.done).map((j) => j.app + j.updated).join());
  createEffect(finished, () => { void refetch(); }, { defer: true });
  const installing = () => jobs().filter((j) => j.action === "install" && (running(j) || (j.error && !data()?.installed.some((r) => r.app === j.app))));

  // A storefront's "Install on nook" lands here: /store/install?app=ID&catalog=official, or &source=owner/repo
  // for a community catalog, which is offered for adding first.
  const [params, setParams] = useSearchParams();
  const [offer, setOffer] = createSignal<string | null>(null);
  let handled = false;
  createEffect(() => ({ d: data(), app: params.app as string | undefined, source: params.source as string | undefined }), ({ d, app, source }) => {
    if (!d || !app || handled) return;
    handled = true;
    const cat = source ? d.catalogs.find((c) => c.repo?.toLowerCase() === source.toLowerCase() || c.url === source || c.url === `${source.replace(/\/$/, "")}/`) : d.catalogs.find((c) => c.official);
    if (!cat) { setOffer(source!); return; }
    const a = d.catalog.find((x) => x.catalog === cat.id && x.id === app);
    if (a?.needsNewerNook) { navigate(appPath(a), { replace: true }); return; }
    if (a) setPicked(a);
    else say(`${app} isn't in ${cat.official ? "the Store" : cat.name}`, { kind: "error", detail: "Check for new apps, or check the link." });
    setParams({ app: undefined, catalog: undefined, source: undefined }, { replace: true });
  });
  const addOffered = async () => {
    const source = offer()!;
    setOffer(null);
    const ok = await attempt("Couldn't add that catalog", async () => {
      const r = await api<{ name: string; fingerprint: string }>("/api/store/catalogs", { source });
      say(`Added ${r.name}`, { kind: "success", detail: `Its signing key is ${r.fingerprint}.` });
      handled = false;
      setRefresh(true); refetch();
    });
    if (!ok) setParams({ app: undefined, source: undefined }, { replace: true });
  };

  return (
    <Show when={!loc.pathname.startsWith("/store/apps/")} fallback={
      <Show when={detail()} fallback={<Show when={data()}><PageHead title="That app isn't in the Store" back={{ href: "/store/install", label: "Browse" }} /><p class="lede">Go back and check for new apps, or check the link.</p></Show>}>
        {(a) => <>
          <AppDetail app={a()} all={data()?.catalog ?? []} installed={installedIDs().has(`${a().catalog}/${a().id}`)} onInstall={() => setPicked(a())} />
          <InstallSheet app={picked()} onClose={() => setPicked(null)} onDone={() => { refetch(); leave("/store"); }} taken={installedIDs()} used={new Set(data()?.taken ?? [])} poll={pollNow} />
        </>}
      </Show>
    }>
    <>
      <PageHead title="Store">
        <button class="btn btn-ghost btn-sm" onClick={() => { setRefresh(true); refetch(); }}>Check for new apps</button>
      </PageHead>
      <p class="lede">Apps you can put on your server. Each one is kept apart from the others, and if an update doesn't work, nook goes back to the version before it.</p>
      <Show when={data.error || data()?.error}><div class="note note-bad">{String(data.error?.message ?? data()?.error)}</div></Show>

      <nav class="tabs" role="tablist">
        <a href="/store" class={["tab", { "tab-active": loc.pathname === "/store" }]} role="tab">Installed<Show when={data()?.installed.length}> ({data()!.installed.length})</Show></a>
        <a href="/store/install" class={["tab", { "tab-active": browsing() }]} role="tab">Browse</a>
        <a href="/store/catalogs" class={["tab", { "tab-active": managing() }]} role="tab">Catalogs</a>
      </nav>

      <Show when={!browsing() && !managing()}>
        <Show when={installing().length}>
          <ul class="list">
            <For each={installing()}>
              {(j) => (
                <li class="row job-row">
                  <span class="row-main"><span>{j.app}</span><small>{j.name} <span class="mono">{j.to}</span></small></span>
                  <span class="row-end"><Show when={j.error} fallback={<StatusBadge warn>{jobLine(j)}</StatusBadge>}><StatusBadge ok={false} title={j.error}>didn't install</StatusBadge></Show></span>
                </li>
              )}
            </For>
          </ul>
        </Show>
        <Show when={data()?.installed.length} fallback={<Show when={data() && !installing().length}><p class="empty">You haven't installed anything from the Store yet. <a class="link" href="/store/install">Browse apps</a></p></Show>}>
          <ul class="list">
            <For each={data()!.installed}>
              {(r) => (
                <li><button class="row" onClick={() => setOpen(r.app)}>
                  <span class="row-main"><span>{r.app}</span><small>{r.name} <span class="mono">{r.version}</span> · {updatesText[r.policy]}{r.experimental ? " · experimental" : ""}</small></span>
                  <span class="row-end">
                    <Show when={running(jobFor(r.app))} fallback={<>
                      <Origin official={r.official} name={r.catalogName} />
                      <Show when={r.lastError}><StatusBadge ok={false} title={r.lastError}>update failed</StatusBadge></Show>
                      <Show when={r.available}><StatusBadge warn>{r.latest} is out</StatusBadge></Show>
                    </>}><StatusBadge warn>{jobLine(jobFor(r.app)!)}</StatusBadge></Show>
                    <span class="chev">›</span>
                  </span>
                </button></li>
              )}
            </For>
          </ul>
          <p class="hint">To delete an app and its data, open it on Apps.</p>
        </Show>
      </Show>

      <Show when={browsing()}>
        <ul class="list">
          <For each={data()?.catalog} fallback={<Show when={data()}><li class="row"><span class="empty">There are no apps here yet.</span></li></Show>}>
            {(a) => (
              <li><a class="row" href={appPath(a)}>
                <AppIcon app={a} />
                <span class="row-main">
                  <span>{a.name} <Origin official={a.official} name={a.catalogName} /> <Show when={a.experimental}><Experimental /></Show></span>
                  <small>{a.description}</small>
                  <Show when={a.needsNewerNook}><small>Needs nook {a.nook} or newer</small></Show>
                </span>
                <span class="row-end"><Show when={installedIDs().has(`${a.catalog}/${a.id}`)}><span class="badge">Installed</span></Show><span class="chev">›</span></span>
              </a></li>
            )}
          </For>
        </ul>
        <Show when={data()?.fetchedAt}><p class="hint">Last checked for new apps {new Date(data()!.fetchedAt).toLocaleString()}.</p></Show>
      </Show>

      <Show when={managing()}>
        <div class="page-head sub-head">
          <p class="hint">A catalog is a list of apps you can install. The people who make nook check every app in the official one. Anyone can run a community catalog, and nook doesn't check those.</p>
          <div class="page-actions"><button class="btn" onClick={() => setAdding(true)}>Add a catalog</button></div>
        </div>
        <ul class="list">
          <For each={data()?.catalogs}>
            {(c) => (
              <li class="row">
                <span class="row-main">
                  <span>{c.official ? "Official catalog" : c.name} <Origin official={c.official} name="Community" /></span>
                  <small>{c.apps} {c.apps === 1 ? "app" : "apps"} · signing key <span class="mono">{c.fingerprint}</span><Show when={c.repo && !c.official}> · <a class="link" href={`https://github.com/${c.repo}`} target="_blank" rel="noopener">{c.repo}</a></Show></small>
                  <Show when={c.error}><small class="text-error">{c.error}</small></Show>
                </span>
                <span class="row-end">
                  <Show when={!c.official}>
                    <Confirm label="Remove" yes="Remove" ask={(() => {
                      const using = (data()?.installed ?? []).filter((r) => r.catalog === c.id).map((r) => r.app);
                      return `Remove ${c.name}?${using.length ? ` ${listOf(using)} will keep running, but won't get updates.` : ""}`;
                    })()} onYes={async () => {
                      await attempt("Couldn't remove it", async () => { await api(`/api/store/catalogs/${encodeURIComponent(c.id)}/remove`, {}); say(`Removed ${c.name}`, { kind: "success" }); });
                      refetch();
                    }} />
                  </Show>
                </span>
              </li>
            )}
          </For>
        </ul>
      </Show>

      <Sheet open={adding()} title="Add a catalog" onClose={() => setAdding(false)}
        footer={<><button class="btn btn-secondary" onClick={() => setAdding(false)}>Cancel</button><button class="btn" type="submit" form="add-catalog">Add</button></>}>
        <form id="add-catalog" onSubmit={async (e) => {
          e.preventDefault();
          const source = String(new FormData(e.currentTarget).get("source")).trim();
          setAdding(false);
          await attempt("Couldn't add that catalog", async () => {
            const r = await api<{ name: string; fingerprint: string }>("/api/store/catalogs", { source });
            say(`Added ${r.name}`, { kind: "success", detail: `Its signing key is ${r.fingerprint}. Check that with whoever runs it.` });
            setRefresh(true); refetch();
          });
        }}>
          <div class="note note-warn">nook doesn't check what's in a community catalog. Only add one from people you trust.</div>
          <Field label="GitHub repo or web address" hint="Whoever runs the catalog can give you this."><input class="input mono" name="source" required placeholder="owner/nook-catalog" autocomplete="off" /></Field>
        </form>
      </Sheet>

      <Sheet open={!!offer()} title="Add a community catalog?" onClose={() => { setOffer(null); setParams({ app: undefined, source: undefined }, { replace: true }); }}
        footer={<><button class="btn btn-secondary" onClick={() => { setOffer(null); setParams({ app: undefined, source: undefined }, { replace: true }); }}>Cancel</button><button class="btn" onClick={addOffered}>Add and continue</button></>}>
        <div class="stack">
          <p><strong class="mono">{offer()}</strong> isn't one of your catalogs yet. Add it to install this app.</p>
          <div class="note note-warn"><span>It's a community catalog, and nook doesn't check what's in it. Only add it if you trust whoever runs it.</span></div>
        </div>
      </Sheet>
      <InstallSheet app={picked()} onClose={() => setPicked(null)} onDone={() => { refetch(); leave("/store"); }} taken={installedIDs()} used={new Set(data()?.taken ?? [])} poll={pollNow} />
      <InstalledSheet row={row()} onClose={() => setOpen(null)} onDone={() => refetch()} poll={pollNow} />
    </>
    </Show>
  );
}

const kindLabel: Record<string, string> = { web: "A website with its own address", service: "Something your other apps use", cron: "A task that runs on a schedule", runtime: "A language other apps are written in" };

const hasAddress = (app: CatalogApp) => (app.kind || "web") === "web";

// A need's service name without "?" or a version ("email?", "postgres>=16"); a list as "a, b or c".
const serviceOf = (n: string) => n.replace(/[?<>=~^].*$/, "");
const orList = (v?: string[]) => (v?.length ? (v.length > 1 ? `${v.slice(0, -1).join(", ")} or ${v.at(-1)}` : v[0]) : "");
const appLinks = (list: CatalogApp[]) => <For each={list}>{(p, i) => <>{i() ? ", " : ""}<a class="link" href={appPath(p)}>{p.name}</a></>}</For>;

function NeedsNook(props: { name: string; version: string }) {
  return <div class="note note-warn"><span>{props.name} needs nook {props.version} or newer. Update nook first.</span></div>;
}

function AppDetail(props: { app: CatalogApp; all: CatalogApp[]; installed: boolean; onInstall: () => void }) {
  const provided = () => Object.entries(props.app.provides ?? {}).map(([name, p]) => ({ name, desc: p.desc?.replaceAll("{version}", orList(props.app.versions) || props.app.version) }));
  const providers = (need: string) => props.all.filter((x) => x.provides?.[serviceOf(need)]);
  const users = (service: string) => props.all.filter((x) => x.needs?.some((n) => serviceOf(n) === service));
  const a = () => props.app;
  const arches = () => Object.keys(a().artifacts ?? {}).join(", ");
  return (
    <>
      <PageHead title={<span class="app-title"><AppIcon app={a()} big />{a().name}</span>} back={{ href: "/store/install", label: "Browse" }}>
        <button class="btn" disabled={a().needsNewerNook} onClick={props.onInstall}>{props.installed ? "Install another" : "Install"}</button>
      </PageHead>
      <p class="cmd-line"><Origin official={a().official} name={a().catalogName} /> <Show when={a().experimental}><Experimental /></Show> <span class="mono text-secondary">{a().version}</span></p>
      <p class="lede">{a().description}</p>
      <Show when={a().needsNewerNook}><div class="app-note"><NeedsNook name={a().name} version={a().nook!} /></div></Show>
      <Show when={a().screenshots?.length}>
        <ul class="gallery" aria-label="Screenshots">
          <For each={a().screenshots}>
            {(i) => <li><a href={imageURL(a(), i)} target="_blank" rel="noopener"><img src={imageURL(a(), i)} alt={i.alt ?? ""} width={i.width} height={i.height} style={i.width && i.height ? { "--ar": `${i.width} / ${i.height}` } : undefined} loading="lazy" /></a></li>}
          </For>
        </ul>
      </Show>
      <section class="section">
        <h2>Details</h2>
        <dl class="facts card">
          <dt>Kind</dt><dd>{kindLabel[a().kind || "web"]}</dd>
          <Show when={a().license}><dt>License</dt><dd>{a().license}</dd></Show>
          <Show when={a().memory}><dt>Memory</dt><dd>Up to {memoryText(a().memory!)}</dd></Show>
          <Show when={arches()}><dt>Runs on</dt><dd>{arches()}</dd></Show>
          <Show when={a().serverPackages?.length}><dt>Also installs</dt><dd>{listOf(a().serverPackages!)}, from Debian, which every app can use</dd></Show>
          <Show when={a().ports?.length}><dt>Open to the internet</dt><dd>Ports {listOf(a().ports!.map(String))}, as soon as you install it</dd></Show>
        </dl>
      </section>
      <Show when={provided().length}>
        <section class="section">
          <h2>What it gives your other apps</h2>
          <ul class="list">
            <For each={provided()}>{(p) => <li class="row"><span class="row-main"><span>{capitalized(serviceName(p.name))}</span><Show when={p.desc}><small>{capitalized(p.desc!)}</small></Show><Show when={users(p.name).length}><small>Used by {appLinks(users(p.name))}</small></Show></span></li>}</For>
          </ul>
        </section>
      </Show>
      <Show when={a().needs?.length}>
        <section class="section">
          <h2>What it needs</h2>
          <ul class="list">
            <For each={a().needs}>{(n) => <li class="row"><span class="row-main"><span>{capitalized(serviceName(serviceOf(n)))}</span><small>{n.endsWith("?") ? "Optional. " : ""}<Show when={providers(n).length} fallback="No app in the Store provides it yet.">{appLinks(providers(n))} can provide it</Show></small></span></li>}</For>
          </ul>
        </section>
      </Show>
      <Show when={a().env?.length}>
        <section class="section">
          <h2>What it asks you for</h2>
          <ul class="list">
            <For each={a().env}>{(f) => <li class="row"><span class="row-main"><span class="mono">{f.key}</span><small>{f.desc}<Show when={f.default}> · <span class="mono">{f.default}</span> unless you change it</Show></small></span></li>}</For>
          </ul>
        </section>
      </Show>
      <Show when={a().homepage || a().repo}>
        <section class="section">
          <h2>Where it comes from</h2>
          <ul class="list">
            <Show when={a().homepage}><li><a class="row" href={a().homepage} target="_blank" rel="noopener"><span class="row-main"><span>Website</span><small class="mono">{a().homepage!.replace(/^https:\/\//, "")}</small></span><span class="row-end"><span class="chev">↗</span></span></a></li></Show>
            <Show when={a().repo}><li><a class="row" href={a().repo} target="_blank" rel="noopener"><span class="row-main"><span>Source code</span><small class="mono">{a().repo!.replace(/^https:\/\//, "")}</small></span><span class="row-end"><span class="chev">↗</span></span></a></li></Show>
          </ul>
        </section>
      </Show>
    </>
  );
}

// run starts a store request with its progress in the sheet; the request's own output shows if it fails. Once nook
// has it in hand, the job says how it ends.
async function run(path: string, body: unknown, poll: () => void, setPhase: (p: Phase) => void, setOut: (s: string) => void) {
  setPhase("running");
  setOut("");
  setBusy((n) => n + 1);
  poll();
  let r: { ok: boolean; out: string };
  try { r = await api<{ ok: boolean; out: string }>(path, body); } catch (e) { r = { ok: false, out: (e as Error).message }; }
  setBusy((n) => n - 1);
  poll();
  setOut(r.out);
  setPhase(r.ok ? "following" : "failed");
  return r.ok;
}

function InstalledSheet(props: { row?: Row; onClose: () => void; onDone: () => void; poll: () => void }) {
  const [requested, setPhaseNow] = createSignal<Phase>("form");
  const [before, setBefore] = createSignal<string>();
  const [out, setOutNow] = createSignal("");
  const [target, setTarget] = createSignal("");
  const [installingPkgs, setInstallingPkgs] = createSignal(false);
  let session = 0; // a run started before the sheet was closed doesn't write into the next one
  const guard = <T,>(f: (v: T) => void) => { const s = session; return (v: T) => { if (s === session) f(v); }; };
  // an update the daily check started, or one started before the sheet was closed, shows here too, and stays
  // shown once it finishes until the sheet closes
  const job = () => props.row && jobFor(props.row.app);
  const phase = () => shownPhase(requested(), job(), before());
  const [watching, setWatching] = createSignal(false);
  createEffect(() => running(job()), (isRunning) => { if (isRunning) setWatching(true); });
  const close = () => { session++; setPhaseNow("form"); setWatching(false); props.onClose(); };
  const showing = () => phase() !== "form" || watching();
  const ended = () => phase() === "done" || (phase() === "form" && job()?.done && !job()?.error);
  return (
    <Sheet open={!!props.row} title={props.row?.app ?? ""} onClose={close}
      footer={<Show when={showing()}><button class="btn btn-secondary" onClick={close}>{phase() === "running" || running(job()) ? "Hide" : "Close"}</button></Show>}>
      <Show when={props.row}>
        {(r) => (
          <Show when={!showing()} fallback={
            <div class="stack">
              <p class="update-versions"><span class="mono">{job()?.from ?? r().version}</span> <span aria-hidden="true">→</span> <strong class="mono">{job()?.to ?? target()}</strong></p>
              <JobProgress job={requested() !== "form" && job()?.started === before() ? undefined : job()} />
              <Show when={ended()}><p class="note">{r().app} is now on {job()?.to ?? target()}.</p></Show>
              <Show when={requested() === "failed" && out()}><pre class="output">{out()}</pre></Show>
              <Show when={running(job()) || phase() === "running"}><p class="hint">You can close this. It keeps going, and the Store shows how far it is.</p></Show>
            </div>
          }>
          <div class="stack">
            <dl class="facts">
              <dt>App</dt><dd>{r().name}</dd>
              <dt>From</dt><dd><Origin official={r().official} name={r().catalogName} /> <Show when={r().experimental}><Experimental /></Show></dd>
              <dt>Version</dt><dd class="mono">{r().version}<Show when={r().available}> · {r().latest} is out</Show></dd>
              <dt>{r().url ? "Address" : "Site"}</dt><dd><Show when={r().url} fallback={<span class="mono">{r().site}</span>}><a class="link" href={r().url} target="_blank" rel="noopener">{r().site}</a></Show></dd>
              <Show when={r().serverPackages?.length}>
                <dt>Also uses</dt>
                <dd class="pkg-list"><For each={r().serverPackages}>{(p) => <span class={`badge ${p.installed ? "badge-success" : "badge-error"}`}><span class="mono">{p.name}</span> {p.installed ? "installed" : "not installed"}</span>}</For></dd>
              </Show>
            </dl>
            <Show when={r().serverPackages?.some((p) => !p.installed)}>
              <div class="note note-warn"><span>{r().name} needs some Debian packages that aren't on this server.</span></div>
            </Show>
            <Show when={r().available && r().needsNook}><NeedsNook name={`${r().name} ${r().latest}`} version={r().needsNook!} /></Show>
            <Show when={r().lastError}><div class="note note-bad">The last update went wrong. {r().lastError}</div></Show>
            <Field label="Updates" hint={policyHint[r().policy]}>
              <select class="select" onChange={async (e) => {
                const p = e.currentTarget.value;
                await attempt("Couldn't change updates", async () => { await api(`/api/store/${r().app}/policy`, { policy: p }); say(`${r().app} ${updatesText[p]}`, { kind: "success" }); });
                props.onDone();
              }}>
                <For each={Object.keys(policyLabel)}>{(p) => <option value={p} selected={p === r().policy}>{policyLabel[p]}</option>}</For>
              </select>
            </Field>
            <div class="actions-grid">
              <Show when={r().available && !r().needsNook}>
                <button class="btn" onClick={async () => { const a = r().app; setTarget(r().latest); setBefore(jobFor(a)?.started); await run(`/api/store/${a}/update`, {}, props.poll, guard(setPhaseNow), guard(setOutNow)); props.onDone(); }}>Update to {r().latest}</button>
              </Show>
              <Show when={r().serverPackages?.some((p) => !p.installed)}>
                <button class="btn" disabled={installingPkgs()} onClick={async () => {
                  setInstallingPkgs(true);
                  await attempt("Couldn't install the packages", async () => {
                    const res = await api<{ ok: boolean; out: string }>(`/api/store/${r().app}/packages`, {});
                    if (!res.ok) throw new Error(res.out.trim().split("\n").slice(-3).join(" "));
                    say(`${r().app}: packages installed`, { kind: "success" });
                  });
                  setInstallingPkgs(false);
                  props.onDone();
                }}>{installingPkgs() ? "Installing…" : "Install packages"}</button>
              </Show>
              <a class="btn btn-secondary" href={`/apps/${r().app}`}>Settings</a>
            </div>
          </div>
          </Show>
        )}
      </Show>
    </Sheet>
  );
}

function InstallSheet(props: { app: CatalogApp | null; onClose: () => void; onDone: () => void; taken: Set<string>; used: Set<string>; poll: () => void }) {
  const [requested, setPhaseNow] = createSignal<Phase>("form");
  const [before, setBefore] = createSignal<string>();
  const [out, setOutNow] = createSignal("");
  const [name, setName] = createSignal("");
  let session = 0;
  const guard = <T,>(f: (v: T) => void) => { const s = session; return (v: T) => { if (s === session) f(v); }; };
  const finished = () => phase() === "done" || phase() === "failed";
  const close = () => { session++; const ok = phase() === "done"; setPhaseNow("form"); props.onClose(); if (ok) props.onDone(); };
  const [major, setMajor] = createSignal("");
  const pick = () => major() || (props.app?.versions ?? []).slice(-1)[0] || "";
  const job = () => { const j = jobFor(name()); return j && j.action === "install" && j.started !== before() ? j : undefined; };
  const phase = () => shownPhase(requested(), job(), before());
  // an app with majors installs each as its own app: postgres-17
  // another copy of an app (a second PocketBase) gets the first number free for both its app and its site:
  // pocketbase-2 at pocketbase-2.<domain>, then -3, and so on
  const copyNo = (a: CatalogApp) => {
    const site = a.site ?? a.id;
    for (let n = 1; ; n++) {
      const sfx = n === 1 ? "" : `-${n}`;
      const free = !props.used.has(`app:${a.id}${sfx}`) && !props.used.has(`site:${site}${sfx}`) && (n > 1 || !props.taken.has(`${a.catalog}/${a.id}`));
      if (free) return sfx;
    }
  };
  const defaultName = (a: CatalogApp) => (a.versions?.length ? `${a.id}-${pick().replace(".", "-")}` : `${a.id}${copyNo(a)}`);
  const defaultSite = (a: CatalogApp) => (a.versions?.length ? defaultName(a) : `${a.site ?? a.id}${copyNo(a)}`);
  return (
    <Sheet open={!!props.app} title={props.app ? (phase() === "failed" ? `${props.app.name} didn't install` : `Install ${props.app.name}`) : ""} onClose={close}
      footer={<Show when={phase() === "form"} fallback={<button type="button" class="btn btn-secondary" onClick={close}>{finished() ? "Close" : "Hide"}</button>}>
        <button type="button" class="btn btn-secondary" onClick={close}>Cancel</button><button class="btn" type="submit" form="store-install">Install</button>
      </Show>}>
      <Show when={props.app}>
        {(a) => (
          <Show when={phase() === "form"} fallback={
            <div class="stack">
              <p class="update-versions"><strong>{name()}</strong> <span class="mono">{a().version}</span></p>
              <JobProgress job={job()} />
              <Show when={phase() === "done"}><p class="note">{props.app!.name} is installed. You'll find it on Apps as {name()}.</p></Show>
              <Show when={requested() === "failed" && out()}><pre class="output">{out()}</pre></Show>
              <Show when={phase() === "running"}><p class="hint">You can close this. It keeps going, and the Store shows how far it is.</p></Show>
            </div>
          }>
          <form id="store-install" onSubmit={async (e) => {
            e.preventDefault();
            const app = a();
            const f = new FormData(e.currentTarget);
            const env: Record<string, string> = {};
            for (const fld of app.env ?? []) env[fld.key] = String(f.get(`env.${fld.key}`) ?? "");
            const body = { catalog: app.catalog, id: app.id, app: String(f.get("app")), site: String(f.get("site")), policy: String(f.get("policy")), version: app.versions?.length ? pick() : "", set: env };
            setName(body.app);
            setBefore(jobFor(body.app)?.started);
            await run("/api/store/install", body, props.poll, guard(setPhaseNow), guard(setOutNow));
          }}>
            <Show when={a().official} fallback={
              <div class="note note-warn"><span>This is from <strong>{a().catalogName}</strong>, a community catalog. nook doesn't check its apps, so only install it if you trust whoever runs it.</span></div>
            }>
              <p class="cmd-line"><Origin official name="" /> <span class="hint">Checked by the people who make nook.</span></p>
            </Show>
            <Show when={a().experimental}>
              <div class="note note-warn"><span>{a().name} is new, or hasn't been tested much. Don't rely on it for anything important yet.</span></div>
            </Show>
            <p class="hint">{a().description}<Show when={!a().versions?.length}> Version <span class="mono">{a().version}</span>.</Show></p>
            <Show when={a().versions?.length}>
              <Field label="Version" hint="Each version is an app of its own, so you can run two side by side.">
                <select class="select" onChange={(e) => setMajor(e.currentTarget.value)}><For each={[...(a().versions ?? [])].reverse()}>{(v) => <option value={v} selected={v === pick()}>{a().name} {v}</option>}</For></select>
              </Field>
            </Show>
            <div class="field-row">
              <Field label="Name"><AppNameInput class="input mono" name="app" value={defaultName(a())} /></Field>
              <Field label={hasAddress(a()) ? "Address" : "Site name"}><input class="input mono" name="site" value={defaultSite(a())} required /></Field>
            </div>
            <p class="hint">{hasAddress(a()) ? "The address can be one word, which goes under your default domain, or a whole address the app may use." : "It has no web address of its own."}</p>
            <Field label="Updates">
              <select class="select" name="policy"><For each={Object.keys(policyLabel)}>{(p) => <option value={p} selected={p === "minor"}>{policyLabel[p]}</option>}</For></select>
            </Field>
            <For each={a().env}>
              {(fld) => (
                <Field label={fld.key + (fld.required ? " *" : "")} hint={fld.desc}>
                  <input class="input mono" name={`env.${fld.key}`} type={fld.secret ? "password" : "text"} placeholder={fld.default} required={fld.required && !fld.default} autocomplete="off" />
                </Field>
              )}
            </For>
          </form>
          </Show>
        )}
      </Show>
    </Sheet>
  );
}
