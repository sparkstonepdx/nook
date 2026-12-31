import { For, Show, createSignal } from "solid-js";
import { createResource } from "../resource";
import { api, attempt, say } from "../api";
import { listOf } from "../format";
import { AppTokens } from "../apptokens";
import { Field, PageHead, Confirm, Sheet } from "../components";

type User = { name: string; created: string; invitedBy: string; me: boolean; admin: boolean; apps: string[] };
type Users = { users: User[]; inviteHours: number };

// Admin: the whole dashboard and every app. Member: no dashboard, only the sites of the apps ticked here, when
// those apps have their nook login on.
function Access(props: { apps: string[]; admin: boolean; picked: string[]; onChange: (admin: boolean, picked: string[]) => void }) {
  return (
    <div class="stack">
      <div class="seg" role="group" aria-label="Access">
        <button type="button" class={{ on: props.admin }} aria-pressed={props.admin ? "true" : "false"} onClick={() => props.onChange(true, props.picked)}>Everything</button>
        <button type="button" class={{ on: !props.admin }} aria-pressed={!props.admin ? "true" : "false"} onClick={() => props.onChange(false, props.picked)}>Only some apps</button>
      </div>
      <Show when={!props.admin}>
        <Show when={props.apps.length} fallback={<p class="hint">No apps yet.</p>}>
          <div class="app-picks">
            <For each={props.apps}>
              {(a) => (
                <label class="pick"><input type="checkbox" checked={props.picked.includes(a)}
                  onChange={(e) => props.onChange(false, e.currentTarget.checked ? [...props.picked, a] : props.picked.filter((x) => x !== a))} /> {a}</label>
              )}
            </For>
          </div>
        </Show>
        <p class="hint">They can open these apps' sites, but not this dashboard. An app only asks for a login if you turn that on, under Access on its page.</p>
      </Show>
    </div>
  );
}

function accessText(person: User) {
  if (person.admin) return "Can do everything";
  return person.apps.length ? `Can use ${listOf(person.apps)}` : "Can't use any apps yet";
}

export default function UsersPage() {
  const [data, { refetch }] = createResource(() => api<Users>("/api/users"));
  const [apps] = createResource(() => api<{ apps: { name: string }[] }>("/api/overview").then((o) => o.apps.map((a) => a.name)).catch(() => [] as string[]));
  const [link, setLink] = createSignal("");
  const [inv, setInv] = createSignal<{ admin: boolean; picked: string[] }>({ admin: true, picked: [] });
  const [editing, setEditing] = createSignal<{ name: string; admin: boolean; picked: string[] } | null>(null);
  const [inviting, setInviting] = createSignal(false);
  const closeInvite = () => { setInviting(false); setLink(""); setInv({ admin: true, picked: [] }); };
  const act = async (fn: () => Promise<unknown>, ok: string) => {
    if (await attempt("That didn't work", fn)) { say(ok, { kind: "success" }); refetch(); }
  };
  return (
    <>
      <PageHead title="People">
        <button class="btn" onClick={() => setInviting(true)}>Invite someone</button>
      </PageHead>
      <section class="section people">
        <ul class="list">
          <For each={data()?.users}>
            {(person) => (
              <li class="row">
                <span class="row-main">
                  <span>{person.name}<Show when={person.me}> <span class="badge">you</span></Show></span>
                  <small>{accessText(person)}. Joined {new Date(person.created).toLocaleDateString()}{person.invitedBy ? `, invited by ${person.invitedBy}` : ""}.</small>
                </span>
                <span class="row-end"><Show when={!person.me}>
                  <button class="btn btn-ghost btn-sm" onClick={() => setEditing({ name: person.name, admin: person.admin, picked: person.apps })}>Change access</button>
                  <Confirm label="Remove" yes="Remove" ask={`Remove ${person.name}? They're logged out of everything right away.`} onYes={() => act(() => api(`/api/users/${encodeURIComponent(person.name)}/remove`, {}), `Removed ${person.name}`)} />
                </Show></span>
              </li>
            )}
          </For>
        </ul>
      </section>

      <Sheet open={inviting()} title="Invite someone" onClose={closeInvite}>
        <Show when={link()} fallback={
          <div class="stack">
            <Access apps={apps() ?? []} admin={inv().admin} picked={inv().picked} onChange={(admin, picked) => setInv({ admin, picked })} />
            <div class="actions-row"><button class="btn" disabled={!inv().admin && !inv().picked.length} onClick={() => act(async () => setLink((await api<{ link: string }>("/api/users/invite", { admin: inv().admin, apps: inv().picked })).link), "Invite link made")}>Make an invite link</button></div>
          </div>
        }>
          <div class="stack">
            <p>Send this link to them privately. They pick a name and password when they open it. It works once, within {data()?.inviteHours ?? 24} hours.</p>
            <div class="field-row">
              <input class="input mono" readonly value={link()} aria-label="Invite link" onFocus={(e) => e.currentTarget.setSelectionRange(0, e.currentTarget.value.length)} />
              <button class="btn btn-secondary" onClick={() => { navigator.clipboard?.writeText(link()); say("Invite link copied"); }}>Copy</button>
            </div>
          </div>
        </Show>
      </Sheet>

      <AppTokens heading="Tokens" />
      <PasswordSection />

      <Sheet open={!!editing()} title={editing() ? `${editing()!.name}'s access` : ""} onClose={() => setEditing(null)}
        footer={<><button class="btn btn-secondary" onClick={() => setEditing(null)}>Cancel</button><button class="btn" onClick={() => {
          const e = editing()!; setEditing(null);
          act(() => api(`/api/users/${encodeURIComponent(e.name)}/access`, { admin: e.admin, apps: e.picked }), `Changed ${e.name}'s access`);
        }}>Save</button></>}>
        <Show when={editing()}>
          {(e) => <Access apps={apps() ?? []} admin={e().admin} picked={e().picked} onChange={(admin, picked) => setEditing({ ...e(), admin, picked })} />}
        </Show>
      </Sheet>
    </>
  );
}

export function PasswordSection() {
  return (
    <section class="section">
      <h2>Your password</h2>
      <form class="card stack" onSubmit={async (e) => {
        e.preventDefault();
        const form = e.currentTarget;
        const f = Object.fromEntries(new FormData(form));
        if (await attempt("That didn't work", () => api("/api/password", f).then(() => form.reset()))) say("Password changed", { kind: "success" });
      }}>
        <div class="field-row">
          <Field label="New password"><input class="input" name="password" type="password" autocomplete="new-password" minlength={12} required /></Field>
          <Field label="Again"><input class="input" name="password2" type="password" autocomplete="new-password" minlength={12} required /></Field>
          <button class="btn btn-secondary">Change</button>
        </div>
        <p class="hint">Use at least 12 characters. You'll be logged out everywhere else.</p>
      </form>
    </section>
  );
}
