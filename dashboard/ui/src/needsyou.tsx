import { For, Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import { createResource } from "./resource";
import { api, runCmd } from "./api";
import { capitalized, isMoving, siteIssue, watcherStopped, type App, type MoveState, type Site } from "./apps";
import { Confirm } from "./components";
import { listOf } from "./format";
import type { Advice, Headroom } from "./headroom";
import { jobWords, sideWords, type MoveWords } from "./appmove-words";
import { JobButton, MoveByHandButtons, type AppMoves } from "./appmoves";
import { WaitingRequests, providerName, waitingFor, type createServices } from "./services";
import type { SystemStatus } from "./system";

// The first thing on the home page: what's broken or waiting on a person, each with what to do about it.

type Need = { level: "tight" | "watch"; title: string; detail?: string; action: JSX.Element };

const LinkButton = (props: { href: string; children: JSX.Element }) => <a class="btn btn-secondary btn-sm" href={props.href}>{props.children}</a>;

function siteNeed(app: App, site: Site): Need {
  const name = site.host || site.name;
  if (site.host && !site.live) {
    if (site.refused) return { level: "tight", title: `${name} isn't working`, detail: `${app.name}: ${site.refused}.`, action: <LinkButton href={`/apps/${app.name}/domains`}>See domains</LinkButton> };
    const action = <LinkButton href={`/apps/${app.name}/sync-log`}>See history</LinkButton>;
    if (site.failed) return { level: "tight", title: `${name} didn't go live`, detail: `${capitalized(site.failed)}.`, action };
    return { level: "watch", title: `${name} isn't live yet`, detail: "nook is publishing it now, or finishing earlier changes first. If this doesn't clear, the deploy history says why.", action };
  }
  const action = <LinkButton href={`/apps/${app.name}/sites/${encodeURIComponent(site.name)}/logs`}>See logs</LinkButton>;
  if (site.kind === "cron") return { level: "tight", title: `${name} didn't finish its last run`, detail: `It's part of ${app.name}.`, action };
  if (site.ActiveState === "failed") return { level: "tight", title: `${name} was stopped by an error`, action };
  return { level: "tight", title: `${name} isn't answering`, detail: site.healthError, action };
}

const dataNeed = (app: App): Need => ({ level: "watch", title: `${app.name} is stopped while its data moves to ${providerName(app.dataTo!)}`,
  action: <LinkButton href={`/apps/${app.name}/services`}>See the move</LinkButton> });

function NeedRow(props: { level: Need["level"]; title: string; detail?: string; children: JSX.Element }) {
  return (
    <li class="row">
      <span class={`status-dot status-${props.level}`} aria-hidden="true" />
      <span class="row-main"><span>{props.title}</span><Show when={props.detail}><small>{props.detail}</small></Show></span>
      <span class="row-end">{props.children}</span>
    </li>
  );
}

const levelOf = (words: MoveWords): Need["level"] => (words.tight ? "tight" : "watch");

// Moves of single apps change by the second. Each row is made once for its move, so a live update doesn't close what's open in it.
function MoveNeeds(props: { apps: App[]; moves: AppMoves; after: (done: Promise<unknown>) => void }) {
  return (
    <>
      <For each={props.moves.jobs().map((job) => job.id)}>
        {(id) => (
          <Show when={props.moves.jobs().find((job) => job.id === id)}>
            {(job) => <NeedRow level={levelOf(jobWords(job()))} title={jobWords(job()).title} detail={jobWords(job()).detail}><JobButton job={job()} moves={props.moves} /></NeedRow>}
          </Show>
        )}
      </For>
      <For each={movedByHand(props.apps, props.moves).map((app) => app.name)}>
        {(name) => (
          <Show when={props.apps.find((app) => app.name === name)?.moving}>
            {(moving) => <NeedRow level={levelOf(sideWords(name, moving()))} title={sideWords(name, moving()).title} detail={sideWords(name, moving()).detail}><MoveByHandButtons app={name} moving={moving()} after={props.after} /></NeedRow>}
          </Show>
        )}
      </For>
    </>
  );
}

/** The apps whose move this dashboard doesn't run, so all it can offer is this server's side. */
const movedByHand = (apps: App[], moves: AppMoves) => apps.filter((app) => app.moving && !moves.covers(app.name));

function appNeeds(app: App, after: (done: Promise<unknown>) => void): Need[] {
  if (app.dataTo) return [dataNeed(app)];
  if (isMoving(app)) return []; // MoveNeeds has it
  const needs = app.sites.filter(siteIssue).map((site) => siteNeed(app, site));
  if (watcherStopped(app)) {
    needs.push({ level: "tight", title: `New versions of ${app.name} won't go live`, detail: "nook has stopped watching its files.",
      action: <button class="btn btn-secondary btn-sm" onClick={() => after(runCmd(`Checked ${app.name} again`, `/api/apps/${app.name}/sync`))}>Check now</button> });
  }
  if (app.portsAsk.length) {
    const ports = app.portsAsk.map(String);
    needs.push({ level: "watch", title: `${app.name} wants to use ${ports.length === 1 ? "port" : "ports"} ${listOf(ports)}`, detail: "Anyone on the internet could then reach it there.",
      action: <LinkButton href={`/apps/${app.name}`}>Open {app.name}</LinkButton> });
  }
  return needs;
}

const adviceNeed = (advice: Advice): Need => ({ level: advice.level, title: advice.title, detail: advice.detail,
  action: advice.app ? <LinkButton href={`/apps/${advice.app}`}>Open {advice.app}</LinkButton> : <LinkButton href="/server">See server</LinkButton> });

function systemNeeds(system: SystemStatus): Need[] {
  const needs: Need[] = [];
  const installsThemselves = system.auto && !system.error && !system.packages.some((update) => update.security && update.problem);
  if (system.security && !installsThemselves) {
    needs.push({ level: "tight", title: `${system.security} security ${system.security === 1 ? "fix is" : "fixes are"} waiting for the server`, detail: system.error, action: <LinkButton href="/server">See server</LinkButton> });
  }
  if (system.restart) {
    needs.push({ level: "watch", title: "The server needs a restart", detail: `Your sites will be down for the minute or so it takes. Why: ${system.restartWhy}.`, action: <LinkButton href="/server">See server</LinkButton> });
  }
  return needs;
}

type HeldState = Exclude<MoveState, "serving">;
type Held = Omit<Need, "action"> & { ask: string; otherServerMayRun?: boolean };

const BOTH_RUNNING = "If both run, each ends up with different data.";

const heldBecause: Record<HeldState, Held> = {
  stopping: { level: "watch", title: "Your apps are stopped for the move to your new server", detail: "nook is taking a last backup. If you start them here, the move is called off.", ask: "Call off the move and start your apps here?" },
  stopped: { level: "watch", title: "Your apps are stopped for the move to your new server", detail: "The new server is restoring them. If you start them here, the move is called off.", ask: "Call off the move and start your apps here?" },
  moved: { level: "watch", title: "Your apps moved to your new server", detail: "They're stopped here, and so are this server's backups. When your addresses point to the new server, you can turn this one off.", otherServerMayRun: true, ask: `Turn off the new server first. ${BOTH_RUNNING} Start your apps here?` },
  arriving: { level: "tight", title: "The move to this server hasn't finished", detail: "Your apps start here when the old server says they're stopped there. If the move failed, run its command again.", otherServerMayRun: true, ask: `Turn off the old server first. ${BOTH_RUNNING} Start your apps here?` },
  unknown: { level: "tight", title: "nook keeps your apps stopped", detail: "It can't read its note about a move, so another server may be running them.", otherServerMayRun: true, ask: `Turn off the other server first. ${BOTH_RUNNING} Start your apps here?` },
};

function moveNeed(state: HeldState, after: (done: Promise<unknown>) => void): Need {
  const held = heldBecause[state];
  const start = () => after(runCmd("Your apps are starting here", "/api/move/resume", { otherServerIsOff: !!held.otherServerMayRun }));
  return { ...held, action: <Confirm label="Start apps here" class="btn btn-secondary btn-sm" ask={held.ask} yes="Start apps" onYes={start} /> };
}

const webServerNeed: Need = { level: "tight", title: "Your sites can't be reached", detail: "The web server has stopped.", get action() { return <LinkButton href="/server">See server</LinkButton>; } };

export function NeedsYou(props: { apps: App[]; move?: MoveState; webServerRunning: boolean; headroom?: Headroom; services: ReturnType<typeof createServices>; moves: AppMoves; after: (done: Promise<unknown>) => void }) {
  const [system] = createResource(() => api<SystemStatus>("/api/system"));
  const systemStatus = () => (system.error ? undefined : system());
  // one row for as long as the state stays, so its question isn't closed by the next live update
  const move = createMemo(() => props.move ?? "serving");
  const heldNeed = createMemo(() => { const state = move(); return state === "serving" ? undefined : moveNeed(state, props.after); });
  const appsOrMoveNeeds = () => { const held = heldNeed(); return held ? [held] : props.apps.flatMap((app) => appNeeds(app, props.after)); };
  const needs = () => {
    const status = systemStatus();
    const all = [
      ...(props.webServerRunning ? [] : [webServerNeed]),
      ...appsOrMoveNeeds(),
      ...(props.headroom?.advice ?? []).map(adviceNeed),
      ...(status ? systemNeeds(status) : []),
    ];
    return [...all.filter((need) => need.level === "tight"), ...all.filter((need) => need.level === "watch")];
  };
  const waiting = () => waitingFor(props.services.view());
  const moving = () => props.moves.jobs().length + movedByHand(props.apps, props.moves).length;
  return (
    <Show when={needs().length || moving() || waiting().length}>
      <section class="section needs-you">
        <h2>Needs you</h2>
        <ul class="list">
          <MoveNeeds apps={props.apps} moves={props.moves} after={props.after} />
          <For each={needs()}>{(need) => <NeedRow level={need.level} title={need.title} detail={need.detail}>{need.action}</NeedRow>}</For>
          <WaitingRequests services={props.services} dots />
        </ul>
      </section>
    </Show>
  );
}
