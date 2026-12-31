// Checking a new server's host key before setting it up. A key belongs to the address it was read from, so changing the
// address drops it, even one that's still on its way.

export type HostKey = { type: string; fingerprint: string };

export type HostCheckState =
  | { name: "form"; problem: string }
  | { name: "scanning"; address: string }
  | { name: "key shown"; keys: HostKey[]; problem: string }
  | { name: "confirming move"; keys: HostKey[] }
  | { name: "starting"; keys: HostKey[] };

export type HostCheckEvent =
  | { name: "scan asked"; address: string }
  | { name: "keys arrived"; address: string; keys: HostKey[] }
  | { name: "scan failed"; address: string; problem: string }
  | { name: "address edited" }
  | { name: "move asked" }
  | { name: "move put off" }
  | { name: "start asked" }
  | { name: "start failed"; problem: string }
  | { name: "started" };

export const newHostCheck: HostCheckState = { name: "form", problem: "" };

export function nextHostCheck(state: HostCheckState, event: HostCheckEvent): HostCheckState {
  switch (state.name) {
    case "form":
      return event.name === "scan asked" ? { name: "scanning", address: event.address } : state;
    case "scanning":
      if (event.name === "address edited") return newHostCheck;
      if (event.name === "keys arrived" && event.address === state.address) return { name: "key shown", keys: event.keys, problem: "" };
      if (event.name === "scan failed" && event.address === state.address) return { name: "form", problem: event.problem };
      return state;
    case "key shown":
      if (event.name === "address edited") return newHostCheck;
      if (event.name === "scan asked") return { name: "scanning", address: event.address };
      if (event.name === "move asked") return { name: "confirming move", keys: state.keys };
      if (event.name === "start asked") return { name: "starting", keys: state.keys };
      return state;
    case "confirming move":
      if (event.name === "address edited") return newHostCheck;
      if (event.name === "scan asked") return { name: "scanning", address: event.address };
      if (event.name === "move put off") return { name: "key shown", keys: state.keys, problem: "" };
      if (event.name === "start asked") return { name: "starting", keys: state.keys };
      return state;
    case "starting":
      if (event.name === "start failed") return { name: "key shown", keys: state.keys, problem: event.problem };
      return event.name === "started" ? newHostCheck : state;
    default:
      return state satisfies never;
  }
}
