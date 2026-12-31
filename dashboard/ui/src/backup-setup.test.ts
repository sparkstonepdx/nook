import assert from "node:assert/strict";
import { test } from "node:test";
import { newBackupSetup, nextBackupSetup, showsBackupSetup, type BackupSetupEvent } from "./backup-setup.ts";

const after = (...events: BackupSetupEvent[]) => events.reduce(nextBackupSetup, newBackupSetup);
const CONFIGURED = true;

test("the password stays until it's saved, whatever the status says", () => {
  const made = after({ name: "submitted" }, { name: "set up", password: "secret" });
  assert.deepEqual(made, { name: "password", password: "secret" });
  assert.ok(showsBackupSetup(made, CONFIGURED));
  assert.ok(!showsBackupSetup(nextBackupSetup(made, { name: "password saved" }), CONFIGURED));
});

test("the status arriving before the answer doesn't close the setup", () => {
  assert.ok(showsBackupSetup(after({ name: "submitted" }), CONFIGURED));
});

test("a password the person gave isn't shown back", () => {
  assert.equal(after({ name: "submitted" }, { name: "set up", password: "" }).name, "form");
});

test("a failure goes back to the form and says why", () => {
  assert.deepEqual(after({ name: "submitted" }, { name: "failed", problem: "no such bucket" }), { name: "form", problem: "no such bucket" });
});

test("a second submit while saving, or a late one with the password on screen, changes nothing", () => {
  assert.equal(after({ name: "submitted" }, { name: "submitted" }).name, "saving");
  assert.equal(after({ name: "submitted" }, { name: "set up", password: "secret" }, { name: "submitted" }).name, "password");
});
