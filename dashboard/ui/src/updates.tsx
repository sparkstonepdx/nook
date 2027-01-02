import { ago } from "./format";
import { Show, createEffect, createSignal } from "solid-js";
import { createResource } from "./resource";
import { ApiError, api, say, server } from "./api";
import { Sheet } from "./components";
import { Ansi } from "./ansi";
import { connectionLost, live } from "./live";
import { StepList, downloadLabel, percentOf, type ShownStep, type StepState } from "./steps";

type UpdateStatus = { current: string; latest: string; available: boolean; url: string; notes: string; checkedAt: string; error?: string; job?: UpdateJob };
type UpdateStep = "backup" | "download" | "check" | "install" | "save" | "setup" | "restart" | "goBack";
type UpdateJob = {
  from: string; to: string; steps: UpdateStep[]; step: UpdateStep; bytes?: number; total?: number; started: string;
  done?: boolean; error?: string; backupFailed?: string; setupFailed?: string; wentBack?: boolean;
};

// Updating, in one place: the banner and the footer both open the update sheet.
const [updateOpen, setUpdateOpen] = createSignal(false);
const UPDATED_KEY = "nook-updated";

// After the reload that finishes an update, say it worked.
export function sayIfUpdated() {
  try {
    const v = sessionStorage.getItem(UPDATED_KEY);
    if (v) { sessionStorage.removeItem(UPDATED_KEY); say(`Updated to nook ${v}`, { kind: "success" }); }
  } catch { /* storage off */ }
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

// Whether the updated server is back on version: its helper, which answers this, and this page's own process. The
// helper restarts last, so until it's back the page would only have errors to show.
async function isBackOn(version: string): Promise<boolean> {
  try {
    const helper = await api<UpdateStatus>("/api/update");
    if (helper.current !== version) return false;
    return !!server || (await api<{ version: string }>("/api/version")).version === version;
  } catch { return false; }
}

const isGoing = (job?: UpdateJob | null) => !!job && !job.done;

const stepLabels: Record<Exclude<UpdateStep, "goBack">, string> = {
  backup: "Backing up", download: "Downloading", check: "Checking its signature", install: "Putting it in place", save: "Saving a copy of nook's data",
  setup: "Updating the server's settings", restart: "Restarting the dashboard",
};

function shownSteps(job: UpdateJob): ShownStep[] {
  const at = job.steps.indexOf(job.step);
  const goesBack = job.steps.includes("goBack");
  const stateOf = (i: number): StepState => {
    if (goesBack && job.steps[i] === "restart") return "failed";
    if (job.wentBack && job.steps[i] === "goBack") return "done";
    if (i < at || (job.done && !job.error)) return "done";
    if (i > at) return "todo";
    return job.done ? "failed" : "now";
  };
  return job.steps.map((step, i) => {
    const shown: ShownStep = { key: step, label: step === "goBack" ? `Going back to ${job.from}` : stepLabels[step], state: stateOf(i) };
    if (step === "backup" && job.backupFailed) return { ...shown, state: "failed", note: `The backup didn't work, so nook updates without it: ${job.backupFailed}` };
    if (step === "download" && shown.state === "now") return { ...shown, label: downloadLabel(job.bytes, job.total), percent: percentOf(job.bytes, job.total) };
    return shown;
  });
}

type Phase = "ready" | "going" | "failed" | "slow";

const LOOK_EVERY_MS = 1500;
const RESTART_MAY_TAKE_MS = 300_000; // nook gives the new version 90 seconds to answer, and the old one again if it goes back

// The update that's going, live while there is one or the sheet is open.
const [job, setJob] = createSignal<UpdateJob | null>(null);
function WatchUpdate() {
  const update = live<{ job: UpdateJob | null }>("update");
  createEffect(update.data, (answer) => { if (answer) setJob(answer.job); });
  return null;
}

function UpdateSheet(props: { s: () => UpdateStatus | null | undefined; mutate: (v: UpdateStatus | null) => void }) {
  const [phase, setPhase] = createSignal<Phase>("ready");
  const [out, setOut] = createSignal("");
  let following = false; // not a signal: the loop asks for it right after it's set, when a signal still has its old value
  const [startedBefore, setStartedBefore] = createSignal(""); // the last update's start, to tell this one from it
  const target = () => (isGoing(job()) ? job()!.to : props.s()?.latest ?? "");
  const thisJob = () => { const current = job(); return current && current.started !== startedBefore() ? current : null; };
  const close = () => { setUpdateOpen(false); if (phase() !== "going") setPhase("ready"); };
  const fail = (why: string) => {
    if (!following) return; // the request and the job can both say so
    following = false;
    setOut(why);
    setPhase("failed");
    if (!updateOpen()) say("The update didn't install", { kind: "error", detail: why });
  };

  // The update is over when the dashboard runs the new version. It can't be asked while it restarts, so the time
  // that may take counts from when the steps before it stopped moving.
  const follow = async (version: string) => {
    setPhase("going");
    following = true;
    let moving = Date.now();
    while (following && Date.now() - moving < RESTART_MAY_TAKE_MS) {
      await sleep(LOOK_EVERY_MS);
      const current = thisJob();
      if (current?.done && current.error) return fail(current.error);
      if (isGoing(current) && current!.step !== "restart" && !connectionLost()) moving = Date.now();
      if (!(await isBackOn(version))) continue;
      following = false;
      setPhase("ready");
      if (!updateOpen()) { // hidden: whatever they're doing on this page isn't interrupted
        setJob(null);
        props.mutate(await api<UpdateStatus>("/api/update"));
        say(`Updated to nook ${version}`, { kind: "success" });
        return;
      }
      try { sessionStorage.setItem(UPDATED_KEY, version); } catch { /* storage off */ }
      location.reload();
      return;
    }
    if (!following) return;
    following = false;
    setPhase("slow");
  };

  const run = async () => {
    setStartedBefore(job()?.started ?? props.s()?.job?.started ?? "");
    void follow(props.s()!.latest);
    // The update restarts the updated server's dashboard, which usually cuts this request off (or, for another
    // server, the request relayed to it, which comes back as a 502): that's expected, not a failure. Any other error
    // is a real one: a refusal (another server that won't take this one's requests, throttling), or a download,
    // signature or disk failure.
    try {
      const r = await api<{ ok: boolean; out: string }>("/api/update", {});
      if (!r.ok) fail(r.out);
    } catch (e) {
      if (e instanceof ApiError && e.status < 500) fail(e.message);
    }
  };

  // one that someone else started, or this page before it was reloaded
  createEffect(() => (isGoing(job()) && phase() === "ready" ? job()!.to : ""), (version) => {
    if (!version) return;
    setStartedBefore("");
    void follow(version);
  });

  return (
    <Sheet open={updateOpen()} title={phase() === "failed" ? "The update didn't install" : "Update nook"} onClose={close}
      footer={
        <Show when={phase() === "ready"} fallback={<>
          <button class="btn btn-secondary" onClick={close}>{phase() === "going" ? "Hide" : "Close"}</button>
          <Show when={phase() === "slow"}><button class="btn" onClick={() => location.reload()}>Reload</button></Show>
        </>}>
          <button class="btn btn-secondary" onClick={close}>Not now</button>
          <button class="btn" onClick={run}>Install {props.s()?.latest}</button>
        </Show>
      }>
      <Show when={updateOpen() || phase() === "going" || isGoing(job() ?? props.s()?.job)}><WatchUpdate /></Show>
      <Show when={props.s()}>{(s) => (
        <div class="stack">
          <p class="update-versions"><span class="mono">{s().current}</span> <span aria-hidden="true">→</span> <strong class="mono">{target()}</strong></p>
          <Show when={phase() === "ready"}>
            <p class="hint">The dashboard restarts for a few seconds. Running sites aren't touched.</p>
            <Show when={s().notes}><div class="update-notes">{s().notes.replace(/^#+\s*/gm, "").trim()}</div></Show>
            <a class="link" href={s().url} target="_blank" rel="noopener">Release on GitHub ↗</a>
          </Show>
          <Show when={phase() !== "ready"}>
            {/* an older version of nook, on another server, doesn't say which step it's at */}
            <Show when={thisJob()} fallback={<Show when={phase() === "going"}><p class="note">Installing…</p></Show>}>
              {(current) => <StepList steps={shownSteps(current())} />}
            </Show>
          </Show>
          <Show when={phase() === "going"}><p class="hint">This page reloads when it's done. You can close this, and the update keeps going.</p></Show>
          <Show when={phase() === "slow"}><div class="note note-warn"><span>{target()} is installed, but the dashboard hasn't come back on it after 5 minutes. Reload to check; if the footer still shows the old version, nook's daily check restarts it, or run <span class="mono">sudo systemctl restart nook-web</span>.</span></div></Show>
          <Show when={phase() === "failed"}><pre class="output"><Ansi text={out()} /></pre></Show>
        </div>
      )}</Show>
    </Sheet>
  );
}

// One update check shared by the banner and the footer.
export function useUpdate() {
  const [s, { mutate }] = createResource(() => api<UpdateStatus>("/api/update").catch(() => null));
  return { s, mutate };
}

export function UpdateBanner(props: { s: () => UpdateStatus | null | undefined }) {
  return (<>
    <Show when={props.s()?.job?.done && props.s()!.job!.setupFailed}>
      {(why) => (
        <div class="note note-warn"><span>nook {props.s()!.job!.to} is installed, but updating the server's settings failed. To try again, run <span class="mono">sudo nook-admin install --upgrade</span>. What went wrong: {why()}</span></div>
      )}
    </Show>
    <Show when={props.s()?.available && props.s()!.job?.wentBack && props.s()!.job!.to === props.s()!.latest}>
      <div class="note note-warn"><span>{props.s()!.job!.error}</span></div>
    </Show>
    <Show when={props.s()?.available && !isGoing(props.s()?.job)}>
      <div class="note update-banner">
        <span>nook <strong>{props.s()!.latest}</strong> is ready to install.</span>
        <span class="page-actions">
          <a class="btn btn-ghost btn-sm" href={props.s()!.url} target="_blank" rel="noopener">What's new</a>
          <button class="btn btn-sm" onClick={() => setUpdateOpen(true)}>Update</button>
        </span>
      </div>
    </Show>
  </>);
}

// The version this server runs, when it last looked for a release, and a way to look now.
export function UpdateFooter(props: { s: () => UpdateStatus | null | undefined; mutate: (v: UpdateStatus | null) => void }) {
  const [checking, setChecking] = createSignal(false);
  const check = async () => {
    setChecking(true);
    try {
      const r = await api<UpdateStatus>("/api/update/check", {});
      props.mutate(r);
      if (r.error) say("Couldn't check for updates", { kind: "error", detail: r.error });
      else if (r.available) setUpdateOpen(true); // found one: go straight to installing it
      else say("nook is up to date", { kind: "success" });
    } catch (e) { say("Couldn't check for updates", { kind: "error", detail: (e as Error).message }); }
    setChecking(false);
  };
  // the version serving this page, not just the one the update installed: if they differ, the restart didn't take
  // (this dashboard's own: on another server, the status's current is that server's helper, so there's nothing to compare)
  const [running] = createResource(() => props.s()?.current, () => server ? Promise.resolve("") : api<{ version: string }>("/api/version").then((r) => r.version).catch(() => ""));
  return (
    <footer class="update-footer">
      <UpdateSheet s={props.s} mutate={props.mutate} />
      <Show when={props.s()} fallback={<span>nook</span>}>
        {(s) => (<>
          <span>nook <span class="mono">{running() || s().current}</span></span>
          <Show when={running() && s().current && running() !== s().current && running() !== "dev"}>
            <span class="text-error" title="The update installed, but the dashboard's process hasn't restarted onto it. The next daily check restarts it.">{s().current} installed, not running yet</span>
          </Show>
          <Show when={!s().error} fallback={<span class="text-error" title={s().error}>update check failed</span>}>
            <span>{s().available ? `${s().latest} is ready` : s().checkedAt ? `up to date, checked ${ago(Date.parse(s().checkedAt!) / 1000)}` : "not checked yet"}</span>
          </Show>
          <Show when={!isGoing(job() ?? s().job)} fallback={<button class="btn btn-ghost btn-sm" onClick={() => setUpdateOpen(true)}>Updating…</button>}>
          <Show when={s().available} fallback={<button class="btn btn-ghost btn-sm" disabled={checking()} onClick={check}>{checking() ? "Checking…" : "Check now"}</button>}>
            <button class="btn btn-sm" onClick={() => setUpdateOpen(true)}>Update</button>
          </Show>
          </Show>
        </>)}
      </Show>
    </footer>
  );
}
