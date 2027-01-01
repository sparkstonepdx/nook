import assert from "node:assert/strict";
import { test } from "node:test";
import { shownPhase } from "./store-phase.ts";

const started = "2026-12-31T12:00:00Z";
const earlier = "2026-12-30T12:00:00Z";

test("an update is in progress until its job ends, whatever the request answered", () => {
  assert.equal(shownPhase("following", { started }), "running");
  assert.equal(shownPhase("following", undefined), "running");
  assert.equal(shownPhase("following", { started, done: true }), "done");
  assert.equal(shownPhase("following", { started, done: true, error: "2.0 didn't work" }), "failed");
});

test("the update before this one doesn't count as its outcome", () => {
  assert.equal(shownPhase("following", { started: earlier, done: true }, earlier), "running");
});

test("a request that failed has failed", () => {
  assert.equal(shownPhase("failed", { started }), "failed");
  assert.equal(shownPhase("form", { started, done: true }), "form");
});
