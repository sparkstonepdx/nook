// Setting up backups, one value at a time. The live status can say backups are configured before the answer with their
// password gets here, or while it's on screen, so what shows can't be worked out from the status alone.

export type BackupSetupState =
  | { name: "form"; problem: string }
  | { name: "saving" }
  | { name: "password"; password: string };

export type BackupSetupEvent =
  | { name: "submitted" }
  | { name: "failed"; problem: string }
  | { name: "set up"; password: string } // empty when the person gave the password themselves
  | { name: "password saved" };

export const newBackupSetup: BackupSetupState = { name: "form", problem: "" };

export function nextBackupSetup(state: BackupSetupState, event: BackupSetupEvent): BackupSetupState {
  switch (state.name) {
    case "form":
      return event.name === "submitted" ? { name: "saving" } : state;
    case "saving":
      if (event.name === "failed") return { name: "form", problem: event.problem };
      if (event.name === "set up") return event.password ? { name: "password", password: event.password } : newBackupSetup;
      return state;
    case "password":
      return event.name === "password saved" ? newBackupSetup : state;
    default:
      return state satisfies never;
  }
}

export const showsBackupSetup = (state: BackupSetupState, configured: boolean) => !configured || state.name !== "form";
