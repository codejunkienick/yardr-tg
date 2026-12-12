import type { MediaItem } from "./api";

export type MediaAsset = { url: string; video: boolean };
export type MediaEntry = MediaAsset | "loading" | "failed" | undefined;

const TAG_PRIORITY = [
  "before",
  "after",
  "desktop",
  "mobile",
  "tablet",
  "dark",
  "light",
] as const;

export const MIN_ZOOM = 1;
export const MAX_ZOOM = 3;
export const MAX_NOTE_RUNES = 1200;

export function mediaNotePrefix(
  item: Pick<MediaItem, "name" | "note_seq">,
): string {
  const name = item.name.trim().replace(/\s+/g, " ");
  if (name && item.note_seq > 0) {
    return `[media: ${name} (note #${item.note_seq})]`;
  }
  if (name) return `[media: ${name}]`;
  if (item.note_seq > 0) return `[media: note #${item.note_seq}]`;
  return "[media]";
}

export function maxMediaFeedbackLength(
  item: Pick<MediaItem, "name" | "note_seq">,
): number {
  const prefixLen = [...mediaNotePrefix(item)].length + 1;
  return Math.max(1, MAX_NOTE_RUNES - prefixLen);
}

export function formatMediaNote(
  item: Pick<MediaItem, "name" | "note_seq">,
  feedback: string,
): string {
  const trimmed = feedback.trim();
  if (!trimmed) return "";
  return `${mediaNotePrefix(item)} ${trimmed}`;
}

export function applyFeedbackChip(
  current: string,
  starter: string,
  allStarters: readonly string[],
): string {
  const leading = current.trimStart();
  if (!leading.trim()) return starter;
  for (const s of allStarters) {
    if (leading.trim() === s.trim()) return starter;
    if (leading.startsWith(s)) {
      const rest = leading.slice(s.length).trimStart();
      if (!rest) return starter;
      return starter.endsWith(" ") ? `${starter}${rest}` : `${starter} ${rest}`;
    }
  }
  return starter.endsWith(" ")
    ? `${starter}${leading}`
    : `${starter} ${leading}`;
}

export function isImageItem(
  item: Pick<MediaItem, "type">,
  asset?: MediaEntry,
): boolean {
  if (typeof asset === "object") return !asset.video;
  return item.type.startsWith("image/");
}

export function latestImagePair(
  items: readonly Pick<MediaItem, "hash" | "type">[],
  assets?: ReadonlyMap<string, MediaEntry>,
): [number, number] | undefined {
  let prev = -1;
  let last = -1;
  for (let i = 0; i < items.length; i++) {
    const item = items[i];
    if (!isImageItem(item, assets?.get(item.hash))) continue;
    prev = last;
    last = i;
  }
  return prev >= 0 && last >= 0 ? [prev, last] : undefined;
}

export function mediaTag(name: string): string | undefined {
  if (!name) return undefined;
  const stem = name.replace(/\.[^./\\]+$/, "").toLowerCase();
  const tokens = new Set(stem.split(/[^a-z0-9]+/).filter(Boolean));
  for (const tag of TAG_PRIORITY) {
    if (tokens.has(tag)) return tag;
  }
  return undefined;
}

export function toggleCompareSelection(
  selected: readonly number[],
  index: number,
): { selected: number[]; pair?: [number, number] } {
  if (selected.includes(index)) {
    return { selected: selected.filter((i) => i !== index) };
  }
  if (selected.length === 0) {
    return { selected: [index] };
  }
  return { selected: [], pair: [selected[0], index] };
}

export function clampZoom(scale: number): number {
  if (!Number.isFinite(scale)) return MIN_ZOOM;
  return Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, scale));
}

export function nextZoomLevel(scale: number): number {
  if (!Number.isFinite(scale) || scale < 1.5) return 2;
  if (scale < 2.5) return 3;
  return 1;
}

export function clampPan(
  x: number,
  y: number,
  scale: number,
  width: number,
  height: number,
): { x: number; y: number } {
  if (
    !Number.isFinite(scale) ||
    scale <= MIN_ZOOM ||
    width <= 0 ||
    height <= 0
  ) {
    return { x: 0, y: 0 };
  }
  const maxX = ((scale - 1) * width) / 2;
  const maxY = ((scale - 1) * height) / 2;
  const clampedX = Number.isFinite(x) ? Math.min(maxX, Math.max(-maxX, x)) : 0;
  const clampedY = Number.isFinite(y) ? Math.min(maxY, Math.max(-maxY, y)) : 0;
  return { x: clampedX, y: clampedY };
}

export function clampSlider(pct: number): number {
  if (!Number.isFinite(pct)) return 50;
  return Math.min(100, Math.max(0, Math.round(pct * 10) / 10));
}

export function stepSlider(
  pct: number,
  key: string,
  shift = false,
): number | undefined {
  const step = shift ? 10 : 5;
  switch (key) {
    case "ArrowLeft":
      return clampSlider(pct - step);
    case "ArrowRight":
      return clampSlider(pct + step);
    case "Home":
      return 0;
    case "End":
      return 100;
    default:
      return undefined;
  }
}
