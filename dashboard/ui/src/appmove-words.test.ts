import assert from "node:assert/strict";
import { test } from "node:test";
import { canCallOff, jobWords, moveEnded, sideWords, type AppMoveJob, type AppMoveJobState, type AppMoving } from "./appmove-words.ts";

const job = (state: AppMoveJobState, more: Partial<AppMoveJob> = {}): AppMoveJob => ({ id: "1", app: "blog", from: "a", fromName: "alpha.example", to: "b", toName: "beta.example", started: "", state, ...more });

test("a move can be called off until the app runs on the new server", () => {
  const states: AppMoveJobState[] = ["leaving", "arriving", "releasing", "starting", "removing", "moved", "callingOff", "goingBack", "stayed"];
  assert.deepEqual(states.filter((state) => canCallOff(job(state))), ["leaving", "arriving", "releasing", "starting"]);
  assert.deepEqual(states.filter((state) => moveEnded(job(state))), ["moved", "stayed"]);
});

test("a server that doesn't answer isn't a move that failed", () => {
  const words = jobWords(job("arriving", { problem: "couldn't reach beta.example" }));
  assert.equal(words.title, "Moving blog to beta.example");
  assert.match(words.detail, /try again.*Couldn't reach beta\.example\.$/);
});

test("a move that went back says why, and where the app runs", () => {
  assert.equal(jobWords(job("stayed", { why: "web doesn't answer" })).detail, "It runs on alpha.example, as before. Web doesn't answer.");
  assert.equal(jobWords(job("stayed", { problem: "it couldn't be started" })).tight, true);
});

test("an app is only started or deleted by hand after a warning, unless the other server can't have it", () => {
  const offers = (state: AppMoving["state"]) => sideWords("blog", { state, other: "beta.example" }).byHand.map((offer) => `${offer.do} ${offer.sure}`);
  assert.deepEqual(offers("stopped"), ["start false"]);
  assert.deepEqual(offers("moved"), ["start true", "remove true"]);
  assert.deepEqual(offers("ready"), ["start true", "remove true"]);
  assert.deepEqual(offers("starting"), []);
  assert.deepEqual(offers("unknown"), ["start true"]);
});
