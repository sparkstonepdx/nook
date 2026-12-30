import { PageHead } from "../components";
import { Backups as BackupPanel } from "../backups";

// Server-wide backups: setup, the last run, Back up now. Each app's switch and Restore stay in its Manage sheet.
export default function Backups() {
  return (
    <>
      <PageHead title="Backups" />
      <p class="lede">To restore an app, or leave it out of backups, open it from the Apps page.</p>
      <BackupPanel />
    </>
  );
}
