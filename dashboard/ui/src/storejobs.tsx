import { For, Show, createEffect, createSignal } from "solid-js";
import { live } from "./live";

// What a store install or update is doing, from /api/store/jobs. The server writes it as it goes, so a job the
// daily check started, or one whose sheet was closed, shows up all the same.
export type StoreJob = {
  app: string; action: "install" | "update"; name: string; from?: string; to: string;
  step: string; bytes?: number; total?: number; started: string; updated: string; done?: boolean; error?: string; warning?: string; waiting?: boolean;
};

const [jobs, setJobs] = createSignal<StoreJob[]>([]);
export { jobs };
export const jobFor = (app: string) => jobs().find((j) => j.app === app);
export const running = (j?: StoreJob) => !!j && !j.done;

// Live while the page that calls it is open: the server sends them whenever they change. Returns "read it now",
// for right after starting one.
export function watchJobs() {
  const l = live<{ jobs: StoreJob[] }>("storeJobs");
  createEffect(() => { const d = l.data(); if (d) setJobs(d.jobs ?? []); });
  return l.poke;
}

const mb = (n: number) => (n / 1048576).toFixed(n < 10 * 1048576 ? 1 : 0);
const placing = ["download", "check", "unpack", "deploy"];
const steps = [...placing, "live", "health"];
const goingBack = [...placing, "rollback"];

function label(j: StoreJob, step: string) {
  switch (step) {
    case "download":
      return j.total ? `Downloading ${mb(j.bytes ?? 0)} of ${mb(j.total)} MB` : j.bytes ? `Downloading ${mb(j.bytes)} MB` : "Downloading";
    case "check": return "Checking the download";
    case "unpack": return "Unpacking";
    case "deploy":
      if (!j.app) return "Putting it in place";
      return j.action === "install" ? `Installing as ${j.app}` : `Changing to ${j.to}`;
    case "live": return "Going live";
    case "health": return "Checking that it works";
    case "rollback": return `${j.to} didn't work, so going back to ${j.from}`;
  }
  return step;
}

function waitingFor(j: StoreJob) {
  if (j.step === "rollback") return `nook puts ${j.from} live again after any earlier changes.`;
  if (j.action === "install") return `nook puts ${j.app} live after any earlier changes, and then checks that it works.`;
  return `nook puts ${j.to} live after any earlier changes. Then it checks that ${j.to} works, and goes back to ${j.from} if it doesn't.`;
}

// The steps with where the job is, a bar while it downloads, and how it ended.
export function JobProgress(props: { job?: StoreJob }) {
  const list = () => (props.job?.step === "rollback" ? goingBack : steps);
  const at = () => list().indexOf(props.job?.step ?? "download");
  const state = (i: number) => {
    const j = props.job;
    if (!j) return i === 0 ? "now" : "todo";
    if (j.done && !j.error) return "done";
    if (i < at()) return "done";
    if (i === at()) return j.done ? "failed" : "now";
    return "todo";
  };
  const pct = () => (props.job?.total ? Math.min(100, Math.round(((props.job.bytes ?? 0) / props.job.total) * 100)) : 0);
  return (
    <div class="stack">
      <ol class="job-steps" aria-live="polite">
        <For each={list()}>
          {(s, i) => (
            <li class={`job-step job-${state(i())}`}>
              <span class="job-mark" aria-hidden="true">{{ done: "✓", now: "", failed: "✕", todo: "" }[state(i())]}</span>
              <span class="job-text">
                <span>{props.job ? label(props.job, s) : s === "download" ? "Starting" : label({ action: "install" } as StoreJob, s)}</span>
                <Show when={s === "download" && state(i()) === "now" && props.job?.total}>
                  <span class="meter" role="progressbar" aria-valuenow={pct()} aria-valuemin={0} aria-valuemax={100}><span style={{ width: `${pct()}%` }} /></span>
                </Show>
              </span>
            </li>
          )}
        </For>
      </ol>
      <Show when={running(props.job) && props.job!.waiting}><div class="note"><span>{waitingFor(props.job!)}</span></div></Show>
      <Show when={props.job?.done && props.job.warning}>
        <div class="note note-warn"><span>{props.job!.warning}. Its logs may say more.</span></div>
      </Show>
      <Show when={props.job?.done && props.job.error}>
        <div class="note note-bad"><span>{props.job!.error}</span></div>
      </Show>
    </div>
  );
}

// A one-line status for a list row: "Updating · 45%", "Installing…", "Going back…", "Waiting to go live".
export function jobLine(j: StoreJob) {
  if (j.step === "rollback") return "Going back…";
  if (j.waiting) return "Waiting to go live";
  const verb = j.action === "install" ? "Installing" : "Updating";
  if (j.step === "download" && j.total) return `${verb} · ${Math.round(((j.bytes ?? 0) / j.total) * 100)}%`;
  return `${verb}…`;
}
