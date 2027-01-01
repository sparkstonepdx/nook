import assert from "node:assert/strict";
import { test } from "node:test";
import { newHostCheck, nextHostCheck, type HostCheckEvent } from "./host-check.ts";

const after = (...events: HostCheckEvent[]) => events.reduce(nextHostCheck, newHostCheck);
const keys = [{ type: "ED25519", fingerprint: "SHA256:first" }];
const askFirst: HostCheckEvent = { name: "scan asked", address: "203.0.113.7:22" };
const firstKeys: HostCheckEvent = { name: "keys arrived", address: "203.0.113.7:22", keys };
const edited: HostCheckEvent = { name: "address edited" };

test("a key read before the address was edited isn't shown for the new one", () => {
  assert.deepEqual(after(askFirst, edited, firstKeys), newHostCheck);
  const askSecond: HostCheckEvent = { name: "scan asked", address: "203.0.113.8:22" };
  assert.deepEqual(after(askFirst, edited, askSecond, firstKeys), { name: "scanning", address: "203.0.113.8:22" });
});

test("a start that fails keeps the checked key, and says why", () => {
  assert.deepEqual(after(askFirst, firstKeys, { name: "start asked" }, { name: "start failed", problem: "busy" }), { name: "key shown", keys, problem: "busy" });
});
