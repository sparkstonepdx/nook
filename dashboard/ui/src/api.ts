import { createSignal } from "solid-js";

export type CmdResult = { ok: boolean; code: number; cmd: string; out: string };

export type PublicPort = number | `${number}/udp`;

export class ApiError extends Error {
  constructor(public status: number, message: string) { super(message); }
}

// undefined = not checked yet, null = logged out
export const [user, setUser] = createSignal<string | null | undefined>(undefined);
// admins get the whole dashboard; members only a launcher of their apps' sites
export const [admin, setAdmin] = createSignal(false);
// the apps a member may use; empty for admins, who may use all of them
export const [memberApps, setMemberApps] = createSignal<string[]>([]);
export type Session = { user: string | null; admin?: boolean; apps?: string[] };
export async function loadSession() {
  try {
    const s = await api<Session>("/api/session");
    setAdmin(!!s.admin); setMemberApps(s.apps ?? []); setUser(s.user);
  } catch { setUser(null); }
}

/** The live connection dropped: if that's because this person lost access, take what they had open off the screen. */
export async function checkAccess() {
  const session = await api<Session>("/api/session").catch(() => undefined);
  if (!session) return; // the server can't be reached, which says nothing about access
  setAdmin(!!session.admin); setMemberApps(session.apps ?? []); setUser(session.user);
}

// When a login worked but the browser didn't keep its cookie, why, and the way in that does work. Safari keeps no
// Secure cookie from a page whose certificate it doesn't trust, which is this dashboard at its IP address.
export function unkeptLogin(): string {
  const ip = /^[0-9.]+$/.test(location.hostname) || location.hostname.includes(":");
  return ip
    ? "Your login works, but this browser won't keep a login on a certificate it doesn't trust, and this dashboard at its IP address has a self-signed one. If it's linked, run it from your other server's dashboard (the server picker at the top). Or give it an address on its Domains page from there: its dashboard gets a real certificate and logins stick."
    : `Your login works, but this browser didn't keep it. Check that it allows cookies for ${location.hostname}.`;
}

// Which server the dashboard is acting on: "" for this one, or a linked server's id. It's in the address
// (?server=ID), so back, forward, a reload and a shared link all keep it; every request carries it (X-Nook-Server)
// and this server passes it on. Switching loads the page again, so nothing cached for one server shows for another.
export const server: string = new URLSearchParams(location.search).get("server") ?? "";

/** path with the server being acted on in its address (or without one, for this server). */
export function onServer(path: string, id = server): string {
  const u = new URL(path, location.origin);
  if (id) u.searchParams.set("server", id);
  else u.searchParams.delete("server");
  return u.pathname + u.search + u.hash;
}

export function switchServer(id: string, to = location.pathname) {
  location.assign(onServer(to, id));
}

// on: the server to ask, when it isn't the one being acted on ("" is still that one; use the id for this server)
export async function api<T = any>(path: string, body?: unknown, on?: string): Promise<T> {
  const post = body !== undefined;
  const headers: Record<string, string> = post ? { "content-type": "application/json" } : {};
  const srv = on ?? server;
  if (srv) headers["x-nook-server"] = srv;
  const res = await fetch(path, {
    method: post ? "POST" : "GET",
    headers,
    body: post ? JSON.stringify(body) : undefined,
    credentials: "same-origin",
  });
  const data = await res.json().catch(() => ({}));
  if (res.status === 401 && !path.startsWith("/api/login") && !path.startsWith("/api/invite")) setUser(null);
  if (!res.ok) throw new ApiError(res.status, data.error || res.statusText);
  return data as T;
}

// A command's output, shown in the result sheet.
export type Result = CmdResult & { title: string; warning?: string };
export const [result, setResult] = createSignal<Result | null>(null);

// Notices: one line low on the screen, above the dock. From build-docs: read time is
// about 280 ms a word plus 1.5 s, at least 3.5 s, 5 s with an action, 8 s for a problem, never over 10 s.
export type Notice = { id: number; text: string; detail?: string; kind?: "success" | "warning" | "error"; action?: { label: string; run: () => void } };
export const [notices, setNotices] = createSignal<Notice[]>([]);
let nextId = 1;

export function toastMs(text: string, opts: { bad?: boolean; actions?: boolean } = {}): number {
  const words = text.trim().split(/\s+/).filter(Boolean).length;
  const floor = opts.bad ? 8000 : opts.actions ? 5000 : 3500;
  return Math.min(10_000, Math.max(floor, 1500 + words * 280));
}

export function say(text: string, opts: Omit<Notice, "id" | "text"> = {}) {
  const n = { id: nextId++, text, ...opts };
  setNotices((l) => [...l.slice(-2), n]);
  const ms = toastMs(`${text} ${opts.detail ?? ""}`, { bad: opts.kind === "error", actions: !!opts.action });
  setTimeout(() => dismiss(n.id), ms);
}

// Runs fn, saying `failed` with the error if it throws. True if it worked; fn says its own success.
export async function attempt(failed: string, fn: () => Promise<unknown>): Promise<boolean> {
  try { await fn(); return true; }
  catch (e) { say(failed, { kind: "error", detail: (e as Error).message }); return false; }
}

export const dismiss = (id: number) => setNotices((l) => l.filter((n) => n.id !== id));

// runCmd runs a command on the server. A success says so in a notice, with the output a tap away; a failure,
// or anything with a warning to read, opens the output in a sheet.
export async function runCmd(title: string, path: string, body: unknown = {}, warning?: string) {
  let r: CmdResult;
  try {
    r = await api<CmdResult>(path, body);
  } catch (e) {
    r = { ok: false, code: -1, cmd: "", out: (e as Error).message };
  }
  // a failure doesn't get the success title ("Added the plugin"): the command line under it says what was tried
  const res = { ...r, title: r.ok ? title : "That didn't work", warning };
  if (!r.ok || warning) setResult(res);
  else say(title, { kind: "success", action: r.out.trim() ? { label: "Output", run: () => setResult(res) } : undefined });
  return r;
}
