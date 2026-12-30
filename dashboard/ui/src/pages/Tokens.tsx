import { AppTokens } from "../apptokens";
import { PageHead } from "../components";

export default function TokensPage() {
  return (
    <>
      <PageHead title="Tokens" />
      <p class="lede">Access to one of your apps for a script, a device or another project. To deploy an app, use its own token, on its Deploy page.</p>
      <AppTokens />
    </>
  );
}
