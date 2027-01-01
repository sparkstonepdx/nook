import { Show, createSignal, lazy, onSettled, type Component } from "solid-js";
import { newerBuildReady } from "./update";

// The pages that aren't needed to show the app list, loaded apart from it so it shows sooner.

const importOthers = () => import("./pages/others");
type OtherPages = Awaited<ReturnType<typeof importOthers>>;

/** Load them now, so opening one is instant. If it fails, opening one tries again. */
export const loadOtherPages = () => { importOthers().catch(() => undefined); };

const orUnloaded = (page: Promise<{ default: Component }>) => page.catch(() => ({ default: UnloadedPage }));

export const otherPage = (name: keyof OtherPages) => lazy(() => orUnloaded(importOthers().then((pages) => ({ default: pages[name] }))));

// apart from the others: it brings the Markdown parser, which is as big as all of them
export const Docs = lazy(() => orUnloaded(import("./pages/Docs")));

// A page whose file didn't come. After nook updates, a tab that was already open asks for files the new build no
// longer has: loading the address again gets the new build. With no new build, the connection is what failed, and
// loading again by itself could go round forever.
function UnloadedPage() {
  const [failed, setFailed] = createSignal(false);
  onSettled(() => {
    void newerBuildReady().then((ready) => { if (ready) location.reload(); else setFailed(true); });
  });
  return (
    <Show when={failed()} fallback={<p class="empty">Loading…</p>}>
      <div class="note note-bad" role="alert">
        <span>This page didn't load. Check your connection.</span>
        <button class="btn btn-sm" onClick={() => location.reload()}>Try again</button>
      </div>
    </Show>
  );
}
