import { Show, createMemo, createSignal, flush, onCleanup, onSettled } from "solid-js";
import { Portal, type JSX } from "@solidjs/web";
import { holdFocus } from "./focus-layer";
import { pushSheet } from "./sheet-history";

// A sheet slides up from the bottom (centred from 700px). It closes with ×, Escape, Back, a tap on the backdrop, and a
// swipe down: from the header always, and from the body once it's scrolled to the top. From build-docs' kit
// (Sheet.tsx), without the parts nook doesn't use.

type SheetProps = { title: string; onClose: () => void; wide?: boolean; footer?: JSX.Element; children: JSX.Element };

export function Sheet(props: SheetProps & { open: boolean }) {
  // Only open/closed matters: `open={!!props.app}` would otherwise make the sheet again every time the page refreshes
  // its data and hands over a new object.
  const open = createMemo(() => !!props.open);
  return <Show when={open()}><Portal><OpenSheet title={props.title} onClose={props.onClose} wide={props.wide} footer={props.footer}>{props.children}</OpenSheet></Portal></Show>;
}

/** The tap that opened a sheet can land on the backdrop that just appeared. */
const IGNORE_BACKDROP_MS = 400;
/** Before this much, a touch could still be a tap. */
const CLEAR_MOVE_PX = 4;
/** Let go past a third of the sheet, or this far on a tall one, and it closes. */
const LONGEST_SWIPE_PX = 160;
const FLICK_PX_PER_MS = 0.5;
const SHORTEST_FLICK_PX = 24;
/** How fast a swipe was going when it let go comes from its last moments. */
const SPEED_OVER_MS = 100;
const SLIDE_OFF_MS = 180;
/** Far enough below the screen to take the sheet's shadow with it. */
const PAST_THE_EDGE_PX = 40;

const TYPED_IN = "input:not([type=checkbox]):not([type=radio]), textarea, select";
const reducedMotion = matchMedia("(prefers-reduced-motion: reduce)");

/**
 * One touch on the sheet. "watching": which way isn't clear yet. "scrolling": pulling up at the top, scrolled by hand,
 * since the browser won't there. "dragging": the sheet follows the finger. "leaving": swiped away and sliding off;
 * onClose comes once it's gone.
 */
type Touch = { pointerId: number; startY: number; startedAt: number };
type Dragging = Touch & { name: "dragging"; distance: number; trail: { at: number; y: number }[] };
type TouchState = { name: "idle" } | (Touch & { name: "watching" }) | (Touch & { name: "scrolling"; lastY: number }) | Dragging | { name: "leaving" };

function speedOf({ trail, distance, startedAt }: Dragging) {
  const now = performance.now();
  const recent = trail.filter(({ at }) => now - at < SPEED_OVER_MS);
  if (recent.length < 2) return distance / Math.max(1, now - startedAt);
  const first = recent[0], last = recent[recent.length - 1];
  return (last.y - first.y) / Math.max(1, last.at - first.at);
}

/** A slider, anything that scrolls by itself, and a mouse selecting text or dragging a link all need the drag. */
function usesDrag(event: PointerEvent, body: HTMLElement) {
  const target = event.target as HTMLElement;
  if (target.closest("input[type=range]")) return true;
  if (event.pointerType === "mouse") return !!target.closest("a, input, select, textarea, pre, code, .mono");
  for (let element: HTMLElement | null = target; element && element !== body; element = element.parentElement) {
    const { overflowX, overflowY } = getComputedStyle(element);
    const scrollsAcross = overflowX !== "visible" && overflowX !== "hidden" && element.scrollWidth > element.clientWidth;
    const scrollsDown = overflowY !== "visible" && overflowY !== "hidden" && element.scrollHeight > element.clientHeight;
    if (scrollsAcross || scrollsDown) return true;
  }
  return false;
}

/** The page behind stays still while any sheet is open. One can open as another closes. */
let openSheets = 0;
function holdPage() {
  openSheets++;
  document.body.style.overflow = "hidden";
  return () => { if (--openSheets === 0) document.body.style.overflow = ""; };
}

function OpenSheet(props: SheetProps) {
  let backdrop!: HTMLDivElement, sheet!: HTMLElement, body!: HTMLDivElement, title!: HTMLHeadingElement;
  const openedAt = performance.now();
  let touch: TouchState = { name: "idle" };
  const close = () => { if (touch.name !== "leaving") props.onClose(); };

  holdFocus({ element: () => backdrop, start: () => title, onEscape: close });

  const letPageGo = holdPage();
  let release = () => {}, gone = false;
  onSettled(() => { if (!gone) release = pushSheet(close); });
  onCleanup(() => { gone = true; letPageGo(); release(); });

  /**
   * What a phone's keyboard leaves of the page, while it's up. It covers the page without making it shorter, and the
   * browser slides the page up to show the field, so a tall sheet would lose its title off the top.
   */
  const [visible, setVisible] = createSignal<{ above: number; height: number; below: number } | null>(null);
  onSettled(() => {
    const viewport = window.visualViewport;
    if (!viewport) return;
    const measure = () => {
      const { offsetTop: above, height, scale } = viewport;
      const isCovered = height < document.documentElement.clientHeight - 1 && scale === 1; // zoomed in shows less too
      setVisible(isCovered ? { above, height, below: Math.max(0, backdrop.clientHeight - above - height) } : null);
    };
    const onResize = () => {
      measure();
      flush();
      const field = document.activeElement;
      if (field?.matches(TYPED_IN) && body.contains(field)) field.scrollIntoView({ block: "center" });
    };
    measure();
    viewport.addEventListener("resize", onResize);
    viewport.addEventListener("scroll", measure);
    return () => { viewport.removeEventListener("resize", onResize); viewport.removeEventListener("scroll", measure); };
  });

  const [dragged, setDragged] = createSignal(0);
  const [dragging, setDragging] = createSignal(false);
  const [atTop, setAtTop] = createSignal(true);
  const moveTo = (next: TouchState) => { touch = next; setDragging(next.name === "dragging"); };
  /** A watched touch can be let go where the sheet never hears of it, so the next one takes over. */
  const isFree = () => touch.name === "idle" || touch.name === "watching";
  /** The click that ends a drag or a scroll isn't a press on what was under it. */
  let swallowClick = false;
  const begin = (event: PointerEvent): Touch => ({ pointerId: event.pointerId, startY: event.clientY, startedAt: performance.now() });

  const onHeaderDown = (event: PointerEvent) => {
    if (!isFree() || (event.target as HTMLElement).closest("button")) return;
    moveTo({ ...begin(event), name: "dragging", distance: 0, trail: [] });
    (event.currentTarget as HTMLElement).setPointerCapture(event.pointerId);
  };
  // The body takes the pointer only once the touch clearly moves: taking it here would send a tap's click to the body
  // instead of what was tapped.
  const onBodyDown = (event: PointerEvent) => {
    if (!isFree()) return;
    swallowClick = false;
    if (!usesDrag(event, body)) moveTo({ ...begin(event), name: "watching" });
  };
  const decide = (event: PointerEvent, watched: Touch) => {
    const moved = event.clientY - watched.startY;
    if (Math.abs(moved) <= CLEAR_MOVE_PX) return;
    if (body.scrollTop > 0) { moveTo({ name: "idle" }); return; } // an ordinary scroll, the browser's
    const { pointerId, startY, startedAt } = watched;
    if (moved > 0) moveTo({ pointerId, startY, startedAt, name: "dragging", distance: 0, trail: [] });
    else moveTo({ pointerId, startY, startedAt, name: "scrolling", lastY: startY });
    swallowClick = true;
    body.setPointerCapture(pointerId);
  };
  const onMove = (event: PointerEvent) => {
    if (!("pointerId" in touch) || touch.pointerId !== event.pointerId) return;
    if (touch.name === "watching") decide(event, touch);
    if (touch.name === "scrolling") {
      event.preventDefault();
      body.scrollTop += touch.lastY - event.clientY;
      touch.lastY = event.clientY;
    }
    if (touch.name === "dragging") {
      event.preventDefault();
      touch.trail.push({ at: performance.now(), y: event.clientY });
      touch.distance = Math.max(0, event.clientY - touch.startY);
      setDragged(touch.distance);
    }
  };
  const slideOff = (from: number) => {
    if (reducedMotion.matches) { moveTo({ name: "idle" }); props.onClose(); return; }
    moveTo({ name: "leaving" });
    const frames = [{ transform: `translateY(${from}px)` }, { transform: `translateY(${sheet.offsetHeight + PAST_THE_EDGE_PX}px)` }];
    const done = () => props.onClose();
    sheet.animate(frames, { duration: SLIDE_OFF_MS, easing: "ease-in", fill: "forwards" }).finished.then(done, done);
  };
  const onUp = (event: PointerEvent) => {
    if (!("pointerId" in touch) || touch.pointerId !== event.pointerId) return;
    const ended = touch;
    moveTo({ name: "idle" });
    if (ended.name !== "dragging") return;
    setDragged(0);
    const isFar = ended.distance > Math.min(sheet.offsetHeight / 3, LONGEST_SWIPE_PX);
    const isFlick = ended.distance > SHORTEST_FLICK_PX && speedOf(ended) > FLICK_PX_PER_MS;
    if (event.type !== "pointercancel" && (isFar || isFlick)) slideOff(ended.distance);
  };
  const onClickCapture = (event: MouseEvent) => {
    const isFromKeyboard = event.detail === 0;
    if (!swallowClick || isFromKeyboard) return;
    swallowClick = false;
    event.preventDefault();
    event.stopPropagation();
  };

  return (
    <div class="sheet-backdrop" ref={backdrop} onClick={(event) => { if (event.target === event.currentTarget && performance.now() - openedAt > IGNORE_BACKDROP_MS) close(); }}>
      <section ref={sheet} class={["sheet", { "sheet-wide": !!props.wide, "sheet-dragging": dragging() }]} role="dialog" aria-modal="true" aria-label={props.title}
        style={{
          transform: dragged() ? `translateY(${dragged()}px)` : undefined,
          "margin-block": visible() ? `${visible()!.above}px ${visible()!.below}px` : undefined,
          "max-height": visible() ? `${visible()!.height}px` : undefined,
        }}>
        <div class="sheet-grab" onPointerDown={onHeaderDown} onPointerMove={onMove} onPointerUp={onUp} onPointerCancel={onUp}>
          <div class="sheet-grip" aria-hidden="true" />
          <div class="sheet-header">
            <h2 ref={title} tabindex="-1">{props.title}</h2>
            <button type="button" class="icon-btn" aria-label="Close" onClick={close}>×</button>
          </div>
        </div>
        <div class={["sheet-body", { "sheet-body-top": atTop() }]}
          ref={(element) => {
            body = element;
            element.addEventListener("scroll", () => setAtTop(element.scrollTop <= 0), { passive: true });
            element.addEventListener("click", onClickCapture, true);
          }}
          onPointerDown={onBodyDown} onPointerMove={onMove} onPointerUp={onUp} onPointerCancel={onUp}>{props.children}</div>
        <Show when={props.footer}><div class="sheet-footer">{props.footer}</div></Show>
      </section>
    </div>
  );
}
