// Links, the settings and search show the next page in place of this one, so an episode plays on. They are the
// server's own pages, and what isn't one, or doesn't load, is left to the browser as it is without this. A page
// is only asked for once its link is pressed, as asking counts as a visit.
const elsewhere = /^\/(api|auth|bookorbit|health|mcp|media|player|static)(\/|$)/;
const handled = "[data-audio], [data-fetch], .more, .youtube"; // By the other scripts.
const fields = "a, button, input, select, textarea";

let asking = new AbortController();
let slow;
let native = false; // Whether a form is being given back to the browser.

// samePage is whether two addresses have the same page, whatever part of it they lead to.
function samePage(...addresses) {
  const [one, other] = addresses.map((address) => {
    const { origin, pathname, searchParams } = new URL(address, location);
    searchParams.sort();
    return `${origin}${pathname}?${searchParams}`;
  });
  return one === other;
}

// ask gets a page, or null when the browser should. It is undefined once something else was asked for.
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
    const isPage = response.headers.get("Content-Type")?.startsWith("text/html");
    // A refused form is shown again with what is wrong.
    if (isPage && (response.ok || options) && !elsewhere.test(new URL(response.url).pathname)) {
      const page = new DOMParser().parseFromString(text, "text/html");
      // A sign-in page in front of this one may come instead.
      if (page.querySelector("header .pill") && page.querySelector(".page > main"))
        found = { ok: response.ok, page, url: response.url };
    }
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

// Each entry in the history has a number, to know where its page was scrolled to.
const tops = JSON.parse(sessionStorage.getItem("tops")) ?? {};
let here; // The number of the entry shown.
let shown = location.href;

function number() {
  here = history.state?.entry ?? Date.now();
  if (!history.state?.entry) history.replaceState({ entry: here }, "");
}

number();

// Browsers put back the place themselves only when they load the page.
addEventListener("pagehide", () => {
  tops[here] = scrollY;
  sessionStorage.setItem("tops", JSON.stringify(tops));
  history.scrollRestoration = "auto";
});

function enter(url) {
  if (samePage(url, shown)) history.replaceState({ entry: here }, "", url);
  else {
    tops[here] = scrollY;
    history.scrollRestoration = "manual";
    here = Date.now();
    history.pushState({ entry: here }, "", url);
  }
  shown = location.href;
}

// Only what differs is changed, so that an open menu stays open and the keyboard shortcuts keep their button.
function swapHeader(page) {
  const [round, next] = [document, page].map((each) => each.querySelector("header .round"));
  const swap = (part) =>
    document.querySelector(part).replaceWith(document.importNode(page.querySelector(part), true));
  swap("header .pill");
  swap('header .round > [href="/search"]');
  document
    .querySelector("#views")
    .replaceChildren(...document.importNode(page.querySelector("#views"), true).childNodes);
  const reading = ':scope > a:not([href="/search"])'; // Hide Read or Show Read.
  round.querySelector(reading)?.remove();
  const link = next.querySelector(reading);
  if (link) round.append(document.importNode(link, true));
}

// swapSide keeps the sidebar where it is scrolled to when it has the same section.
function swapSide(page, isSame) {
  const side = document.querySelector(".side");
  const next = document.importNode(page.querySelector(".side"), true);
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
  document.body.className = page.body.className;
  swapHeader(page);
  swapSide(page, section() === before);
  // Imported rather than moved, as a video moved from another document doesn't find its sources.
  document.querySelector("main").replaceWith(document.importNode(page.querySelector("main"), true));
  document.dispatchEvent(new Event("today:swap"));
}

// anchor notes where the stories in sight are, and gives what brings the first still here back there.
function anchor() {
  const top = scrollY;
  const places = [...document.querySelectorAll("article")]
    .map((story) => [story, story.getBoundingClientRect()])
    .filter(([, box]) => top && box.bottom > 58 && box.top < innerHeight)
    .sort(([, one], [, other]) => (one.top < 57) - (other.top < 57)); // One cut off at the top is the last resort.
  return () => {
    for (const [story, box] of places) {
      const now = story.isConnected ? story : document.getElementById(story.id);
      if (!now) continue;
      const { height, top: at } = now.getBoundingClientRect();
      // One cut off at the top may be too short now to be in sight there.
      scrollBy(0, at - (box.top + height > 58 ? box.top : 58));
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
  if (!part || focused.closest("[popover]")) return () => {};
  const all = () => [...(document.querySelector(part)?.querySelectorAll(fields) ?? [])];
  const at = all().indexOf(focused);
  const focusVisible = focused.matches(":focus-visible");
  return () => all()[at]?.focus({ focusVisible, preventScroll: true });
}

// leave has the browser load an address, even the one shown.
function leave(address) {
  if (samePage(address, location)) location.reload();
  else location.assign(address);
}

async function follow(address, stays) {
  const found = await ask(address);
  if (found === undefined) return;
  if (!found) {
    leave(address);
    return;
  }
  const { page, url } = found;
  const isSame = new URL(url).pathname === new URL(shown).pathname;
  const [back, focus] = [anchor(), refocus()];
  enter(url + new URL(address).hash);
  document.querySelector("#views").hidePopover();
  swapPage(page);
  if (stays && isSame) back();
  else show();
  if (isSame) focus();
}

// show goes to the part of a new page that its address names, or the top.
function show(top = 0) {
  scrollTo(0, top);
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
  const from = isView && pageOf(topStory());
  const to = new URL(link.href);
  if (from) {
    const names = new URLSearchParams(location.search);
    to.search = new URL(from).search;
    for (const [name, value] of new URL(link.href).searchParams)
      if (!names.has(name)) to.searchParams.set(name, value);
  }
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
    document.body.className = found.page.body.className;
    swapHeader(found.page);
  }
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
  else follow(link.href, link.matches(".round > a:not([href='/search'])"));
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
  if (!form.matches('[action^="/settings/"]')) return;
  event.preventDefault();
  const found = await ask(form.action, { body: sent, method: "POST" });
  if (found === undefined) return;
  if (!found) {
    // Each of these can be sent twice.
    native = true;
    form.requestSubmit(submitter);
    native = false;
    return;
  }
  const [back, focus] = [anchor(), refocus()];
  // It is still the same page, so going back leaves it. A refused form's address has no page of its own.
  if (found.ok) {
    shown = found.url;
    enter(found.url);
  }
  swapPage(found.page);
  back();
  focus();
  // What went well needn't stay over the page for long.
  const notice = document.querySelector(".notice:not(.error)");
  setTimeout(() => notice?.classList.add("seen"), 4000);
});

// Going back or forward, the address has changed already.
addEventListener("popstate", async () => {
  if (samePage(shown, location)) {
    // Only the part of the page differs, or it was left before the next one came.
    asking.abort();
    settle();
    number();
    return;
  }
  tops[here] = scrollY;
  const found = await ask(location.href);
  if (found === undefined) return;
  if (!found) {
    location.reload();
    return;
  }
  number();
  history.replaceState({ entry: here }, "", found.url + location.hash);
  shown = location.href;
  document.querySelector("#views").hidePopover();
  swapPage(found.page);
  show(tops[here]);
});
