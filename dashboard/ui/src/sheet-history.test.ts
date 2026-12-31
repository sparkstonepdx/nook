import assert from "node:assert/strict";
import { beforeEach, mock, test } from "node:test";

type Entry = { state: { sheet?: number } | null };

// A browser's history: going back is asked for now and happens later, when `arrive` is called.
class FakeHistory {
  entries: Entry[] = [{ state: null }];
  at = 0;
  asked = 0;
  listeners = new Set<() => void>();
  get state() { return this.entries[this.at].state; }
  pushState(state: Entry["state"]) { this.entries = [...this.entries.slice(0, this.at + 1), { state }]; this.at++; }
  back() { this.asked++; }
  arrive() {
    if (!this.asked) return;
    this.asked--;
    this.at--;
    for (const listener of [...this.listeners]) if (this.listeners.has(listener)) listener();
  }
  arriveAll() { while (this.asked) this.arrive(); }
}

let fake = new FakeHistory();
Object.assign(globalThis, {
  window: {
    addEventListener: (_: string, listener: () => void) => fake.listeners.add(listener),
    removeEventListener: (_: string, listener: () => void) => fake.listeners.delete(listener),
  },
});
Object.defineProperty(globalThis, "history", { get: () => fake, configurable: true });
const { afterSheets, pushSheet, watchSheetHistory } = await import("./sheet-history.ts");

mock.timers.enable({ apis: ["setTimeout"] });
beforeEach(() => { fake = new FakeHistory(); watchSheetHistory(); });

function openSheet() {
  const sheet = { closedByBack: 0, close: () => {} };
  sheet.close = pushSheet(() => { sheet.closedByBack++; });
  return sheet;
}
const nextTask = () => mock.timers.tick(0);
const pressBack = () => { fake.back(); fake.arrive(); };

test("a sheet that opens while the last one is stepped back over stays open", () => {
  openSheet().close();
  nextTask();
  const error = openSheet();
  fake.arriveAll();
  assert.equal(error.closedByBack, 0);
  pressBack();
  assert.equal(error.closedByBack, 1);
  assert.equal(fake.at, 0);
});

test("a sheet that opens as another closes takes its entry, so one Back closes it", () => {
  openSheet().close();
  const next = openSheet();
  nextTask();
  assert.equal(fake.asked, 0);
  pressBack();
  assert.equal(next.closedByBack, 1);
  assert.equal(fake.at, 0);
});

test("a sheet that opens just before another closes leaves no entry behind", () => {
  const first = openSheet();
  const next = openSheet();
  first.close();
  pressBack();
  fake.arriveAll();
  assert.equal(next.closedByBack, 1);
  assert.equal(fake.at, 0);
});

test("Back closes only the top sheet", () => {
  const under = openSheet();
  const top = openSheet();
  pressBack();
  assert.deepEqual([under.closedByBack, top.closedByBack], [0, 1]);
});

test("a page asked for as a sheet closes opens once the step back is done", () => {
  openSheet().close();
  let page = "";
  afterSheets(() => { page = "/store"; });
  nextTask();
  assert.equal(page, "");
  fake.arriveAll();
  assert.equal(page, "/store");
});

test("a sheet closed before its entry was made leaves nothing behind", () => {
  openSheet().close();
  nextTask();
  openSheet().close();
  fake.arriveAll();
  nextTask();
  assert.equal(fake.at, 0);
  assert.equal(fake.asked, 0);
});
