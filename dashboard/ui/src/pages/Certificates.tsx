import { For, Show, createSignal } from "solid-js";
import { createResource } from "../resource";
import { api, runCmd } from "../api";
import { Confirm, Field, PageHead, Sheet, StatusBadge } from "../components";
import { listOf } from "../format";

type Nested = { domain: string; status: string; detail?: string; expires?: string; retry?: string };
type CertDomain = { domain: string; for: string[] | null; wildcard: boolean; provider?: string; status?: string; detail?: string; expires?: string; retry?: string; nested?: Nested[] };
type Provider = { id: string; name: string; module: string; package: string; hint: string; tokenUrl?: string; steps?: string[] };
type Certs = { caddy: { version: string; preferWildcard: boolean; held: boolean; modules: Record<string, boolean> }; domains: CertDomain[] | null; providers: Provider[] };

const statusLabel: Record<string, string> = { issued: "ready", waiting: "waiting", limited: "waiting for the weekly limit", error: "failed" };
const pending = (s?: string) => s === "waiting" || s === "limited";
// When Let's Encrypt allows the next try, in the viewer's own time: "Sat, Nov 14, 12:21 AM".
const nextTry = (iso: string) => new Date(iso).toLocaleString([], { weekday: "short", month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });

// the zone a domain most likely is: its last two labels (apps.example.com is in example.com). Only a hint in the
// steps: nook finds the real zone when it checks the token.
const zoneOf = (d: string) => d.split(".").slice(-2).join(".");

// who uses a domain, short: "default domain and 18 apps", "wordbag and kinlog"
function usedBy(f: string[] | null) {
  if (!f?.length) return "no longer used by any app";
  const dflt = f.includes("default domain");
  const apps = f.filter((x) => x !== "default domain");
  const named = apps.length <= 2 ? apps.join(" and ") : `${apps.length} apps`;
  return dflt ? (apps.length ? `default domain and ${named}` : "default domain") : named;
}

// One shared (wildcard) certificate per domain, by DNS challenge, instead of one per address, so apps and pull
// request previews don't use up Let's Encrypt's weekly limit.
export default function CertificatesPage() {
  const [certs, { refetch }] = createResource(() => api<Certs>("/api/certificates"));
  const [setting, setSetting] = createSignal<CertDomain | null>(null);
  const [provider, setProvider] = createSignal("cloudflare");
  const after = async (p?: Promise<unknown>) => { await p; refetch(); };
  const prov = () => certs()?.providers.find((p) => p.id === provider());
  const hasPlugin = (id: string) => !!certs()?.caddy.modules[id];
  const without = () => (certs()?.domains ?? []).filter((d) => !d.wildcard).map((d) => d.domain);
  const anyWildcard = () => (certs()?.domains ?? []).some((d) => d.wildcard);

  return (
    <>
      <PageHead back={{ href: "/server", label: "Server" }} title="Certificates" />
      <p class="lede">Certificates give your sites https. nook gets and renews them by itself.</p>
      <Show when={certs.error}><div class="note note-bad">{String(certs.error!.message)}</div></Show>
      <Show when={certs.loading && !certs()}><p class="hint">Checking certificates…</p></Show>
      <Show when={certs()}>{(c) => (<div class="stack">
        <Show when={without().length}>
          <div class="note note-warn"><span>Use one shared certificate for <strong>{listOf(without())}</strong>. Without it every app and preview gets its own, and Let's Encrypt allows each domain 50 a week.</span></div>
        </Show>
        <ul class="list">
          <For each={c().domains ?? []}>
            {(d) => (
              <li class="cert-item"><div class="row">
                <span class="row-main">
                  <span><span class="mono">{d.wildcard ? `*.${d.domain}` : d.domain}</span><Show when={d.wildcard}> <StatusBadge ok={d.status === "issued"} warn={pending(d.status)}>{statusLabel[d.status ?? ""] ?? d.status}</StatusBadge></Show></span>
                  <small>{usedBy(d.for)} · {d.wildcard ? `one shared certificate, through ${c().providers.find((p) => p.id === d.provider)?.name ?? d.provider}` : "a certificate for each address"}
                    <Show when={d.expires}> · valid until {new Date(d.expires!).toLocaleDateString()}</Show></small>
                  <Show when={d.retry}><small class="next-try">Next try: {nextTry(d.retry!)}</small></Show>
                  <Show when={d.status === "error" || pending(d.status)}><small class={d.status === "error" ? "text-error" : ""}>{d.detail}</small></Show>

                </span>
                <span class="row-end">
                  <Show when={d.wildcard} fallback={<button class="btn btn-sm" onClick={() => setSetting(d)}>Share one certificate</button>}>
                    <button class="btn btn-ghost btn-sm" onClick={() => setSetting(d)}>Change token</button>
                    <Confirm label="Stop sharing" yes="Stop sharing" ask={`Stop sharing one certificate on ${d.domain}? Each address gets its own again, and those count towards the weekly limit.`} onYes={() => after(runCmd(`Each address on ${d.domain} gets its own certificate`, `/api/certificates/${encodeURIComponent(d.domain)}/remove`, {}))} />
                  </Show>
                </span>
              </div>
              <Show when={d.nested?.length}>
                <ul class="nested-certs" aria-label={`Shared certificates under ${d.domain}`}>
                  <For each={d.nested}>
                    {(n) => (
                      <li>
                        <span class="mono">*.{n.domain}</span>
                        <StatusBadge ok={n.status === "issued"} warn={pending(n.status)}>{statusLabel[n.status] ?? n.status}</StatusBadge>
                        <Show when={n.status === "error"}><small class="text-error">{n.detail}</small></Show>
                      </li>
                    )}
                  </For>
                </ul>
              </Show>
              </li>
            )}
          </For>
        </ul>
        <details class="chart-table">
          <summary>What a shared certificate covers</summary>
          <p class="hint">It's called a wildcard certificate, and it covers one level: <span class="mono">blog.example.com</span>. A site deeper down, like the pull request preview <span class="mono">pr-12.blog.example.com</span>, gets another (<span class="mono">*.blog.example.com</span>) by itself. The domain keeps its own certificate, and so does every site until the shared one is ready. If Let's Encrypt's weekly limit is reached, new sites wait for the shared one.</p>
        </details>
        <ul class="list">
          <li class="row">
            <span class="row-main">
              <span>Caddy, the web server <span class="mono">{c().caddy.version || "?"}</span></span>
              <small>{c().providers.map((p) => `${p.name} plugin: ${hasPlugin(p.id) ? "added" : "not added"}`).join(" · ")}<Show when={c().caddy.held}> · new versions come with the system updates, on the Server page</Show></small>
              <Show when={anyWildcard() && !c().caddy.preferWildcard}><small class="text-error">Caddy {c().caddy.version} can't share a certificate between your apps' addresses. Update it to 2.10 or later.</small></Show>
            </span>
            <span class="row-end">
              <Show when={c().caddy.held}><Confirm label="Update Caddy" yes="Update" ask="Update Caddy, keeping its plugins? Sites pause for a few seconds while it restarts." onYes={() => after(runCmd("Updated Caddy", "/api/caddy/upgrade", {}))} /></Show>
            </span>
          </li>
        </ul>
      </div>)}</Show>

      <Sheet open={!!setting()} title={setting()?.wildcard ? `Change the token for ${setting()?.domain}` : `One certificate for ${setting()?.domain ?? ""}`} onClose={() => setSetting(null)}
        footer={<><button class="btn btn-secondary" onClick={() => setSetting(null)}>Cancel</button><button class="btn" type="submit" form="wildcard" disabled={!hasPlugin(provider())}>Save</button></>}>
        <Show when={setting()}>{(d) => (
          <form id="wildcard" class="stack" onSubmit={(e) => {
            e.preventDefault();
            const f = new FormData(e.currentTarget);
            const domain = d().domain;
            setSetting(null);
            after(runCmd(`Sharing one certificate on ${domain}`, "/api/certificates", { domain, provider: provider(), token: String(f.get("token") || "") }));
          }}>
            <p class="hint">nook adds a DNS record to prove <span class="mono">{d().domain}</span> is yours, so its DNS has to be at one of these providers.</p>
            <Field label="DNS provider">
              <select class="select" onChange={(e) => setProvider(e.currentTarget.value)}>
                <For each={certs()?.providers}>{(p) => <option value={p.id} selected={p.id === provider()}>{p.name}</option>}</For>
              </select>
            </Field>
            <Show when={hasPlugin(provider())} fallback={
              <div class="stack">
                <div class="note note-warn"><span>The web server, Caddy, needs a {prov()?.name} plugin first. Sites pause for a few seconds while it's added.</span></div>
                <button type="button" class="btn btn-secondary" onClick={() => after(runCmd(`Added the ${prov()?.name} plugin to Caddy`, "/api/caddy/plugin", { provider: provider() }))}>Add the {prov()?.name} plugin to Caddy</button>
              </div>
            }>
              <Show when={prov()?.steps?.length}>
                <div class="token-steps">
                  <strong>Make a {prov()?.name} token</strong>
                  <ol>
                    <For each={prov()!.steps}>{(step) => <li>{step.replace("{zone}", zoneOf(d().domain))}</li>}</For>
                  </ol>
                  <Show when={prov()?.tokenUrl}><a class="btn btn-secondary btn-sm" href={prov()!.tokenUrl} target="_blank" rel="noopener">Open {prov()?.name}'s API Tokens page ↗</a></Show>
                </div>
              </Show>
              <Field label="API token" hint={prov()?.hint}>
                <input class="input mono" name="token" type="password" autocomplete="off" required />
              </Field>
              <p class="hint">nook checks that the token works before saving it. Only the server's root user can read it. Sites pause for a few seconds while the web server restarts.</p>
            </Show>
          </form>
        )}</Show>
      </Sheet>
    </>
  );
}
