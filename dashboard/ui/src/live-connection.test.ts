import assert from "node:assert/strict";
import { test } from "node:test";
import { isLost, nextConnection, retryWait, type ConnectionEvent, type ConnectionState } from "./live-connection.ts";

const idle: ConnectionState = { name: "idle" };
const after = (...events: ConnectionEvent[]) => events.reduce(nextConnection, idle);
const subscribed: ConnectionEvent = { name: "subscribed" };
const opened: ConnectionEvent = { name: "opened" };
const dropped: ConnectionEvent = { name: "closed", wanted: true };
const waitOver: ConnectionEvent = { name: "wait over", wanted: true };

test("a drop is lost once a try to reconnect fails, until one works", () => {
  assert.ok(!isLost(after(subscribed, opened, dropped)));
  const failedAgain = [subscribed, opened, dropped, waitOver, dropped];
  assert.ok(isLost(after(...failedAgain)));
  assert.ok(isLost(after(...failedAgain, waitOver)), "still lost while it tries again");
  assert.ok(!isLost(after(...failedAgain, waitOver, opened)));
});

test("a first connection that never opens is lost too", () => assert.ok(isLost(after(subscribed, dropped))));

test("subscribing while it waits connects at once, and the wait's end doesn't connect twice", () => {
  const connecting = after(subscribed, opened, dropped, subscribed);
  assert.equal(connecting.name, "connecting");
  assert.equal(nextConnection(connecting, waitOver), connecting);
});

test("with nothing subscribed a drop isn't retried", () => assert.deepEqual(after(subscribed, opened, { name: "closed", wanted: false }), idle));

test("logging out while it waits ends the tries", () => assert.deepEqual(after(subscribed, opened, dropped, { name: "wait over", wanted: false }), idle));

test("the wait doubles, up to a limit", () => assert.deepEqual([0, 1, 2, 10].map(retryWait), [1000, 2000, 4000, 15_000]));
