// Marking a story as read, loading more, keyboard shortcuts and swipes. Every page works without them.
// beginSkimming, at the end, sets what is about the page itself, again for each that takes another's place.
// post gives whether a change was made. If it wasn't, the bar offers to try again.
async function post(article, change, again) {
  const { signal } = stay;
  const response = await fetch(`/item/${article.id}/${change}`, { method: "POST" }).catch(
    () => null,
  );
  if (!response?.ok) fail(unsaved, !signal.aborted && again);
  return response?.ok;
}

// skip marks a story as read without counting it as opened.
async function skip(article) {
  const { signal } = stay;
  // The server may count it as read from now on, even if its answer is lost.
  for (const each of entries(article)) each.dataset.skipped = true;
  if (!(await post(article, "skip", () => skip(article)))) return;
  for (const each of entries(article)) each.classList.add("read");
  if (signal.aborted) return; // Another page is here since.
  tell("1 Story Marked as Read", () => unskip(article));
}

async function unskip(article) {
  const back = undoing;
  if (!(await post(article, "unskip", () => unskip(article)))) return;
  showUnread(article);
  if (undoing === back) hush();
}

// showUnread undoes a story's look as skipped, unless it was opened since.
function showUnread(article) {
  for (const each of copies(article)) {
    delete each.dataset.skipped;
    if (each.dataset.opened) continue;
    // It may have been marked as played meanwhile.
    if (each.querySelector('[data-on="watched"][aria-pressed="true"]')) each.dataset.played = "";
    else each.classList.remove("read");
  }
}

// More's next page is added above it when the end is near or it is pressed.
let main, more;
let news; // Says how loading goes.
let added; // The page each added story came from.
let further; // More's address as the server gave it.
let loading, pressed;
let run; // The stories here from the days, or the list, that More carries on, and how many came before them.

const isUnread = (story) => !story.matches(".read, [data-skipped]");

// Read stories leave the server's count while they are hidden.
function isShrinking(address) {
  const { searchParams } = new URL(address);
  return searchParams.has("unread") && searchParams.has("from");
}

// following is a page's address, corrected to start after those of the stories that are still unread.
function following(address, { start, stories }) {
  if (!isShrinking(address)) return address;
  const url = new URL(address);
  url.searchParams.set("from", start + [...stories].filter(isUnread).length);
  return url.href;
}

// pageOf is the address of the page that an added story came from, or undefined for any other.
function pageOf(story) {
  const page = added.get(story);
  if (!page) return;
  const stories = [...page.run.stories].slice(0, page.before);
  return following(page.address, { start: page.run.start, stories });
}

// topStory is the first in sight that will still be there when an address is loaded.
function topStory(address = location) {
  const hides = new URL(address).searchParams.has("unread");
  return [...document.querySelectorAll("article")].find(
    (story) => story.getBoundingClientRect().bottom > 58 && (!hides || isUnread(story)),
  );
}

function say(text) {
  news.textContent = text;
  more.textContent = text || "More";
}

// A list's entry that isn't stored yet has no ID.
function nameOf(story) {
  const [link, comments] = [".title", ".comments"].map((part) => story.querySelector(part)?.href);
  return story.id || `${link} ${comments}`;
}

// add puts a page's new stories before More, under the headings here where those carry on.
function add(page, address) {
  const box = document.querySelector(".results") ?? main;
  const place = (node) => box.insertBefore(node, box === main ? more : null);
  const headings = [...box.querySelectorAll(":scope > :is(h2, .divide)")];
  let day = headings.findLast((each) => each.matches("h2"))?.textContent;
  const divider = (node) => node?.matches(".divide") && node.textContent;
  let divided = divider(headings.at(-1));
  let waiting = []; // Headings to add once a story under them is.
  const here = new Map([...box.querySelectorAll("article")].map((each) => [nameOf(each), each]));
  let previous = [...here.values()].at(-1);
  const before = run.stories.size;
  const stories = [];
  for (const node of (
    page.querySelector(".results") ?? page.querySelector("main")
  ).querySelectorAll(":scope > :is(h2, .divide, article), :scope > .grid > article")) {
    if (node.matches("h2")) {
      waiting = node.textContent === day ? [] : [node];
      continue;
    }
    if (node.matches(".divide")) {
      if (waiting.length || divided !== divider(node)) waiting.push(node);
      continue;
    }
    const held = here.get(nameOf(node));
    // Imported rather than moved, as a video moved from another document doesn't find its sources.
    const story = held ?? document.importNode(node, true);
    run.stories.add(story);
    if (held) continue;
    here.set(nameOf(story), story);
    if (!stories.length) box.querySelector(":scope > .empty")?.remove();
    for (const heading of waiting) {
      place(heading);
      divided = divider(heading);
      if (!divided) [day, previous] = [heading.textContent, null];
    }
    waiting = [];
    // The server's numbers leave out what was read since.
    const [number, last] = [story, previous].map((each) => each?.querySelector(".number"));
    if (number && last) number.textContent = `${parseInt(last.textContent) + 1}.`;
    previous = story;
    if (node.parentElement.matches(".grid")) {
      let grid = box === main ? more.previousElementSibling : box.lastElementChild;
      if (!grid?.matches(".grid")) grid = place(document.importNode(node.parentElement));
      grid.append(story);
    } else place(story);
    added.set(story, { address, before, run });
    stories.push(story);
  }
  return stories;
}

async function loadMore() {
  if (loading) return;
  loading = true;
  const { signal } = stay;
  say("Loading…");
  let address, page, unread;
  try {
    // One read meanwhile may have moved the page along, past a story, so that is loaded again.
    do {
      address = following(further, run);
      unread = [...run.stories].filter(isUnread);
      const response = await fetch(address, {
        signal: AbortSignal.any([signal, AbortSignal.timeout(30000)]),
      });
      page = new DOMParser().parseFromString(await response.text(), "text/html");
      // A sign-in page in front of this one may come instead.
      if (!response.ok || !page.querySelector("main[data-stories]"))
        throw new Error("Not a page of stories");
    } while (isShrinking(address) && !unread.every(isUnread));
  } catch {
    if (signal.aborted) return; // What these are about is another page's by now.
    loading = false;
    say("Stories Didn't Load. Try Again");
    return;
  }
  if (signal.aborted) return;
  loading = false;
  if (!new URL(address).searchParams.has("from")) run = { start: 0, stories: new Set() };
  const before = run.stories.size;
  const found = page.querySelectorAll("main article").length;
  const [first] = add(page, address);
  // When every story was here already, as many new ones came before them.
  if (found && run.stories.size === before) run.start += found;
  const next = page.querySelector(".more")?.getAttribute("href");
  const isFocused =
    document.activeElement === more || (pressed && document.activeElement === document.body);
  if (next) {
    further = new URL(next, address).href;
    more.href = following(further, run);
    say(found ? "" : "Nothing There. Try Earlier Days");
  } else {
    say(first ? "" : "No More Stories");
    near.disconnect();
    more.remove();
  }
  if (isFocused && (first || !next)) {
    last = first ?? [...main.querySelectorAll("article")].at(-1);
    last?.querySelector(titles).focus();
  }
  pressed = false;
  // Days without stories never end, so going on past them is left to the reader.
  if (next && found) watchEnd();
}

const near = new IntersectionObserver(
  (changes) => {
    if (changes.at(-1).isIntersecting && !document.hidden) loadMore();
  },
  { rootMargin: "0px 0px 200%" },
);

// A page that opens with its end in sight stays as it is until the reader goes on.
let scrolled;

// watchEnd looks again whether the end is near, even if it was before.
function watchEnd() {
  near.disconnect();
  if (scrolled && more?.isConnected && main.querySelector("article")) near.observe(more);
}

function followEnd({ signal }) {
  // One too short to scroll still hears of the wheel or finger. The sidebar and menus scroll by themselves.
  const going = new AbortController();
  const start = (event) => {
    if (event.deltaY <= 0 || event.target.closest?.(".side, :popover-open")) return;
    scrolled = true;
    going.abort();
    watchEnd();
  };
  const heard = { passive: true, signal: AbortSignal.any([going.signal, signal]) };
  // Going to a page's place, once it is swapped in, isn't the reader's scrolling.
  requestAnimationFrame(() =>
    requestAnimationFrame(() => {
      for (const type of ["scroll", "touchmove", "wheel"])
        document.addEventListener(type, start, heard);
    }),
  );
  document.addEventListener("visibilitychange", watchEnd, { signal });
  const go = (event) => {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    event.preventDefault();
    pressed = true;
    loadMore();
  };
  more.addEventListener("click", go, { signal });
  const reading = new MutationObserver(() => (more.href = following(further, run)));
  reading.observe(main, { attributeFilter: ["class", "data-skipped"], subtree: true });
  signal.addEventListener("abort", () => reading.disconnect());
}

const titles = ".title, h1 a";
const threads = ".thread > .comment"; // Each comment that answers the story itself.
let last;

function current() {
  return document.activeElement.closest(`article, ${threads}`) ?? last;
}

// currentStory is the one that is about, even from its comments.
const currentStory = () => current()?.closest("article") ?? document.querySelector(".story");

// moveThread goes to the thread after or before the current one, or before or after the top of the screen.
function moveThread(step) {
  const all = [...document.querySelectorAll(`.story, ${threads}`)];
  const from = current();
  const top = (each) => each.getBoundingClientRect().top;
  // One near the end of the page can't be brought to the top, so that is gone on from wherever it is in sight.
  const isHere = from && top(from) > 50 && top(from) < innerHeight;
  const next =
    step > 0 ? all.find((each) => top(each) > 60) : all.findLast((each) => top(each) < 50);
  const to = isHere ? all[all.indexOf(from) + step] : next;
  if (!to) return;
  last = to;
  to.querySelector(to.matches(".story") ? titles : "summary").focus({ preventScroll: true });
  to.scrollIntoView();
}

// move goes to the next or previous story, or the first in sight when the current one isn't.
function move(step) {
  if (document.querySelector(threads)) return moveThread(step);
  const articles = [...document.querySelectorAll("article")];
  const inSight = (article) => {
    const { bottom, top } = article.getBoundingClientRect();
    return bottom > 58 && top < innerHeight;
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

const press = (selector) => () => currentStory()?.querySelector(selector)?.click();

// mark marks the current story as read, as swiping it does.
function mark() {
  const story = currentStory();
  if (story?.id && main.matches("[data-stories]") && !story.matches(".read")) skip(story);
}

// queue presses Queue, or opens a video's playlists where it has those instead.
function queue() {
  const story = currentStory();
  const button = story?.querySelector('[data-on="later"]') ?? story?.querySelector(".playlists");
  if (button?.matches(".playlists")) button.focus(); // It shows only then, and leads into its menu.
  button?.click();
}

const shortcuts = {
  j: ["Next Story or Thread", () => move(1)],
  k: ["Previous Story or Thread", () => move(-1)],
  o: ["Open Story", press(titles)],
  c: ["Open Comments", press(".comments")],
  l: ["Like", press('.votes [data-on="1"]')],
  d: ["Dislike", press('.votes [data-on="-1"]')],
  s: ["Save or Star", press('[action$="/save"] button')],
  q: ["Queue or Playlists", queue],
  m: ["Mark as Read", mark],
  u: [
    "Undo Mark as Read",
    () => undo.querySelector(".again").textContent === "Undo" && undoing?.(),
  ],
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

const showHelp = document.querySelector(".help");
showHelp.after(help);
showHelp.popoverTargetElement = help;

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
  if (isSelecting() && /[cdlmqs]/.test(key)) return; // These are for one story.
  event.preventDefault();
  shortcuts[key][1]();
});

// Swiping right saves a story, and left marks it as read. The page still scrolls up and down,
// as the styles leave only sideways movement to this, and the screen's edges are for going back.
const edge = 32;
const enough = 80;
let swipe;

document.addEventListener("pointerdown", (event) => {
  if (swipe || isSelecting() || !event.isPrimary || event.pointerType !== "touch") return;
  const article = event.target.closest(
    ".card[id], .episode[id], .line[id], :not(.strip) > .tile[id]",
  );
  if (!article || event.target.closest("video, iframe, .youtube, .menu")) return;
  if (event.clientX < edge || event.clientX > innerWidth - edge) return;
  const save = article.querySelector('[action$="/save"] [aria-pressed="false"]');
  swipe = { article, save, by: 0, id: event.pointerId, x: event.clientX, y: event.clientY };
});

document.addEventListener("pointermove", (event) => {
  if (event.pointerId !== swipe?.id) return;
  const { article, save } = swipe;
  const by = event.clientX - swipe.x;
  const sideways = Math.abs(by) > 12 && Math.abs(by) > 2 * Math.abs(event.clientY - swipe.y);
  if (!swipe.by && !sideways) return;
  const allowed = by > 0 ? save : !article.classList.contains("read");
  swipe.by = allowed ? by : 0;
  article.dataset.swipe = swipe.by ? (by > 0 ? save.title : "Mark as Read") : "";
  article.classList.toggle("ready", Math.abs(swipe.by) >= enough);
  article.style.setProperty("--by", `${Math.max(-120, Math.min(120, swipe.by))}px`);
});

function endSwipe(event) {
  if (event.pointerId !== swipe?.id) return;
  const { article, save, by } = swipe;
  swipe = null;
  delete article.dataset.swipe;
  article.classList.remove("ready");
  if (event.type === "pointercancel" || Math.abs(by) < enough) return;
  if (by > 0) save.click();
  else skip(article);
}

document.addEventListener("pointerup", endSwipe);
document.addEventListener("pointercancel", endSwipe);

// What is about a page that another took the place of, for when it is put back.
const states = new WeakMap();

function beginSkimming() {
  const { signal } = stay;
  near.disconnect();
  hush();
  main = document.querySelector("main");
  more = document.querySelector(".more");
  news = main.querySelector(".news") ?? document.createElement("p");
  news.className = "news";
  news.role = "status";
  more?.after(news);
  loading = pressed = scrolled = false;
  ({ added, further, last, run } = states.get(main) ?? {
    added: new Map(),
    further: more?.href,
    last: document.querySelector(".story"),
    run: {
      start: Number(new URLSearchParams(location.search).get("from")),
      stories: new Set(main.querySelectorAll("article")),
    },
  });
  swipe = null;
  signal.addEventListener("abort", () => {
    states.set(main, { added, further, last, run });
    delete swipe?.article.dataset.swipe;
    swipe?.article.classList.remove("ready");
  });
  if (!more) return;
  say("");
  more.href = following(further, run); // Some may have been read on another page.
  followEnd(stay);
}

beginSkimming();
document.addEventListener("today:swap", beginSkimming);
