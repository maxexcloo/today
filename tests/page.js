// A page as the server sends one, with only what the scripts look for, and what the browser has that Happy DOM lacks.
import { readFileSync } from "node:fs";
import vm from "node:vm";
import { Window } from "happy-dom";

const read = (name) => readFileSync(new URL(`../static/${name}.js`, import.meta.url), "utf8");
const classic = ["today", "skim", "navigate", "edit"].map(
  (name) => new vm.Script(read(name), { filename: `static/${name}.js` }),
);
// A module's names are its own.
const player = new vm.Script(`{${read("player")}}`, { filename: "static/player.js" });

const press = (on, isOn, name) =>
  `<button name="value" value="${isOn ? 0 : on}" data-on="${on}" aria-pressed="${isOn}">${name}</button>`;

export const story = (id, { isRead = false, isSaved = false, more = "" } = {}) => `
  <article id="${id}" class="card ${isRead ? "read" : ""}">
    <input type="checkbox" class="pick" name="item" value="${id}" form="edit" />
    <a class="title" href="https://news.example/${id}" target="_blank">Story ${id}</a>
    <form class="votes" method="post" action="/item/${id}/rating" data-keeps>
      ${press(1, false, "Like")}${press(-1, false, "Dislike")}
    </form>
    <form method="post" action="/item/${id}/save">${press(1, isSaved, "Save").replace("<button", '<button title="Save"')}</form>
    <a class="comments" href="/item/${id}" target="_blank">Comments</a>
    ${more}
  </article>`;

export const pageOf = (stories, more = "") => `<!doctype html>
<html><head><title>Today</title></head><body>
<header>
  <nav class="pill"><a href="/" aria-current="page">News</a></nav>
  <div class="round">
    <button type="button" class="help">Shortcuts</button>
    <a href="/search">Search</a>
    <nav popover id="views"></nav>
  </div>
</header>
<div class="page">
  <details class="side"><summary>Sources</summary><nav></nav></details>
  <main data-stories>
    <input type="checkbox" id="selecting" form="edit" />
    ${stories}
    ${more && `<a class="more" href="${more}">More</a>`}
    <form id="edit" method="post" action="/edit">
      <button name="do" value="" hidden></button>
      <output></output>
      <button type="button" class="all">Select All</button>
      <div class="deeds">
        <button name="do" value="read">Mark as Read</button>
        <button name="do" value="like">Like</button>
        <button name="do" value="unsave" data-from="Saved" data-note="They go.">Remove</button>
      </div>
      <button type="reset">Done</button>
    </form>
  </main>
</div>
<div id="undo" hidden><span></span><button type="button" class="again">Undo</button><button type="button" class="close"></button></div>
<section id="player" hidden>
  <audio></audio>
  <button type="button" data-skip="-15"></button>
  <button type="button" class="toggle" title="Play"></button>
  <button type="button" data-skip="30"></button>
  <div class="playing"><a></a><small></small></div>
  <div class="seek"><output></output><input type="range" /><span></span><span class="left"></span></div>
  <div popover id="player-queue">
    <div class="speeds"><button type="button" value="1"></button><button type="button" value="1.5"></button></div>
    <div class="next"></div>
  </div>
  <button type="button" class="close"><svg></svg></button>
</section>
</body></html>`;

// Popovers are open by an attribute here.
function addPopovers({ document, HTMLElement }) {
  for (const node of [document, document.createElement("div")])
    for (const name of ["closest", "matches", "querySelector", "querySelectorAll"]) {
      let owner = node;
      while (owner && !Object.hasOwn(owner, name)) owner = Object.getPrototypeOf(owner);
      if (!owner) continue; // A document has only the last two.
      const find = owner[name];
      owner[name] = function (selector) {
        return find.call(this, selector.replaceAll(":popover-open", "[data-is-open]"));
      };
    }
  HTMLElement.prototype.showPopover = function () {
    this.dataset.isOpen = "";
  };
  HTMLElement.prototype.hidePopover = function () {
    delete this.dataset.isOpen;
  };
}

// open runs the scripts on a page. What they ask for is kept in asked, and answered by answer, which can wait.
export function open(t, html, { answer = () => ({}), at = "/hn", kept = {} } = {}) {
  const window = new Window({
    height: 600,
    settings: {
      enableJavaScriptEvaluation: true,
      navigation: { disableMainFrameNavigation: true },
      suppressInsecureJavaScriptEnvironmentWarning: true,
    },
    url: `https://today.example${at}`,
  });
  t.after(() => window.happyDOM.abort());
  const { document } = window;
  addPopovers(window);
  const asked = [];
  window.fetch = async (address, { body, method = "GET" } = {}) => {
    const url = new URL(address, window.location.href);
    const sent = new URLSearchParams(String(body ?? ""));
    sent.sort(); // Browsers don't agree with Happy DOM on the order.
    asked.push(`${method} ${url.pathname}${url.search} ${sent}`.trim());
    const { ok = true, status = 200, json = {}, text = "" } = (await answer(url, body)) ?? {};
    const headers = new Headers({ "Content-Type": "text/html" });
    return { headers, json: async () => json, ok, status, text: async () => text, url: url.href };
  };
  // Stories are 100 pixels high, below a header of 60.
  const layout = { isPhone: false, scrolled: 0 };
  window.Element.prototype.getBoundingClientRect = function () {
    const place = [...document.querySelectorAll("article")].indexOf(this);
    const top = 60 + 100 * place - layout.scrolled;
    return { bottom: top + 100, height: 100, top };
  };
  window.HTMLElement.prototype.checkVisibility = () => layout.isPhone;
  for (const [name, value] of Object.entries(kept)) window.sessionStorage.setItem(name, value);
  document.write(html);

  // Happy DOM has audio without playing any.
  const audio = document.querySelector("audio");
  const sound = { duration: NaN, paused: true };
  for (const name of Object.keys(sound))
    Object.defineProperty(audio, name, { get: () => sound[name] });
  audio.play = async () => {
    sound.paused = false;
    audio.dispatchEvent(new window.Event("play"));
  };
  audio.pause = () => {
    if (sound.paused) return;
    sound.paused = true;
    audio.dispatchEvent(new window.Event("pause"));
  };
  audio.load = () => {};

  if (!vm.isContext(window)) vm.createContext(window);
  for (const script of [...classic, player]) script.runInContext(window);
  return {
    asked,
    audio,
    document,
    layout,
    sound,
    window,
    find: (selector) => document.querySelector(selector),
    key: (key, more = {}) =>
      document.activeElement.dispatchEvent(
        new window.KeyboardEvent("keydown", { bubbles: true, cancelable: true, key, ...more }),
      ),
    click: (target, more = {}) =>
      (typeof target === "string" ? document.querySelector(target) : target).dispatchEvent(
        new window.MouseEvent("click", { bubbles: true, cancelable: true, ...more }),
      ),
    // Lets answers and what waits for them finish.
    settle: () => new Promise((done) => setTimeout(done, 20)),
  };
}
