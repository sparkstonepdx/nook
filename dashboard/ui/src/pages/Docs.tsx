import { For, Show } from "solid-js";
import { createResource } from "../resource";
import { useParams } from "@solidjs/router";
import { admin } from "../api";
import { loadAppDocs } from "../appdocs";
import { PageHead } from "../components";
import { Markdown } from "../markdown";

// An app's own docs, and where it runs on this server.
export default function Docs() {
  const params = useParams();
  const [view] = createResource(() => params.app, loadAppDocs);
  const loaded = () => (view.error ? undefined : view());
  const back = () => (admin() ? { href: `/apps/${params.app}`, label: params.app! } : { href: "/", label: "Your apps" });
  return (
    <>
      <PageHead back={back()} title={`${params.app} docs`} />
      <Show when={view.error}><div class="note note-bad">{(view.error as Error).message}</div></Show>
      <Show when={view.loading}><p class="empty">Loading…</p></Show>
      <Show when={loaded()?.urls.length}>
        <section class="section">
          <h2>{loaded()!.urls.length === 1 ? "Address" : "Addresses"}</h2>
          <ul class="list">
            <For each={loaded()!.urls}>{(url) => <li><a class="row" href={url} target="_blank" rel="noopener"><span class="row-main"><span class="doc-address">{url}</span></span><span class="row-end"><span class="chev">↗</span></span></a></li>}</For>
          </ul>
        </section>
      </Show>
      <For each={loaded()?.docs} fallback={<Show when={loaded()}><p class="empty">{params.app} has no docs of its own.</p></Show>}>
        {(doc) => <article class="section doc"><Markdown text={doc.text} /></article>}
      </For>
    </>
  );
}
