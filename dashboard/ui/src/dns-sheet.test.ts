import assert from "node:assert/strict";
import { test } from "node:test";
import { nextDNSSheet, type DNSSheetEvent, type DNSSheetState } from "./dns-sheet.ts";

const closed: DNSSheetState<string> = { name: "closed" };
const after = (...events: DNSSheetEvent<string>[]) => events.reduce(nextDNSSheet<string>, closed);
const first = { app: "mail", domain: "first.example" };
const second = { app: "mail", domain: "second.example" };

test("opening another domain never shows the last one's plan", () => {
  const state = after({ name: "opened", wanted: first }, { name: "plan arrived", wanted: first, plan: "first's" }, { name: "closed" }, { name: "opened", wanted: second });
  assert.deepEqual(state, { name: "loading", wanted: second });
});

test("a plan that comes late, for another domain or a closed sheet, is ignored", () => {
  const late: DNSSheetEvent<string> = { name: "plan arrived", wanted: first, plan: "first's" };
  assert.deepEqual(after({ name: "opened", wanted: first }, { name: "closed" }, late), closed);
  assert.deepEqual(after({ name: "opened", wanted: first }, { name: "closed" }, { name: "opened", wanted: second }, late), { name: "loading", wanted: second });
});

test("a late failure for the domain before is ignored too", () => {
  const state = after({ name: "opened", wanted: first }, { name: "closed" }, { name: "opened", wanted: second }, { name: "plan arrived", wanted: second, plan: "second's" }, { name: "plan failed", wanted: first, problem: "timeout" });
  assert.deepEqual(state, { name: "planned", wanted: second, plan: "second's" });
});
