import { PageHead } from "../components";
import { Backups as BackupPanel } from "../backups";

// Server-wide backups: setup, the last run, Back up now. Each app's switch and Restore are on its own page.
export default function Backups() {
  return (
    <>
      <PageHead back={{ href: "/server", label: "Server" }} title="Backups" />
      <p class="lede">To restore an app, or leave it out of backups, open it from the Apps page.</p>
      <BackupPanel />
    </>
  );
}
