import { A, useLocation, useNavigate } from "@solidjs/router";
import { ServerPick } from "./links";
import { For, Show, createEffect, createMemo, createResource, createSignal, onCleanup, onMount, type JSX } from "solid-js";
import { Portal } from "solid-js/web";
import { Ansi } from "./ansi";
import { askLater, install, installPrompt, isAndroid, isIOS, markInstalled, shouldAskInstall } from "./install";
import { applyUpdate, updateReady } from "./update";
import { api, user, setUser, result, setResult, runCmd, notices, dismiss, say } from "./api";
export { UpdateBanner, UpdateFooter, sayIfUpdated, useUpdate } from "./updates";

// The four sections, and the pages that belong to each.
const links = [
  { href: "/", label: "Apps", icon: "M5 4h4a1 1 0 0 1 1 1v4a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1ZM15 4h4a1 1 0 0 1 1 1v4a1 1 0 0 1-1 1h-4a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1ZM5 14h4a1 1 0 0 1 1 1v4a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1v-4a1 1 0 0 1 1-1ZM15 14h4a1 1 0 0 1 1 1v4a1 1 0 0 1-1 1h-4a1 1 0 0 1-1-1v-4a1 1 0 0 1 1-1Z", pages: ["/apps/"] },
  { href: "/store", label: "Store", icon: "M5 8h14l1 11a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1ZM8.5 11V7a3.5 3.5 0 0 1 7 0v4", pages: [] },
  { href: "/server", label: "Server", icon: "M5 4h14a1 1 0 0 1 1 1v4a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1ZM5 14h14a1 1 0 0 1 1 1v4a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1v-4a1 1 0 0 1 1-1ZM8 7h.01M8 17h.01", pages: ["/backups", "/certificates", "/domains", "/not-found", "/services"] },
  { href: "/users", label: "People", icon: "M9 11a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7ZM2.5 20v-1a5 5 0 0 1 5-5h3a5 5 0 0 1 5 5v1M16 4.3a3.5 3.5 0 0 1 0 6.4M18.5 14.4a5 5 0 0 1 3 4.6v1", pages: ["/tokens"] },
];
const isHere = (link: (typeof links)[number], path: string) => path === link.href || (link.href !== "/" && path.startsWith(link.href)) || link.pages.some((page) => path.startsWith(page));

// On a wide screen the sections are in the top bar; on a phone they move to a dock under the thumb.
export function Nav() {
  const navigate = useNavigate();
  const logout = async () => { await api("/api/logout", {}); setUser(null); navigate("/login"); };
  return (
    <>
      <header class="navbar navbar-flush top-bar">
        <A href="/" class="brand"><Logo /></A>
        <OverflowNav class="menubar wide-only" link="nav-link" />
        <div class="navbar-end">
          <ServerPick />
          <span class="text-secondary">{user()}</span>
          <button class="btn btn-ghost btn-sm" onClick={logout}>Log out</button>
        </div>
      </header>
      <Dock>
        <OverflowNav class="dock-nav" link="dock-link" icons up max={5} />
      </Dock>
    </>
  );
}

const SectionIcon = (props: { path: string }) => (
  <svg viewBox="0 0 24 24" width="22" height="22" aria-hidden="true"><path d={props.path} fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" /></svg>
);

/** The three-line menu mark. */
const MenuIcon = () => (
  <svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true"><path d="M4 7h16M4 12h16M4 17h10" stroke="currentColor" stroke-width="2" stroke-linecap="round" /></svg>
);

// Wordbag's overflow row (its PageHead): the sections that fit stay in the bar, in order, and the rest go under ≡.
// The current one always stays out in the bar. Widths come from an invisible copy at natural size, so nothing
// wraps or scrolls sideways. up: the menu opens upward (the dock, at the bottom of the screen). max: the most slots in
// the row, ≡ included (build-docs: the bottom row holds five at most, however wide the screen).
function OverflowNav(props: { class: string; link: string; icons?: boolean; up?: boolean; max?: number }) {
  const location = useLocation();
  const [shown, setShown] = createSignal(links.length);
  const [open, setOpen] = createSignal(false);
  let nav!: HTMLElement, ruler!: HTMLDivElement;
  const fit = () => {
    if (!nav || !ruler || !nav.clientWidth) return;
    const widths = [...ruler.children].map((el) => (el as HTMLElement).offsetWidth);
    const more = widths.pop()!, room = nav.clientWidth;
    const total = (n: number) => widths.slice(0, n).reduce((a, b) => a + b, 0);
    const max = props.max ?? Infinity;
    if (widths.length <= max && total(widths.length) <= room) return setShown(widths.length);
    let n = Math.min(widths.length - 1, max - 1); // room for ≡
    while (n > 1 && total(n) + more > room) n--;
    setShown(n);
  };
  const here = () => links.findIndex((l) => isHere(l, location.pathname));
  const inBar = createMemo(() => {
    const n = shown(), i = here();
    const idx = links.map((_, k) => k).slice(0, n);
    if (n < links.length && i >= n) idx[n - 1] = i;
    return new Set(idx);
  });
  onMount(() => {
    fit();
    const ro = new ResizeObserver(fit);
    ro.observe(nav);
    void document.fonts?.ready.then(fit);
    const away = (e: Event) => { if (open() && !(e.target as HTMLElement).closest(".nav-more")) setOpen(false); };
    const esc = (e: KeyboardEvent) => { if (e.key === "Escape") setOpen(false); };
    document.addEventListener("pointerdown", away);
    document.addEventListener("keydown", esc);
    onCleanup(() => { ro.disconnect(); document.removeEventListener("pointerdown", away); document.removeEventListener("keydown", esc); });
  });
  createEffect(() => { location.pathname; setOpen(false); });
  return (
    <nav class={`${props.class} overflow-nav`} aria-label="Sections" ref={nav}>
      <For each={links}>{(l, i) => <Show when={inBar().has(i())}><A href={l.href} class={props.link} activeClass="" classList={{ "nav-active": isHere(l, location.pathname) }} aria-current={isHere(l, location.pathname) ? "page" : undefined}><Show when={props.icons}><SectionIcon path={l.icon} /></Show>{l.label}</A></Show>}</For>
      <Show when={inBar().size < links.length}>
        <div class="nav-more">
          <button type="button" class={`${props.link} menu-btn`} aria-label="More sections" aria-haspopup="true" aria-expanded={open() ? "true" : "false"} onClick={() => setOpen(!open())}><MenuIcon /></button>
          <Show when={open()}>
            <div class={`nav-menu${props.up ? " up" : ""}`} role="menu">
              <For each={links}>{(l, i) => <Show when={!inBar().has(i())}><A href={l.href} role="menuitem" activeClass="" classList={{ "nav-active": isHere(l, location.pathname) }} onClick={() => setOpen(false)}>{l.label}</A></Show>}</For>
            </div>
          </Show>
        </div>
      </Show>
      {/* the same links at their natural width, out of sight, for measuring */}
      <div class="nav-ruler" aria-hidden="true" ref={ruler}>
        <For each={links}>{(l) => <span class={props.link}><Show when={props.icons}><SectionIcon path={l.icon} /></Show>{l.label}</span>}</For>
        <span class={`${props.link} menu-btn`}><MenuIcon /></span>
      </div>
    </nav>
  );
}

// The dock publishes its height as --dock-h so notices and the page's bottom padding sit above it.
function Dock(props: { children: JSX.Element }) {
  let el!: HTMLDivElement;
  onMount(() => {
    const set = () => document.documentElement.style.setProperty("--dock-h", `${getComputedStyle(el).display === "none" ? 0 : el.offsetHeight}px`);
    const ro = new ResizeObserver(set);
    ro.observe(el);
    window.addEventListener("resize", set);
    set();
    onCleanup(() => { ro.disconnect(); window.removeEventListener("resize", set); document.documentElement.style.removeProperty("--dock-h"); });
  });
  return <div ref={el} class="dock phone-only">{props.children}</div>;
}

// Install the dashboard: build-docs' InstallAsk, low on the screen with the other notices.
function InstallAsk() {
  const [how, setHow] = createSignal(false);
  return (
    <Show when={user() && shouldAskInstall()}>
      <li class="notice install-ask">
        <img src="/icon-192.png" alt="" width="44" height="44" />
        <span class="notice-text">
          <strong>Install nook</strong>
          <small>Open your server from your home screen or dock, like any other app.</small>
          <Show when={how()}>
            <Show when={isIOS()} fallback={<small>Open your browser's menu, then tap <b>Install app</b> or <b>Add to Home screen</b>.</small>}>
              <small>In Safari, tap <b>Share</b>, then <b>Add to Home Screen</b>.</small>
            </Show>
          </Show>
          <span class="notice-actions">
            <Show when={installPrompt()} fallback={<Show when={(isIOS() || isAndroid()) && !how()}><button class="btn btn-sm" onClick={() => setHow(true)}>Show me how</button></Show>}>
              <button class="btn btn-sm" onClick={() => void install()}>Install</button>
            </Show>
            <Show when={how()}><button class="btn btn-sm btn-secondary" onClick={() => { markInstalled(); askLater(); }}>It's installed</button></Show>
            <button class="btn btn-sm btn-ghost" onClick={askLater}>Not now</button>
          </span>
        </span>
      </li>
    </Show>
  );
}

// A newer dashboard is on the server (nook updated itself while this page was open).
export function ReloadBanner() {
  return (
    <Show when={updateReady()}>
      <div class="note update-banner">
        <span>This page is from an older version of nook.</span>
        <span class="page-actions"><button class="btn btn-sm" onClick={() => void applyUpdate()}>Reload</button></span>
      </div>
    </Show>
  );
}

export function Notices() {
  return (
    <Portal>
      <ul class="notices" aria-live="polite">
        <InstallAsk />
        <For each={notices()}>
          {(n) => (
            <li class={`notice${n.kind ? ` notice-${n.kind}` : ""}`} onClick={() => dismiss(n.id)}>
              <span class="notice-text"><strong>{n.text}</strong><Show when={n.detail}><small>{n.detail}</small></Show></span>
              <Show when={n.action}>
                <span class="notice-actions"><button class="btn btn-secondary btn-sm" onClick={(e) => { e.stopPropagation(); dismiss(n.id); n.action!.run(); }}>{n.action!.label}</button></span>
              </Show>
            </li>
          )}
        </For>
      </ul>
    </Portal>
  );
}

// A sheet slides up from the bottom (centred from 700px). It closes with ×, Escape, Back, or a tap on the
// backdrop after the first 400 ms. Swipe-to-close is @sparkstone/kit's, which needs Solid 2.
let sheetIds = 0;
let steppedBack = Promise.resolve(); // done once a closed sheet's step back in the history is

// For going to another page as a sheet closes: a page pushed while the step back is on its way would be undone by it.
export function useLeave() {
  const navigate = useNavigate();
  return async (to: string) => { await steppedBack; navigate(to); };
}

// The mark: an arch with an app inside. The window is a hole, so it sits on any background.
export function Logo() {
  return (
    <span class="brand-lockup">
      <svg class="brand-mark" viewBox="0 0 64 64" aria-hidden="true"><path d="M12 60V30a20 20 0 0 1 40 0v30Z M19 32a5 5 0 0 1 5-5h16a5 5 0 0 1 5 5v16a5 5 0 0 1-5 5H24a5 5 0 0 1-5-5Z" fill="currentColor" fill-rule="evenodd" /><rect x="25.5" y="33.5" width="13" height="13" rx="3" class="brand-tile" /></svg>
      nook
    </span>
  );
}

export function Sheet(props: { open: boolean; title: string; onClose: () => void; wide?: boolean; footer?: JSX.Element; children: JSX.Element }) {
  let opened = 0;
  let pushed = false;
  // Only open/closed matters: `open={!!props.app}` would otherwise rerun this (and step Back, closing the
  // sheet) every time the page refreshes its data and hands over a new object.
  const open = createMemo(() => !!props.open);
  createEffect(() => {
    if (!open()) return;
    opened = Date.now();
    const id = ++sheetIds; // this sheet's own history entry, so another sheet's Back step never closes it
    history.pushState({ ...history.state, sheet: id }, "");
    pushed = true;
    const onPop = () => { pushed = false; props.onClose(); };
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") close(); };
    window.addEventListener("popstate", onPop);
    window.addEventListener("keydown", onKey);
    document.body.style.overflow = "hidden";
    onCleanup(() => {
      window.removeEventListener("popstate", onPop);
      window.removeEventListener("keydown", onKey);
      document.body.style.overflow = "";
      // Step back over our own history entry, unless something navigated past it: a link in the sheet
      // unmounts the page before the router pushes the new URL, so look once that's happened.
      if (pushed) {
        steppedBack = new Promise((done) => setTimeout(() => {
          if (history.state?.sheet !== id) return done();
          window.addEventListener("popstate", () => done(), { once: true });
          history.back();
        }));
      }
      pushed = false;
    });
  });
  const close = () => props.onClose();
  return (
    <Show when={props.open}>
      <Portal>
        <div class="sheet-backdrop" onClick={(e) => { if (e.target === e.currentTarget && Date.now() - opened > 400) close(); }}>
          <div class="sheet" classList={{ "sheet-wide": props.wide }} role="dialog" aria-modal="true" aria-label={props.title}>
            <div class="sheet-grip" />
            <div class="sheet-header">
              <h2>{props.title}</h2>
              <button class="icon-btn" aria-label="Close" onClick={close}>×</button>
            </div>
            <div class="sheet-body">{props.children}</div>
            <Show when={props.footer}><div class="sheet-footer">{props.footer}</div></Show>
          </div>
        </div>
      </Portal>
    </Show>
  );
}

// Asking before something that can't be undone, in place rather than in a browser alert: the
// question and its two buttons take the trigger's spot (and the whole row, in a list). Cancel gets
// focus, so a second Enter or a double tap never confirms by accident; Escape backs out too.
export function ConfirmStrip(props: { ask: JSX.Element; yes: string; onYes: () => void; onNo: () => void }) {
  return (
    <span class="confirm" role="group" aria-label="Confirm"
      onKeyDown={(e) => { if (e.key === "Escape") { e.stopPropagation(); props.onNo(); } }}>
      <span class="confirm-ask">{props.ask}</span>
      <span class="confirm-actions">
        <button type="button" class="btn btn-ghost btn-sm" ref={(el) => queueMicrotask(() => el.focus())} onClick={() => props.onNo()}>Cancel</button>
        <button type="button" class="btn btn-secondary btn-sm danger" onClick={() => props.onYes()}>{props.yes}</button>
      </span>
    </span>
  );
}

export function Confirm(props: { label: JSX.Element; ask: JSX.Element; yes: string; onYes: () => void; class?: string; disabled?: boolean; title?: string }) {
  const [asking, setAsking] = createSignal(false);
  return (
    <Show when={asking()} fallback={<button type="button" class={props.class ?? "btn btn-ghost btn-sm"} disabled={props.disabled} title={props.title} onClick={() => setAsking(true)}>{props.label}</button>}>
      <ConfirmStrip ask={props.ask} yes={props.yes} onNo={() => setAsking(false)} onYes={() => { setAsking(false); props.onYes(); }} />
    </Show>
  );
}

export function ResultSheet() {
  return (
    <Sheet open={!!result()} title={result()?.title ?? ""} onClose={() => setResult(null)} wide
      footer={<>
        <button class="btn btn-secondary" onClick={() => { navigator.clipboard?.writeText(result()?.out ?? ""); say("Output copied"); }}>Copy output</button>
        <button class="btn" onClick={() => setResult(null)}>Close</button>
      </>}>
      <Show when={result()}>
        {(r) => (
          <div class="stack">
            <Show when={r().warning}><div class="note note-warn">{r().warning}</div></Show>
            <Show when={r().cmd}>
              <p class="cmd-line"><code>$ {r().cmd}</code> <StatusBadge ok={r().ok}>exit {r().code}</StatusBadge></p>
            </Show>
            <pre class="output"><Ansi text={r().out || "(no output)"} /></pre>
          </div>
        )}
      </Show>
    </Sheet>
  );
}

// A status: ok is green, a problem is red, warn is amber, and none of them is plain.
export function StatusBadge(props: { ok?: boolean; warn?: boolean; children: JSX.Element; title?: string }) {
  const cls = () => (props.warn ? "badge-warning" : props.ok === true ? "badge-success" : props.ok === false ? "badge-error" : "");
  return <span class={`badge ${cls()}`} title={props.title}>{props.children}</span>;
}

export function Field(props: { label: string; children: JSX.Element; hint?: string; class?: string }) {
  return (
    <label class={`label ${props.class ?? ""}`}>
      {props.label}
      {props.children}
      <Show when={props.hint}><small class="hint">{props.hint}</small></Show>
    </label>
  );
}

// App names are lowercase, and phone keyboards start a field with a capital.
export function AppNameInput(props: JSX.InputHTMLAttributes<HTMLInputElement>) {
  const lowercase = (input: HTMLInputElement) => {
    const lowered = input.value.toLowerCase();
    if (lowered === input.value) return;
    const cursor = input.selectionStart;
    input.value = lowered;
    input.setSelectionRange(cursor, cursor);
  };
  return (
    <input required pattern="[a-z][a-z0-9\-]{1,23}" autocapitalize="none" autocomplete="off" {...props}
      // rewriting a word the keyboard is still composing can type it twice, so that waits until the field is left
      onInput={(event) => { if (!event.isComposing) lowercase(event.currentTarget); }}
      onChange={(event) => lowercase(event.currentTarget)} />
  );
}

export function ErrorAlert(props: { error?: string }) {
  return <Show when={props.error}><div class="note note-bad" role="alert">{props.error}</div></Show>;
}

// The head of a page: an optional way back, the title, a muted detail, and the page's actions at the end.
export function PageHead(props: { title: JSX.Element; back?: { href: string; label: string }; detail?: JSX.Element; children?: JSX.Element }) {
  return (
    <div class="page-head">
      <Show when={props.back}><div class="back-row"><A class="btn btn-ghost btn-sm back" href={props.back!.href}>‹ {props.back!.label}</A></div></Show>
      <h1>{props.title}</h1>
      <Show when={props.detail}><span class="text-secondary">{props.detail}</span></Show>
      <Show when={props.children}><div class="page-actions">{props.children}</div></Show>
    </div>
  );
}


export function LinkRow(props: { href: string; label: string; children?: JSX.Element }) {
  return <li><A class="row" href={props.href}><span class="row-main"><span>{props.label}</span><small>{props.children}</small></span><span class="row-end"><span class="chev">›</span></span></A></li>;
}

export function SheetRow(props: { label: string; onOpen: () => void; children?: JSX.Element }) {
  return <li><button class="row" onClick={props.onOpen}><span class="row-main"><span>{props.label}</span><small>{props.children}</small></span><span class="row-end"><span class="chev">›</span></span></button></li>;
}

// A deploy token, shown once: the token with its own Copy, and the gh command that stores it in the repo,
// apart from the setup instructions (which never contain it).
/** note replaces the line that says it can't be shown again. */
export function TokenBox(props: { token: string; repo?: string; note?: string }) {
  const repo = () => props.repo || "OWNER/REPO";
  const gh = () => `gh secret set NOOK_TOKEN --repo ${repo()} --body '${props.token}'`;
  const copy = (text: string, what: string) => { navigator.clipboard?.writeText(text); say(`${what} copied`); };
  return (
    <div class="token-box stack">
      <div class="note note-warn"><span>{props.note ?? <>Shown once: the server keeps only its hash. Store it as the repo's <span class="mono">NOOK_TOKEN</span> secret now.</>}</span></div>
      <Field label="Deploy token">
        <div class="field-row">
          <input class="input mono" readonly value={props.token} onFocus={(e) => e.currentTarget.setSelectionRange(0, e.currentTarget.value.length)} />
          <button type="button" class="btn btn-secondary" onClick={() => copy(props.token, "Token")}>Copy</button>
        </div>
      </Field>
      <Field label="Or store it with gh" hint={props.repo ? undefined : "Put your repo in place of OWNER/REPO, or set the repo on the Deploy page."}>
        <div class="field-row">
          <input class="input mono" readonly value={gh()} onFocus={(e) => e.currentTarget.setSelectionRange(0, e.currentTarget.value.length)} />
          <button type="button" class="btn btn-secondary" onClick={() => copy(gh(), "Command")}>Copy</button>
        </div>
      </Field>
    </div>
  );
}
