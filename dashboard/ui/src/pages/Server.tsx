import { For, Show, createEffect, createMemo, createSignal, onCleanup, untrack } from "solid-js";
import { runCmd, server } from "../api";
import { live } from "../live";
import { LinkedServers, current, links } from "../links";
import { LinkRow, PageHead, StatusBadge } from "../components";
import { Meters, type Headroom, type Series } from "../headroom";
import { LimitsSheet } from "../appsheets";
import type { Overview } from "../apps";
import { ServerSetup } from "../serversetup";
import { SystemUpdates } from "../system";

// The Server page: one sentence on how much room is left, a meter per resource, advice when there's
// something to add, and how memory, CPU and disk moved over a day, a week or a month.
export default function Server() {
  const overview = live<Overview>("overview");
  const after = async (done?: Promise<unknown>) => { await done; overview.poke(); };
  const [limits, setLimits] = createSignal("");
  const webServer = () => overview.data()?.system.caddy ?? "active";
  const [range, setRange] = createSignal<"24h" | "7d" | "30d">("24h");
  const h = live<Headroom>("headroom", () => ({ range: range() }));
  // the range the figures on screen are for: while a new one loads the last stay, dimmed (no flash, no jump)
  const [shownRange, setShownRange] = createSignal(range());
  createEffect(() => { if (h.data()?.series) setShownRange(untrack(range)); });
  const data = Object.assign(() => h.data(), { get loading() { return shownRange() !== range(); } });
  const view = createMemo<Headroom | undefined>((prev) => data() ?? prev);
  const [hover, setHover] = createSignal<number | null>(null); // a time, shared by the three charts

  return (
    <>
      <PageHead title="Server" detail={<Show when={webServer() !== "active"}><StatusBadge ok={false}>caddy {webServer()}</StatusBadge></Show>}>
        <button class="btn btn-secondary btn-sm" onClick={() => after(runCmd("Synced all apps", "/api/sync-all"))}>Sync all</button>
        <button class="btn btn-secondary btn-sm" onClick={() => after(runCmd("Reloaded Caddy", "/api/caddy/reload"))}>Reload Caddy</button>
      </PageHead>
      <Show when={view()} fallback={<p class="empty">Measuring…</p>}>
        {(v) => (
          <div class="stack">
            <p class="server-summary"><span class={`status-dot status-${v().status}`} aria-hidden="true" />{v().summary}</p>

            <Show when={v().resources.length}><Meters resources={v().resources} /></Show>

            <Show when={v().advice.length}>
              <ul class="list advice">
                <For each={v().advice}>
                  {(a) => (
                    <li class="row">
                      <span class={`status-dot status-${a.level}`} aria-hidden="true" />
                      <span class="row-main"><span>{a.title}</span><small>{a.detail}</small></span>
                      <Show when={a.app}><span class="row-end"><button class="btn btn-secondary btn-sm" onClick={() => setLimits(a.app!)}>Change limit</button></span></Show>
                    </li>
                  )}
                </For>
              </ul>
            </Show>

            <Show when={v().series.length && v().series[0].points.length > 1}>
              <div class="chart-head">
                <span class="eyebrow">History</span>
                <div class="seg" role="group" aria-label="Range">
                  <For each={["24h", "7d", "30d"] as const}>{(r) => <button type="button" aria-pressed={range() === r} classList={{ on: range() === r }} onClick={() => setRange(r)}>{{ "24h": "Day", "7d": "Week", "30d": "Month" }[r]}</button>}</For>
                </div>
              </div>
              <div class="charts" classList={{ loading: data.loading }}>
                <For each={v().series}>{(s) => <LineChart series={s} hover={hover()} setHover={setHover} range={range()} />}</For>
              </div>
              <ChartTable series={v().series} />
            </Show>
            <Show when={v().status !== "learning" && v().samples < 12}><p class="hint">The graph fills in as nook takes a reading every 5 minutes.</p></Show>
          </div>
        )}
      </Show>
      <section class="section server-settings">
        <h2>Settings</h2>
        <ul class="list">
          <LinkRow href="/backups" label="Backups">Copies of your apps and their data, kept somewhere else</LinkRow>
          <LinkRow href="/domains" label="Domains">Addresses, DNS records and certificates</LinkRow>
          <LinkRow href="/services" label="Services">Which apps use each other, like a database</LinkRow>
        </ul>
      </section>
      <div class="chart-head system-head"><span class="eyebrow">System</span></div>
      <SystemUpdates />
      <div class="chart-head system-head"><span class="eyebrow">Servers</span></div>
      <Show when={!server} fallback={<p class="hint">Linking servers and setting up new ones is on each server's own dashboard. You're acting on {current()?.name} from {links()?.self?.name}.</p>}>
        <LinkedServers />
        <ServerSetup />
      </Show>
      <LimitsSheet app={overview.data()?.apps.find((app) => app.name === limits())} onClose={() => setLimits("")} after={after} />
    </>
  );
}

const fmtTime = (t: number, range: string) =>
  new Date(t * 1000).toLocaleString(undefined, range === "24h" ? { hour: "numeric", minute: "2-digit" } : { month: "short", day: "numeric", hour: range === "7d" ? "numeric" : undefined });

// One series over time: a 2px line over a light area, a hairline grid at 0/50/100%, and a crosshair that
// snaps to the nearest reading and is shared with the other charts.
function LineChart(props: { series: Series; hover: number | null; setHover: (t: number | null) => void; range: string }) {
  const [W, setW] = createSignal(320);
  const H = 104, padL = 30, padR = 4, padT = 8, padB = 18;
  const pts = () => props.series.points;
  const t0 = () => pts()[0]?.t ?? 0, t1 = () => pts()[pts().length - 1]?.t ?? 1;
  const x = (t: number) => padL + ((t - t0()) / Math.max(1, t1() - t0())) * (W() - padL - padR);
  const y = (v: number) => padT + (1 - Math.min(props.series.max, Math.max(0, v)) / props.series.max) * (H - padT - padB);
  const line = () => pts().map((p, i) => `${i ? "L" : "M"}${x(p.t).toFixed(1)},${y(p.v).toFixed(1)}`).join("");
  const area = () => `${line()}L${x(t1()).toFixed(1)},${y(0)}L${x(t0()).toFixed(1)},${y(0)}Z`;
  const nearest = () => {
    const h = props.hover;
    if (h == null || !pts().length) return null;
    return pts().reduce((a, b) => (Math.abs(b.t - h) < Math.abs(a.t - h) ? b : a));
  };
  const last = () => pts()[pts().length - 1];
  let svg!: SVGSVGElement;
  const move = (e: PointerEvent) => {
    const r = svg.getBoundingClientRect();
    const px = e.clientX - r.left;
    const t = t0() + ((px - padL) / (W() - padL - padR)) * (t1() - t0());
    props.setHover(Math.max(t0(), Math.min(t1(), t)));
  };
  return (
    <figure class="chart">
      <figcaption>
        <span>{props.series.name}</span>
        <strong>{(nearest() ?? last())?.v.toFixed(0)}{props.series.unit}</strong>
        <Show when={nearest()}>{(n) => <small>{fmtTime(n().t, props.range)}</small>}</Show>
      </figcaption>
      <svg ref={(el) => { svg = el; const ro = new ResizeObserver(() => setW(Math.max(160, el.clientWidth))); ro.observe(el); onCleanup(() => ro.disconnect()); }} viewBox={`0 0 ${W()} ${H}`} height={H} role="img" aria-label={`${props.series.name}, ${fmtTime(t0(), props.range)} to ${fmtTime(t1(), props.range)}`}
        onPointerMove={move} onPointerDown={move} onPointerLeave={() => props.setHover(null)}>
        <For each={[0, 50, 100]}>{(g) => <><line class="grid" x1={padL} x2={W() - padR} y1={y(g)} y2={y(g)} /><text class="tick" x={padL - 6} y={y(g) + 3}>{g}%</text></>}</For>
        <path class="area" d={area()} />
        <path class="line" d={line()} />
        <Show when={nearest()}>{(n) => <>
          <line class="crosshair" x1={x(n().t)} x2={x(n().t)} y1={padT} y2={H - padB} />
          <circle class="dot" cx={x(n().t)} cy={y(n().v)} r="3.5" />
        </>}</Show>
        <text class="tick start" x={padL} y={H - 4}>{fmtTime(t0(), props.range)}</text>
        <text class="tick" x={W() - padR} y={H - 4}>now</text>
      </svg>
    </figure>
  );
}

// The same figures as a table, for screen readers and anyone who wants the numbers.
function ChartTable(props: { series: Series[] }) {
  const rows = () => {
    const s = props.series;
    const n = s[0]?.points.length ?? 0;
    const step = Math.max(1, Math.floor(n / 12));
    const out: { t: number; v: number[] }[] = [];
    for (let i = n - 1; i >= 0; i -= step) out.push({ t: s[0].points[i].t, v: s.map((x) => x.points[i]?.v ?? NaN) });
    return out;
  };
  return (
    <details class="chart-table">
      <summary>Figures as a table</summary>
      <div class="table-wrap">
        <table class="table">
          <thead><tr><th>Time</th><For each={props.series}>{(s) => <th>{s.name}</th>}</For></tr></thead>
          <tbody><For each={rows()}>{(r) => <tr><td>{new Date(r.t * 1000).toLocaleString()}</td><For each={r.v}>{(v) => <td class="num">{isNaN(v) ? "" : `${v.toFixed(0)}%`}</td>}</For></tr>}</For></tbody>
        </table>
      </div>
    </details>
  );
}
