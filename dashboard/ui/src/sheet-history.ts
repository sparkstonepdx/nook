// Back closes the top sheet instead of leaving the page. Each open sheet has a history entry; one closed any other way
// steps back over its own. Stepping back takes a moment, and whatever would change the history meanwhile waits for it.
// From build-docs' kit (history.ts), for the router here, which keeps its own things in history.state.

type SheetState = { sheet?: number } | null;
const sheetOf = () => (history.state as SheetState)?.sheet ?? 0;

/** The entry of a sheet that closed itself. "leaving": stepped back over next, unless another sheet takes it first. */
type EntryState =
  | { name: "settled" }
  | { name: "leaving"; depth: number; timer: ReturnType<typeof setTimeout>; waiting: (() => void)[] }
  | { name: "stepping"; waiting: (() => void)[] };
let entry: EntryState = { name: "settled" };

/** Entries of sheets that closed under another one: stepped over once that one's is gone. */
const closedUnder = new Set<number>();

function settle(waiting: (() => void)[]) {
  if (closedUnder.delete(sheetOf())) return step(waiting);
  entry = { name: "settled" };
  for (const change of waiting) change();
}

function step(waiting: (() => void)[]) {
  entry = { name: "stepping", waiting };
  history.back();
}

/** Call once, after the router starts listening: a page waiting to be opened goes ahead once the router knows Back happened. */
export function watchSheetHistory() {
  window.addEventListener("popstate", () => {
    if (entry.name === "leaving") clearTimeout(entry.timer);
    settle(entry.name === "settled" ? [] : entry.waiting);
  });
}

/**
 * Gives an open sheet its history entry. onBack runs when Back takes someone below it. Returns what to call when the
 * sheet closes any other way.
 */
export function pushSheet(onBack: () => void): () => void {
  let sheet: { name: "waiting" } | { name: "open"; depth: number } | { name: "closed" } = { name: "waiting" };

  const closeOnBack = () => {
    if (sheet.name !== "open" || sheetOf() >= sheet.depth) return;
    close();
    onBack();
  };
  const close = () => {
    sheet = { name: "closed" };
    window.removeEventListener("popstate", closeOnBack);
  };
  const open = () => {
    if (sheet.name !== "waiting") return;
    let waiting: (() => void)[] = [];
    if (entry.name === "leaving" && sheetOf() === entry.depth) {
      clearTimeout(entry.timer);
      waiting = entry.waiting;
      entry = { name: "settled" };
    } else {
      history.pushState({ ...history.state, sheet: sheetOf() + 1 }, "");
    }
    sheet = { name: "open", depth: sheetOf() };
    closedUnder.delete(sheet.depth);
    window.addEventListener("popstate", closeOnBack);
    for (const change of waiting) change();
  };

  if (entry.name === "stepping") entry.waiting.push(open);
  else open();

  return () => {
    if (sheet.name !== "open") {
      sheet = { name: "closed" };
      return;
    }
    const { depth } = sheet;
    close();
    if (sheetOf() > depth) closedUnder.add(depth);
    if (sheetOf() !== depth) return;
    // a link in the sheet closes it before the router goes to the new page, so look once that has happened
    const timer = setTimeout(() => leave(depth), 0);
    entry = { name: "leaving", depth, timer, waiting: [] };
  };
}

function leave(depth: number) {
  const waiting = entry.name === "leaving" ? entry.waiting : [];
  if (sheetOf() === depth) step(waiting);
  else settle(waiting);
}

/** Runs change once no closed sheet's entry is still being stepped back over, which would undo it. */
export function afterSheets(change: () => void) {
  if (entry.name === "settled") change();
  else entry.waiting.push(change);
}
