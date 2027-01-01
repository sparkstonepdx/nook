import { For, Show, createEffect, createSignal, onSettled } from "solid-js";
import type { JSX } from "@solidjs/web";
import { createResource } from "../resource";
import { useParams } from "@solidjs/router";
import { api, runCmd } from "../api";
import { AppCharts, refreshTrends } from "../appcharts";
import { SiteBadge, cpuPct, grantLabel, isPreview, mainSiteOf, memoryText, sortedSites, watcherStopped, type App, type Overview, type Site } from "../apps";
import { AccessSheet, DeleteSheet, LimitsSheet, SiteSheet } from "../appsheets";
import { AppBackupSheet, appBackupText } from "../backups";
import { LinkRow, PageHead, useLeave } from "../components";
import { jobWords, sideWords } from "../appmove-words";
import { JobButton, MoveRow, createAppMoves, type AppMoves } from "../appmoves";
import { loadDirectory } from "../directory";
import { readAppDocs } from "../appdocs";
import { ago } from "../format";
import { live } from "../live";
import { parseLine } from "../logview";
import { createServices, providerName, waitingFor } from "../services";
import { AppIcon } from "./Launcher";

const OUTPUT_LINES = 6;

// Everything about one app: how it's doing on the left, what you can change on the right.
export default function AppPage() {
  const params = useParams();
  const leave = useLeave();
  const overview = live<Overview>("overview");
  const moves = createAppMoves();
  const app = () => overview.data()?.apps.find((candidate) => candidate.name === params.app);
  const after = async (done?: Promise<unknown>) => { await done; overview.poke(); };
  const [openSite, setOpenSite] = createSignal("");
  const [sheet, setSheet] = createSignal<"" | "access" | "limits" | "backups" | "delete">("");
  const closeSheet = () => setSheet("");
  refreshTrends();
  onSettled(() => { void loadDirectory(); });

  const mainSite = () => mainSiteOf(app());
  const remove = async () => {
    const name = params.app!;
    const page = location.pathname;
    const done = await runCmd(`Deleted ${name}`, `/api/apps/${name}/delete`, { confirm: name });
    if (done.ok && location.pathname === page) leave("/");
  };

  return (
    <Show when={app()} fallback={<NoApp name={params.app!} moves={moves} loading={!overview.data()} error={overview.error()} />}>
      {(current) => (
        <>
          <PageHead back={{ href: "/", label: "Apps" }} title={<span class="app-title"><AppIcon app={current()} />{current().name}</span>}>
            <Show when={mainSite()}>{(site) => <a class="btn" href={`https://${site().host}`} target="_blank" rel="noopener">Open</a>}</Show>
          </PageHead>
          <Show when={current().moving}>
            {(moving) => <div class="note note-warn app-note"><span>{sideWords(current().name, moving()).title}. {sideWords(current().name, moving()).detail}</span></div>}
          </Show>
          <Show when={current().dataTo}>
            <div class="note note-warn app-note"><span>{current().name} is stopped while its data moves to {providerName(current().dataTo!)}. <a class="link" href={`/apps/${current().name}/services`}>See the move</a></span></div>
          </Show>
          <Show when={watcherStopped(current())}>
            <div class="note note-bad app-note"><span>New versions of {current().name} won't go live, because nook has stopped watching its files. <button class="link" onClick={() => after(runCmd(`Checked ${current().name} again`, `/api/apps/${current().name}/sync`))}>Check now</button></span></div>
          </Show>
          <div class="app-page">
            <div class="app-column">
              <Sites app={current()} onOpen={setOpenSite} />
              <section class="section app-usage">
                <h2>Usage</h2>
                <div class="card"><AppCharts app={current().name} onLimits={() => setSheet("limits")} /></div>
              </section>
              <RecentOutput app={current()} />
            </div>
            <div class="app-column">
              <SetUp app={current()} />
              <LookAfter app={current()} onOpen={setSheet} />
              <section class="section app-ending stack">
                <MoveRow app={current().name} moves={moves} />
                <button class="btn btn-ghost danger remove" onClick={() => setSheet("delete")}>Delete {current().name}</button>
              </section>
            </div>
          </div>

          <SiteSheet app={current().name} site={current().sites.find((site) => site.name === openSite())} onClose={() => setOpenSite("")} after={after} />
          <LimitsSheet app={sheet() === "limits" ? current() : undefined} onClose={closeSheet} after={after} />
          <Access app={current()} open={sheet() === "access"} onClose={closeSheet} after={after} />
          <AppBackupSheet app={current().name} open={sheet() === "backups"} onClose={closeSheet} after={after} />
          <DeleteSheet app={current().name} open={sheet() === "delete"} onClose={closeSheet} onDelete={remove} />
        </>
      )}
    </Show>
  );
}

function NoApp(props: { name: string; moves: AppMoves; loading: boolean; error: string }) {
  return (
    <>
      <PageHead back={{ href: "/", label: "Apps" }} title={props.name} />
      <Show when={props.moves.moved(props.name)}>
        {(job) => <div class="stack app-note"><p>{jobWords(job()).title}. {jobWords(job()).detail}</p><div class="actions-row"><JobButton job={job()} moves={props.moves} /></div></div>}
      </Show>
      <Show when={!props.error} fallback={<div class="note note-bad">{props.error}</div>}>
        <p class="empty">{props.loading ? "Loading…" : `There's no app called ${props.name} on this server.`}</p>
      </Show>
    </>
  );
}

function siteDetail(site: Site): string {
  if (site.kind === "cron") return site.next && site.next !== "n/a" ? `Runs on a schedule. Next: ${site.next}` : "Runs on a schedule";
  if (site.kind === "service") return "Runs in the background";
  return isPreview(site.name) ? "Preview" : "";
}

function Sites(props: { app: App; onOpen: (name: string) => void }) {
  return (
    <section class="section app-sites">
      <h2>Sites</h2>
      <ul class="list">
        <For each={sortedSites(props.app.sites)} fallback={<li class="row"><span class="empty">Nothing published yet. <a class="link" href={`/apps/${props.app.name}/deploy`}>How to publish</a></span></li>}>
          {(site) => (
            <li><button class="row" onClick={() => props.onOpen(site.name)}>
              <span class="row-main"><span>{site.host || site.name}</span><Show when={siteDetail(site)}><small>{siteDetail(site)}</small></Show></span>
              <span class="row-end"><SiteBadge site={site} /><span class="chev">›</span></span>
            </button></li>
          )}
        </For>
      </ul>
      <Show when={props.app.redirects.length}><p class="hint">{props.app.redirects.join(", ")} {props.app.redirects.length === 1 ? "goes" : "go"} to the main address.</p></Show>
    </section>
  );
}

function RecentOutput(props: { app: App }) {
  const running = () => props.app.sites.filter((site) => site.running || site.kind === "cron");
  const site = () => (running().find((candidate) => !isPreview(candidate.name)) ?? running()[0])?.name;
  const [text, setText] = createSignal("");
  const log = live<{ log: string }>("siteLogs", () => (site() ? { app: props.app.name, site: site()! } : undefined), { onAppend: (added) => setText((before) => lastLines(before + added)) });
  createEffect(log.data, (read) => { if (read) setText(lastLines(read.log)); });
  return (
    <Show when={site()}>
      <section class="section app-output">
        <div class="page-head"><h2>Recent output</h2><div class="page-actions"><a class="link" href={`/apps/${props.app.name}/sites/${encodeURIComponent(site()!)}/logs`}>All logs</a></div></div>
        <pre class="output">{text() || "Nothing yet."}</pre>
      </section>
    </Show>
  );
}

const lastLines = (text: string) => text.replace(/\n+$/, "").split("\n").slice(-OUTPUT_LINES).map((line) => parseLine(line).plain).join("\n");

function SheetRow(props: { label: string; onOpen: () => void; children?: JSX.Element }) {
  return <li><button class="row" onClick={props.onOpen}><span class="row-main"><span>{props.label}</span><small>{props.children}</small></span><span class="row-end"><span class="chev">›</span></span></button></li>;
}

function SetUp(props: { app: App }) {
  const services = createServices();
  const [docs] = createResource(() => props.app.name, readAppDocs);
  const view = () => services.view();
  const uses = () => (view()?.bindings ?? []).filter((binding) => binding.app === props.app.name).map((binding) => providerName(binding.provider));
  const serviceText = () => {
    if (waitingFor(view(), props.app.name).length) return "Needs you: it's asking to use another app";
    return uses().length ? `Uses ${[...new Set(uses())].join(", ")}` : "Other apps it uses";
  };
  const base = () => `/apps/${props.app.name}`;
  return (
    <section class="section app-setup">
      <h2>Set up</h2>
      <ul class="list">
        <Show when={docs()?.docs.length}><LinkRow href={`${base()}/docs`} label="Docs">How to use {props.app.name}</LinkRow></Show>
        <LinkRow href={`${base()}/deploy`} label="Deploy">{props.app.changed ? `Last change ${ago(props.app.changed)}` : "Put your code on this app"}</LinkRow>
        <LinkRow href={`${base()}/env`} label="Settings">Passwords and other values it needs</LinkRow>
        <LinkRow href={`${base()}/domains`} label="Domains">{props.app.grants.map(([, kind, name]) => grantLabel(kind, name)).join(", ") || "No addresses allowed yet"}</LinkRow>
        <LinkRow href={`${base()}/services`} label="Services">{serviceText()}</LinkRow>
        <LinkRow href={`${base()}/sync-log`} label="Deploy history">What nook did each time something changed</LinkRow>
      </ul>
    </section>
  );
}

function LookAfter(props: { app: App; onOpen: (sheet: "access" | "limits" | "backups") => void }) {
  const accessText = () => {
    if (props.app.portsAsk.length) return "Needs you: it wants to use ports of its own";
    return props.app.login || props.app.loginApp ? "Only people with a nook login" : "Anyone can open it";
  };
  return (
    <section class="section app-care">
      <h2>Look after</h2>
      <ul class="list">
        <SheetRow label="Access" onOpen={() => props.onOpen("access")}>{accessText()}</SheetRow>
        <SheetRow label="Limits" onOpen={() => props.onOpen("limits")}>{memoryText(props.app.memoryMax || "?")} memory, {cpuPct(props.app.cpu)} CPU</SheetRow>
        <SheetRow label="Backups" onOpen={() => props.onOpen("backups")}>{appBackupText(props.app.name)}</SheetRow>
      </ul>
    </section>
  );
}

type TokenCounts = { issuers: { app: string }[]; tokens: { app: string }[] };

function Access(props: { app: App; open: boolean; onClose: () => void; after: (done?: Promise<unknown>) => void }) {
  // a linked server on an older nook has no tokens page: then there's nothing to say about them
  const [view] = createResource(() => api<TokenCounts>("/api/app-tokens").catch(() => undefined));
  const count = () => (view()?.issuers.some((issuer) => issuer.app === props.app.name) ? view()!.tokens.filter((token) => token.app === props.app.name).length : undefined);
  return <AccessSheet app={props.app} open={props.open} tokens={count()} onClose={props.onClose} after={props.after} />;
}
