import { createEffect, createSignal, createStore, onCleanup, reconcile, type Accessor } from "solid-js";
import { checkAccess, server as acting } from "./api";

// Live values over one websocket per tab (internal/web/live.go): subscribe to a topic, get its value now and
// again whenever it changes, until the subscribing component goes. The socket reconnects on its own (1 s, then
// doubling to 15 s) and subscribes again; a subscription the server ended (an error) is tried again in 3 s.

type Msg = { t: string; id: string; data?: unknown; text?: string; error?: string; closed?: boolean };
type Sub = { topic: string; params: Record<string, string>; server: string; onData: (d: any) => void; onAppend?: (t: string) => void; onError: (e: string) => void };

const subs = new Map<string, Sub>();
let sock: WebSocket | null = null;
let ready = false;
let backoff = 1000;
let nextId = 1;
let dropped = false;
let pagesOpen = 0; // pages that need a login
const reconnected: (() => void)[] = [];
/** fn runs each time the socket comes back after dropping: nook-web restarted (an update, say). */
export const onReconnect = (fn: () => void) => { reconnected.push(fn); };

const send = (m: object) => { if (sock && ready) sock.send(JSON.stringify(m)); };
const subMsg = (id: string, s: Sub) => ({ t: "sub", id, topic: s.topic, params: s.params, server: s.server || undefined });

const wanted = () => subs.size > 0 || pagesOpen > 0;

/** Keep the socket for as long as the calling component is there: the server ends it when this login ends. */
export function keepConnected() {
  pagesOpen++;
  connect();
  onCleanup(() => { pagesOpen--; });
}

function connect() {
  if (sock || !wanted()) return;
  const ws = new WebSocket(`${location.protocol === "https:" ? "wss" : "ws"}://${location.host}/api/ws`);
  sock = ws;
  ws.onopen = () => {
    ready = true;
    backoff = 1000;
    for (const [id, s] of subs) send(subMsg(id, s));
    if (dropped) for (const fn of reconnected) fn();
    dropped = false;
  };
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
    if (ready) dropped = true;
    sock = null;
    ready = false;
    if (wanted()) setTimeout(connect, backoff);
    backoff = Math.min(backoff * 2, 15_000);
    checkAccess();
  };
}

function subscribe(s: Sub) {
  const id = String(nextId++);
  subs.set(id, s);
  if (ready) send(subMsg(id, s));
  else connect();
  return {
    stop: () => { subs.delete(id); send({ t: "unsub", id }); },
    poke: () => send({ t: "poke", id }),
  };
}

export type Live<T> = {
  data: Accessor<T | undefined>;
  error: Accessor<string>;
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
  const [gen, setGen] = createSignal(0);
  let cur: ReturnType<typeof subscribe> | undefined;
  createEffect(() => { gen(); return params ? params() : {}; }, (p) => {
    if (!p) return;
    const subscription = subscribe({
      topic, params: p, server: opts.server ?? acting,
      onData: (d) => { setError(""); setData(() => d as T); opts.onValue?.(d as T); },
      onAppend: opts.onAppend,
      onError: (e) => setError(e),
    });
    cur = subscription;
    return () => { subscription.stop(); cur = undefined; };
  });
  return { data, error, poke: () => cur?.poke(), restart: () => setGen((g) => g + 1) };
}
