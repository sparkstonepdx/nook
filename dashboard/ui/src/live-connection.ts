// The live connection's states, for live.ts. It's lost once a try to get it back has failed: a drop that the first try
// mends, as when nook restarts, isn't worth telling anyone about.

const FIRST_RETRY_MS = 1000;
const LONGEST_RETRY_MS = 15_000;

export type ConnectionState =
  | { name: "idle" }
  | { name: "connecting"; failedTries: number; again: boolean }
  | { name: "open" }
  | { name: "waiting"; failedTries: number };

export type ConnectionEvent =
  | { name: "subscribed" }
  | { name: "opened" }
  | { name: "closed"; wanted: boolean } // wanted: something still subscribes
  | { name: "wait over" };

export function nextConnection(state: ConnectionState, event: ConnectionEvent): ConnectionState {
  switch (state.name) {
    case "idle":
      return event.name === "subscribed" ? { name: "connecting", failedTries: 0, again: false } : state;
    case "connecting":
      if (event.name === "opened") return { name: "open" };
      if (event.name === "closed") return event.wanted ? { name: "waiting", failedTries: state.failedTries + 1 } : { name: "idle" };
      return state;
    case "open":
      if (event.name === "closed") return event.wanted ? { name: "waiting", failedTries: 0 } : { name: "idle" };
      return state;
    case "waiting":
      if (event.name === "subscribed" || event.name === "wait over") return { name: "connecting", failedTries: state.failedTries, again: true };
      return state;
    default:
      return state satisfies never;
  }
}

export const retryWait = (failedTries: number) => Math.min(FIRST_RETRY_MS * 2 ** failedTries, LONGEST_RETRY_MS);

export const isLost = (state: ConnectionState) => (state.name === "waiting" || state.name === "connecting") && state.failedTries > 0;
