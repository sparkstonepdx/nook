import { For, Show, createEffect, createMemo, createSignal, untrack } from "solid-js";
import { createResource } from "./resource";
import { api, attempt, runCmd, say } from "./api";
import { Confirm, ConfirmStrip, ErrorAlert, Field, Sheet, StatusBadge } from "./components";
import { live } from "./live";
import { nextServices, type ServicesEvent, type ServicesState } from "./services-view";

// What apps get from each other: who needs something, who is connected to what, and connecting them. For every app on
// Services, or for one on its own page.

type Iface = { name: string; desc: string; env: string[] };
type Provider = { id: string; interface: string; desc: string; version?: string; ready: boolean; note?: string };
type Move = { id: string; version?: string };
export type Binding = { app: string; interface: string; provider: string; as?: Record<string, string>; env: string[]; ready: boolean; moves?: Move[] };
type Migration = { app: string; interface: string; from: string; to: string; started: string; state?: "copying" | "switching" | "settling" | "undoing" | "starting" | "ended"; problem?: string; done?: boolean; error?: string; out?: string };
type Request = { app: string; interface: string; wants?: string; sites: string[]; optional?: boolean };
export type ServicesView = { apps: string[]; interfaces: Iface[]; providers: Provider[]; bindings: Binding[]; requests: Request[]; migrations: Migration[] };

export const providerName = (id: string) => id.replace(/^app:/, "");

// "DATABASE_URL=PG_URL, X=Y" -> { DATABASE_URL: "PG_URL", X: "Y" }
const parseRenames = (text: string) => {
  const out: Record<string, string> = {};
  for (const part of text.split(/[,\s]+/)) {
    const [from, to] = part.split("=");
    if (from && to) out[from] = to;
  }
  return out;
};

// The services nook knows by name, as people say them. Any other keeps the name its provider gave it.
const plainNames: Record<string, string> = { postgres: "a database", email: "a way to send email", alerts: "a place to send alerts", notify: "a way to send notifications", analytics: "visitor counts", s3: "file storage" };
export const serviceName = (name: string) => plainNames[name] ?? name;
const withVersion = (provider: { id: string; version?: string }) => `${providerName(provider.id)}${provider.version ? ` ${provider.version}` : ""}`;
const HAS_DATA = "postgres";

const readServices = () => api<ServicesView>("/api/services");
const providersOf = (view: ServicesView | undefined, name: string) => (view?.providers ?? []).filter((provider) => provider.interface === name);
// an optional service is only worth asking about once something can provide it
export const waitingFor = (view: ServicesView | undefined, app?: string) =>
  (view?.requests ?? []).filter((request) => (!app || request.app === app) && (!request.optional || providersOf(view, request.interface).some((provider) => provider.ready)));

export function createServices() {
  const [state, setState] = createSignal<ServicesState<ServicesView>>({ name: "loading" });
  const move = (event: ServicesEvent<ServicesView>) => setState((now) => nextServices(now, event));
  const [answer, { refetch: readAgain }] = createResource(readServices);
  createEffect(() => ({ reading: answer.loading, problem: answer.error?.message, view: answer() }), ({ reading, problem, view }) => {
    if (reading) return;
    if (problem) move({ name: "read failed", problem });
    else if (view) move({ name: "read", view });
  });

  const following = createMemo(() => state().name === "following");
  const followed = live<ServicesView>("services", () => (following() ? {} : undefined), { onValue: (view) => move({ name: "live value", view }) });
  createEffect(followed.error, (error) => { if (error) move({ name: "live failed", problem: `Can't see how the move is going right now. nook keeps trying, and you can reload the page to look again. (${error})` }); });

  const view = () => { const now = state(); return "view" in now ? now.view : undefined; };
  const problem = () => { const now = state(); return "problem" in now ? now.problem : ""; };
  const refetch = () => (untrack(following) ? followed.poke() : void readAgain());
  return { view, problem, refetch };
}

async function connectApp(services: ReturnType<typeof createServices>, app: string, name: string, provider: string, renames: Record<string, string> = {}) {
  await runCmd(`Connected ${app} to ${providerName(provider)}`, "/api/services/bind", { app, interface: name, provider, set: renames });
  services.refetch();
}

// A row for each service an app is asking for. dots: beside rows that start with a status dot.
export function WaitingRequests(props: { services: ReturnType<typeof createServices>; app?: string; dots?: boolean }) {
  const view = () => props.services.view();
  return (
    <For each={waitingFor(view(), props.app)}>
      {(request) => <RequestRow request={request} dot={props.dots} providers={providersOf(view(), request.interface).filter((provider) => provider.ready)}
        onConnect={(provider) => connectApp(props.services, request.app, request.interface, provider)} />}
    </For>
  );
}

// the moves whose end was said already, so coming back to the page doesn't say it again
const told = new Set<string>();

export function ServiceConnections(props: { services: ReturnType<typeof createServices>; app?: string; connecting: boolean; onConnecting: (open: boolean) => void }) {
  const view = () => props.services.view();
  const refetch = () => props.services.refetch();
  const [moving, setMoving] = createSignal<Binding | null>(null);
  const bindings = () => (view()?.bindings ?? []).filter((binding) => !props.app || binding.app === props.app);
  const migrationOf = (binding: Binding) => (view()?.migrations ?? []).find((migration) => migration.app === binding.app && migration.interface === binding.interface);
  const isMoving = (binding: Binding) => !!migrationOf(binding) && !migrationOf(binding)!.done;

  createEffect(() => view()?.migrations ?? [], (migrations) => {
    for (const migration of migrations) {
      const key = migration.app + migration.started;
      if (!migration.done || told.has(key)) continue;
      told.add(key);
      if (migration.error) say(`Couldn't move ${migration.app}`, { kind: "error", detail: migration.error });
      else say(`${migration.app} now uses ${providerName(migration.to)}`, { kind: "success" });
    }
  });
  const connect = (app: string, name: string, provider: string, renames: Record<string, string>) => connectApp(props.services, app, name, provider, renames);
  const disconnect = async (binding: Binding) => {
    await runCmd(`Disconnected ${binding.app} from ${providerName(binding.provider)}`, "/api/services/unbind", { app: binding.app, interface: binding.interface });
    refetch();
  };
  const move = async (binding: Binding, to: string) => {
    setMoving(null);
    if (await attempt(`Couldn't move ${binding.app}`, () => api("/api/services/migrate", { app: binding.app, interface: binding.interface, provider: to }))) refetch();
  };

  const [askingCallOff, setAskingCallOff] = createSignal(""); // out here, since the rows are made again with each answer
  const callOff = async (binding: Binding) => {
    await attempt(`Couldn't do that for ${binding.app}`, () => api("/api/services/migrate/call-off", { app: binding.app }));
    refetch();
  };
  const moveText = (migration: Migration) => {
    const to = providerName(migration.to);
    if (migration.problem) return `Moving to ${to} stopped part way, and ${migration.app} is stopped. ${migration.problem}`;
    if (migration.state === "undoing") return `Not moving to ${to} after all. ${migration.app} starts again on the data it had.`;
    if (migration.state === "settling" || migration.state === "starting") return `Starting ${migration.app} again.`;
    return `Moving to ${to}. ${migration.app} is stopped while its data is copied.`;
  };

  return (
    <>
      <ErrorAlert error={props.services.problem()} />
      <Show when={waitingFor(view(), props.app).length}>
        <section class="section">
          <h2>Needs you</h2>
          <ul class="list">
            <WaitingRequests services={props.services} app={props.app} />
          </ul>
        </section>
      </Show>

      <section class="section">
        <h2>{props.app ? "What it uses" : "Connected"}</h2>
        <ul class="list">
          <For each={bindings()} fallback={<li class="row"><span class="empty">{props.app ? `${props.app} doesn't use any other app.` : "No apps are connected yet."}</span></li>}>
            {(binding) => (
              <li class="row">
                <span class="row-main">
                  <span><Show when={!props.app}>{binding.app} <span class="text-secondary">uses</span> </Show>{providerName(binding.provider)}</span>
                  <small>Gives it {serviceName(binding.interface)}<Show when={binding.env.length}>, through <span class="mono">{binding.env.join(" ")}</span></Show></small>
                  <Show when={isMoving(binding)}><small class={{ "text-error": !!migrationOf(binding)!.problem }}>{moveText(migrationOf(binding)!)}</small></Show>
                  <Show when={migrationOf(binding)?.error}><small class="text-error">Couldn't move to {providerName(migrationOf(binding)!.to)}: {migrationOf(binding)!.error}</small></Show>
                </span>
                <span class="row-end">
                  <Show when={!binding.ready}><StatusBadge ok={false}>not running</StatusBadge></Show>
                  <Show when={isMoving(binding) && migrationOf(binding)!.problem}><button class="btn btn-sm btn-secondary" onClick={() => callOff(binding)}>Try again</button></Show>
                  <Show when={migrationOf(binding)?.state === "copying" && !migrationOf(binding)!.problem}>
                    <Show when={askingCallOff() === binding.app} fallback={<button class="btn btn-ghost btn-sm" onClick={() => setAskingCallOff(binding.app)}>Call it off</button>}>
                      <ConfirmStrip yes="Call it off" onNo={() => setAskingCallOff("")} onYes={() => { setAskingCallOff(""); callOff(binding); }} ask={`Stop copying, and start ${binding.app} on the data it had?`} />
                    </Show>
                  </Show>
                  <Show when={!isMoving(binding)}>
                    <Show when={binding.moves?.length}><button class="btn btn-sm btn-secondary" onClick={() => setMoving(binding)}>Move</button></Show>
                    <Confirm label="Disconnect" yes="Disconnect" onYes={() => disconnect(binding)}
                      ask={`Disconnect ${binding.app} from ${providerName(binding.provider)}? ${binding.app} will restart and won't be able to use ${binding.interface === HAS_DATA ? `its data. ${providerName(binding.provider)} decides whether to keep that data.` : "it."}`} />
                  </Show>
                </span>
              </li>
            )}
          </For>
        </ul>
      </section>

      <MoveSheet binding={moving()} onClose={() => setMoving(null)} onMove={move} />
      <ConnectSheet view={view()} app={props.app} open={props.connecting} onClose={() => props.onConnecting(false)} onConnect={connect} />
    </>
  );
}

function RequestRow(props: { request: Request; dot?: boolean; providers: Provider[]; onConnect: (provider: string) => void }) {
  const [picked, setPicked] = createSignal("");
  const provider = () => picked() || props.providers[0]?.id;
  return (
    <li class="row">
      <Show when={props.dot}><span class="status-dot status-watch" aria-hidden="true" /></Show>
      <span class="row-main">
        <span>{props.request.app} {props.request.optional ? "can use" : "needs"} {serviceName(props.request.interface)}</span>
        <small>
          <Show when={props.providers.length} fallback={<>None of your apps can give it one yet. Look in the Store for one that provides <span class="mono">{props.request.interface}{props.request.wants ?? ""}</span>.</>}>
            {providerName(provider())} can provide it. {props.request.app} will restart when you connect them.
          </Show>
        </small>
      </span>
      <Show when={props.providers.length}>
        <span class="row-end">
          <Show when={props.providers.length > 1}>
            <select class="select" aria-label="Connect to" onChange={(event) => setPicked(event.currentTarget.value)}><For each={props.providers}>{(option) => <option value={option.id}>{withVersion(option)}</option>}</For></select>
          </Show>
          <button class="btn btn-sm" onClick={() => props.onConnect(provider())}>{props.providers.length > 1 ? "Connect" : `Connect to ${providerName(provider())}`}</button>
        </span>
      </Show>
    </li>
  );
}

function MoveSheet(props: { binding: Binding | null; onClose: () => void; onMove: (binding: Binding, to: string) => void }) {
  return (
    <Sheet open={!!props.binding} title={`Move ${props.binding?.app}'s data`} onClose={props.onClose}
      footer={<><button class="btn btn-secondary" onClick={props.onClose}>Cancel</button><button class="btn" type="submit" form="move-service">Move it</button></>}>
      <Show when={props.binding}>{(binding) => (
        <form id="move-service" onSubmit={(event) => { event.preventDefault(); props.onMove(binding(), String(new FormData(event.currentTarget).get("to"))); }}>
          <p>{binding().app} uses {providerName(binding().provider)} now. nook copies its data to the one you pick, then switches it over.</p>
          <Field label="Move to">
            <select class="select" name="to"><For each={binding().moves}>{(option) => <option value={option.id}>{withVersion(option)}</option>}</For></select>
          </Field>
          <ul class="hint">
            <li>{binding().app} is stopped while the data is copied.</li>
            <li>If anything goes wrong, it goes back to how it is now.</li>
            <li>{providerName(binding().provider)} keeps its copy until you remove it.</li>
          </ul>
        </form>
      )}</Show>
    </Sheet>
  );
}

function ConnectSheet(props: { view?: ServicesView; app?: string; open: boolean; onClose: () => void; onConnect: (app: string, name: string, provider: string, renames: Record<string, string>) => void }) {
  const [wanted, setWanted] = createSignal("");
  const offered = () => [...new Set((props.view?.providers ?? []).map((provider) => provider.interface))];
  const settings = () => props.view?.interfaces.find((known) => known.name === wanted())?.env ?? [];
  const submit = (event: SubmitEvent) => {
    event.preventDefault();
    const form = new FormData(event.currentTarget as HTMLFormElement);
    props.onClose();
    props.onConnect(props.app ?? String(form.get("app")), String(form.get("interface")), String(form.get("provider")), parseRenames(String(form.get("renames") || "")));
  };
  return (
    <Sheet open={props.open} title={`Connect ${props.app ?? "an app"}`} onClose={props.onClose}
      footer={<><button class="btn btn-secondary" onClick={props.onClose}>Cancel</button><button class="btn" type="submit" form="connect" disabled={!wanted()}>Connect</button></>}>
      <form id="connect" onSubmit={submit}>
        <Show when={!props.app}><Field label="App"><select class="select" name="app" required><For each={props.view?.apps}>{(app) => <option>{app}</option>}</For></select></Field></Show>
        <div class="field-row">
          <Field label="What it needs">
            <select class="select" name="interface" required onChange={(event) => setWanted(event.currentTarget.value)}>
              <option value="" disabled selected={!wanted()}>Pick one</option>
              <For each={offered()}>{(name) => <option value={name} selected={name === wanted()}>{plainNames[name] ? `${plainNames[name]} (${name})` : name}</option>}</For>
            </select>
          </Field>
          <Field label="Connect to">
            <select class="select" name="provider" required><For each={providersOf(props.view, wanted()).filter((provider) => provider.ready)}>{(provider) => <option value={provider.id}>{withVersion(provider)}</option>}</For></select>
          </Field>
        </div>
        <Show when={wanted()}><p class="hint">The app will restart. It finds the connection in <span class="mono">{settings().join(" ")}</span>.</p></Show>
        <Field label="Use different names" hint="Only if the app expects other names for those settings."><input class="input mono" name="renames" placeholder="DATABASE_URL=PG_URL" /></Field>
      </form>
    </Sheet>
  );
}
