import { A } from "@solidjs/router";
import { For, Show, createEffect, createSignal, on, onMount } from "solid-js";
import { api, onServer, server, setResult, type CmdResult } from "../api";
import { appIssues, capitalized, goingLive, isMoving, mainSiteOf, siteIssue, siteState, sortedSites, watcherStopped, webServerUp, type App, type Overview } from "../apps";
import { AppNameInput, Field, PageHead, Sheet, TokenBox } from "../components";
import { createAppMoves } from "../appmoves";
import { loadDirectory } from "../directory";
import { ago } from "../format";
import { Meters, type Headroom } from "../headroom";
import { OtherServersApps, current, sameEntity } from "../links";
import { loadOtherPages } from "../laterpages";
import { liveRows } from "../live";
import { NeedsYou } from "../needsyou";
import { createServices, serviceName, waitingFor } from "../services";
import { AppIcon } from "./Launcher";

// The home page: what needs a person first, then every app, with how full the server is beside them.
export default function Apps() {
  const overview = liveRows<Overview>("overview");
  const headroom = liveRows<Headroom>("headroom", () => ({ charts: "none" }));
  const services = createServices();
  const moves = createAppMoves();
  const after = async (done?: Promise<unknown>) => { await done; overview.poke(); };
  const [creating, setCreating] = createSignal(false);
  onMount(loadDirectory);
  const listed = () => !!overview.data();
  createEffect(on(listed, (ready) => { if (ready) loadOtherPages(); }));

  const waitingOn = (app: App) => waitingFor(services.view.error ? undefined : services.view(), app.name).find((request) => !request.optional);
  const needsPerson = (app: App) => appIssues(app) > 0 || app.portsAsk.length > 0 || !!waitingOn(app);
  const sorted = () => [...(overview.data()?.apps ?? [])].sort((a, b) => Number(needsPerson(b)) - Number(needsPerson(a)) || b.changed - a.changed || a.name.localeCompare(b.name));
  const usedBy = (app: App) => new Set((services.view.error ? [] : services.view()?.bindings ?? []).filter((binding) => binding.provider === `app:${app.name}`).map((binding) => binding.app)).size;

  return (
    <>
      <PageHead title="Apps">
        <button class="btn" onClick={() => setCreating(true)}>New app</button>
      </PageHead>
      <Show when={overview.error()}><div class="note note-bad app-note"><span>{overview.error()}</span></div></Show>

      <Show when={overview.data()} fallback={<Show when={!overview.error()}><p class="empty">Loading…</p></Show>}>
        {(data) => (
          <div class="home">
            <div class="home-main">
              <NeedsYou apps={data().apps} move={data().move} webServerRunning={webServerUp(data().system.caddy)} headroom={headroom.data()} services={services} moves={moves} after={after} />
              <section class="section">
                <h2>Your apps</h2>
                <Show when={data().apps.length} fallback={<p class="empty">No apps yet. Make one with New app, or pick one from the <A class="link" href="/store">Store</A>.</p>}>
                  <ul class="app-cards">
                    <For each={sorted()}>{(app) => <AppCard app={app} waitingOn={waitingOn(app)?.interface} usedBy={usedBy(app)} arrivals={overview.arrivals()} />}</For>
                  </ul>
                </Show>
              </section>
              <OtherServersApps />
            </div>
            <section class="section home-server">
              <div class="page-head"><h2>Server</h2><div class="page-actions"><A class="link" href="/server">More</A></div></div>
              <Show when={headroom.data()?.resources.length} fallback={<p class="empty">{headroom.error() || "Measuring…"}</p>}>
                <Meters resources={headroom.data()!.resources} />
              </Show>
            </section>
            <NewApp open={creating()} defaults={data().defaults} onClose={() => setCreating(false)} onDone={after} />
          </div>
        )}
      </Show>
    </>
  );
}

// One app: the card opens its page here, the arrow opens its site.
function AppCard(props: { app: App; waitingOn?: string; usedBy: number; arrivals: number }) {
  const site = () => mainSiteOf(props.app);
  const broken = () => isMoving(props.app) ? undefined : sortedSites(props.app.sites).find((candidate) => siteIssue(candidate) && !goingLive(candidate)) ?? props.app.sites.find(goingLive);
  const onlyWaiting = () => !!broken() && goingLive(broken()!) && !watcherStopped(props.app);
  const problem = () => {
    if (broken()) return capitalized(siteState(broken()!).text);
    if (watcherStopped(props.app)) return "New versions won't go live";
    if (props.waitingOn) return `Needs ${serviceName(props.waitingOn)}`;
    return props.app.portsAsk.length ? "Wants to use ports" : "";
  };
  const detail = () => {
    props.arrivals; // word "Changed 5 min ago" again with each update
    if (props.app.moving) return ["moved", "removing"].includes(props.app.moving.state) ? "Moved to another server" : "Moving";
    if (props.app.dataTo) return "Stopped while its data moves";
    if (props.usedBy) return `Used by ${props.usedBy} ${props.usedBy === 1 ? "app" : "apps"}`;
    return props.app.changed ? `Changed ${ago(props.app.changed)}` : "Nothing published yet";
  };
  return (
    <li class="app-card">
      <AppIcon app={props.app} />
      <span class="app-card-text">
        <A class="app-card-name" href={`/apps/${props.app.name}`}>{props.app.name}</A>
        <small classList={{ "text-error": !!problem() && !onlyWaiting() }}>{problem() || detail()}</small>
      </span>
      <Show when={site()}>
        {(open) => (
          <a class="app-card-open" href={`https://${open().host}`} target="_blank" rel="noopener" aria-label={`Open ${open().host}`} title={open().host}>
            <svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true"><path d="M14 5h5v5M19 5l-8 8M10 6H6a1 1 0 0 0-1 1v11a1 1 0 0 0 1 1h11a1 1 0 0 0 1-1v-4" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" /></svg>
          </a>
        )}
      </Show>
    </li>
  );
}

function NewApp(props: { open: boolean; defaults: Overview["defaults"]; onClose: () => void; onDone: () => void }) {
  const [created, setCreated] = createSignal<{ app: string; token: string; repo: string; on: string } | null>(null);
  // which server it goes on: the one being acted on, or another of yours
  const targets = () => sameEntity();
  const submit = async (e: SubmitEvent) => {
    e.preventDefault();
    const form = e.currentTarget as HTMLFormElement;
    const { on, ...f } = Object.fromEntries(new FormData(form)) as Record<string, string>;
    const target = targets().find((t) => t.id === on);
    const id = !target || target.here ? "" : target.id;
    props.onClose();
    let r: CmdResult & { data?: { token: string; repo: string } };
    try { r = await api("/api/apps", f, id); } catch (x) { r = { ok: false, code: -1, cmd: "", out: (x as Error).message }; }
    if (r.ok && r.data?.token) { form.reset(); setCreated({ app: f.name, token: r.data.token, repo: r.data.repo, on: id }); }
    else setResult({ ...r, title: r.ok ? `Created ${f.name}` : `Couldn't create ${f.name}` });
    props.onDone();
  };
  return (<>
    <Sheet open={!!created()} title={`Created ${created()?.app ?? ""}`} onClose={() => setCreated(null)}
      footer={<><button class="btn btn-secondary" onClick={() => setCreated(null)}>Done</button><Show when={created()?.on !== server} fallback={<A class="btn" href={`/apps/${created()?.app}/deploy`}>Setup instructions</A>}>
        {/* another server: a full load, since the page acts on one server per load */}
        <a class="btn" href={onServer(`/apps/${created()?.app}/deploy`, created()?.on)}>Setup instructions</a>
      </Show></>}>
      <Show when={created()}>{(c) => (
        <div class="stack">
          <TokenBox token={c().token} repo={c().repo} />
          <p class="hint">The rest of the setup is on the app's Deploy page whenever you need it.</p>
        </div>
      )}</Show>
    </Sheet>
    <Sheet open={props.open} title="New app" onClose={props.onClose}
      footer={<><button class="btn btn-secondary" onClick={props.onClose}>Cancel</button><button class="btn" type="submit" form="new-app">Create</button></>}>
      <form id="new-app" onSubmit={submit}>
        <Field label="Name"><AppNameInput class="input" name="name" placeholder="myapp" /></Field>
        <Show when={targets().length > 1}>
          <Field label="Server">
            <select class="select" name="on" value={current()?.id ?? ""}>
              <For each={targets()}>{(t) => <option value={t.id}>{t.name}</option>}</For>
            </select>
          </Field>
        </Show>
        <div class="field-row">
          <Field label="Memory" hint="for all its processes"><input class="input" name="memory" value={props.defaults.memory} required /></Field>
          <Field label="CPU" hint="100% is one core"><input class="input" name="cpu" value={props.defaults.cpu} required /></Field>
          <Field label="Tasks" hint="processes and threads"><input class="input" name="tasks" value={props.defaults.tasks} required /></Field>
        </div>
        <Field label="GitHub repo" hint="Optional. Fills in the gh command and the deploy instructions."><input class="input" name="repo" placeholder="sparkstonepdx/myapp" pattern="[A-Za-z0-9_.\-]+/[A-Za-z0-9_.\-]+" /></Field>
      </form>
    </Sheet>
  </>);
}

