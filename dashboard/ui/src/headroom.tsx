import { For, Show } from "solid-js";
import { StatusBadge } from "./components";

// How much room the server has left (the "headroom" topic): shared by the home page and Server.

export type Resource = { name: string; status: "ok" | "watch" | "tight"; used: number; figure: string; detail: string };
export type Advice = { level: "watch" | "tight"; title: string; detail: string; app?: string };
export type Point = { t: number; v: number };
export type Series = { name: string; unit: string; points: Point[]; max: number };
export type Headroom = { status: "ok" | "watch" | "tight" | "learning"; summary: string; resources: Resource[]; advice: Advice[]; series: Series[]; since?: number; samples: number };

const statusWord = { ok: "plenty", watch: "watch", tight: "tight" } as const;
const SMALLEST_BAR = 1.5; // percent, so a bar near zero still shows

export function Meters(props: { resources: Resource[] }) {
  return (
    <ul class="list meters">
      <For each={props.resources}>
        {(resource) => (
          <li class="row meter-row" title={resource.detail}>
            <span class="meter-name">{resource.name}</span>
            <span class={`meter meter-${resource.status}`} role="meter" aria-valuemin="0" aria-valuemax="100" aria-valuenow={Math.round(resource.used * 100)} aria-label={`${resource.name} ${resource.figure}`}>
              <span style={{ width: `${Math.min(100, Math.max(SMALLEST_BAR, resource.used * 100))}%` }} />
            </span>
            <span class="meter-figure">{resource.figure}<Show when={resource.status !== "ok"}><StatusBadge warn={resource.status === "watch"} ok={resource.status === "tight" ? false : undefined}>{statusWord[resource.status]}</StatusBadge></Show></span>
          </li>
        )}
      </For>
    </ul>
  );
}
