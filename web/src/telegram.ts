interface TelegramWebApp {
  initData: string;
  ready(): void;
  expand(): void;
  close(): void;
  isVersionAtLeast?(version: string): boolean;
  setHeaderColor?(color: string): void;
  setBackgroundColor?(color: string): void;
  openLink?(url: string): void;
  openTelegramLink?(url: string): void;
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

export const webApp = window.Telegram?.WebApp;
export const backButton = webApp?.BackButton;
export const haptic = webApp?.HapticFeedback;

export function matchTelegramChrome() {
  const graphite = getComputedStyle(document.documentElement)
    .getPropertyValue("--bg")
    .trim();
  if (webApp?.isVersionAtLeast?.("6.1")) webApp.setBackgroundColor?.(graphite);
  if (webApp?.isVersionAtLeast?.("6.9")) webApp.setHeaderColor?.(graphite);
}
