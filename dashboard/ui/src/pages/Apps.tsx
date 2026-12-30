import { For, Show, createSignal } from "solid-js";
import { OtherServersApps, current, sameEntity } from "../links";
import { live } from "../live";
import { A } from "@solidjs/router";
import { api, onServer, server, setResult, type CmdResult } from "../api";
import { StatusBadge, Field, PageHead, Sheet, TokenBox } from "../components";
import { appIssues, type Overview } from "../apps";
import { LimitsSheet } from "../appsheets";
import Server from "./Server";
import Launcher from "./Launcher";
import { refreshTrends } from "../appcharts";
import { ago } from "../format";
import { storedSignal } from "../storage";

// The list shows the apps changed most recently (and any with a problem) until you ask for all of them.
const RECENT = 5;
const ALL_KEY = "nook-all-apps";

export default function Apps() {
  const ov = live<Overview>("overview");
  const data = Object.assign(() => ov.data(), { get error() { return ov.error() ? new Error(ov.error()) : undefined; } });
  const refetch = ov.poke;
  const after = async (p?: Promise<unknown>) => { await p; refetch(); };
  refreshTrends();
  const [creating, setCreating] = createSignal(false);
  const [limits, setLimits] = createSignal<string | null>(null);
  const appOf = (name: string | null | undefined) => data()?.apps.find((a) => a.name === name);
  const [showAll, setShowAll] = storedSignal(ALL_KEY, false);
  const toggleShowAll = () => setShowAll(!showAll());
  const trimmed = () => (data()?.apps.length ?? 0) > RECENT + 1 && !showAll();
  const shown = () => {
    const apps = data()?.apps ?? [];
    if (!trimmed()) return apps;
    const recent = [...apps].sort((a, b) => b.changed - a.changed);
    const keep = new Set([...recent.slice(0, RECENT), ...apps.filter((a) => appIssues(a))].map((a) => a.name));
    return recent.filter((a) => keep.has(a.name));
  };

  return (
    <>
      <PageHead title="Apps" detail={data()?.baseDomain}>
        <button class="btn" onClick={() => setCreating(true)}>New app</button>
      </PageHead>
      <Show when={data.error}><div class="note note-bad">{String(data.error!.message)}</div></Show>
      <Launcher />

      <Show when={data()?.apps.length} fallback={<Show when={data()}><p class="empty">No apps yet.</p></Show>}>
        <Show when={data()!.apps.length > RECENT + 1}><p class="apps-scope">{trimmed() ? "Changed recently" : "All apps"}</p></Show>
        <ul class="list apps">
          <For each={shown()}>
            {(app) => (
              <li><A class="row app-row" href={`/apps/${app.name}`}>
                <span class="row-main">
                  <span class="app-name">{app.name}</span>
                  <small>{app.sites.length} {app.sites.length === 1 ? "site" : "sites"}<Show when={app.changed}> · changed {ago(app.changed)}</Show></small>
                </span>
                <span class="row-end"><Show when={appIssues(app)}>{(issues) => <StatusBadge ok={false}>{issues()} {issues() === 1 ? "problem" : "problems"}</StatusBadge>}</Show><span class="chev">›</span></span>
              </A></li>
            )}
          </For>
        </ul>
        <Show when={(data()?.apps.length ?? 0) > RECENT + 1}>
          <button class="btn btn-ghost btn-sm launcher-more" onClick={toggleShowAll}>{showAll() ? "Show recent" : `Show all ${data()!.apps.length} apps`}</button>
        </Show>
      </Show>

      <OtherServersApps />

      <Show when={data()}>
        <Server caddy={data()!.system.caddy} onLimits={(a) => setLimits(a)} after={after} />
      </Show>

      <Show when={data()}>{(d) => <NewApp open={creating()} defaults={d().defaults} onClose={() => setCreating(false)} onDone={() => refetch()} />}</Show>
      <LimitsSheet app={appOf(limits())} onClose={() => setLimits(null)} after={after} />
    </>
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
        <Field label="Name"><input class="input" name="name" required pattern="[a-z][a-z0-9\-]{1,23}" placeholder="myapp" autocomplete="off" /></Field>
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

