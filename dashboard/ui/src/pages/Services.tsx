import { For, Show, createSignal } from "solid-js";
import { PageHead, StatusBadge } from "../components";
import { ServiceConnections, createServices, providerName, serviceName } from "../services";

export default function Services() {
  const services = createServices();
  const [connecting, setConnecting] = createSignal(false);
  const providers = () => (services.view.error ? [] : services.view()?.providers ?? []);
  return (
    <>
      <PageHead back={{ href: "/server", label: "Server" }} title="Services">
        <button class="btn" onClick={() => setConnecting(true)}>Connect an app</button>
      </PageHead>
      <p class="lede">Some apps use others, like a blog that keeps its posts in a database. You choose which apps can.</p>
      <ServiceConnections services={services} connecting={connecting()} onConnecting={setConnecting} />

      <section class="section">
        <h2>Apps that others can use</h2>
        <ul class="list">
          <For each={providers()} fallback={<li class="row"><span class="empty">None yet. The Store has some, like PostgreSQL.</span></li>}>
            {(provider) => (
              <li class="row">
                <span class="row-main"><span>{providerName(provider.id)}{provider.version ? ` ${provider.version}` : ""}</span><small>Provides {serviceName(provider.interface)}<Show when={provider.desc}>. {provider.desc}</Show></small></span>
                <span class="row-end"><Show when={!provider.ready}><StatusBadge ok={false}>{provider.note || "not running"}</StatusBadge></Show></span>
              </li>
            )}
          </For>
        </ul>
      </section>
    </>
  );
}
