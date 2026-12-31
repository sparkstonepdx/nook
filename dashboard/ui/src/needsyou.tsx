import { A } from "@solidjs/router";
import { For, Show, createResource, type JSX } from "solid-js";
import { api, runCmd } from "./api";
import { capitalized, siteIssue, watcherStopped, type App, type Site } from "./apps";
import { listOf } from "./format";
import type { Advice, Headroom } from "./headroom";
import { WaitingRequests, waitingFor, type createServices } from "./services";
import type { SystemStatus } from "./system";

// The first thing on the home page: what's broken or waiting on a person, each with what to do about it.

type Need = { level: "tight" | "watch"; title: string; detail?: string; action: JSX.Element };

const LinkButton = (props: { href: string; children: JSX.Element }) => <A class="btn btn-secondary btn-sm" href={props.href}>{props.children}</A>;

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

function appNeeds(app: App, after: (done: Promise<unknown>) => void): Need[] {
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
  const installsThemselves = system.auto && !system.error;
  if (system.security && !installsThemselves) {
    needs.push({ level: "tight", title: `${system.security} security ${system.security === 1 ? "fix is" : "fixes are"} waiting for the server`, detail: system.error, action: <LinkButton href="/server">See server</LinkButton> });
  }
  if (system.restart) {
    needs.push({ level: "watch", title: "The server needs a restart", detail: `Your sites will be down for the minute or so it takes. Why: ${system.restartWhy}.`, action: <LinkButton href="/server">See server</LinkButton> });
  }
  return needs;
}

const webServerNeed: Need = { level: "tight", title: "Your sites can't be reached", detail: "The web server has stopped.", get action() { return <LinkButton href="/server">See server</LinkButton>; } };

export function NeedsYou(props: { apps: App[]; webServerRunning: boolean; headroom?: Headroom; services: ReturnType<typeof createServices>; after: (done: Promise<unknown>) => void }) {
  const [system] = createResource(() => api<SystemStatus>("/api/system"));
  const systemStatus = () => (system.error ? undefined : system());
  const needs = () => {
    const status = systemStatus();
    const all = [
      ...(props.webServerRunning ? [] : [webServerNeed]),
      ...props.apps.flatMap((app) => appNeeds(app, props.after)),
      ...(props.headroom?.advice ?? []).map(adviceNeed),
      ...(status ? systemNeeds(status) : []),
    ];
    return [...all.filter((need) => need.level === "tight"), ...all.filter((need) => need.level === "watch")];
  };
  const waiting = () => waitingFor(props.services.view.error ? undefined : props.services.view());
  return (
    <Show when={needs().length || waiting().length}>
      <section class="section needs-you">
        <h2>Needs you</h2>
        <ul class="list">
          <For each={needs()}>
            {(need) => (
              <li class="row">
                <span class={`status-dot status-${need.level}`} aria-hidden="true" />
                <span class="row-main"><span>{need.title}</span><Show when={need.detail}><small>{need.detail}</small></Show></span>
                <span class="row-end">{need.action}</span>
              </li>
            )}
          </For>
          <WaitingRequests services={props.services} dots />
        </ul>
      </section>
    </Show>
  );
}
