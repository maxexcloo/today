// Links, the settings and search show the next page in place of this one, so an episode plays on. They are the
// server's own pages, and what isn't one, or doesn't load, is left to the browser as it is without this. A page
// is only asked for once its link is pressed, as asking counts as a visit.
const elsewhere = /^\/(api|auth|bookorbit|health|mcp|media|player|static)(\/|$)/;
const handled = "[data-audio], [data-fetch], .more, .youtube"; // By the other scripts.
const listForms = '[action="/lists"], [action^="/lists/"], [action="/save"], .move'; // Forms that change them.
const fields = "a, button, input, select, textarea";

let asking = new AbortController();
let slow;
let native = false; // Whether a form is being given back to the browser.
let sending = false; // Whether a form's answer is still to come.

// samePage is whether two addresses have the same page, whatever part of it they lead to.
function samePage(...addresses) {
  const [one, other] = addresses.map((address) => {
    const { origin, pathname, searchParams } = new URL(address, location);
    searchParams.sort();
    return `${origin}${pathname}?${searchParams}`;
  });
  return one === other;
}

// The styles and scripts of a page, whose addresses change with what is in them.
const files = (page) =>
  [...page.querySelectorAll('head :is([href^="/static/"], [src^="/static/"])')]
    .map((each) => each.getAttribute("href") ?? each.getAttribute("src"))
    .join();

// ask gets a page, or null when the browser should, as for one from after a deploy. It is undefined once something else
// was asked for. A form's answer can also be only text.
async function ask(address, options) {
  asking.abort();
  asking = new AbortController();
  const { signal } = asking;
  clearTimeout(slow);
  slow = setTimeout(() => (document.querySelector("main").ariaBusy = "true"), 150);
  let found = null;
  const load = async () => {
    const response = await fetch(address, { ...options, signal });
    return [response, await response.text()];
  };
  try {
    // Chrome can cancel what is asked for while it is still going back or forward, so that is asked for again.
    const [response, text] = await load().catch(async (error) => {
      if (signal.aborted || options) throw error;
      await new Promise((done) => setTimeout(done, 100));
      return load();
    });
    const isHTML = response.headers.get("Content-Type")?.startsWith("text/html");
    // A refused form is shown again with what is wrong.
    if (isHTML && (response.ok || options) && !elsewhere.test(new URL(response.url).pathname)) {
      const page = new DOMParser().parseFromString(text, "text/html");
      // A sign-in page in front of this one may come instead.
      const isOurs = page.querySelector("header .pill") && page.querySelector(".page > main");
      const isNewer = files(page) !== files(document);
      if (isOurs && (options || !isNewer))
        found = { isNewer, ok: response.ok, page: partsOf(page), url: response.url };
    } else if (options && !isHTML) found = { ok: response.ok, text };
  } catch {
    // Such as when it leads to another site.
  }
  if (signal.aborted) return;
  settle();
  return found;
}

function settle() {
  clearTimeout(slow);
  document.querySelector("main").ariaBusy = null;
}

// Each entry in the history has a number, to know where its page was scrolled to and what was in sight.
const spots = JSON.parse(sessionStorage.getItem("spots")) ?? {};
let here; // The number of the entry shown.
let shown = location.href;

function number() {
  here = history.state?.entry ?? Date.now();
  if (!history.state?.entry) history.replaceState({ entry: here }, "");
}

number();

// note keeps the place on the page shown, by the story at its top.
function note() {
  const story = scrollY && topStory(shown);
  spots[here] = { top: scrollY };
  if (!story?.id) return;
  spots[here].at = story.getBoundingClientRect().top;
  spots[here].story = story.id;
  // The page's own address has only the first of its stories.
  if (pageOf(story)) spots[here].page = holding(story).href;
}

// holding is the address of the page with a story, which the server finds even if it has moved to another by then.
function holding(story) {
  const address = new URL(pageOf(story) ?? location.href);
  const { pathname, searchParams } = address;
  // The Daily Briefing and a search have no page for each story.
  if (story.id && pathname !== "/" && pathname !== "/search") searchParams.set("at", story.id);
  return address;
}

// toward is where a link that changes this page leads, at the page with a story.
function toward(link, story) {
  const address = holding(story);
  const [now, next] = [location, link].map((each) => new URL(each.href).searchParams);
  for (const name of new Set([...now.keys(), ...next.keys()])) {
    if (["after", "day", "from"].includes(name)) continue; // Which are the story's.
    if (next.has(name)) address.searchParams.set(name, next.get(name));
    else address.searchParams.delete(name);
  }
  return address.href;
}

// keep holds on to a page of stories as it is about to go, with all that More added.
function keep() {
  if (!document.querySelector("main[data-stories]")) return;
  const page = partsOf(document);
  const focused = page.main.contains(document.activeElement) && document.activeElement;
  kept.set(here, { ...page, back: anchor(), focused });
  if (kept.size > 3) kept.delete(kept.keys().next().value);
}

// Browsers put back the place themselves only when they load the page.
addEventListener("pagehide", () => {
  note();
  sessionStorage.setItem("spots", JSON.stringify(spots));
  history.scrollRestoration = "auto";
});

function enter(url) {
  if (samePage(url, shown)) history.replaceState({ entry: here }, "", url);
  else {
    note();
    keep();
    history.scrollRestoration = "manual";
    here = Date.now();
    history.pushState({ entry: here }, "", url);
  }
  shown = location.href;
}

// partsOf is what differs between pages.
function partsOf(page) {
  const [main, pill, reading, search, side, views] = [
    ".page > main",
    "header .pill",
    "header .round > .reading", // Hide Read or Show Read.
    'header .round > [href="/search"]',
    ".side",
    "#views",
  ].map((part) => page.querySelector(part));
  const { className } = page.body;
  return {
    className,
    main,
    pill,
    reading,
    search,
    side,
    title: page.title,
    views: [...views.childNodes],
  };
}

// adopt copies what is from another document, rather than moving it, as a video moved from one doesn't find its sources.
const adopt = (node) => (node.ownerDocument === document ? node : document.importNode(node, true));

// Only what differs is changed, so that an open menu stays open and the keyboard shortcuts keep their button.
function swapHeader(page) {
  const now = partsOf(document);
  now.pill.replaceWith(adopt(page.pill));
  now.search.replaceWith(adopt(page.search));
  document.querySelector("#views").replaceChildren(...page.views.map(adopt));
  now.reading?.remove();
  if (page.reading) document.querySelector("header .round").append(adopt(page.reading));
}

// swapSide keeps the sidebar where it is scrolled to when it has the same section.
function swapSide(page, isSame) {
  const side = document.querySelector(".side");
  const next = adopt(page.side);
  const lists = (within) =>
    new Map(
      [...within.querySelectorAll("nav, [data-fold] .places")].map((each) => [
        each.closest("[data-fold]")?.dataset.fold,
        each,
      ]),
    );
  const places = [...lists(side)].map(([name, each]) => [name, each.scrollTop]);
  side.replaceWith(next);
  if (!isSame) return;
  const now = lists(next);
  for (const [name, top] of places) if (now.has(name)) now.get(name).scrollTop = top;
}

// swapPage shows another page, all but the player. Its address must be this one's already, as its links and the
// other scripts go by that.
function swapPage(page) {
  stay.abort();
  stay = new AbortController();
  const section = () => document.querySelector(".pill [aria-current]")?.getAttribute("href");
  const before = section();
  document.title = page.title;
  document.body.className = page.className;
  swapHeader(page);
  swapSide(page, section() === before);
  document.querySelector("main").replaceWith(adopt(page.main));
  document.dispatchEvent(new Event("today:swap"));
}

// bring scrolls a story to where it was. One cut off at the top may be too short now to be in sight there.
function bring(story, at) {
  const { height, top } = story.getBoundingClientRect();
  scrollBy(0, top - (at + height > 58 && at < innerHeight ? at : 58));
}

// anchor notes where the stories in sight are, and gives what brings the first still here back there, or else the one
// given.
function anchor(next) {
  const top = scrollY;
  const inSight = [...document.querySelectorAll("article")]
    .map((story) => [story, story.getBoundingClientRect()])
    .filter(([, box]) => top && box.bottom > 58 && box.top < innerHeight)
    .sort(([, one], [, other]) => (one.top < 57) - (other.top < 57)); // One cut off at the top is the last resort.
  if (next) inSight.push([next, next.getBoundingClientRect()]);
  return () => {
    for (const [story, box] of inSight) {
      const now = story.isConnected ? story : document.getElementById(story.id);
      if (!now) continue;
      bring(now, box.top);
      return;
    }
    scrollTo(0, top);
  };
}

// refocus notes what has the focus, and gives what focuses the same on a page like this one.
function refocus() {
  const focused = document.activeElement;
  const part = [".pill", ".round", ".side", ".tools", ".settings"].find((each) =>
    focused.closest(each),
  );
  if (!part || focused.closest(":popover-open")) return () => {};
  const all = () => [...(document.querySelector(part)?.querySelectorAll(fields) ?? [])];
  const at = all().indexOf(focused);
  const focusVisible = focused.matches(":focus-visible");
  return () => all()[at]?.focus({ focusVisible, preventScroll: true });
}

// announce has a screen reader say which page took this one's place, unless something on it has the focus.
function announce() {
  const heading = document.querySelector("main h1");
  if (!heading || document.activeElement !== document.body) return;
  heading.tabIndex = -1;
  heading.focus({ focusVisible: false, preventScroll: true });
}

// leave has the browser load an address, even the one shown, whose place isn't gone back to.
function leave(address) {
  if (samePage(address, location)) {
    history.replaceState(null, "");
    location.reload();
  } else location.assign(address);
}

// follow shows a link's page. One that only changes this page keeps its place, given the story to go to.
async function follow(address, stays, story) {
  const found = await ask(address);
  if (found === undefined) return;
  if (!found) {
    leave(address);
    return;
  }
  const { page, url } = found;
  const isSame = new URL(url).pathname === new URL(shown).pathname;
  const [back, focus] = [anchor(story), refocus()];
  enter(url + new URL(address).hash);
  document.querySelector("#views").hidePopover();
  swapPage(page);
  if (stays && isSame) back();
  else show();
  if (isSame) focus();
  announce();
}

// show goes to the place noted on a new page, or else the part that its address names, or the top.
function show({ at, page, story, top = 0 } = {}) {
  const held = story && document.getElementById(story);
  scrollTo(0, page ? 0 : top); // How far down it was is of no use on another page.
  if (held) bring(held, at);
  if (top) return;
  const part = location.hash && document.getElementById(decodeURIComponent(location.hash.slice(1)));
  if (part) part.scrollIntoView();
  else document.querySelector("main [autofocus]:not([popover] *)")?.focus();
}

// choose changes how pages look, with the menu left open. Only the view changes the stories, and those a page added
// below came from it rather than from every page before it.
async function choose(link, isKeyboard) {
  const views = document.querySelector("#views");
  const links = () => [...views.querySelectorAll(".setting a")];
  const at = links().indexOf(link);
  const isView = new URL(link.href).searchParams.has("view");
  const story = isView && topStory();
  const to = story && pageOf(story) ? toward(link, story) : link.href;
  const found = await ask(to);
  if (found === undefined) return;
  if (!found) {
    leave(to);
    return;
  }
  const back = anchor();
  if (isView) {
    enter(found.url);
    swapPage(found.page);
  } else {
    document.body.className = found.page.className;
    swapHeader(found.page);
  }
  kept.clear(); // They look as they did before.
  back();
  if (!views.matches(":popover-open")) return;
  // The end of the zoom has no link.
  const next = links()[at];
  const focused = next?.href ? next : next?.parentElement.querySelector("a[href]");
  focused?.focus({ focusVisible: isKeyboard, preventScroll: true });
}

// order sorts the sidebar, leaving the page beside it alone.
async function order(link) {
  const found = await ask(link.href);
  if (found === undefined) return;
  if (!found) {
    leave(link.href);
    return;
  }
  kept.clear();
  const focus = refocus();
  const { open } = document.querySelector(".side");
  swapSide(found.page, true);
  document.querySelector(".side").open = open;
  focus();
}

document.addEventListener("click", (event) => {
  const link = event.target.closest("a[href]");
  if (!link || event.button || event.defaultPrevented) return;
  if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
  if (link.target || link.hasAttribute("download") || link.matches(handled)) return;
  if (link.origin !== location.origin || elsewhere.test(link.pathname)) return;
  if (link.href.includes("#") && samePage(link.href, location)) return;
  event.preventDefault();
  if (link.matches("#views .setting a")) choose(link, !event.detail);
  else if (link.matches(".order a")) order(link);
  else if (link.matches(".round > .reading")) {
    // The places in a search don't move with what is hidden, so it opens at its first page.
    const story = scrollY && location.pathname !== "/search" && topStory(link.href);
    follow(story ? toward(link, story) : link.href, true, story);
  } else follow(link.href);
});

document.addEventListener("submit", async (event) => {
  const { submitter, target: form } = event;
  if (native || event.defaultPrevented) return;
  const sent = new URLSearchParams(new FormData(form, submitter));
  if (form.matches(".search")) {
    event.preventDefault();
    const to = new URL(form.action);
    to.search = sent;
    follow(to.href);
    return;
  }
  // Connecting a service goes to its own site, so that is left to the browser.
  const isSettings = form.matches('[action^="/settings/"]');
  if (!isSettings && !form.matches(listForms)) return;
  event.preventDefault();
  if (sending) return; // Pressing twice mustn't add two.
  sending = true;
  let found = await ask(form.action, { body: sent, method: "POST" });
  sending = false;
  if (found?.ok && !found.page) {
    // Only the change was made, so this page is asked for again.
    const story = topStory();
    const address = story && pageOf(story) ? holding(story).href : location.href;
    found = await ask(address);
    if (found === null) leave(address);
    if (!found) return;
  }
  if (found === undefined) return;
  if (!found?.page) {
    if (!isSettings) {
      if (found?.text) fail(found.text);
      else fail(unsaved, resend(submitter));
      return;
    }
    // Each of these can be sent twice.
    native = true;
    form.requestSubmit(submitter);
    native = false;
    return;
  }
  if (found.ok && found.isNewer) {
    leave(found.url);
    return;
  }
  const isSame = !found.ok || new URL(found.url).pathname === new URL(shown).pathname;
  const [back, focus] = [anchor(), refocus()];
  // Only a new list is another page to go back from. A refused form's address has no page of its own.
  if (found.ok) {
    if (!form.matches('[action="/lists"]')) shown = found.url;
    enter(found.url);
  }
  kept.clear(); // They may have what was changed.
  swapPage(found.page);
  if (isSame) back();
  else show();
  focus();
  announce();
  // What went well needn't stay over the page for long.
  const notice = document.querySelector(".notice:not(.error)");
  setTimeout(() => notice?.classList.add("seen"), 4000);
});

// restore shows a page that was asked for again, at the place noted on it.
function restore({ page, url }, place) {
  history.replaceState({ entry: here }, "", url + location.hash);
  shown = location.href;
  document.querySelector("#views").hidePopover();
  swapPage(page);
  show(place);
  announce();
}

// Going back or forward, the address has changed already.
addEventListener("popstate", async () => {
  const entry = history.state?.entry;
  const page = kept.get(entry);
  if (page) {
    asking.abort();
    settle();
    note();
    kept.delete(entry);
    keep();
    here = entry;
    shown = location.href;
    document.querySelector("#views").hidePopover();
    swapPage(page);
    page.back();
    if (page.focused) page.focused.focus({ focusVisible: false, preventScroll: true });
    announce();
    return;
  }
  if (samePage(shown, location)) {
    // Only the part of the page differs, or it was left before the next one came.
    asking.abort();
    settle();
    number();
    return;
  }
  const place = spots[entry];
  const found = await ask(place?.page ?? location.href);
  if (found === undefined) return;
  if (!found) {
    location.reload();
    return;
  }
  note();
  keep();
  number();
  restore(found, place);
});

// A page loaded again has only its first stories, so the one that was in sight is gone to.
async function resume(place) {
  if (!place?.page || document.getElementById(place.story)) return;
  history.scrollRestoration = "manual";
  const found = await ask(place.page);
  if (found) restore(found, place);
}

resume(spots[here]);
