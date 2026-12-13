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

/** Attach on window: Escape is Back unless a dialog, form, IME or viewer owns it. */
export function escapeBack(e: KeyboardEvent, back: () => void): void {
  if (e.key !== "Escape" || ignored(e)) return;
  e.preventDefault();
  back();
}
