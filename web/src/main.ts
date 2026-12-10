import { mount } from "svelte";
import App from "./App.svelte";
import "./base.css";

const target = document.querySelector<HTMLElement>("#app");
const launch = document.querySelector("#launch-message");
if (target && launch) {
  const openTelegram = launch.textContent ?? "";
  launch.remove();
  mount(App, {
    target,
    props: { openTelegram, unavailable: target.dataset.unavailable ?? "" },
  });
}
