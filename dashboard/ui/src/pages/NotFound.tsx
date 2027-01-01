import { Show, createSignal } from "solid-js";
import { createResource } from "../resource";
import { api, runCmd } from "../api";
import { Confirm, Field, PageHead, StatusBadge } from "../components";
import { saveTyped } from "../save-typed";

type NotFound = { html: string; custom: boolean; max: number };

// What a static site without its own 404.html shows for a path it doesn't have.
export default function NotFoundPage() {
  const [page, { refetch }] = createResource(() => api<NotFound>("/api/not-found"));
  const [draft, setDraft] = createSignal<string | null>(null);
  const text = () => draft() ?? page()?.html ?? "";
  const tooBig = () => new Blob([text()]).size > (page()?.max ?? Infinity);
  const save = async (html: string, title: string) => {
    await saveTyped(text, async () => (await runCmd(title, "/api/not-found", { html })).ok, () => setDraft(null));
    refetch();
  };

  return (
    <>
      <PageHead back={{ href: "/server", label: "Server" }} title="Page not found" detail={<Show when={page()?.custom}><StatusBadge>edited</StatusBadge></Show>} />
      <p class="lede">What visitors see at a path that doesn't exist, on any static site without its own <span class="mono">404.html</span>.</p>
      <Show when={page.error}><div class="note note-bad">{String(page.error!.message)}</div></Show>
      <form class="card stack" onSubmit={(e) => { e.preventDefault(); save(text(), "Saved the page"); }}>
        <Field label="HTML" hint={`One file, up to ${Math.round((page()?.max ?? 0) / 1024)} KB, with its styles and images inside it. It changes as soon as you save.`}>
          <textarea class="textarea mono" rows={14} spellcheck={false} autocomplete="off" value={text()} onInput={(e) => setDraft(e.currentTarget.value)} />
        </Field>
        <Show when={tooBig()}><div class="note note-bad">Too big: keep it under {Math.round((page()?.max ?? 0) / 1024)} KB.</div></Show>
        <div class="field-row">
          <button class="btn btn-secondary" disabled={draft() === null || tooBig()}>Save</button>
          <Show when={page()?.custom}>
            <Confirm class="btn btn-ghost" label="Use nook's own" yes="Use nook's own" ask="Put nook's own page back? You'll lose your edits." onYes={() => save("", "Put nook's own page back")} />
          </Show>
        </div>
      </form>
    </>
  );
}
