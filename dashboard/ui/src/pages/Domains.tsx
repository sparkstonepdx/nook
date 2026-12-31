import { For, Show, createSignal } from "solid-js";
import { createResource } from "../resource";
import { api, runCmd, say } from "../api";
import { PageHead } from "../components";
import { AllowAddress, DomainGrants, type Domains } from "../domaingrants";

export default function DomainsPage() {
  const [data, { refetch }] = createResource(() => api<Domains>("/api/domains"));
  const after = async (done?: Promise<unknown>) => { await done; refetch(); };
  const [allowing, setAllowing] = createSignal(false);

  return (
    <>
      <PageHead back={{ href: "/server", label: "Server" }} title="Domains">
        <button class="btn" onClick={() => setAllowing(true)}>Allow an address</button>
      </PageHead>
      <Show when={data.error}><div class="note note-bad">{String(data.error!.message)}</div></Show>
      <Show when={!data.error && data()}>{(domains) => (<>
        <section class="section">
          <h2>What each app may use</h2>
          <DomainGrants domains={domains()} after={after} />
          <p class="hint">If two apps want the same address, the first one keeps it. If a domain has no www site, www goes to the domain.</p>
        </section>

        <Show when={domains().cloudflare}><OwnRecords /></Show>

        <section class="section">
          <h2>DNS records</h2>
          <ul class="list">
            <For each={domains().dns}>{(record) => (
              <li class="row">
                <span class="row-main">
                  <span><span class="mono">{record.type}</span> <span class="mono">{record.name}</span></span>
                  <small class="mono dns-value">{record.value}</small>
                  <Show when={record.note}><small>for {record.note}</small></Show>
                </span>
                <span class="row-end"><button type="button" class="btn btn-ghost btn-sm" aria-label={`Copy the ${record.type} value for ${record.name}`} onClick={() => navigator.clipboard?.writeText(record.value).then(() => say("Copied"))}>Copy</button></span>
              </li>
            )}</For>
          </ul>
          <p class="hint">Your domains need these wherever you manage their DNS, so they point to this server.</p>
        </section>

        <AllowAddress domains={domains()} open={allowing()} onClose={() => setAllowing(false)} after={after} />
      </>)}</Show>
    </>
  );
}

type OwnDNS = { on: boolean; names: { name: string; state: string; detail?: string; at: number }[] };
const ownLabel: Record<string, string> = { here: "Points here", added: "Record added", elsewhere: "Points somewhere else, so nook left it alone", nozone: "Your Cloudflare token doesn't cover this domain", error: "Couldn't add a record" };

// This server's own records: addresses it serves that don't point here get one through Cloudflare.
function OwnRecords() {
  const [own, { refetch }] = createResource(() => api<OwnDNS>("/api/dns/own"));
  const set = async (on: boolean) => { await runCmd(on ? "Adding records for new sites" : "No longer adding records", "/api/dns/own", { on: String(on) }); refetch(); };
  const notHere = () => (own()?.names ?? []).filter((n) => n.state !== "here");
  return (
    <section class="section">
      <h2>Add DNS records for me</h2>
      <Show when={own.error}><div class="note note-bad">{String(own.error!.message)}</div></Show>
      <Show when={own()}>{(o) => (<div class="stack">
        <label class="switch-row">
          <input type="checkbox" role="switch" checked={o().on} onChange={(e) => set(e.currentTarget.checked)} />
          <span><span>Add a record when a new site needs one</span><small>Through Cloudflare. nook never replaces a record that points somewhere else.</small></span>
        </label>
        <Show when={o().on && o().names.length}>
          <ul class="list">
            <For each={notHere()} fallback={<li class="row"><span class="empty">All {o().names.length} of your addresses point here.</span></li>}>
              {(n) => (
                <li class="row"><span class="row-main"><span class="mono">{n.name}</span><small class={n.state === "error" ? "text-error" : ""}>{ownLabel[n.state] ?? n.state}{n.detail && n.state !== "nozone" ? `: ${n.detail}` : ""}</small></span></li>
              )}
            </For>
          </ul>
        </Show>
      </div>)}</Show>
    </section>
  );
}

