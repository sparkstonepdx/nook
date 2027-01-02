import { For, Show } from "solid-js";

export type StepState = "done" | "now" | "failed" | "todo";
export type ShownStep = { key: string; label: string; state: StepState; percent?: number; note?: string };

const marks: Record<StepState, string> = { done: "✓", now: "", failed: "✕", todo: "" };

const megabyte = 1024 * 1024;
const megabytes = (bytes: number) => (bytes / megabyte).toFixed(bytes < 10 * megabyte ? 1 : 0);

export function downloadLabel(bytes = 0, total = 0) {
  if (total) return `Downloading ${megabytes(bytes)} of ${megabytes(total)} MB`;
  return bytes ? `Downloading ${megabytes(bytes)} MB` : "Downloading";
}

export const percentOf = (bytes = 0, total = 0) => (total ? Math.min(100, Math.round((bytes / total) * 100)) : undefined);

// A longer job's steps, with a bar under the one that says how far it is.
export function StepList(props: { steps: ShownStep[] }) {
  return (
    <ol class="job-steps" aria-live="polite">
      <For each={props.steps} keyed={(step) => step.key}>
        {(step) => (
          <li class={`job-step job-${step().state}`}>
            <span class="job-mark" aria-hidden="true">{marks[step().state]}</span>
            <span class="job-text">
              <span>{step().label}</span>
              <Show when={step().note}><small class="text-error">{step().note}</small></Show>
              <Show when={step().percent !== undefined}>
                <span class="meter" role="progressbar" aria-valuenow={step().percent} aria-valuemin={0} aria-valuemax={100}><span style={{ width: `${step().percent}%` }} /></span>
              </Show>
            </span>
          </li>
        )}
      </For>
    </ol>
  );
}
