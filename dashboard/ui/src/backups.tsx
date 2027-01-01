import { For, Show, createEffect, createRoot, createSignal, runWithOwner } from "solid-js";
import { createResource } from "./resource";
import { api, attempt, runCmd, say } from "./api";
import { newBackupSetup, nextBackupSetup, showsBackupSetup, type BackupSetupEvent } from "./backup-setup";
import { Confirm, Field, Sheet } from "./components";
import { bytes } from "./format";
import { live } from "./live";

// Backups (core/backup.go): set up once with an S3-compatible bucket, then daily, before each update, and on
// demand. Its own page (/backups); each app's page has its own switch and Restore.
type AppBackup = { app: string; snapshot?: string; added: number; size: number; files: number; frozen?: boolean; hooks?: number; error?: string };
export type BackupStatus = {
  configured: boolean; repo?: string; serverId: string; time: string; keep: string; skip: string[];
  running: boolean; started?: number; finished?: number; reason?: string; ok: boolean; error?: string;
  server?: AppBackup; apps: AppBackup[]; checked?: number; checkError?: string; lastOk?: number;
  appsHeld?: boolean; // a move keeps this server's apps stopped, and its backups with them
};
type Snapshot = { id: string; short_id: string; time: string; hostname: string; tags: string[] };

// live once a page that shows it opens (not at startup, which may be the login page), and kept across pages
const [status, setStatus] = createSignal<BackupStatus>();
// kept across pages too: a password shown once must still be there after a look at another page
const [setup, setSetup] = createSignal(newBackupSetup);
const moveSetup = (event: BackupSetupEvent) => setSetup((state) => nextBackupSetup(state, event));
let poke: (() => void) | undefined;
const refetchStatus = () => poke?.();
const load = () => {
  if (poke) return;
  runWithOwner(null, () => createRoot(() => {
    const b = live<BackupStatus>("backup");
    createEffect(b.data, (d) => { if (d) setStatus(d); });
    poke = b.poke;
  }));
};
export { status as backupStatus, refetchStatus };

const when = (unix: number) => new Date(unix * 1000).toLocaleString([], { weekday: "short", hour: "numeric", minute: "2-digit" });

/** The Server page's line about them. */
export function serverBackupText() {
  load();
  const known = status();
  if (!known) return "Checking…";
  if (!known.configured) return "Not set up yet. Without them, your data is only on this server";
  if (known.running) return "Backing up now";
  if (known.appsHeld) return "Off while your apps are stopped here";
  if (!known.finished) return `The first one runs at ${known.time}`;
  return known.ok ? `Last one ${when(known.finished)}` : `The last one failed, ${when(known.finished)}`;
}

export function Backups() {
  load();
  return (
    <div class="stack backups">
      <Show when={status()} fallback={<p class="hint">Reading…</p>}>
        {(s) => <Show when={!showsBackupSetup(setup(), s().configured)} fallback={<BackupSetup />}><BackupState s={s()} /></Show>}
      </Show>
    </div>
  );
}

function BackupState(props: { s: BackupStatus }) {
  const s = () => props.s;
  const added = () => s().apps.reduce((n, a) => n + a.added, s().server?.added ?? 0);
  let starting = false;
  const run = async () => {
    if (starting) return;
    starting = true;
    await attempt("Couldn't start a backup", async () => { await api("/api/backup/run", {}); say("Backup started", { kind: "success" }); });
    starting = false;
    refetchStatus();
  };
  return (
    <div class="stack">
      <Show when={s().running || s().appsHeld} fallback={
        <Show when={s().finished} fallback={<p>The first backup runs at {s().time}. You can also run one now.</p>}>
          <Show when={s().ok} fallback={<div class="note note-bad"><span>The last backup failed ({when(s().finished!)}): {s().error}</span></div>}>
            <p>Last backup {when(s().finished!)}: {s().apps.length} {s().apps.length === 1 ? "app" : "apps"} and nook's own settings, {bytes(added())} new. The next one is at {s().time}.</p>
          </Show>
        </Show>
      }>
        <Show when={s().running} fallback={<p class="note"><span>Backups are off while your apps are stopped here for a move, so they can't replace the other server's. They start again when you start your apps here, from <a class="link" href="/">Apps</a>.</span></p>}>
          <p class="note">Backing up… {s().apps.length} {s().apps.length === 1 ? "app" : "apps"} done so far.</p>
        </Show>
      </Show>
      <Show when={s().checkError}><div class="note note-bad"><span>The weekly check found a problem: {s().checkError}</span></div></Show>
      <p class="hint">To <span class="mono">{s().repo}</span>, encrypted. Kept: {s().keep.split(",").map((n, i) => `${n} ${["daily", "weekly", "monthly"][i]}`).join(", ")}. This server is <span class="mono">{s().serverId}</span>.<Show when={s().skip.length}> Left out: {s().skip.join(", ")}.</Show></p>
      <div class="actions-row"><button class="btn btn-secondary btn-sm" disabled={s().running || s().appsHeld} onClick={run}>Back up now</button></div>
    </div>
  );
}

function BackupSetup() {
  const [existing, setExisting] = createSignal(false);
  const password = () => { const now = setup(); return now.name === "password" ? now.password : ""; };
  const problem = () => { const now = setup(); return now.name === "form" ? now.problem : ""; };
  const saving = () => setup().name === "saving";
  return (
    <Show when={!password()} fallback={
      <div class="stack">
        <div class="note note-warn"><span>Backups are set up. This is their password, shown once: keep it somewhere other than this server, like a password manager. Without it, nobody can read the backups, not even you.</span></div>
        <div class="field-row">
          <input class="input mono" readonly value={password()} onFocus={(e) => e.currentTarget.select()} />
          <button type="button" class="btn btn-secondary" onClick={() => { navigator.clipboard?.writeText(password()); say("Password copied"); }}>Copy</button>
        </div>
        <button class="btn" onClick={() => { moveSetup({ name: "password saved" }); refetchStatus(); }}>I've saved it</button>
      </div>
    }>
      <form class="stack" onSubmit={async (e) => {
        e.preventDefault();
        const f = Object.fromEntries(new FormData(e.currentTarget)) as Record<string, string>;
        moveSetup({ name: "submitted" });
        try {
          const r = await api<{ password?: string }>("/api/backup/setup", { repo: f.repo, key: f.key, time: f.time, set: { secret: f.secret, password: existing() ? f.password : "" } });
          moveSetup({ name: "set up", password: r.password ?? "" });
          if (!r.password) say("Backups are set up", { kind: "success" });
          refetchStatus();
        } catch (err) { moveSetup({ name: "failed", problem: (err as Error).message }); }
      }}>
        <p class="hint">nook copies your apps, their data and its own settings to storage you rent elsewhere, encrypted. It does this every day and before each nook update. Any S3-compatible storage works, like Cloudflare R2 or Backblaze B2.</p>
        <Field label="Destination" hint="s3:https://ENDPOINT/BUCKET/PATH. For R2: s3:https://ACCOUNT_ID.r2.cloudflarestorage.com/BUCKET/nook">
          <input class="input mono" name="repo" required placeholder="s3:https://…r2.cloudflarestorage.com/backups/nook" autocomplete="off" />
        </Field>
        <div class="field-row">
          <Field label="Access key id"><input class="input mono" name="key" required autocomplete="off" /></Field>
          <Field label="Secret access key"><input class="input mono" name="secret" type="password" required autocomplete="off" /></Field>
        </div>
        <Field label="Daily at" hint="Server time"><input class="input" name="time" type="time" value="03:17" required /></Field>
        <label class="switch-row">
          <input type="checkbox" role="switch" checked={existing()} onChange={(e) => setExisting(e.currentTarget.checked)} />
          <span><span>Use backups you already have</span><small>From another server, or from this one before you reinstalled it. You'll need their password.</small></span>
        </label>
        <Show when={existing()}><Field label="Their password"><input class="input mono" name="password" type="password" required autocomplete="off" /></Field></Show>
        <Show when={problem()}><div class="note note-bad"><span>{problem()}</span></div></Show>
        <div class="actions-row"><button class="btn" disabled={saving()}>{saving() ? "Setting up…" : "Set up backups"}</button></div>
      </form>
    </Show>
  );
}

// On an app's page: whether it's backed up, its last backup, and restoring one.
export function appBackupText(app: string) {
  load();
  const known = status();
  if (!known) return "Checking…";
  if (!known.configured) return "Not set up on this server yet";
  if (known.skip.includes(app)) return "Not being backed up";
  const last = known.apps.find((backup) => backup.app === app);
  return last?.snapshot ? `Last backup ${when(known.finished ?? 0)}, ${bytes(last.size)}` : "It will be in the next backup";
}

export function AppBackupSheet(props: { app: string; open: boolean; onClose: () => void; after: (done?: Promise<unknown>) => void }) {
  const [restoring, setRestoring] = createSignal(false);
  const skipped = () => !!status()?.skip.includes(props.app);
  const change = async (on: boolean) => {
    await runCmd(on ? `${props.app} is backed up now` : `${props.app} isn't backed up any more`, `/api/apps/${props.app}/backup-skip`, { skip: !on });
    refetchStatus();
  };
  return (
    <>
      <Sheet open={props.open && !restoring()} title={`${props.app}'s backups`} onClose={props.onClose}>
        <Show when={status()?.configured} fallback={<p>Backups aren't set up on this server yet. <a class="link" href="/backups">Set them up</a></p>}>
          <div class="stack">
            <label class="switch-row">
              <input type="checkbox" role="switch" checked={!skipped()} onChange={(event) => change(event.currentTarget.checked)} />
              <span><span>Back up {props.app}</span><small>{appBackupText(props.app)}.</small></span>
            </label>
            <div class="actions-row"><button class="btn btn-secondary" onClick={() => setRestoring(true)}>Restore a backup</button></div>
          </div>
        </Show>
      </Sheet>
      <RestoreSheet app={props.app} open={restoring()} onClose={() => { setRestoring(false); props.onClose(); }} after={props.after} />
    </>
  );
}

function RestoreSheet(props: { app: string; open: boolean; onClose: () => void; after: (p?: Promise<unknown>) => void }) {
  const [snaps] = createResource(() => props.open && props.app, (app) => api<{ snapshots: Snapshot[] }>(`/api/backup/snapshots?app=${encodeURIComponent(app)}`).then((r) => r.snapshots ?? []));
  return (
    <Sheet open={props.open} title={`Restore ${props.app}`} onClose={props.onClose}>
      <div class="stack">
        <p class="hint">Pick a day. {props.app}'s data goes back to how it was then, and {props.app} restarts. nook keeps a copy of today's data too, in case you pick the wrong day.</p>
        <Show when={!snaps.error} fallback={<div class="note note-bad"><span>{String(snaps.error?.message)}</span></div>}>
          <Show when={snaps()} fallback={<p class="hint">Looking for backups…</p>}>
            <ul class="list">
              <For each={snaps()} fallback={<li class="row"><span class="empty">No backups of {props.app} yet.</span></li>}>
                {(sn) => (
                  <li class="row">
                    <span class="row-main"><span>{new Date(sn.time).toLocaleString([], { weekday: "short", month: "short", day: "numeric", hour: "numeric", minute: "2-digit" })}</span><small class="mono">{sn.short_id}</small></span>
                    <span class="row-end">
                      <Confirm label="Restore" class="btn btn-secondary btn-sm" ask={`Put ${props.app}'s data back to this one?`} yes="Restore" onYes={() => { props.onClose(); props.after(runCmd(`Restored ${props.app}`, `/api/apps/${props.app}/restore`, { snapshot: sn.id })); }} />
                    </span>
                  </li>
                )}
              </For>
            </ul>
          </Show>
        </Show>
      </div>
    </Sheet>
  );
}
