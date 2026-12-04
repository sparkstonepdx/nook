import { For, Show, createResource, createSignal } from "solid-js";
import { A, useParams } from "@solidjs/router";
import { api, attempt, say } from "../api";
import { Field, PageHead, TokenBox, Confirm } from "../components";

type Token = { id: string; app: string; label: string; created: number; read?: boolean };
type Tokens = { tokens: Token[]; base: string };

export default function DeployPage() {
  const params = useParams();
  const [data, { refetch }] = createResource(() => params.app, (app) => api<Tokens>(`/api/apps/${app}/tokens`));
  const [fresh, setFresh] = createSignal<{ token: string; info: Token } | null>(null);
  const [freshRead, setFreshRead] = createSignal<{ token: string; info: Token } | null>(null);
  const deployTokens = () => data()?.tokens.filter((t) => !t.read);
  const readTokens = () => data()?.tokens.filter((t) => t.read);
  const [site, setSite] = createSignal("");
  const [howto, { refetch: refetchHowto }] = createResource(() => [params.app, site()] as const, ([app, s]) =>
    api<{ text: string; repo: string; sites: string[] }>(`/api/apps/${app}/instructions?site=${encodeURIComponent(s)}`));
  const selfSigned = () => /:\d+\/api\//.test(data()?.base ?? "");

  return (
    <>
      <PageHead title="Deploy" back={{ href: "/", label: "Apps" }} detail={params.app} />
      <p class="lede">
        Any CI deploys with one HTTPS request: POST the folder as a .tar.gz to the site's URL with a deploy token.
        Add <span class="mono">?pr=N</span> for a preview, and <span class="mono">-F "env.KEY=value"</span> to send that site's env.
      </p>
      <Show when={data.error}><div class="note note-bad">{String(data.error!.message)}</div></Show>
      <Show when={selfSigned()}>
        <div class="note note-warn">The dashboard has no address yet, so deploys would go to the IP's self-signed certificate, which curl refuses. Set one on the Domains page.</div>
      </Show>

      <section class="section">
        <h2>Tokens</h2>
        <div class="stack">
          <Show when={fresh()}>
            <div class="card stack">
              <p class="cmd-line"><strong>New token</strong> <span class="mono text-secondary">{fresh()!.info.id}</span></p>
              <TokenBox token={fresh()!.token} repo={howto()?.repo} />
            </div>
          </Show>
          <ul class="list">
            <For each={deployTokens()} fallback={<li class="row"><span class="empty">No tokens. Make one below.</span></li>}>
              {(t) => (
                <li class="row">
                  <span class="row-main"><span>{t.label || "no label"}</span><small><span class="mono">{t.id}</span> · made {new Date(t.created * 1000).toLocaleDateString()}</small></span>
                  <span class="row-end">
                    <Confirm label="Revoke" yes="Revoke" ask={`Revoke token ${t.id}? Deploys using it stop working right away.`} onYes={async () => {
                      await attempt("Couldn't revoke it", async () => { await api(`/api/apps/${params.app}/tokens/${t.id}/revoke`, {}); say(`Revoked ${t.id}`, { kind: "success" }); });
                      refetch();
                    }} />
                  </span>
                </li>
              )}
            </For>
          </ul>
          <form class="card" onSubmit={async (e) => {
            e.preventDefault();
            const form = e.currentTarget;
            await attempt("Couldn't make a token", async () => {
              setFresh(await api(`/api/apps/${params.app}/tokens`, { label: String(new FormData(form).get("label")) }));
              form.reset();
              refetch();
            });
          }}>
            <div class="field-row">
              <Field label="Label"><input class="input" name="label" maxLength={40} placeholder="github: owner/repo" /></Field>
              <button class="btn">New token</button>
            </div>
          </form>
        </div>
      </section>

      <section class="section">
        <h2>Install tokens</h2>
        <div class="stack">
          <p class="hint">For reading {params.app}'s sites that need a token or a login, like installing from a registry on a laptop or in another project's CI. GET and HEAD only, on {params.app}'s sites: they deploy and publish nothing. The site sees the label.</p>
          <Show when={freshRead()}>
            <div class="card stack">
              <p class="cmd-line"><strong>New install token</strong> <span class="mono text-secondary">{freshRead()!.info.id}</span></p>
              <div class="note note-warn"><span>Shown once: the server keeps only its hash.</span></div>
              <div class="field-row">
                <input class="input mono" readonly value={freshRead()!.token} onFocus={(e) => e.currentTarget.setSelectionRange(0, e.currentTarget.value.length)} />
                <button type="button" class="btn btn-secondary" onClick={() => { navigator.clipboard?.writeText(freshRead()!.token); say("Token copied"); }}>Copy</button>
              </div>
            </div>
          </Show>
          <Show when={readTokens()?.length}>
            <ul class="list">
              <For each={readTokens()}>
                {(t) => (
                  <li class="row">
                    <span class="row-main"><span>{t.label || "no label"}</span><small><span class="mono">{t.id}</span> · made {new Date(t.created * 1000).toLocaleDateString()}</small></span>
                    <span class="row-end">
                      <Confirm label="Revoke" yes="Revoke" ask={`Revoke install token ${t.id}? Installs using it stop working right away.`} onYes={async () => {
                        await attempt("Couldn't revoke it", async () => { await api(`/api/apps/${params.app}/tokens/${t.id}/revoke`, {}); say(`Revoked ${t.id}`, { kind: "success" }); });
                        refetch();
                      }} />
                    </span>
                  </li>
                )}
              </For>
            </ul>
          </Show>
          <form class="card" onSubmit={async (e) => {
            e.preventDefault();
            const form = e.currentTarget;
            await attempt("Couldn't make a token", async () => {
              setFreshRead(await api(`/api/apps/${params.app}/tokens`, { label: String(new FormData(form).get("label")), read: "true" }));
              form.reset();
              refetch();
            });
          }}>
            <div class="field-row">
              <Field label="Label"><input class="input" name="label" maxLength={40} placeholder="laptop" /></Field>
              <button class="btn btn-secondary">New install token</button>
            </div>
          </form>
        </div>
      </section>

      <section class="section">
        <div class="page-head">
          <h2>Setup instructions</h2>
          <div class="page-actions">
            <button class="btn btn-secondary btn-sm" onClick={async () => { await navigator.clipboard.writeText(howto()?.text ?? ""); say("Instructions copied"); }}>Copy all</button>
          </div>
        </div>
        <div class="stack">
          <p class="hint">The workflow and everything else a repo needs, apart from the token above. <span class="mono">nook-admin instructions {params.app}</span> prints them too.</p>
          <form class="card" onSubmit={async (e) => {
            e.preventDefault();
            const repo = String(new FormData(e.currentTarget).get("repo")).trim();
            await attempt("Couldn't save the repo", async () => {
              await api(`/api/apps/${params.app}/repo`, { repo });
              say("Repo saved", { kind: "success" });
              refetchHowto();
            });
          }}>
            <div class="field-row">
              <Field label="Site">
                <input class="input mono" list="deploy-sites" value={site()} placeholder={params.app} onChange={(e) => setSite(e.currentTarget.value.trim())} />
                <datalist id="deploy-sites"><For each={howto()?.sites}>{(s) => <option value={s} />}</For></datalist>
              </Field>
              <Field label="GitHub repo"><input class="input mono" name="repo" value={howto()?.repo ?? ""} placeholder="owner/name" /></Field>
              <button class="btn btn-secondary">Save</button>
            </div>
          </form>
          <pre class="output instructions"><code>{howto()?.text}</code></pre>
        </div>
      </section>
    </>
  );
}
