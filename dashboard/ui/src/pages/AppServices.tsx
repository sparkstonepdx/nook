import { For, Show, createSignal } from "solid-js";
import { useParams } from "@solidjs/router";
import { PageHead } from "../components";
import { ServiceConnections, createServices, providerName, serviceName } from "../services";

export default function AppServicesPage() {
  const params = useParams();
  const services = createServices();
  const [connecting, setConnecting] = createSignal(false);
  // a provider is app:NAME, or app:NAME/SITE when it provides from several sites
  const usedBy = () => (services.view.error ? [] : (services.view()?.bindings ?? []).filter((binding) => providerName(binding.provider).split("/")[0] === params.app));
  return (
    <>
      <PageHead title="Services" back={{ href: `/apps/${params.app}`, label: params.app! }}>
        <button class="btn" onClick={() => setConnecting(true)}>Connect to an app</button>
      </PageHead>
      <ServiceConnections services={services} app={params.app} connecting={connecting()} onConnecting={setConnecting} />
      <Show when={usedBy().length}>
        <section class="section">
          <h2>Apps that use it</h2>
          <ul class="list"><For each={usedBy()}>{(binding) => <li class="row"><span class="row-main"><span>{binding.app}</span><small>Gets {serviceName(binding.interface)}</small></span></li>}</For></ul>
        </section>
      </Show>
    </>
  );
}
