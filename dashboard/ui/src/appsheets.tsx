import { Show, createSignal, untrack } from "solid-js";
import { A } from "@solidjs/router";
import { runCmd } from "./api";
import { SiteBadge, capitalized, cpuPct, mb, type App, type Site } from "./apps";
import { reloadTrends } from "./appcharts";
import { Confirm, Field, Sheet } from "./components";
import { directory, setListed } from "./directory";

// The sheets that open over an app's page.

type After = (done?: Promise<unknown>) => void;

const kindTitle = { static: "Files, served as they are", web: "A program that answers at this address", service: "Runs in the background, for apps connected to it", cron: "Runs on a schedule" };

export function SiteSheet(props: { app: string; site?: Site; onClose: () => void; after: (p?: Promise<unknown>) => void }) {
  // read the app and site before closing: closing clears them (props.app was "" by the time the URL was built)
  const op = (o: string, title: string) => { const app = props.app, s = props.site!; props.onClose(); props.after(runCmd(title, `/api/apps/${encodeURIComponent(app)}/sites/${encodeURIComponent(s.name)}/${o}`)); };
  const name = () => props.site?.host || props.site?.name || "";
  return (
    <Sheet open={!!props.site} title={name()} onClose={props.onClose}>
      <Show when={props.site}>
        {(s) => (
          <div class="stack">
            <p class="cmd-line"><SiteBadge site={s()} /> <span class="text-secondary">{kindTitle[s().kind]}</span></p>
            <Show when={s().host && !s().live}>
              <Show when={s().refused} fallback={<Show when={s().failed} fallback={<div class="note note-warn"><span>This isn't live yet: nook is publishing it now, or finishing earlier changes first. If this doesn't clear, <A class="link" href={`/apps/${props.app}/sync-log`}>the deploy history</A> says why.</span></div>}><div class="note note-bad"><span>This didn't go live. {capitalized(s().failed!)}.</span></div></Show>}><div class="note note-bad"><span>{props.app}: {s().refused}.</span></div></Show>
            </Show>
            <dl class="facts">
              <Show when={s().kind === "cron"}><dt>Schedule</dt><dd class="mono">{s().schedule}</dd><dt>Next</dt><dd>{s().next && s().next !== "n/a" ? s().next : "not scheduled"}</dd><dt>Last run</dt><dd>{s().last && s().last !== "n/a" ? `${s().last} (${s().result})` : "never"}</dd></Show>
              <Show when={s().running}><Show when={s().MainPID && s().MainPID !== "0"}><dt>Process ID</dt><dd class="mono">{s().MainPID}</dd></Show><dt>Restarts</dt><dd>{s().NRestarts || 0}</dd></Show>
              <Show when={s().health}><dt>Health check</dt><dd><span class="mono">{s().health}</span> · <Show when={s().healthy !== false} fallback={<span class="danger-text">{(s().healthError || "not answering").replace(`${s().health} `, "")}</span>}>{s().healthy ? "answering" : "not checked"}</Show></dd></Show>
              <Show when={s().port}><dt>Port</dt><dd class="mono">{s().port}</dd></Show>
              <Show when={mb(s().MemoryCurrent)}><dt>Memory</dt><dd>{mb(s().MemoryCurrent)}</dd></Show>
              <dt>Folder</dt><dd class="mono">sites/{s().name}</dd>
              <Show when={s().strict}><dt>Sandbox</dt><dd>Strict. Its <span class="mono">nook.json</span> limits which system calls it can make.</dd></Show>
            </dl>
            <Show when={s().host && s().live}>
              {(() => {
                const card = () => directory()?.find((c) => c.host === s().host);
                const noIcon = () => { const c = card(); return c?.why && !c.icon && !c.maskable && !c.favicon ? c.why : ""; };
                return (<>
                  <Show when={noIcon()}><div class="note note-warn"><span>It has no icon to show. {noIcon()}</span></div></Show>
                  <label class="switch-row">
                    <input type="checkbox" role="switch" checked={!!card()?.listed} disabled={!card()} onChange={(e) => setListed(s().host, e.currentTarget.checked)} />
                    <span><span>Show in the public directory</span><small>{card()?.installable === false ? "Anyone can see it there, with its page title and icon." : "Anyone can see it there, with its own name and icon."}</small></span>
                  </label>
                </>);
              })()}
            </Show>
            <div class="actions-grid">
              <Show when={s().host && s().live}><a class="btn" href={`https://${s().host}`} target="_blank" rel="noopener">Open site</a></Show>
              <Show when={s().kind === "cron"}><button class="btn btn-secondary" onClick={() => op("restart", `Started ${s().name}`)}>Run now</button></Show>
              <Show when={s().running}>
                <button class="btn btn-secondary" onClick={() => op("restart", `Restarted ${name()}`)}>Restart</button>
                <Show when={s().ActiveState === "active"} fallback={<button class="btn btn-secondary" onClick={() => op("start", `Started ${name()}`)}>Start</button>}>
                  <button class="btn btn-secondary" onClick={() => op("stop", `Stopped ${name()}`)}>Stop</button>
                </Show>
              </Show>
              <Show when={s().running || s().kind === "cron"}><A class="btn btn-secondary" href={`/apps/${props.app}/sites/${encodeURIComponent(s().name)}/logs`}>Logs</A></Show>
            </div>
            <Confirm class="btn btn-ghost danger remove" label="Remove site" ask={`Remove ${name()}? It goes offline and its files are deleted.`} yes="Remove" onYes={() => op("remove", `Removed ${name()}`)} />
          </div>
        )}
      </Show>
    </Sheet>
  );
}

// An app's memory, CPU and process limits. The running slice changes at once; nothing restarts.
export function LimitsSheet(props: { app?: App; onClose: () => void; after: (p?: Promise<unknown>) => void }) {
  return (
    <Sheet open={!!props.app} title={props.app ? `${props.app.name}'s limits` : ""} onClose={props.onClose}
      footer={<><button class="btn btn-secondary" onClick={props.onClose}>Cancel</button><button class="btn" type="submit" form="limits">Save</button></>}>
      <Show when={props.app}>
        {(a) => {
          // the fields start at what's set when the sheet opens; the app's live numbers refresh every few seconds and
          // would otherwise put them back over what's being typed
          const memoryMax = untrack(() => /^\d+[KMG]$/.test(a().memoryMax || "") ? a().memoryMax : "");
          const cpu = untrack(() => /^\d+%$/.test(cpuPct(a().cpu)) ? cpuPct(a().cpu) : "");
          const tasksMax = untrack(() => /^\d+$/.test(a().tasksMax || "") ? a().tasksMax : "");
          return (
          <form id="limits" onSubmit={(e) => {
            e.preventDefault();
            const f = Object.fromEntries(new FormData(e.currentTarget)) as Record<string, string>;
            const name = a().name;
            props.onClose();
            props.after(runCmd(`Changed ${name}'s limits`, `/api/apps/${name}/limits`, f).finally(reloadTrends));
          }}>
            <p class="hint">{mb(a().memory) ? `Using ${mb(a().memory)} now. ` : ""}Changes apply right away, and nothing restarts.</p>
            <div class="field-row">
              <Field label="Memory" hint="Like 512M or 2G"><input class="input" name="memory" value={memoryMax} placeholder="keep" pattern="\s*\d+(\.\d)?\s*[KkMmGg]([Ii]?[Bb])?\s*" title="A number and K, M or G, like 512M or 2g" /></Field>
              <Field label="CPU" hint="100% is one processor core"><input class="input" name="cpu" value={cpu} placeholder="keep" pattern="\s*\d+\s*%?\s*" title="A percent, like 50% (100% is one core)" /></Field>
            </div>
            <Field label="Processes and threads" hint={`${/^\d+$/.test(a().tasks || "") ? `Running ${a().tasks} now. ` : ""}The most the app can run at once. Most apps need few; a CI runner needs thousands.`}>
              <input class="input" name="tasks" value={tasksMax} placeholder="keep" pattern="\d+" inputmode="numeric" title="A whole number, like 4096" />
            </Field>
          </form>
          );
        }}
      </Show>
    </Sheet>
  );
}

// Who can get in: people, scripts, and the ports it answers on itself.
export function AccessSheet(props: { app?: App; open: boolean; tokens?: number; onClose: () => void; after: After }) {
  const ports = (list: (number | string)[], revoke: boolean) => ({ ports: list.join(","), revoke });
  return (
    <Sheet open={props.open && !!props.app} title={`Who can use ${props.app?.name ?? ""}`} onClose={props.onClose}>
      <Show when={props.app}>{(app) => (
        <div class="stack">
          <label class="switch-row">
            <input type="checkbox" role="switch" checked={app().login || app().loginApp} disabled={app().loginApp} onChange={(event) => {
              const on = event.currentTarget.checked;
              props.after(runCmd(on ? `${app().name} asks for a nook login now` : `Anyone can open ${app().name} now`, `/api/apps/${app().name}/login`, { on }));
            }} />
            <span><span>Ask for a nook login</span><small>Only admins and people you've given this app can open its sites and previews. Scripts can still use its deploy token.{app().loginApp ? " This app always asks, so you can't turn it off." : ""}</small></span>
          </label>
          <Show when={props.tokens !== undefined}>
            <ul class="list"><li><A class="row" href={`/tokens?app=${app().name}`}><span class="row-main"><span>Tokens</span><small>{props.tokens ? `${props.tokens} in use` : "For a script, a device or another project"}</small></span><span class="row-end"><span class="chev">›</span></span></A></li></ul>
          </Show>
          <Show when={app().ports.length || app().portsAsk.length}>
            <ul class="list">
              <Show when={app().portsAsk.length}>
                <li class="row"><span class="row-main"><span>It wants to use ports <span class="mono">{app().portsAsk.join(", ")}</span></span><small>Anyone on the internet could reach it there. Mail servers need this.</small></span>
                  <span class="row-end"><button class="btn btn-sm" onClick={() => props.after(runCmd(`${app().name} can use ports ${app().portsAsk.join(", ")}`, `/api/apps/${app().name}/ports`, ports(app().portsAsk, false)))}>Allow</button></span></li>
              </Show>
              <Show when={app().ports.length}>
                <li class="row"><span class="row-main"><span>It can use ports <span class="mono">{app().ports.join(", ")}</span></span><small>Anyone on the internet can reach it there.</small></span>
                  <span class="row-end"><button class="btn btn-sm btn-secondary" onClick={() => props.after(runCmd(`${app().name} can't use its ports now`, `/api/apps/${app().name}/ports`, ports(app().ports, true)))}>Stop</button></span></li>
              </Show>
            </ul>
          </Show>
        </div>
      )}</Show>
    </Sheet>
  );
}

export function DeleteSheet(props: { app: string; open: boolean; onClose: () => void; onDelete: () => void }) {
  const [typed, setTyped] = createSignal("");
  const close = () => { setTyped(""); props.onClose(); };
  return (
    <Sheet open={props.open} title={`Delete ${props.app}?`} onClose={close}
      footer={<><button class="btn btn-secondary" onClick={close}>Keep it</button><button class="btn danger-fill" type="submit" form="delete-app" disabled={typed() !== props.app}>Delete {props.app}</button></>}>
      <form id="delete-app" onSubmit={(event) => { event.preventDefault(); close(); props.onDelete(); }}>
        <p>Its sites go offline, and everything it keeps on this server is deleted.</p>
        <Field label={`Type ${props.app} to confirm`}><input class="input" value={typed()} onInput={(event) => setTyped(event.currentTarget.value)} autocomplete="off" /></Field>
      </form>
    </Sheet>
  );
}
