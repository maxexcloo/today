// Marking many stories as read, keyboard shortcuts and swipes. Every page works without them.
const above = document.querySelector("#above");
const undo = document.querySelector("#undo");
const more = document.querySelector(".more");
const further = more && new URL(more.href);
let skipped = [];
let hiding;

async function post(address, values) {
  const response = await fetch(address, {
    body: new URLSearchParams(values),
    method: "POST",
  }).catch(() => null);
  if (!response?.ok) alert("That didn't save. Try again.");
  return response?.ok ? response.text() : null;
}

// skip marks stories as read in one request, without counting them as opened.
async function skip(articles) {
  const unread = articles.filter((article) => !article.classList.contains("read"));
  if (!unread.length) return;
  const batch = await post(above.action, { ids: unread.map(({ id }) => id), to: unread.at(-1).id });
  if (batch === null) return;
  for (const each of unread.flatMap((article) => [...entries(article)])) each.classList.add("read");
  skipped = unread;
  undo.querySelector("button").value = batch;
  undo.querySelector("span").textContent =
    `${unread.length} ${unread.length === 1 ? "Story" : "Stories"} Marked as Read`;
  undo.hidden = false;
  clearTimeout(hiding);
  hiding = setTimeout(() => (undo.hidden = true), 10000);
}

async function unskip() {
  const [articles, batch] = [skipped, undo.querySelector("button").value];
  if ((await post(undo.action, { batch })) === null) return;
  for (const each of articles.flatMap((article) => [...entries(article)]))
    if (!each.dataset.opened) each.classList.remove("read");
  if (undo.querySelector("button").value === batch) undo.hidden = true;
}

document.addEventListener("submit", (event) => {
  if (event.target === above) {
    event.preventDefault();
    const articles = [...document.querySelectorAll("article[id]")];
    skip(articles.slice(0, articles.indexOf(event.submitter.closest("article")) + 1));
  } else if (event.target === undo && skipped.length) {
    event.preventDefault();
    unskip();
  }
});

// With read stories hidden, those read here leave the next page's count, so More starts sooner.
if (further?.searchParams.has("unread") && further.searchParams.has("from")) {
  const from = Number(further.searchParams.get("from"));
  new MutationObserver(() => {
    further.searchParams.set("from", from - document.querySelectorAll("article.read").length);
    more.href = further;
  }).observe(document.querySelector("main"), { attributeFilter: ["class"], subtree: true });
}

const titles = ".title, h1 a";
let last = document.querySelector(".story");

function current() {
  return document.activeElement.closest("article") ?? last;
}

// move goes to the next or previous story, or the first in sight when the current one isn't.
function move(step) {
  const articles = [...document.querySelectorAll("article")];
  const inSight = (article) => {
    const { bottom, top } = article.getBoundingClientRect();
    return bottom > 70 && top < innerHeight;
  };
  const from = current();
  const to =
    from && inSight(from) ? articles[articles.indexOf(from) + step] : articles.find(inSight);
  if (!to) return;
  last = to;
  to.querySelector(titles).focus({ preventScroll: true });
  to.scrollIntoView({ block: "nearest" });
}

function search() {
  const box = document.querySelector(".search input");
  if (box) {
    box.focus();
    box.select();
  } else document.querySelector('header a[href="/search"]').click();
}

const press = (selector) => () => current()?.querySelector(selector)?.click();

const shortcuts = {
  j: ["Next Story", () => move(1)],
  k: ["Previous Story", () => move(-1)],
  o: ["Open Story", press(titles)],
  c: ["Open Comments", press('a[href^="/item/"], .comments')],
  l: ["Like", press('.votes [data-on="1"]')],
  d: ["Dislike", press('.votes [data-on="-1"]')],
  b: ["Bookmark", press('[action$="/bookmark"] button, [action="/save"] button')],
  w: ["Later", press('[data-on="later"]')],
  m: ["Mark Above as Read", press(".above")],
  u: ["Undo Mark as Read", () => undo && !undo.hidden && undo.querySelector("button").click()],
  "/": ["Search", search],
  "?": ["Show Shortcuts", () => help.showPopover()],
};

const help = document.createElement("div");
help.autofocus = true;
help.className = "shortcuts";
help.id = "shortcuts";
help.popover = "auto";
help.role = "dialog";
help.tabIndex = -1;
help.ariaLabel = "Keyboard Shortcuts";
const keys = document.createElement("dl");
for (const [key, [label]] of Object.entries(shortcuts)) {
  const [name, does] = [document.createElement("dt"), document.createElement("dd")];
  name.textContent = key.toUpperCase();
  does.textContent = label;
  keys.append(name, does);
}
help.append(keys);
document.body.append(help);

const showHelp = document.createElement("button");
showHelp.className = "help";
showHelp.popoverTargetElement = help;
showHelp.textContent = "Keyboard Shortcuts";
document.querySelector("footer")?.append(showHelp);

document.addEventListener("keydown", (event) => {
  const key = event.key.toLowerCase();
  if (event.altKey || event.ctrlKey || event.metaKey || event.getModifierState("AltGraph")) return;
  if ((event.shiftKey && /^[a-z]$/.test(key)) || event.isComposing || event.defaultPrevented)
    return;
  if (event.target.closest("input, select, textarea, [contenteditable]")) return;
  if (key === "?" && help.matches(":popover-open")) {
    help.hidePopover();
    return;
  }
  if (document.querySelector(":popover-open") || !Object.hasOwn(shortcuts, key)) return;
  if (event.repeat && key !== "j" && key !== "k") return;
  event.preventDefault();
  shortcuts[key][1]();
});

// Swiping right bookmarks a story, and left marks it as read. The page still scrolls up and down,
// as the styles leave only sideways movement to this, and the screen's edges are for going back.
const edge = 32;
const enough = 80;
let swipe;

document.addEventListener("pointerdown", (event) => {
  if (swipe || !event.isPrimary || event.pointerType !== "touch") return;
  const article = event.target.closest(".card[id], .line[id]");
  if (!article || event.target.closest("video, iframe, .youtube, .menu")) return;
  if (event.clientX < edge || event.clientX > innerWidth - edge) return;
  const bookmark = article.querySelector('[action$="/bookmark"] [aria-pressed="false"]');
  swipe = { article, bookmark, by: 0, id: event.pointerId, x: event.clientX, y: event.clientY };
});

document.addEventListener("pointermove", (event) => {
  if (event.pointerId !== swipe?.id) return;
  const { article, bookmark } = swipe;
  const by = event.clientX - swipe.x;
  const sideways = Math.abs(by) > 12 && Math.abs(by) > 2 * Math.abs(event.clientY - swipe.y);
  if (!swipe.by && !sideways) return;
  const allowed = by > 0 ? bookmark : !article.classList.contains("read");
  swipe.by = allowed ? by : 0;
  article.dataset.swipe = swipe.by ? (by > 0 ? "Bookmark" : "Mark as Read") : "";
  article.classList.toggle("ready", Math.abs(swipe.by) >= enough);
  article.style.translate = `${Math.max(-120, Math.min(120, swipe.by))}px`;
});

function endSwipe(event) {
  if (event.pointerId !== swipe?.id) return;
  const { article, bookmark, by } = swipe;
  swipe = null;
  delete article.dataset.swipe;
  article.classList.remove("ready");
  article.style.translate = "";
  if (event.type === "pointercancel" || Math.abs(by) < enough) return;
  if (by > 0) bookmark.click();
  else skip([article]);
}

document.addEventListener("pointerup", endSwipe);
document.addEventListener("pointercancel", endSwipe);
