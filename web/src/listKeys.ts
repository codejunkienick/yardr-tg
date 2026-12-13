// Keyboard focus for a list of `[data-row]` buttons. Moves focus only: Enter
// stays the native button activation and no key triggers an action.
const MOVE: Record<string, number> = { ArrowDown: 1, j: 1, ArrowUp: -1, k: -1 };

function isEditable(el: EventTarget | null): boolean {
  if (!(el instanceof HTMLElement)) return false;
  return (
    el.isContentEditable ||
    !!el.closest("input, textarea, select, [contenteditable]")
  );
}

/** True when the key belongs to something else: a form, IME, modifier, dialog or viewer. */
function ignored(e: KeyboardEvent): boolean {
  if (e.defaultPrevented || e.isComposing || e.keyCode === 229) return true;
  if (e.ctrlKey || e.metaKey || e.altKey) return true;
  if (isEditable(e.target)) return true;
  const el = e.target instanceof HTMLElement ? e.target : null;
  if (el?.closest("dialog, [aria-modal='true'], [data-viewer]")) return true;
  return !!document.querySelector("dialog[open], [aria-modal='true']");
}

/** Attach as `onkeydown` on the list container; `onHelp` opens the help dialog. */
export function listKeys(e: KeyboardEvent, onHelp?: () => void): void {
  if (ignored(e)) return;
  if (e.key === "?") {
    if (!onHelp) return;
    e.preventDefault();
    onHelp();
    return;
  }
  // Shifted arrows and J/K belong to selection or the OS; "?" above keeps its own Shift.
  if (e.shiftKey) return;
  const step = MOVE[e.key];
  const list = e.currentTarget;
  if (!step || !(list instanceof HTMLElement)) return;
  const rows = [...list.querySelectorAll<HTMLElement>("[data-row]")].filter(
    (row) => row.getClientRects().length > 0 && !row.hasAttribute("disabled"),
  );
  if (!rows.length) return;
  const at = rows.indexOf(document.activeElement as HTMLElement);
  const next =
    at < 0
      ? step > 0
        ? 0
        : rows.length - 1
      : Math.min(rows.length - 1, Math.max(0, at + step));
  e.preventDefault();
  rows[next]?.focus();
}

/** A focused `[data-row]` button and its offset inside the scrollport. */
export interface RowAnchor {
  id: string;
  /** Row top minus scrollport top, in px, when captured. */
  delta: number;
  /** Scrollport scrollTop when captured. */
  top: number;
}

/**
 * Capture before a queue snapshot swaps: the focused row when focus is on a
 * list row, else null so background refreshes never steal focus or scroll.
 */
export function captureRowAnchor(
  list: HTMLElement | undefined,
): RowAnchor | null {
  const active = document.activeElement;
  if (!(list && active instanceof HTMLElement)) return null;
  if (!active.hasAttribute("data-row") || !list.contains(active)) return null;
  const id = active.dataset.id ?? "";
  if (!id) return null;
  return {
    id,
    delta:
      active.getBoundingClientRect().top - list.getBoundingClientRect().top,
    top: list.scrollTop,
  };
}

/**
 * Re-anchor after the swap: the row keeps its scrollport offset and focus
 * returns to it when the swap dropped focus. A row that left the queue
 * keeps the scroll position and leaves focus alone.
 */
export function restoreRowAnchor(
  list: HTMLElement | undefined,
  anchor: RowAnchor | null,
): void {
  if (!list || !anchor) return;
  const row = [...list.querySelectorAll<HTMLElement>("[data-row]")].find(
    (candidate) => candidate.dataset.id === anchor.id,
  );
  if (!row) {
    if (Math.abs(list.scrollTop - anchor.top) > 1) list.scrollTop = anchor.top;
    return;
  }
  const shift =
    row.getBoundingClientRect().top -
    list.getBoundingClientRect().top -
    anchor.delta;
  if (Math.abs(shift) > 1) list.scrollTop += shift;
  const active = document.activeElement;
  if (
    !(active instanceof HTMLElement) ||
    !active.hasAttribute("data-row") ||
    !list.contains(active)
  ) {
    row.focus({ preventScroll: true });
  }
}

/** Attach on window: Escape is Back unless a dialog, form, IME or viewer owns it. */
export function escapeBack(e: KeyboardEvent, back: () => void): void {
  if (e.key !== "Escape" || ignored(e)) return;
  e.preventDefault();
  back();
}
