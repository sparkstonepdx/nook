import { onCleanup, onSettled } from "solid-js";

// Where the keyboard is while something is open over the page: focus moves in, Tab stays in, Escape leaves, and
// focus goes back to what opened it. From build-docs' kit (focus-layer.ts).

const TABBABLE = "a[href], button, input, select, textarea, summary, audio[controls], video[controls], [contenteditable]:not([contenteditable=false]), [tabindex]";

type Layer = {
  element: HTMLElement;
  /** Where focus goes once it's closed: the first of these still on the page. */
  returnTo: HTMLElement[];
  onEscape: () => void;
};
/** The one on top is last, and has the keyboard. */
const layers: Layer[] = [];

/** What has focus, looking inside web components. */
function focused(): HTMLElement | null {
  let element = document.activeElement;
  while (element?.shadowRoot?.activeElement) element = element.shadowRoot.activeElement;
  return element && element !== document.body ? (element as HTMLElement) : null;
}

const isRadio = (element: Element): element is HTMLInputElement => element.matches("input[type=radio]");
/** Tab stops once at a set of radio buttons, on the chosen one if there is one. */
const isSameStop = (one: Element | null, other: Element) =>
  one === other || (!!one && isRadio(one) && isRadio(other) && !!one.name && one.name === other.name && one.form === other.form);

/** Everything Tab stops at, in order, looking inside web components. */
function tabStops(root: ParentNode): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>("*")].flatMap((element) => {
    if (element.shadowRoot) return tabStops(element.shadowRoot);
    const isStop = element.matches(TABBABLE) && element.tabIndex >= 0 && !element.matches(":disabled") && !element.closest("[inert]");
    return isStop && element.checkVisibility({ visibilityProperty: true }) ? [element] : [];
  });
}

/** Long text with nothing in it to stop at is itself a stop, so the arrow keys can scroll it. */
function letScrollersFocus(root: HTMLElement) {
  for (const element of root.querySelectorAll<HTMLElement>("*")) {
    const isScroller = element.scrollHeight > element.clientHeight + 1 && /auto|scroll/.test(getComputedStyle(element).overflowY);
    if (isScroller && !element.matches(TABBABLE) && tabStops(element).length === 0) element.tabIndex = 0;
  }
}

function keepTabInside(event: KeyboardEvent, { element }: Layer) {
  letScrollersFocus(element);
  const stops = tabStops(element), current = focused();
  const [first, last] = [stops[0], stops[stops.length - 1]];
  const [next, end] = event.shiftKey ? [last, first] : [first, last];
  // on the title, which isn't a stop, going back is leaving too
  const isBeforeFirst = event.shiftKey && !!first && !!current && !!(current.compareDocumentPosition(first) & Node.DOCUMENT_POSITION_FOLLOWING);
  const isMovingWithin = element.contains(document.activeElement) && !!end && !isSameStop(current, end) && !isBeforeFirst;
  if (isMovingWithin) return;
  event.preventDefault();
  next?.focus();
}

/** Safari doesn't focus a button that's tapped, so what was tapped is remembered here. */
let lastPressed: HTMLElement | null = null;

if (typeof document !== "undefined") {
  document.addEventListener("click", (event) => { lastPressed = (event.target as Element).closest<HTMLElement>("a[href], button, summary, [role=button]"); }, true);
  // on the window, so after Solid's own handlers, which are on the document
  window.addEventListener("keydown", (event) => {
    const top = layers.at(-1);
    // whatever is open inside it (a menu, a hint) has had its turn first
    if (!top || event.defaultPrevented || event.isComposing) return;
    if (event.key === "Tab") keepTabInside(event, top);
    if (event.key === "Escape") top.onEscape();
  });
}

/**
 * Gives an element the keyboard for as long as the component calling this is there. `start` is what's focused as it
 * opens, unless something in it already took focus.
 */
export function holdFocus({ element, start, onEscape }: { element: () => HTMLElement; start: () => HTMLElement; onEscape: () => void }) {
  const opener = focused() ?? lastPressed;
  // opened from something that closes as this opens: go back to what opened that
  const under = layers.find((layer) => layer.element.contains(document.activeElement) || (!!opener && layer.element.contains(opener)));
  let layer: Layer | undefined;
  onSettled(() => {
    layer = { element: element(), returnTo: [...(opener ? [opener] : []), ...(under?.returnTo ?? [])], onEscape };
    layers.push(layer);
    if (!layer.element.contains(document.activeElement)) start().focus({ preventScroll: true });
  });
  onCleanup(() => {
    if (!layer) return;
    layers.splice(layers.indexOf(layer), 1);
    const current = document.activeElement, isElsewhere = !!current && current !== document.body && !layer.element.contains(current);
    if (isElsewhere) return;
    const { returnTo } = layer, closing = layer.element;
    returnTo.find((target) => target.isConnected && !closing.contains(target) && target.checkVisibility())?.focus({ preventScroll: true });
  });
}
