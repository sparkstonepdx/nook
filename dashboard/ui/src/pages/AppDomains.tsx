import { Show, createSignal } from "solid-js";
import { createResource } from "../resource";
import { useParams } from "@solidjs/router";
import { api } from "../api";
import { ErrorAlert, PageHead } from "../components";
import { AllowAddress, DomainGrants, type Domains } from "../domaingrants";

export default function AppDomainsPage() {
  const params = useParams();
  const [domains, { refetch }] = createResource(() => api<Domains>("/api/domains"));
  const [allowing, setAllowing] = createSignal(false);
  const after = async (done?: Promise<unknown>) => { await done; refetch(); };
  return (
    <>
      <PageHead title="Domains" back={{ href: `/apps/${params.app}`, label: params.app! }}>
        <button class="btn" onClick={() => setAllowing(true)}>Allow an address</button>
      </PageHead>
      <p class="lede">The addresses {params.app} can put its sites at. Each one also needs DNS records that point here: <a class="link" href="/domains">see which</a>.</p>
      <ErrorAlert error={domains.error && String(domains.error.message)} />
      <Show when={!domains.error && domains()}>{(found) => (<>
        <DomainGrants domains={found()} app={params.app} after={after} />
        <AllowAddress domains={found()} app={params.app} open={allowing()} onClose={() => setAllowing(false)} after={after} />
      </>)}</Show>
    </>
  );
}
