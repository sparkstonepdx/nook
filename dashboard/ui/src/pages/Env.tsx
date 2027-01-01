import { For, Show, createSignal } from "solid-js";
import { createResource } from "../resource";
import { useParams, useSearchParams } from "@solidjs/router";
import { api, runCmd } from "../api";
import { Field, PageHead, Confirm } from "../components";
import { saveTyped } from "../save-typed";

type Env = { vars: { key: string; value: string }[]; running: string[]; affected: string[]; scope: string; scopes: string[]; sites: string[] };

const isPreview = (s: string) => /^pr-\d+\./.test(s) || /-pr-\d+$/.test(s);
const label = (scope: string) => {
  if (scope === "app") return "The whole app";
  if (scope === "ci") return "Sent by GitHub, for the whole app";
  const [kind, name] = scope.split(":");
  return { site: `Only ${name}`, previews: `Previews of ${name}`, deploy: `Sent with ${name}'s last deploy` }[kind] ?? scope;
};
const explain: Record<string, string> = {
  app: "Every site of this app gets these.",
  site: "Only this site gets these. If the whole app has the same name, this value wins.",
  previews: "Every preview of this site gets these, and the site itself doesn't. Previews never see the site's own values, so its passwords stay out of them.",
  deploy: "These came with the site's last deploy, so you can't change them here. To use a different value, add one for the site itself.",
  ci: "GitHub sent these for every site of this app, so you can't change them here. To use a different value, add one for the whole app.",
};

export default function EnvPage() {
  const params = useParams();
  const [search, setSearch] = useSearchParams();
  const scope = () => (search.scope as string) || "app";
  const kind = () => scope().split(":")[0];
  const [data, { refetch }] = createResource(() => [params.app, scope()] as const, ([app, sc]) => api<Env>(`/api/apps/${app}/env?scope=${encodeURIComponent(sc)}`));
  const scopes = () => {
    const d = data();
    const all = ["app"];
    for (const s of d?.sites ?? []) if (!isPreview(s)) all.push(`site:${s}`, `previews:${s}`);
    for (const s of d?.scopes ?? []) if (!all.includes(s)) all.push(s);
    if (!all.includes(scope())) all.push(scope());
    return all;
  };
  const [shown, setShown] = createSignal<Set<string>>(new Set());
  const toggle = (k: string) => { const s = new Set(shown()); s.has(k) ? s.delete(k) : s.add(k); setShown(s); };
  const apply = async (title: string, body: { set?: Record<string, string>; unset?: string[] }) => {
    const done = await runCmd(title, `/api/apps/${params.app}/env`, { ...body, scope: scope() });
    refetch();
    return done.ok;
  };
  const saveForm = (form: HTMLFormElement, title: string, set: Record<string, string>) =>
    saveTyped(() => JSON.stringify([...new FormData(form)]), () => apply(title, { set }), () => form.reset());

  return (
    <>
      <PageHead title="Settings" back={{ href: `/apps/${params.app}`, label: params.app! }} />
      <section class="section">
        <div class="card stack">
          <Field label="For">
            <select class="select" onChange={(e) => setSearch({ scope: e.currentTarget.value === "app" ? undefined : e.currentTarget.value })}>
              <For each={scopes()}>{(s) => <option value={s} selected={s === scope()}>{label(s)}</option>}</For>
            </select>
          </Field>
          <p class="hint">
            {explain[kind()]}
            <Show when={data()?.affected.length}> When you save, {data()!.affected.join(", ")} will restart.</Show>
          </p>
          <details class="hint">
            <summary>If a name is set in more than one place</summary>
            The last of these wins: the app's own secrets.env, sent by GitHub, the whole app, services, previews, sent with a deploy, the site. nook always sets PORT, HOST, SITE and SITE_HOST itself.
          </details>
        </div>
      </section>
      <Show when={data.error}><div class="note note-bad">{String(data.error!.message)}</div></Show>

      <section class="section">
        <h2>What's set</h2>
        <ul class="list">
          <For each={data()?.vars} fallback={<li class="row"><span class="empty">Nothing set yet.</span></li>}>
            {(v) => (
              <li class="row">
                <span class="row-main"><span class="mono">{v.key}</span><small class="mono env-value">{shown().has(v.key) ? v.value : "••••••••"}</small></span>
                <span class="row-end">
                  <button class="btn btn-ghost btn-sm" onClick={() => toggle(v.key)}>{shown().has(v.key) ? "Hide" : "Show"}</button>
                  <Show when={!["deploy", "ci"].includes(kind())}><Confirm label="Remove" yes="Remove" ask={`Remove ${v.key}? The sites that use it will restart.`} onYes={() => apply(`Removed ${v.key}`, { unset: [v.key] })} /></Show>
                </span>
              </li>
            )}
          </For>
        </ul>
      </section>

      <Show when={!["deploy", "ci"].includes(kind())}>
      <section class="section">
        <h2>Add one</h2>
        <form class="card stack" onSubmit={(e) => {
          e.preventDefault();
          const form = e.currentTarget;
          const f = new FormData(form);
          const key = String(f.get("key")), value = String(f.get("value"));
          void saveForm(form, `Set ${key}`, { [key]: value });
        }}>
          <div class="field-row">
            <Field label="Name"><input class="input mono" name="key" required pattern="[A-Za-z_][A-Za-z0-9_]*" placeholder="VAPID_PRIVATE_KEY" autocomplete="off" /></Field>
            <Field label="Value"><input class="input mono" name="value" type="password" autocomplete="off" placeholder="value" /></Field>
            <button class="btn">Save</button>
          </div>
          <p class="hint">If the name is already there, this replaces its value.</p>
        </form>
      </section>

      <section class="section">
        <h2>Add several</h2>
        <form class="card stack" onSubmit={(e) => {
          e.preventDefault();
          const form = e.currentTarget;
          const set: Record<string, string> = {};
          for (const line of String(new FormData(form).get("lines")).split("\n")) {
            const m = line.match(/^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)=(.*)$/);
            if (m) set[m[1]] = m[2].trim().replace(/^"(.*)"$/, "$1").replace(/^'(.*)'$/, "$1");
          }
          if (Object.keys(set).length) void saveForm(form, `Set ${Object.keys(set).join(", ")}`, set);
        }}>
          <Field label="Lines" hint="One NAME=value on each line, like a .env file.">
            <textarea class="textarea mono" name="lines" rows={5} placeholder={"DATABASE_URL=...\nAPI_KEY=..."} autocomplete="off" spellcheck={false} />
          </Field>
          <button class="btn btn-secondary" style={{ "align-self": "flex-start" }}>Save all</button>
        </form>
      </section>
      </Show>
    </>
  );
}
