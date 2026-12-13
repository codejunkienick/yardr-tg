interface TelegramThemeParams {
  bg_color?: string;
  secondary_bg_color?: string;
  bottom_bar_bg_color?: string;
}

interface TelegramWebApp {
  initData: string;
  initDataUnsafe?: {
    start_param?: string;
  };
  colorScheme?: "light" | "dark";
  themeParams?: TelegramThemeParams;
  platform?: string;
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
  return candidate && hexColorPattern.test(candidate) ? candidate : fallback;
}

export function parseStartBead(): string {
  const raw = webApp?.initDataUnsafe?.start_param?.trim() ?? "";
  if (!raw.startsWith("bead_")) return "";
  const id = raw.slice("bead_".length);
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
