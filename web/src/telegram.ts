interface TelegramThemeParams {
  bg_color?: string;
  secondary_bg_color?: string;
  bottom_bar_bg_color?: string;
  section_bg_color?: string;
  text_color?: string;
  hint_color?: string;
  accent_text_color?: string;
  button_color?: string;
  button_text_color?: string;
}

interface TelegramWebApp {
  initData: string;
  initDataUnsafe?: {
    start_param?: string;
  };
  colorScheme?: "light" | "dark";
  themeParams?: TelegramThemeParams;
  platform?: string;
  isFullscreen?: boolean;
  ready(): void;
  expand(): void;
  requestFullscreen?(): void;
  close(): void;
  isVersionAtLeast?(version: string): boolean;
  setHeaderColor?(color: string): void;
  setBackgroundColor?(color: string): void;
  setBottomBarColor?(color: string): void;
  disableVerticalSwipes?(): void;
  openLink?(url: string): void;
  openTelegramLink?(url: string): void;
  onEvent?(eventType: string, callback: () => void): void;
  offEvent?(eventType: string, callback: () => void): void;
  BackButton?: {
    show(): void;
    hide(): void;
    onClick(callback: () => void): void;
    offClick(callback: () => void): void;
  };
  HapticFeedback?: {
    selectionChanged(): void;
    impactOccurred(style: "light"): void;
    notificationOccurred(type: "success" | "error"): void;
  };
}

declare global {
  interface Window {
    Telegram?: { WebApp?: TelegramWebApp };
  }
}

const beadIDPattern = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const hexColorPattern = /^#[0-9a-fA-F]{6}$/;

export const webApp = window.Telegram?.WebApp;
export const backButton = webApp?.BackButton;
export const haptic = webApp?.HapticFeedback;

function pickHexColor(candidate: string | undefined, fallback: string): string {
  return typeof candidate === "string" && hexColorPattern.test(candidate)
    ? candidate
    : fallback;
}

function luminance(hex: string) {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = Number.parseInt(hex.slice(i, i + 2), 16) / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function readable(a: string, b: string) {
  const x = luminance(a),
    y = luminance(b);
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05) >= 4.5;
}

// Reset overrides on every switch. Accept a custom surface only if the
// fallback inks still work, then check each custom ink across all surfaces.
function applyPalette(params: TelegramThemeParams, bg: string, bar: string) {
  const root = document.documentElement;
  const surfaces = {
    page: params.secondary_bg_color,
    paper: bg,
    inset: params.section_bg_color,
    "bar-bg": bar,
  };
  const inks = {
    main: params.text_color,
    secondary: params.hint_color,
    accent: params.accent_text_color,
  };
  for (const token of [
    ...Object.keys(surfaces),
    ...Object.keys(inks),
    "btn",
    "accent-ink",
  ])
    root.style.removeProperty(`--${token}`);
  const css = getComputedStyle(root);
  const fallback = (key: string) => css.getPropertyValue(`--${key}`).trim();
  const defaults = [
    ...Object.keys(inks),
    "run-text",
    "wait-text",
    "fault-text",
  ].map(fallback);
  const fills = ["selected", "wait-tint"].map(fallback);
  for (const [key, value] of Object.entries(surfaces)) {
    const fill = pickHexColor(value, fallback(key));
    if (defaults.every((ink) => readable(ink, fill)))
      root.style.setProperty(`--${key}`, fill);
    fills.push(fallback(key));
  }
  for (const [key, value] of Object.entries(inks)) {
    const ink = pickHexColor(value, fallback(key));
    if (fills.every((fill) => readable(ink, fill)))
      root.style.setProperty(`--${key}`, ink);
  }
  const btn = pickHexColor(params.button_color, "");
  const ink = pickHexColor(params.button_text_color, "");
  if (btn && ink && readable(btn, ink)) {
    root.style.setProperty("--btn", btn);
    root.style.setProperty("--accent-ink", ink);
  }
}

export function parseStartBead(): string {
  const raw = webApp?.initDataUnsafe?.start_param?.trim() ?? "";
  if (raw.startsWith("bead_")) {
    const id = raw.slice("bead_".length);
    if (beadIDPattern.test(id)) return id;
  }
  const id = new URLSearchParams(window.location.search).get("bead") ?? "";
  return beadIDPattern.test(id) ? id : "";
}

export function matchTelegramChrome(app: TelegramWebApp | undefined = webApp) {
  const scheme =
    app?.colorScheme ??
    (globalThis.matchMedia?.("(prefers-color-scheme: light)").matches
      ? "light"
      : "dark");
  const isLight = scheme === "light";
  document.documentElement.dataset.theme = isLight ? "light" : "dark";
  const bg = pickHexColor(
    app?.themeParams?.bg_color,
    isLight ? "#ffffff" : "#161718",
  );
  const bar = pickHexColor(
    app?.themeParams?.bottom_bar_bg_color ??
      app?.themeParams?.secondary_bg_color,
    isLight ? "#f4f5f7" : "#181A1B",
  );
  applyPalette(app?.themeParams ?? {}, bg, bar);
  const themeMeta = document.querySelector('meta[name="theme-color"]');
  if (themeMeta) themeMeta.setAttribute("content", bg);
  if (app?.isVersionAtLeast?.("6.1")) app.setBackgroundColor?.(bg);
  if (app?.isVersionAtLeast?.("6.9")) app.setHeaderColor?.(bg);
  if (app?.isVersionAtLeast?.("7.10")) app.setBottomBarColor?.(bar);
}

const onThemeChanged = () => matchTelegramChrome();

export function watchTelegramTheme(): () => void {
  matchTelegramChrome();
  if (webApp?.isVersionAtLeast?.("7.7")) webApp.disableVerticalSwipes?.();
  webApp?.onEvent?.("themeChanged", onThemeChanged);
  return () => {
    webApp?.offEvent?.("themeChanged", onThemeChanged);
  };
}

export function isDesktopTelegramPlatform(platform: unknown): boolean {
  return platform === "tdesktop" || platform === "macos";
}

interface ViewportFillWebApp {
  platform?: unknown;
  isFullscreen?: unknown;
  onEvent?: (eventType: string, callback: () => void) => void;
  offEvent?: (eventType: string, callback: () => void) => void;
}

// Desktop and fullscreen Telegram fill the viewport: flag the root so
// --app-height resolves to 100dvh instead of a stale stable height.
export function syncViewportFill(
  app: ViewportFillWebApp | null | undefined = webApp,
): () => void {
  const update = () => {
    if (
      isDesktopTelegramPlatform(app?.platform) ||
      app?.isFullscreen === true
    ) {
      document.documentElement.dataset.viewportFill = "true";
    } else {
      delete document.documentElement.dataset.viewportFill;
    }
  };
  update();
  app?.onEvent?.("fullscreenChanged", update);
  app?.onEvent?.("viewportChanged", update);
  return () => {
    app?.offEvent?.("fullscreenChanged", update);
    app?.offEvent?.("viewportChanged", update);
  };
}

interface ViewportWebApp {
  platform?: unknown;
  expand?: unknown;
  requestFullscreen?: unknown;
}

export function expandForPlatform(
  app: ViewportWebApp | null | undefined,
): void {
  if (!app) return;
  if (
    isDesktopTelegramPlatform(app.platform) &&
    typeof app.requestFullscreen === "function"
  ) {
    try {
      app.requestFullscreen();
      return;
    } catch {
      // Fall through to expand() below.
    }
  }
  if (typeof app.expand === "function") {
    try {
      app.expand();
    } catch {
      // Best-effort viewport chrome; ignore client failures.
    }
  }
}
