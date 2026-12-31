import { For, Show, createEffect, createMemo, createSignal, onSettled, untrack } from "solid-js";
import { createResource } from "../resource";
import { api, runCmd, server } from "../api";
import { live } from "../live";
import { LinkedServers, current, links } from "../links";
import { LinkRow, PageHead, SheetRow, StatusBadge } from "../components";
import { Meters, type Headroom, type Series } from "../headroom";
import { LimitsSheet } from "../appsheets";
import { webServerUp, type Overview } from "../apps";
import { serverBackupText } from "../backups";
import type { Domains } from "../domaingrants";
import { DashboardAddressSheet, DefaultDomainSheet } from "../serveraddress";
import { createServices } from "../services";
import { ServerSetup } from "../serversetup";
import { SystemUpdates } from "../system";

// The Server page: how much room is left and how that moved on one side, everything to set or fix on the other.
export default function Server() {
  const overview = live<Overview>("overview");
  const after = async (done?: Promise<unknown>) => { await done; overview.poke(); };
  const [limits, setLimits] = createSignal("");
  const webServer = () => overview.data()?.system.caddy ?? "active";
  const [range, setRange] = createSignal<"24h" | "7d" | "30d">("24h");
  const h = live<Headroom>("headroom", () => ({ range: range() }));
  // the range the figures on screen are for: while a new one loads the last stay, dimmed (no flash, no jump)
  const [shownRange, setShownRange] = createSignal<"24h" | "7d" | "30d">("24h");
  createEffect(h.data, (read) => { if (read?.series) setShownRange(untrack(range)); });
  const changingRange = () => shownRange() !== range();
  const view = createMemo<Headroom | undefined>((prev) => h.data() ?? prev);
  const [hover, setHover] = createSignal<number | null>(null); // a time, shared by the three charts

  const [domains, { refetch: refetchDomains }] = createResource(() => api<Domains>("/api/domains"));
  const knownDomains = () => (domains.error ? undefined : domains());
  const afterDomains = async (done?: Promise<unknown>) => { await done; refetchDomains(); };
  const [open, setOpen] = createSignal<"" | "defaultDomain" | "dashboardAddress">("");
  const services = createServices();
  const connections = () => (services.view.error ? undefined : services.view()?.bindings.length);
  const enoughHistory = () => (view()?.series[0]?.points.length ?? 0) > 1;

  return (
    <>
      <PageHead title="Server" detail={<Show when={!webServerUp(webServer())}><StatusBadge ok={false}>web server {webServer()}</StatusBadge></Show>} />
      <div class="server-page">
        <div class="server-column">
          <section class="section server-room">
            <h2>How full it is</h2>
            <Show when={view()} fallback={<p class="empty">Measuring…</p>}>
              {(current) => (
                <div class="stack">
                  <p class="server-summary"><span class={`status-dot status-${current().status}`} aria-hidden="true" />{current().summary}</p>
                  <Show when={current().resources.length}><Meters resources={current().resources} /></Show>
                  <Show when={current().advice.length}>
                    <ul class="list advice">
                      <For each={current().advice}>
                        {(advice) => (
                          <li class="row">
                            <span class={`status-dot status-${advice.level}`} aria-hidden="true" />
                            <span class="row-main"><span>{advice.title}</span><small>{advice.detail}</small></span>
                            <Show when={advice.app}><span class="row-end"><button class="btn btn-secondary btn-sm" onClick={() => setLimits(advice.app!)}>Change limit</button></span></Show>
                          </li>
                        )}
                      </For>
                    </ul>
                  </Show>
                </div>
              )}
            </Show>
          </section>

          <Show when={view()}>
            {(current) => (
              <section class="section server-history">
                <div class="page-head">
                  <h2>History</h2>
                  <div class="page-actions">
                    <div class="seg" role="group" aria-label="Range">
                      <For each={["24h", "7d", "30d"] as const}>{(r) => <button type="button" aria-pressed={range() === r ? "true" : "false"} class={{ on: range() === r }} onClick={() => setRange(r)}>{{ "24h": "Day", "7d": "Week", "30d": "Month" }[r]}</button>}</For>
                    </div>
                  </div>
                </div>
                <Show when={enoughHistory()} fallback={<p class="empty">It fills in as nook takes a reading every 5 minutes.</p>}>
                  <div class={["charts", { loading: changingRange() }]}>
                    <For each={current().series}>{(s) => <LineChart series={s} hover={hover()} setHover={setHover} range={range()} />}</For>
                  </div>
                  <ChartTable series={current().series} />
                </Show>
              </section>
            )}
          </Show>
        </div>

        <div class="server-column">
          <section class="section">
            <h2>Updates</h2>
            <SystemUpdates />
          </section>

          <section class="section">
            <h2>Settings</h2>
            <ul class="list">
              <LinkRow href="/backups" label="Backups">{serverBackupText()}</LinkRow>
              <LinkRow href="/domains" label="Domains">Which addresses your apps can use, and their DNS records</LinkRow>
              <Show when={knownDomains()}>
                {(known) => (<>
                  <SheetRow label="Default domain" onOpen={() => setOpen("defaultDomain")}>{known().baseDomain}{known().baseDomainUnfinished ? ". The last change didn't finish" : ""}</SheetRow>
                  <SheetRow label="Dashboard address" onOpen={() => setOpen("dashboardAddress")}>{known().dashboardHost || `Only the IP address, ${known().ip}`}</SheetRow>
                </>)}
              </Show>
              <LinkRow href="/certificates" label="Certificates">Give your sites https</LinkRow>
              <LinkRow href="/services" label="Services">{connections() ? `${connections()} connected` : "Let apps use each other, like a database"}</LinkRow>
              <LinkRow href="/not-found" label="Page not found">What visitors see at a path that doesn't exist</LinkRow>
            </ul>
          </section>

          <section class="section">
            <h2>Other servers</h2>
            <Show when={!server} fallback={<p class="hint">You're looking at {current()?.name}. To link or set up servers, open that server's own dashboard, or go back to {links()?.self?.name}.</p>}>
              <div class="stack">
                <LinkedServers />
                <ServerSetup />
              </div>
            </Show>
          </section>

          <section class="section">
            <h2>If something looks stuck</h2>
            <ul class="list">
              <li class="row">
                <span class="row-main"><span>Check every app for new versions</span><small>nook normally does this as soon as files arrive.</small></span>
                <span class="row-end"><button class="btn btn-secondary btn-sm" onClick={() => after(runCmd("Checked every app", "/api/sync-all"))}>Check now</button></span>
              </li>
              <li class="row">
                <span class="row-main"><span>Reload the web server</span><small>Your sites stay up while it reloads.</small></span>
                <span class="row-end"><button class="btn btn-secondary btn-sm" onClick={() => after(runCmd("Reloaded the web server", "/api/caddy/reload"))}>Reload</button></span>
              </li>
            </ul>
          </section>
        </div>
      </div>
      <LimitsSheet app={overview.data()?.apps.find((app) => app.name === limits())} onClose={() => setLimits("")} after={after} />
      <Show when={knownDomains()}>
        {(known) => (<>
          <DefaultDomainSheet domains={known()} open={open() === "defaultDomain"} onClose={() => setOpen("")} after={afterDomains} />
          <DashboardAddressSheet domains={known()} open={open() === "dashboardAddress"} onClose={() => setOpen("")} after={afterDomains} />
        </>)}
      </Show>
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
  onSettled(() => {
    const ro = new ResizeObserver(() => setW(Math.max(160, svg.clientWidth)));
    ro.observe(svg);
    return () => ro.disconnect();
  });
  return (
    <figure class="chart">
      <figcaption>
        <span>{props.series.name}</span>
        <strong>{(nearest() ?? last())?.v.toFixed(0)}{props.series.unit}</strong>
        <Show when={nearest()}>{(n) => <small>{fmtTime(n().t, props.range)}</small>}</Show>
      </figcaption>
      <svg ref={svg} viewBox={`0 0 ${W()} ${H}`} height={H} role="img" aria-label={`${props.series.name}, ${fmtTime(t0(), props.range)} to ${fmtTime(t1(), props.range)}`}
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
