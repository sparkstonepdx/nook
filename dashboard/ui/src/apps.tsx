import { StatusBadge } from "./components";
import type { PublicPort } from "./api";
import type { AppMoving } from "./appmove-words";

// An app and its sites, as the server reports them (the "overview" topic), and how the dashboard words their state.

export type Site = { name: string; host: string; running: boolean; live: boolean; refused?: string; failed?: string; port: string; ActiveState?: string; SubState?: string; MainPID?: string; MemoryCurrent?: string; NRestarts?: string; kind: "static" | "web" | "service" | "cron"; schedule?: string; next?: string; last?: string; result?: string; health?: string; healthy?: boolean; checking?: boolean; healthError?: string; strict?: boolean };
export type App = { name: string; changed: number; memory: string; memoryMax: string; cpu: string; tasks: string; tasksMax: string; watcher: string; sites: Site[]; redirects: string[]; grants: string[][]; login: boolean; loginApp: boolean; ports: PublicPort[]; portsAsk: PublicPort[]; moving?: AppMoving; dataTo?: string };
/** Where this server is in a move of everything on it (core/movestate.go). Only "serving" runs its apps here. */
export type MoveState = "serving" | "stopping" | "stopped" | "moved" | "arriving" | "unknown";
export type Overview = { baseDomain: string; apps: App[]; move?: MoveState; system: { free: string; df: string; caddy: string }; defaults: { memory: string; cpu: string; tasks: string } };

export const mb = (v?: string) => (v && /^\d+$/.test(v) ? `${Math.round(Number(v) / 1048576)}M` : "");
export const grantLabel = (k: string, n: string) => (k === "domain" ? `${n} + *.${n}` : k === "sub" ? `*.${n}` : k === "port-domain" || k === "port-host" ? `${n} ports` : n);

// A problem worth opening the app for (not "running" or "activating", which pass by themselves).
/** Published, but nook hasn't got to it yet; nothing is stopping it. */
export const goingLive = (site: Site) => !!site.host && !site.live && !site.refused && !site.failed;

export function siteIssue(s: Site) {
  return (s.host && !s.live) || (s.kind === "cron" && s.last && s.last !== "n/a" && s.result !== "success" && s.ActiveState !== "active" && s.ActiveState !== "activating")
    || (s.running && s.ActiveState === "failed") || s.healthy === false;
}

// The web server still answers while it loads a change.
export const webServerUp = (state: string) => state === "active" || state === "reloading" || state === "refreshing";

/** Stopped by nook while it, or its data, moves: then nothing about its sites is a problem. */
export const isMoving = (app: App) => !!app.moving || !!app.dataTo;
export const watcherStopped = (app: App) => app.watcher !== "active" && !isMoving(app);
export const appIssues = (app: App) => isMoving(app) ? 0 : app.sites.filter(siteIssue).length + (watcherStopped(app) ? 1 : 0);

export const isPreview = (name: string) => /^pr-\d+\./.test(name) || /-pr-\d+$/.test(name);

/** The site an app is opened at: its first working address that isn't a preview. */
export const mainSiteOf = (app?: App) => app?.sites.find((site) => site.host && site.live && !isPreview(site.name));

// What's wrong comes first, then the app's own addresses, then what runs behind them, then previews.
function siteRank(site: Site) {
  if (siteIssue(site)) return 0;
  if (isPreview(site.name)) return 3;
  return site.host ? 1 : 2;
}

export function sortedSites(sites: Site[]) {
  return [...sites].sort((a, b) => siteRank(a) - siteRank(b) || (a.host || a.name).localeCompare(b.host || b.name));
}

type SiteState = { text: string; ok?: boolean; warn?: boolean };

export function siteState(site: Site): SiteState {
  if (goingLive(site)) return { text: "going live", warn: true };
  if (site.host && !site.live) return { text: "not working", ok: false };
  if (site.kind === "cron") {
    if (site.ActiveState === "active" || site.ActiveState === "activating") return { text: "running now", warn: true };
    if (!site.last || site.last === "n/a") return { text: "not run yet" };
    return site.result === "success" ? { text: "last run worked", ok: true } : { text: "last run failed", ok: false };
  }
  if (site.ActiveState === "failed") return { text: "stopped by an error", ok: false };
  if (site.healthy === false) return { text: "not answering", ok: false };
  if (site.checking) return { text: "checking", warn: true };
  if (!site.running) return { text: "live", ok: true };
  if (site.ActiveState === "active") return { text: "running", ok: true };
  if (site.ActiveState === "inactive") return { text: "stopped", warn: true };
  return { text: site.ActiveState === "deactivating" ? "stopping" : "starting", warn: true };
}

export function SiteBadge(props: { site: Site }) {
  return <StatusBadge ok={siteState(props.site).ok} warn={siteState(props.site).warn} title={props.site.healthError}>{siteState(props.site).text}</StatusBadge>;
}


// "1s" per second of CPU time = 100%: systemd reports CPUQuotaPerSecUSec as "500ms", "1s", "2s" or "infinity"
export const cpuPct = (q: string) => {
  const m = /^([\d.]+)(ms|s)$/.exec(q || "");
  if (!m) return q === "infinity" ? "no limit" : q || "?";
  return `${Math.round(Number(m[1]) * (m[2] === "s" ? 100 : 0.1))}%`;
};

const units: Record<string, string> = { K: "KB", M: "MB", G: "GB" };
/** "512M" as people write it: "512 MB". */
export const memoryText = (limit: string) => limit.replace(/^(\d+)([KMG])$/, (_, amount, unit) => `${amount} ${units[unit]}`);

export const capitalized = (text: string) => text.slice(0, 1).toUpperCase() + text.slice(1);
