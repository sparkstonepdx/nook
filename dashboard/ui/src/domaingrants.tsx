import { For, Show, createSignal } from "solid-js";
import { createResource } from "./resource";
import { api, runCmd } from "./api";
import { grantLabel } from "./apps";
import { Confirm, Field, Sheet, StatusBadge } from "./components";

// The addresses apps may use: the list, and allowing another. For every app on Domains, or for one on its own page.

export type Grant = { app: string; kind: string; name: string; ports?: string };
export type Domains = {
  baseDomain: string; baseDomainUnfinished?: boolean; ip: string; apps: string[]; grants: Grant[];
  dns: { type: string; name: string; value: string; note: string }[];
  dashboardHost: string; ipAccess: boolean; ipPort: string; cloudflare?: boolean;
};
type DNSChange = { type: string; name: string; value: string; action: "ok" | "add" | "replace"; old?: string[] };
type DNSPlan = { domain: string; app: string; zone: string; changes: DNSChange[] };
type After = (done?: Promise<unknown>) => void;

const kindLabel: Record<string, string> = {
  domain: "This domain and everything under it", sub: "Everything under this domain", host: "Only this address",
  "port-domain": "Its own ports, no website", "port-host": "Its own ports at this address, no website",
};
const isPorts = (kind: string) => kind === "port-domain" || kind === "port-host";
const dnsLabel = { ok: "already set", add: "will be added", replace: "will be replaced" };

export function DomainGrants(props: { domains: Domains; app?: string; after: After }) {
  const [planFor, setPlanFor] = createSignal<{ app: string; domain: string } | null>(null);
  const grants = () => props.domains.grants.filter((grant) => !props.app || grant.app === props.app);
  const remove = (grant: Grant) => props.after(runCmd(`${grant.app} can't use ${grantLabel(grant.kind, grant.name)} now`, "/api/grants", { ...grant, op: "remove" }));
  return (
    <>
      <ul class="list">
        <For each={grants()} fallback={<li class="row"><span class="empty">No addresses allowed yet.</span></li>}>
          {(grant) => (
            <li class="row">
              <span class="row-main"><span class="mono">{grantLabel(grant.kind, grant.name)}<Show when={grant.ports}> {grant.ports!.split(",").join(", ")}</Show></span><small>{props.app ? "" : `${grant.app} · `}{kindLabel[grant.kind]}</small></span>
              <span class="row-end">
                <Show when={grant.ports && props.domains.cloudflare}><button class="btn btn-secondary btn-sm" onClick={() => setPlanFor({ app: grant.app, domain: grant.name })}>Set up DNS</button></Show>
                <Confirm label="Remove" yes="Remove" onYes={() => remove(grant)} ask={grant.ports
                  ? `Stop ${grant.app} using ${grant.name}'s ports ${grant.ports}? ${grant.app} will restart. Its DNS records stay until you delete them.`
                  : `Stop ${grant.app} using ${grantLabel(grant.kind, grant.name)}? Its sites there will go offline.`} />
              </span>
            </li>
          )}
        </For>
      </ul>
      <DNSSheet wanted={planFor()} onClose={() => setPlanFor(null)} after={props.after} />
    </>
  );
}

function DNSSheet(props: { wanted: { app: string; domain: string } | null; onClose: () => void; after: After }) {
  const [plan] = createResource(() => props.wanted, (wanted) => api<DNSPlan>("/api/dns/plan", wanted));
  const pending = () => (plan()?.changes ?? []).filter((change) => change.action !== "ok");
  const replaced = () => pending().filter((change) => change.action === "replace");
  const apply = () => {
    const wanted = props.wanted!;
    props.onClose();
    props.after(runCmd(`DNS is set up for ${wanted.domain}`, "/api/dns/set", wanted));
  };
  return (
    <Sheet open={!!props.wanted} title={`DNS for ${props.wanted?.domain}`} onClose={props.onClose}
      footer={<><button class="btn btn-secondary" onClick={props.onClose}>{pending().length ? "Cancel" : "Close"}</button><Show when={pending().length}>
        <button class="btn" onClick={apply}>{replaced().length ? `Replace ${replaced().length} and add ${pending().length - replaced().length}` : `Add ${pending().length}`}</button>
      </Show></>}>
      <Show when={plan.error}><div class="note note-bad">{String(plan.error?.message)}</div></Show>
      <Show when={plan.loading}><p class="hint">Asking {props.wanted?.app} and Cloudflare…</p></Show>
      <Show when={!plan.error && plan()}>{(found) => (<>
        <p class="hint">{found().app} needs these records at Cloudflare, under {found().zone}. <Show when={!pending().length}>They're all there already.</Show></p>
        <Show when={replaced().some((change) => change.type === "MX")}><div class="note note-warn"><span>This changes where the domain's email goes. New mail will arrive at {found().app} instead.</span></div></Show>
        <ul class="list">
          <For each={found().changes}>{(change) => (
            <li class="row">
              <span class="row-main">
                <span class="mono">{change.type} {change.name}</span>
                <small class="mono dns-value">{change.value}</small>
                <For each={change.old}>{(old) => <small class="mono dns-value text-secondary"><s>{old}</s></small>}</For>
              </span>
              <span class="row-end"><StatusBadge ok={change.action === "ok" ? true : undefined} warn={change.action === "replace"}>{dnsLabel[change.action]}</StatusBadge></span>
            </li>
          )}</For>
        </ul>
      </>)}</Show>
    </Sheet>
  );
}

// what allowing an address sets up through Cloudflare, by kind (core.GrantThroughCloudflare)
const cloudflareSetup: Record<string, string> = {
  domain: "Points the domain and everything under it here, and gets one shared certificate for them.",
  sub: "Points everything under the domain here, and gets one shared certificate for them.",
  host: "Points the address here.",
  "port-host": "Points the address here.",
};
const examples: Record<string, string> = { host: "blog.client.com", "port-host": "mail.client.com" };

export function AllowAddress(props: { domains: Domains; app?: string; open: boolean; onClose: () => void; after: After }) {
  const [kind, setKind] = createSignal("domain");
  const allow = (event: SubmitEvent) => {
    event.preventDefault();
    const wanted = Object.fromEntries(new FormData(event.currentTarget as HTMLFormElement)) as Record<string, string>;
    if (props.app) wanted.app = props.app;
    if (wanted.ports) wanted.ports = wanted.ports.replace(/[\s,]+/g, ",").replace(/^,|,$/g, "");
    if (props.domains.cloudflare) wanted.cloudflare = wanted.cloudflare ? "true" : "false";
    props.onClose();
    props.after(runCmd(`${wanted.app} can use ${grantLabel(wanted.kind, wanted.name)}`, "/api/grants", { ...wanted, op: "add" }));
  };
  return (
    <Sheet open={props.open} title={props.app ? `Allow an address for ${props.app}` : "Allow an address"} onClose={props.onClose}
      footer={<><button class="btn btn-secondary" onClick={props.onClose}>Cancel</button><button class="btn" type="submit" form="allow">Allow</button></>}>
      <form id="allow" onSubmit={allow}>
        <Show when={!props.app}><Field label="App"><select class="select" name="app" required><For each={props.domains.apps}>{(app) => <option>{app}</option>}</For></select></Field></Show>
        <Field label="What it can use">
          <select class="select" name="kind" onChange={(event) => setKind(event.currentTarget.value)}>
            <For each={Object.entries(kindLabel)}>{([value, label]) => <option value={value} selected={kind() === value}>{label}</option>}</For>
          </select>
        </Field>
        <Field label={kind() in examples ? "Address" : "Domain"}><input class="input" name="name" required placeholder={examples[kind()] ?? "client.com"} /></Field>
        <Show when={props.domains.cloudflare && kind() !== "port-domain"}>
          <label class="switch-row">
            <input type="checkbox" role="switch" name="cloudflare" checked />
            <span><span>Set it up at Cloudflare for me</span><small>{cloudflareSetup[kind()]} Records you already have are never replaced.</small></span>
          </label>
        </Show>
        <Show when={isPorts(kind())}>
          <Field label="Ports" hint="For an app that answers on ports of its own, like a mail server. Each port belongs to one app. For a UDP port, add /udp, like 3478/udp."><input class="input mono" name="ports" required placeholder="25, 465, 587, 993" /></Field>
          <p class="hint">The app will restart. <Show when={kind() === "port-domain"} fallback={<>It gets a certificate for the address, and finds the address in <span class="mono">NOOK_PORT_HOSTS</span>.</>}>It finds the domain in <span class="mono">NOOK_PORT_DOMAINS</span>. The DNS records it needs show on Domains afterwards.</Show></p>
        </Show>
      </form>
    </Sheet>
  );
}
