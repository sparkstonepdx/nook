import { For, Show, createSignal } from "solid-js";
import { createResource } from "../resource";
import { useParams } from "@solidjs/router";
import { api, attempt, say } from "../api";
import { Field, PageHead, TokenBox, Confirm } from "../components";

type Token = { id: string; app: string; label: string; created: number; by?: string };
type Tokens = { tokens: Token[]; base: string };

const MADE_ON_SERVER = "(on the server)"; // MadeOnServer in internal/core/link.go
const madeWhere = (token: Token) => {
  if (!token.by) return "made";
  return token.by === MADE_ON_SERVER ? "made on the server" : `made by ${token.by}`;
};

export default function DeployPage() {
  const params = useParams();
  const [data, { refetch }] = createResource(() => params.app, (app) => api<Tokens>(`/api/apps/${app}/tokens`));
  const [fresh, setFresh] = createSignal<{ token: string; info: Token } | null>(null);
  const [site, setSite] = createSignal("");
  const [howto, { refetch: refetchHowto }] = createResource(() => [params.app, site()] as const, ([app, s]) =>
    api<{ text: string; repo: string; sites: string[] }>(`/api/apps/${app}/instructions?site=${encodeURIComponent(s)}`));
  const selfSigned = () => /:\d+\/api\//.test(data()?.base ?? "");

  return (
    <>
      <PageHead title="Deploy" back={{ href: `/apps/${params.app}`, label: params.app! }} />
      <p class="lede">
        Publish {params.app} from its code. Make a token, save it in your GitHub repo, then add the workflow below. After that, each change to the main branch goes live by itself.
      </p>
      <Show when={data.error}><div class="note note-bad">{String(data.error!.message)}</div></Show>
      <Show when={selfSigned()}>
        <div class="note note-warn">Deploys won't work yet, because this dashboard has no address of its own. Set one on the Server page first.</div>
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
            <For each={data()?.tokens} fallback={<li class="row"><span class="empty">No tokens yet. Make one below.</span></li>}>
              {(t) => (
                <li class="row">
                  <span class="row-main"><span>{t.label || "no label"}</span><small><span class="mono">{t.id}</span> · {madeWhere(t)} {new Date(t.created * 1000).toLocaleDateString()}</small></span>
                  <span class="row-end">
                    <Confirm label="Revoke" yes="Revoke" ask={`Revoke ${t.label || t.id}? Whatever deploys with it will stop working right away.`} onYes={async () => {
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
              <Field label="Label"><input class="input" name="label" maxlength={40} placeholder="github: owner/repo" /></Field>
              <button class="btn">New token</button>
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
          <p class="hint">Everything your repo needs, apart from the token.</p>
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
