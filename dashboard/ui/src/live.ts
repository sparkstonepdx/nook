import { createEffect, createSignal, createStore, onCleanup, reconcile, type Accessor } from "solid-js";
import { checkAccess, server as acting } from "./api";
import { isLost, nextConnection, retryWait, type ConnectionEvent, type ConnectionState } from "./live-connection";

// Live values over one websocket per tab (internal/web/live.go): subscribe to a topic, get its value now and
// again whenever it changes, until the subscribing component goes. The socket reconnects on its own (1 s, then
// doubling to 15 s) and subscribes again; a subscription the server ended (an error) is tried again in 3 s.

type Msg = { t: string; id: string; data?: unknown; text?: string; error?: string; closed?: boolean };
type Sub = { topic: string; params: Record<string, string>; server: string; onData: (d: any) => void; onAppend?: (t: string) => void; onError: (e: string) => void; onDrop: () => void };

const subs = new Map<string, Sub>();
let sock: WebSocket | undefined;
let waitTimer: ReturnType<typeof setTimeout> | undefined;
let nextId = 1;
let connection: ConnectionState = { name: "idle" }; // not a signal: what's sent next depends on it at once
const [lost, setLost] = createSignal(false, { ownedWrite: true }); // a page subscribes as it's made
/** The connection dropped and couldn't be had back yet, so what's on screen may be old. */
export const connectionLost = lost;
let pagesOpen = 0; // pages that need a login
const reconnected: (() => void)[] = [];
/** fn runs each time the socket comes back after dropping: nook-web restarted (an update, say). */
export const onReconnect = (fn: () => void) => { reconnected.push(fn); };

const send = (m: object) => { if (connection.name === "open") sock!.send(JSON.stringify(m)); };
const subMsg = (id: string, s: Sub) => ({ t: "sub", id, topic: s.topic, params: s.params, server: s.server || undefined });

function moveConnection(event: ConnectionEvent) {
  const before = connection;
  const now = nextConnection(before, event);
  if (now === before) return;
  connection = now;
  setLost(isLost(now));
  clearTimeout(waitTimer);
  if (now.name === "connecting") connect();
  if (now.name === "waiting") waitTimer = setTimeout(() => moveConnection({ name: "wait over", wanted: wanted() }), retryWait(now.failedTries));
  if (now.name === "open") {
    for (const [id, s] of subs) send(subMsg(id, s));
    if (before.name === "connecting" && before.again) for (const fn of reconnected) fn();
  }
  if (before.name === "open") for (const s of subs.values()) s.onDrop();
}

const wanted = () => subs.size > 0 || pagesOpen > 0;

/** Keep the socket for as long as the calling component is there: the server ends it when this login ends. */
export function keepConnected() {
  pagesOpen++;
  moveConnection({ name: "subscribed" });
  onCleanup(() => { pagesOpen--; });
}

function connect() {
  const ws = new WebSocket(`${location.protocol === "https:" ? "wss" : "ws"}://${location.host}/api/ws`);
  sock = ws;
  ws.onopen = () => moveConnection({ name: "opened" });
  ws.onmessage = (e) => {
    let m: Msg;
    try { m = JSON.parse(e.data); } catch { return; }
    const s = subs.get(m.id);
    if (!s) return;
    if (m.t === "data") s.onData(m.data);
    else if (m.t === "append") s.onAppend?.(m.text ?? "");
    else if (m.t === "error") {
      s.onError(m.error ?? "");
      if (m.closed) setTimeout(() => { if (subs.get(m.id) === s) send(subMsg(m.id, s)); }, 3000);
    }
  };
  ws.onclose = () => {
    moveConnection({ name: "closed", wanted: wanted() });
    checkAccess();
  };
}

function subscribe(s: Sub) {
  const id = String(nextId++);
  subs.set(id, s);
  if (connection.name === "open") send(subMsg(id, s));
  else moveConnection({ name: "subscribed" });
  return {
    stop: () => { subs.delete(id); send({ t: "unsub", id }); },
    poke: () => send({ t: "poke", id }),
  };
}

export type Freshness = "loading" | "live" | "stale";

export type Live<T> = {
  data: Accessor<T | undefined>;
  error: Accessor<string>;
  /** Whether what's here is kept up to date: not while the connection is down, or the server can't give it. */
  freshness: Accessor<Freshness>;
  /** Read it again now (after a change made from this tab). */
  poke: () => void;
  /** Subscribe again: a fresh snapshot (a log's status). */
  restart: () => void;
};

/**
 * live, for a list that stays on screen: each new value is merged into the last, matching rows by name, so only what
 * changed is drawn again and a row stays the same row under a finger. arrivals counts the values, for what's worded
 * from the time ("5 min ago") and so goes out of date by itself.
 */
export function liveRows<T extends object>(topic: string, params?: () => Record<string, string>): Live<T> & { arrivals: Accessor<number> } {
  const [held, hold] = createStore<{ value?: object }>({});
  const [arrivals, setArrivals] = createSignal(0);
  const source = live<T>(topic, params, { onValue: (value) => { hold((store) => { if (store.value) reconcile(value, "name")(store.value); else store.value = value; }); setArrivals((count) => count + 1); } });
  return { ...source, data: () => held.value as T | undefined, arrivals };
}

/**
 * A live value. params, when given, is tracked: a change subscribes again, and undefined means none for now.
 * server is the server to read it from: the one being acted on unless given ("" stays "acting on").
 * onAppend gets what's appended to a log.
 */
export function live<T>(topic: string, params?: () => Record<string, string> | undefined, opts: { server?: string; onAppend?: (t: string) => void; onValue?: (value: T) => void } = {}): Live<T> {
  const [data, setData] = createSignal<T>();
  const [error, setError] = createSignal("");
  const [freshness, setFreshness] = createSignal<Freshness>("loading");
  const [gen, setGen] = createSignal(0);
  let cur: ReturnType<typeof subscribe> | undefined;
  createEffect(() => { gen(); return params ? params() : {}; }, (p) => {
    if (!p) return;
    const subscription = subscribe({
      topic, params: p, server: opts.server ?? acting,
      onData: (d) => { setError(""); setFreshness("live"); setData(() => d as T); opts.onValue?.(d as T); },
      onAppend: opts.onAppend,
      onError: (e) => { setError(e); setFreshness("stale"); },
      onDrop: () => setFreshness("stale"),
    });
    cur = subscription;
    return () => { subscription.stop(); cur = undefined; };
  });
  return { data, error, freshness, poke: () => cur?.poke(), restart: () => setGen((g) => g + 1) };
}
