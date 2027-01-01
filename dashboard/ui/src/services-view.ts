// What the pages about services know: read once, and followed live from the first move of an app's data they see. What
// was last known stays on screen when a later read fails.

type WithMoves = { migrations: { done?: boolean }[] };

export type ServicesState<View> =
  | { name: "loading" }
  | { name: "failed"; problem: string }
  | { name: "read"; view: View; problem: string }
  | { name: "following"; view: View; problem: string };

export type ServicesEvent<View> =
  | { name: "read"; view: View }
  | { name: "read failed"; problem: string }
  | { name: "live value"; view: View }
  | { name: "live failed"; problem: string };

const hasMove = (view: WithMoves) => view.migrations.some((migration) => !migration.done);

const known = <View extends WithMoves>(view: View): ServicesState<View> => ({ name: hasMove(view) ? "following" : "read", view, problem: "" });

export function nextServices<View extends WithMoves>(state: ServicesState<View>, event: ServicesEvent<View>): ServicesState<View> {
  switch (state.name) {
    case "loading":
    case "failed":
      if (event.name === "read") return known(event.view);
      return event.name === "read failed" ? { name: "failed", problem: event.problem } : state;
    case "read":
      if (event.name === "read") return known(event.view);
      return event.name === "read failed" ? { ...state, problem: event.problem } : state;
    case "following": // live values come in order; a read asked for earlier could be older than what's shown
      if (event.name === "live value") return { name: "following", view: event.view, problem: "" };
      return event.name === "live failed" ? { ...state, problem: event.problem } : state;
    default:
      return state satisfies never;
  }
}
