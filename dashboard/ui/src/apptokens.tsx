import { For, Show, createSignal } from "solid-js";
import { createResource } from "./resource";
import { admin, api, attempt, say } from "./api";
import { Confirm, ErrorAlert, Field } from "./components";

type Issuer = { app: string; site: string; host: string; for: ("app" | "name" | "all")[]; scopes: Record<string, string> };
type AppToken = { id: string; app: string; site: string; label: string; for: string; scopes: string[]; by: string; created: number; used?: number };
type View = { issuers: Issuer[]; tokens: AppToken[]; apps: string[]; names: string[] };
type Made = { token: string; info: AppToken };

const NEW_NAME = "new";
const issuerKey = (issuer: { app: string; site: string }) => `${issuer.app}/${issuer.site}`;
const day = (seconds: number) => new Date(seconds * 1000).toLocaleDateString();
const targetName = (target: string) => (target === "all" ? "everything" : target.slice(target.indexOf(":") + 1));

// Tokens nook makes for apps that take them: each says what it's for and what it can do there.
export function AppTokens(props: { heading?: string }) {
  const [view, { refetch }] = createResource(() => api<View>("/api/app-tokens"));
  const [made, setMade] = createSignal<Made | null>(null);
  // an app links here with ?app=files, so its own form is the one showing
  const [picked, setPicked] = createSignal("");
  const asked = new URLSearchParams(location.search).get("app");
  const issuer = () => {
    const issuers = view()?.issuers ?? [];
    return issuers.find((i) => issuerKey(i) === picked()) ?? issuers.find((i) => i.app === asked) ?? issuers[0];
  };
  const hostOf = (token: AppToken) => view()?.issuers.find((i) => issuerKey(i) === issuerKey(token))?.host ?? `${issuerKey(token)}, which takes no tokens now`;

  return (
    <Show when={view.error || admin() || view()?.issuers.length}>
      <ErrorAlert error={view.error && String(view.error.message)} />
      <Show when={!view.error && view()}>
        <section class="section stack">
          <Show when={props.heading}><div><h2>{props.heading}</h2><p class="hint">Let a script, a device or another project use one of your apps.</p></div></Show>
          <Show when={issuer()} fallback={<p class="empty">None of your apps take tokens. One that does says so in its <span class="mono">nook.json</span>, and shows up here.</p>} keyed>
            {(current) => (
              <NewToken issuer={current} issuers={view()!.issuers} apps={view()!.apps} names={view()!.names} onIssuer={setPicked}
                onMade={(fresh) => { setMade(fresh); refetch(); }} />
            )}
          </Show>
          <Show when={made()}>
            {(fresh) => (
              <div class="card stack">
                <div class="note note-warn"><span>Copy it now. nook can't show it again.</span></div>
                <Field label={`Token for ${fresh().info.label}`}>
                  <div class="field-row">
                    <input class="input mono" readonly value={fresh().token} onFocus={(event) => event.currentTarget.select()} />
                    <button type="button" class="btn btn-secondary" onClick={() => { navigator.clipboard?.writeText(fresh().token); say("Token copied"); }}>Copy</button>
                  </div>
                </Field>
              </div>
            )}
          </Show>
        </section>

        <Show when={view()!.tokens.length}>
          <section class="section">
            <h2>Tokens in use</h2>
            <ul class="list">
              <For each={view()!.tokens}>
                {(token) => (
                  <li class="row">
                    <span class="row-main">
                      <span>{token.label} <span class="badge">{targetName(token.for)}</span> <For each={token.scopes}>{(scope) => <><span class="badge">{scope}</span> </>}</For></span>
                      <small>{hostOf(token)} · <span class="mono">{token.id}</span> · made by {token.by} {day(token.created)} · {token.used ? `last used ${day(token.used)}` : "not used yet"}</small>
                    </span>
                    <span class="row-end">
                      <Confirm label="Revoke" yes="Revoke" ask={`Revoke ${token.label}? Whatever uses it stops working right away.`} onYes={async () => {
                        await attempt("Couldn't revoke it", async () => { await api(`/api/app-tokens/${token.id}/revoke`, {}); say(`Revoked ${token.label}`, { kind: "success" }); });
                        if (made()?.info.id === token.id) setMade(null);
                        refetch();
                      }} />
                    </span>
                  </li>
                )}
              </For>
            </ul>
          </section>
        </Show>

        <Show when={admin() && view()!.names.length}>
          <section class="section">
            <h2>Reserved names</h2>
            <ul class="list">
              <For each={view()!.names}>
                {(name) => (
                  <li class="row">
                    <span class="row-main"><span class="mono">{name}</span></span>
                    <span class="row-end">
                      <Confirm label="Remove" yes="Remove" ask={`Remove ${name}? A new app could then take the name, and what other apps keep under it.`} onYes={async () => {
                        await attempt("Couldn't remove it", async () => { await api(`/api/names/${name}/release`, {}); say(`Removed ${name}`, { kind: "success" }); });
                        refetch();
                      }} />
                    </span>
                  </li>
                )}
              </For>
            </ul>
            <p class="hint">For things that aren't apps here, like a project on another server or a shared folder. No app can be created with one of these names.</p>
          </section>
        </Show>
      </Show>
    </Show>
  );
}

function NewToken(props: { issuer: Issuer; issuers: Issuer[]; apps: string[]; names: string[]; onIssuer: (key: string) => void; onMade: (made: Made) => void }) {
  const allows = (kind: Issuer["for"][number]) => props.issuer.for.includes(kind);
  const [target, setTarget] = createSignal(allows("all") ? "all" : "");
  const [newName, setNewName] = createSignal("");
  const [scopes, setScopes] = createSignal<string[]>([]);
  const [label, setLabel] = createSignal("");
  const wanted = () => (target() === NEW_NAME ? `name:${newName().trim()}` : target());
  const ready = () => label().trim() && scopes().length && target() && (target() !== NEW_NAME || newName().trim());
  const make = async (event: SubmitEvent) => {
    event.preventDefault();
    await attempt("Couldn't make a token", async () => {
      props.onMade(await api<Made>("/api/app-tokens", { app: props.issuer.app, site: props.issuer.site, label: label(), for: wanted(), scopes: scopes().join(" ") }));
      setLabel("");
      if (target() === NEW_NAME) setTarget("");
      setNewName("");
    });
  };
  return (
    <form class="card stack" onSubmit={make}>
      <div class="field-row">
        <Field label="App">
          <select class="select" onChange={(event) => props.onIssuer(event.currentTarget.value)}>
            <For each={props.issuers}>{(issuer) => <option value={issuerKey(issuer)} selected={issuer === props.issuer}>{issuer.host}</option>}</For>
          </select>
        </Field>
        <Field label="For">
          <select class="select" value={target()} onChange={(event) => setTarget(event.currentTarget.value)}>
            <Show when={!allows("all")}><option value="" disabled>Pick one</option></Show>
            <Show when={allows("all")}><option value="all">Everything</option></Show>
            <Show when={allows("app")}>
              <optgroup label="Apps"><For each={props.apps}>{(app) => <option value={`app:${app}`}>{app}</option>}</For></optgroup>
            </Show>
            <Show when={allows("name") && (props.names.length || admin())}>
              <optgroup label="Names">
                <For each={props.names}>{(name) => <option value={`name:${name}`}>{name}</option>}</For>
                <Show when={admin()}><option value={NEW_NAME}>New name…</option></Show>
              </optgroup>
            </Show>
          </select>
        </Field>
        <Show when={target() === NEW_NAME}>
          <Field label="New name">
            <input class="input mono" maxlength={63} pattern="[a-z0-9][a-z0-9\-]*" placeholder="design-assets" value={newName()} onInput={(event) => setNewName(event.currentTarget.value)} />
          </Field>
        </Show>
      </div>
      <div class="app-picks" role="group" aria-label="What it can do">
        <For each={Object.entries(props.issuer.scopes)}>
          {([scope, description]) => (
            <label class="pick"><input type="checkbox" checked={scopes().includes(scope)}
              onChange={(event) => setScopes(event.currentTarget.checked ? [...scopes(), scope] : scopes().filter((other) => other !== scope))} /> {description}</label>
          )}
        </For>
      </div>
      <div class="field-row">
        <Field label="Label"><input class="input" maxlength={40} placeholder="laptop" value={label()} onInput={(event) => setLabel(event.currentTarget.value)} /></Field>
        <button class="btn" disabled={!ready()}>New token</button>
      </div>
    </form>
  );
}
