// What the dashboard says about an app that's moving to another server (core/appmove_job.go runs the move, and
// core/appmove.go is each server's side of it).

export type AppMoveJobState = "leaving" | "arriving" | "releasing" | "starting" | "removing" | "moved" | "callingOff" | "goingBack" | "stayed";
export type AppMoveJob = { id: string; app: string; from: string; fromName: string; to: string; toName: string; started: string; state: AppMoveJobState; why?: string; problem?: string; kept?: string; token?: string };

/** One server's side of a move that isn't over. */
export type AppMoving = { state: "stopping" | "stopped" | "moved" | "removing" | "returning" | "restoring" | "ready" | "starting" | "halting" | "discarding" | "unknown"; other: string; problem?: string };

export type MoveWords = { title: string; detail: string; tight?: boolean };

export const moveEnded = (job: AppMoveJob) => job.state === "moved" || job.state === "stayed";
export const canCallOff = (job: AppMoveJob) => ["leaving", "arriving", "releasing", "starting"].includes(job.state);

const sentence = (text: string) => {
  const trimmed = text.trim();
  return trimmed ? trimmed.slice(0, 1).toUpperCase() + trimmed.slice(1) + (/[.!?]$/.test(trimmed) ? "" : ".") : "";
};

const going: Record<Exclude<AppMoveJobState, "moved" | "stayed">, (job: AppMoveJob) => string> = {
  leaving: (job) => `It's stopped on ${job.fromName} while nook backs it up.`,
  arriving: (job) => `It's stopped while nook restores it on ${job.toName}.`,
  releasing: (job) => `It's stopped while ${job.fromName} hands it over.`,
  starting: (job) => `nook is starting it on ${job.toName} and checking that it works.`,
  removing: (job) => `It runs on ${job.toName}. nook is deleting the copy on ${job.fromName}.`,
  callingOff: (job) => `The move goes back. nook is making sure that it won't run on ${job.toName}.`,
  goingBack: (job) => `The move goes back. nook is starting it on ${job.fromName} again.`,
};

export function jobWords(job: AppMoveJob): MoveWords {
  if (job.state === "moved") {
    const kept = job.kept ? ` ${sentence(job.kept)} That's why the copy on ${job.fromName} is still there, stopped.` : "";
    return { title: `${job.app} moved to ${job.toName}`, detail: `Point its domains there, and give its repo the new deploy token.${kept} ${sentence(job.problem ?? "")}`.trim(), tight: !!job.problem };
  }
  if (job.state === "stayed") {
    if (job.problem) return { title: `${job.app} didn't move, and may not be running`, detail: `${sentence(job.problem)} ${sentence(job.why ?? "")}`.trim(), tight: true };
    return { title: `${job.app} didn't move`, detail: `It runs on ${job.fromName}, as before. ${sentence(job.why ?? "")}`.trim() };
  }
  const waiting = job.problem ? ` nook will try again. The last try said: ${sentence(job.problem)}` : "";
  return { title: `Moving ${job.app} to ${job.toName}`, detail: going[job.state](job) + waiting, tight: !!job.problem };
}

/** What a person can do on this server when the move can't finish by itself: each asks first. */
export type MoveByHand = { do: "start" | "remove"; sure: boolean; label: string; ask: string };

const BOTH_RUNNING = "If both run, each ends up with different data.";
const startAnyway = (app: string, other: string): MoveByHand => ({ do: "start", sure: true, label: "Start it here", ask: `Make sure that ${app} doesn't run on ${other}. ${BOTH_RUNNING} Start it here?` });

export function sideWords(app: string, moving: AppMoving): MoveWords & { byHand: MoveByHand[] } {
  const { state, other } = moving;
  const problem = moving.problem ? ` ${sentence(moving.problem)}` : "";
  const words = (title: string, detail: string, byHand: MoveByHand[] = []) => ({ title, detail: detail + problem, tight: !!problem || state === "unknown", byHand });
  switch (state) {
    case "stopping":
    case "stopped":
      return words(`${app} is stopped for its move to ${other}`, "If you start it here, the move is called off.", [{ do: "start", sure: false, label: "Start it here", ask: `Call off the move and start ${app} here?` }]);
    case "moved":
      return words(`${app} moved to ${other}`, "This copy is stopped.", [startAnyway(app, other),
        { do: "remove", sure: true, label: "Delete this copy", ask: `Make sure that ${app} works on ${other} first. Delete this copy, with its data?` }]);
    case "removing":
      return words(`${app} moved to ${other}`, "nook is deleting this copy.");
    case "returning":
      return words(`${app} is starting here again`, "Its move was called off.");
    case "restoring":
    case "ready":
      return words(`${app} is moving here from ${other}`, "It isn't running here yet.", [...(state === "ready" ? [startAnyway(app, other)] : []),
        { do: "remove", sure: true, label: "Delete this copy", ask: `Make sure that ${other} still has ${app}. Delete this copy?` }]);
    case "starting":
      return words(`${app} is moving here from ${other}`, "nook is starting it and checking that it works.");
    case "halting":
    case "discarding":
      return words(`${app} isn't moving here after all`, "nook is deleting this copy.");
    case "unknown":
      return words(`nook keeps ${app} stopped`, "It can't read its note about a move, so another server may be running it.", [startAnyway(app, "another server")]);
  }
}
