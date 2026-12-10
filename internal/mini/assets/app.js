(() => {
  const webApp = window.Telegram?.WebApp;
  const backButton = webApp?.BackButton;
  const haptic = webApp?.HapticFeedback;
  const tabs = [...document.querySelectorAll("nav button")];
  const title = document.querySelector("#view-title");

  function select(tab, feedback = false) {
    const changed = !tab.hasAttribute("aria-current");
    for (const button of tabs) {
      if (button === tab) button.setAttribute("aria-current", "page");
      else button.removeAttribute("aria-current");
    }
    title.textContent = tab.textContent.trim();
    if (tab.id === "parcels") backButton?.hide();
    else backButton?.show();
    if (feedback && changed) haptic?.selectionChanged();
  }

  for (const tab of tabs) tab.addEventListener("click", () => select(tab, true));
  backButton?.onClick(() => select(tabs[0]));
  backButton?.hide();
  webApp?.ready();
  webApp?.expand();

  const initData = webApp?.initData;
  if (!initData) return;

  document.querySelector("#open-telegram").hidden = true;
  fetch("/mini/api/bootstrap", {
    headers: { "X-Telegram-Init-Data": initData },
    redirect: "error",
  })
    .then((response) => {
      if (!response.ok) throw new Error();
      return response.json();
    })
    .then(({ lang, strings }) => {
      document.documentElement.lang = lang;
      for (const label of document.querySelectorAll("[data-text]")) {
        const text = strings[label.dataset.text];
        if (typeof text === "string") label.textContent = text;
      }
      document.title = strings["mini.title"];
      select(tabs.find((tab) => tab.hasAttribute("aria-current")));
      document.querySelector("#status").hidden = true;
    })
    .catch(() => { document.querySelector("#unavailable").hidden = false; });
})();
