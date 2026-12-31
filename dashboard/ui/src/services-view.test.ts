import assert from "node:assert/strict";
import { test } from "node:test";
import { nextServices, type ServicesEvent, type ServicesState } from "./services-view.ts";

type View = { migrations: { app: string; done?: boolean }[] };
const loading: ServicesState<View> = { name: "loading" };
const after = (...events: ServicesEvent<View>[]) => events.reduce(nextServices<View>, loading);
const still: View = { migrations: [] };
const moving: View = { migrations: [{ app: "shop" }] };
const moved: View = { migrations: [{ app: "shop", done: true }] };

test("one failure doesn't stop following a move", () => {
  const failed = after({ name: "read", view: moving }, { name: "live failed", problem: "no answer" });
  assert.deepEqual(failed, { name: "following", view: moving, problem: "no answer" });
  assert.deepEqual(nextServices(failed, { name: "live value", view: moved }), { name: "following", view: moved, problem: "" });
});

test("a read that lands late doesn't put an older view back", () => {
  assert.deepEqual(after({ name: "read", view: moving }, { name: "live value", view: moved }, { name: "read", view: moving }), { name: "following", view: moved, problem: "" });
});

test("what's known stays when a later read fails", () => {
  assert.deepEqual(after({ name: "read", view: still }, { name: "read failed", problem: "no answer" }), { name: "read", view: still, problem: "no answer" });
});
