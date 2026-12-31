// The sheet that shows what setting up a domain's DNS would change. An answer belongs to the opening that asked for
// it, so one for another domain, or for a sheet closed since, is never shown under this one's name.

export type Wanted = { app: string; domain: string };

export type DNSSheetState<Plan> =
  | { name: "closed" }
  | { name: "loading"; wanted: Wanted }
  | { name: "planned"; wanted: Wanted; plan: Plan }
  | { name: "failed"; wanted: Wanted; problem: string };

export type DNSSheetEvent<Plan> =
  | { name: "opened"; wanted: Wanted }
  | { name: "plan arrived"; wanted: Wanted; plan: Plan }
  | { name: "plan failed"; wanted: Wanted; problem: string }
  | { name: "closed" };

export function nextDNSSheet<Plan>(state: DNSSheetState<Plan>, event: DNSSheetEvent<Plan>): DNSSheetState<Plan> {
  if (event.name === "opened") return { name: "loading", wanted: event.wanted };
  if (event.name === "closed") return { name: "closed" };
  switch (state.name) {
    case "loading":
      if (event.wanted !== state.wanted) return state;
      if (event.name === "plan failed") return { name: "failed", wanted: state.wanted, problem: event.problem };
      return { name: "planned", wanted: state.wanted, plan: event.plan };
    case "closed":
    case "planned":
    case "failed":
      return state;
    default:
      return state satisfies never;
  }
}
