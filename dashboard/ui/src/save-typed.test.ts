import assert from "node:assert/strict";
import { test } from "node:test";
import { saveTyped } from "./save-typed.ts";

const SAVED = true;

async function typedAfterSaving(saved: boolean, typedMeanwhile = "") {
  let typed = "KEY=value";
  await saveTyped(() => typed, async () => { typed += typedMeanwhile; return saved; }, () => { typed = ""; });
  return typed;
}

test("a failed save keeps what was typed", async () => assert.equal(await typedAfterSaving(!SAVED), "KEY=value"));
test("a save that worked clears it", async () => assert.equal(await typedAfterSaving(SAVED), ""));
test("what's typed while it saves stays", async () => assert.equal(await typedAfterSaving(SAVED, "\nNEXT=1"), "KEY=value\nNEXT=1"));
