import { storedSignal } from "../storage";
import { Show, createEffect, createMemo, createSignal } from "solid-js";
import { useParams } from "@solidjs/router";
import { say } from "../api";
import { live, type Freshness } from "../live";
import { PageHead, StatusBadge } from "../components";
import { Ansi } from "../ansi";
import { LogView, parseLine, plain } from "../logview";

const RAW_KEY = "nook:logs-raw";
const KEEP_LINES = 3000;
const trimLines = (s: string) => {
  let i = s.length, n = 0;
  while (n <= KEEP_LINES && i > 0) { i = s.lastIndexOf("\n", i - 1); if (i < 0) return s; n++; }
  return s.slice(i + 1);
};
const LEVELS = { all: "All", warn: "Warnings", error: "Errors" } as const;
type Filter = keyof typeof LEVELS;
const keep: Record<Filter, (l?: string) => boolean> = {
  all: () => true,
  warn: (l) => l === "WARN" || l === "ERROR",
  error: (l) => l === "ERROR",
};

export default function Logs() {
  const params = useParams();
  const isSite = () => !!params.site;
  // live: a site's log is followed as it's written (a snapshot, then what's appended); the sync log is sent again
  // when it changes. The log keeps the last 3000 lines on screen.
  const [log, setLog] = createSignal("");
  const site = live<{ host: string; status: string; log: string }>("siteLogs", () => (params.site && params.app ? { app: params.app, site: params.site } : undefined), {
    onAppend: (t) => setLog((l) => trimLines(l + t)),
  });
  const sync = live<{ log: string }>("syncLog", () => (params.site || !params.app ? undefined : { app: params.app }));
  createEffect(() => { const d = isSite() ? site.data() : sync.data(); if (d) setLog(d.log); });
  const src = () => (isSite() ? site : sync);
  const data = Object.assign(
    () => { const d = src().data(); return d ? { host: "", status: "", ...d, log: log() } : undefined; },
    { get error() { return src().error() ? new Error(src().error()) : undefined; } },
  );
  const refetch = () => src().restart();
  const [raw, setRaw] = storedSignal(RAW_KEY, false);
  const [filter, setFilter] = createSignal<Filter>("all");

  const lines = createMemo(() => (data()?.log ?? "").replace(/\n+$/, "").split("\n").map(parseLine));
  // anything with levels can be narrowed to its warnings and errors; a line with no level of its own (a panic's
  // backtrace, say) goes with the line before it
  const leveled = createMemo(() => lines().some((l) => l.level));
  const shown = createMemo(() => {
    if (filter() === "all") return lines();
    let last: string | undefined;
    return lines().filter((l) => { if (l.level) last = l.level; return keep[filter()](last); });
  });
  const copy = () => {
    const text = raw() && filter() === "all" ? plain(data()?.log ?? "") : shown().map((l) => l.plain).join("\n");
    navigator.clipboard?.writeText(text).then(() => say(`${shown().length} lines copied`), () => say("Couldn't copy", { kind: "error" }));
  };

  // new lines keep the box at its end, unless you've scrolled up to read: then it stays put
  let box!: HTMLElement;
  let stick = true;
  const onScroll = () => { stick = box.scrollHeight - box.scrollTop - box.clientHeight < 40; };
  createEffect(() => { shown(); raw(); if (data() && stick) queueMicrotask(() => box && (box.scrollTop = box.scrollHeight)); });
  return (
    <div class="stack">
      <PageHead title={isSite() ? "Logs" : "Deploy history"} back={{ href: `/apps/${params.app}`, label: params.app! }} detail={isSite() ? data()?.host || params.site : undefined}>
        <button class="btn btn-secondary btn-sm" disabled={!data()} onClick={copy}>Copy</button>
        <LiveBadge freshness={src().freshness()} />
        <button class="btn btn-secondary btn-sm" onClick={() => refetch()}>Reload</button>
      </PageHead>
      <Show when={data.error}><div class="note note-bad">{String(data.error!.message)}</div></Show>
      <Show when={isSite() && data()?.status}><pre class="output"><Ansi text={data()!.status} /></pre></Show>
      <div class="lv-bar">
        <Show when={leveled()}>
          <div class="seg" role="group" aria-label="Show">
            {(Object.keys(LEVELS) as Filter[]).map((f) => <button classList={{ on: filter() === f }} onClick={() => setFilter(f)}>{LEVELS[f]}</button>)}
          </div>
        </Show>
        <label class="lv-raw"><input type="checkbox" checked={raw()} onChange={(e) => setRaw(e.currentTarget.checked)} /> Raw</label>
      </div>
      <Show when={data()} fallback={<pre class="output log">Loading…</pre>}>
        <Show
          when={!raw()}
          fallback={<pre ref={(el) => (box = el)} onScroll={onScroll} class="output log"><Ansi text={filter() === "all" ? data()!.log : shown().map((l) => l.raw).join("\n")} /></pre>}
        >
          <div ref={(el) => (box = el)} onScroll={onScroll} class="output log lv-box"><LogView lines={shown()} /></div>
        </Show>
      </Show>
    </div>
  );
}

function LiveBadge(props: { freshness: Freshness }) {
  return (
    <span class="live-badge" classList={{ "live-badge-loading": props.freshness === "loading" }}>
      <Show when={props.freshness === "stale"} fallback={<StatusBadge ok title="New lines show as they're written">Live</StatusBadge>}>
        <StatusBadge warn title="New lines show again once nook can read them">Not live</StatusBadge>
      </Show>
    </span>
  );
}
