// The pages work without this; it saves votes in place, fades stories as they are opened, plays
// videos in place, and fetches summaries.

// Aborted once another page takes the place of this one, and then made again for that.
let stay = new AbortController();

// The last pages this one took the place of, by their numbers in the history. Going back puts them back as they were.
const kept = new Map();

const unsaved = "That didn't save.";

// The bar for what was just done or went wrong. What its button does is about this page, so another page hides it.
const undo = document.querySelector("#undo");
let undoing, hiding;

function showBar(text, label, act) {
  undoing = act;
  undo.querySelector("span").textContent = text;
  undo.querySelector(".again").textContent = label;
  undo.querySelector(".again").hidden = !act;
  undo.hidden = false;
  clearTimeout(hiding);
}

// tell says what was done for a while, with Undo if there is a way to.
function tell(text, back) {
  showBar(text, "Undo", back);
  hiding = setTimeout(hush, 10000);
}

// fail says what went wrong until the reader has seen it, with Retry if trying again could help.
const fail = (text, again) => showBar(text, "Retry", again);

function hush() {
  clearTimeout(hiding);
  undoing = null;
  undo.hidden = true;
}

undo.addEventListener("click", ({ target }) => {
  if (target.closest(".close")) hush();
  if (!target.closest(".again")) return;
  const act = undoing;
  // What was undone or failed again says so itself.
  if (target.textContent === "Retry") hush();
  act?.();
});

// resend is what presses a form's button again, or nothing once its page is gone.
const resend = (button) => button.isConnected && (() => button.form.requestSubmit(button));

document.addEventListener("submit", async (event) => {
  const button = event.submitter;
  if (event.target.matches('[popover] [action$="/lists"]')) {
    event.preventDefault();
    file(button);
    return;
  }
  if (!button.dataset.on) return;
  event.preventDefault();
  // As it is sent, since a second press before the answer sends the same again.
  const on = button.getAttribute("aria-pressed") !== "true";
  const response = await fetch(event.target.action, {
    body: new URLSearchParams(new FormData(event.target, button)),
    method: "POST",
  }).catch(() => null);
  if (!response?.ok) {
    // A list may have come to hold it since the page was loaded.
    if (response?.status === 409) fail(await response.text());
    else fail(unsaved, resend(button));
    return;
  }
  turn(button, on);
  if (!on) return;
  const story = event.target.closest("article");
  if (event.target.matches('[action$="/save"]')) showToo(story, liked);
  else if (button.matches('[data-keeps] [data-on="1"]')) showToo(story, saved);
});

// turn puts a button on or off, and the others in its form off. A thumbnail has some in its menu too, as does the
// story on a page that is kept.
function turn(button, on) {
  const action = button.form.getAttribute("action");
  const same = copies(button.closest("article")).flatMap((each) => [
    ...each.querySelectorAll(`form[action="${action}"] [data-on]`),
  ]);
  for (const each of same) {
    const pressed = each.dataset.on === button.dataset.on && on;
    each.setAttribute("aria-pressed", pressed);
    each.value = pressed ? (each.dataset.on.match(/\d/) ? "0" : "") : each.dataset.on;
  }
  // An episode counts as read for as long as it is marked as played.
  const played = same.find((each) => each.dataset.on === "watched");
  if (!played) return;
  const isPlayed = played.matches('[aria-pressed="true"]');
  for (const { classList, dataset } of copies(button.closest("article"))) {
    if (isPlayed) {
      if (!classList.contains("read")) dataset.played = "";
      classList.add("read");
    } else if ("played" in dataset) {
      delete dataset.played;
      classList.toggle("read", "opened" in dataset);
    }
  }
}

// Saving a story, or adding a video to a playlist, likes it too, and liking news or a link saves it. One found on all of
// Hacker News has no Like button.
const liked = '.votes [data-on="1"]';
const saved = '[action$="/save"] [title="Save"]';

function showToo(story, which) {
  const button = story.querySelector(which);
  if (button) turn(button, true);
}

// hold keeps Save on while one of Karakeep's lists has a story, as the server does.
function hold(story, isHeld) {
  for (const button of story.querySelectorAll('[action$="/save"] button')) {
    button.disabled = isHeld;
    button.title = isHeld ? "Saved, as a Karakeep List Holds It" : "Save";
    button.ariaLabel = isHeld ? button.title : null;
  }
}

// What each menu of lists is asking for, by its form.
const loads = new WeakMap();

// sayIn puts a line at the end of a menu of lists, or takes it away.
function sayIn(menu, text) {
  let line = menu.querySelector("p");
  if (!line) {
    line = document.createElement("p");
    line.role = "status";
    menu.append(line);
  }
  line.hidden = !text;
  line.textContent = text;
}

// showListed has the button of a menu of lists, and of its copies, on while any of them has the story.
function showListed(form) {
  const isListed = !!form.querySelector('[aria-pressed="true"]');
  for (const each of copies(form.closest("article")))
    each.querySelector('[popovertarget^="lists-"]')?.setAttribute("aria-pressed", isListed);
  return isListed;
}

// loadLists fills in a menu of lists as it opens. Those it has already stay where they are, as one may be about to be
// pressed: new ones go below, and any that are gone can't be pressed, and go the next time.
async function loadLists(menu) {
  const form = menu.querySelector("form");
  loads.get(form)?.abort();
  const load = new AbortController();
  loads.set(form, load);
  for (const each of form.querySelectorAll("[data-gone]")) each.remove();
  sayIn(menu, form.querySelector("button") ? "" : "Loading…");
  let found = null;
  try {
    const response = await fetch(`${form.action}?${new URLSearchParams(new FormData(form))}`, {
      signal: load.signal,
    });
    const page = new DOMParser().parseFromString(await response.text(), "text/html");
    if (response.ok) found = page.querySelector('form[action$="/lists"]');
  } catch {
    // It says so below.
  }
  if (load.signal.aborted) return;
  if (!found) {
    sayIn(menu, "The lists didn't load. Open this again to try again.");
    return;
  }
  const next = new Map([...found.querySelectorAll("button")].map((each) => [each.value, each]));
  for (const button of form.querySelectorAll("button")) {
    const now = next.get(button.value);
    next.delete(button.value);
    button.disabled = !now || now.disabled;
    button.setAttribute("aria-pressed", now?.getAttribute("aria-pressed") ?? false);
    if (now) {
      button.name = now.name;
      button.textContent = button.title = now.title;
    } else button.dataset.gone = "";
  }
  form.append(...next.values());
  sayIn(menu, found.querySelector("p")?.textContent ?? "");
  showListed(form);
}

document.addEventListener(
  "beforetoggle",
  ({ newState, target }) => {
    if (newState === "open" && target.matches('[id^="lists-"]')) loadLists(target);
  },
  true,
);

// file adds a video to a playlist or a saved story to a list, or removes it, keeping the menu open for others.
async function file(button) {
  const menu = button.form;
  const adding = button.name === "add";
  loads.get(menu)?.abort(); // What it asked for may be from before this.
  const response = await fetch(menu.action, {
    body: new URLSearchParams(new FormData(menu, button)),
    method: "POST",
  }).catch(() => null);
  if (!response?.ok) {
    fail(unsaved, button.isConnected && (() => file(button)));
    return;
  }
  loads.get(menu)?.abort(); // It may have been opened again since.
  const story = menu.closest("article");
  for (const each of new Set([story, ...copies(story)])) {
    const same = each.querySelector(`.menu [action$="/lists"] [value="${button.value}"]`);
    if (!same) continue; // Its menu hasn't been opened.
    same.name = adding ? "remove" : "add";
    same.setAttribute("aria-pressed", adding);
  }
  const isListed = showListed(menu);
  for (const each of copies(story)) if (each.querySelector(".filing")) hold(each, isListed);
  if (adding) showToo(story, liked); // Removing it leaves the like.
}

// A thumbnail's menu stays open for its buttons, but not once a link in it is followed.
document.addEventListener("click", (event) => {
  event.target.closest(".options a")?.closest(".options").hidePopover();
});

// Browsers give the focus back only from the first menu, not from one opened inside it.
document.addEventListener(
  "toggle",
  ({ newState, target }) => {
    if (newState !== "closed" || document.activeElement !== document.body) return;
    document.querySelector(`.options:popover-open [popovertarget="${target.id}"]`)?.focus();
  },
  true,
);

function opened(event) {
  const link =
    event.button < 2 &&
    event.target.closest(":is(article:is([id], [data-id]), .briefing li) a[target]");
  if (!link) return;
  markRead(link.closest("article, li"));
}

// A story in the briefing can have a card here too, or two on Stremio's page, and any can be on a page that is kept.
function entries({ dataset, id }) {
  const name = id || dataset.id;
  return [document, ...[...kept.values()].map((page) => page.main)].flatMap((page) => [
    ...page.querySelectorAll(`article[id="${name}"], [data-id="${name}"]`),
  ]);
}

// A list's entry that isn't stored yet has no ID to find others by.
const copies = (story) => (story.id || story.dataset.id ? entries(story) : [story]);

function markRead(story) {
  const id = story.id || story.dataset.id;
  if (!id || story.dataset.opened) return;
  for (const each of entries(story)) {
    each.classList.add("read");
    // A story already marked as read may only have been skipped over, so this is sent regardless.
    each.dataset.opened = true;
  }
  fetch(`/item/${id}/read`, { keepalive: true, method: "POST" });
}

document.addEventListener("click", opened);
document.addEventListener("auxclick", opened);

// The server reads these, so what was folded never opens for a moment first.
document.addEventListener(
  "toggle",
  ({ target }) => {
    if (!target.dataset.fold) return;
    const value = target.open ? "open" : "folded";
    document.cookie = `${target.dataset.fold}=${value}; max-age=31536000; path=/; samesite=lax`;
  },
  true,
);

// Show the current subreddit in the middle of its own list, on a phone once the menu is opened. The sidebar
// around that moves only when it is out of sight there. Opening a page never moves the page, nor does
// unfolding a list without it.
function showPlace(within) {
  const place = within.querySelector("[aria-current=page]");
  if (!place?.checkVisibility({ contentVisibilityAuto: true })) return;
  const list = place.closest(".source details .places");
  if (list) {
    const [row, box] = [place, list].map((each) => each.getBoundingClientRect());
    list.scrollTop += row.top - box.top - (list.clientHeight - row.height) / 2;
  }
  const nav = place.closest("nav");
  const [row, source, box] = [place, place.closest(".source"), nav].map((each) =>
    each.getBoundingClientRect(),
  );
  if (row.top < box.top) nav.scrollTop += source.top - box.top;
  else if (row.bottom > box.bottom)
    nav.scrollTop += Math.min(source.top - box.top, source.bottom - box.bottom);
}

document.addEventListener(
  "toggle",
  ({ target }) => {
    if (!target.matches(".side, .side details")) return;
    if (target.open) showPlace(target);
    // Closed from far down its list, a source would be left out of sight above. Only the sidebar moves.
    const [source, nav] = [target.closest(".source"), target.closest("nav")];
    if (target.open || !source) return;
    const above = nav.getBoundingClientRect().top - source.getBoundingClientRect().top;
    if (above > 0) nav.scrollTop -= above;
  },
  true,
);

// On a phone the sidebar opens over the page, and closes as a menu does. Its order leaves it open.
function openSide() {
  const side = document.querySelector(".side");
  return side.open && side.querySelector("summary").checkVisibility() ? side : null;
}

document.addEventListener("pointerdown", ({ target }) => {
  const side = openSide();
  if (side && !side.contains(target)) side.open = false;
});

document.addEventListener("keydown", (event) => {
  if (event.key !== "Escape" || document.querySelector(":popover-open")) return;
  const side = openSide();
  if (!side) return;
  event.preventDefault(); // It does only this, and leaves what is selected.
  side.open = false;
  side.querySelector("summary").focus();
});

document.addEventListener("click", (event) => {
  if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
  if (event.target.closest(".side :is(.places, .source) a") && openSide()) openSide().open = false;
});

// Only one video or episode plays at a time. YouTube's player gives way to its still when another starts.
let player, still;

function stopOthers(playing) {
  for (const each of document.querySelectorAll("audio, video")) if (each !== playing) each.pause();
  player?.replaceWith(still);
  player = null;
}

// Media events don't bubble, so this listens on the way down.
document.addEventListener(
  "play",
  (event) => {
    stopOthers(event.target);
    const story = event.target.closest("article"); // The player at the bottom is in none.
    if (story) markRead(story);
  },
  true,
);

document.addEventListener("click", (event) => {
  const link = event.target.closest(".youtube");
  if (!link || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
  event.preventDefault();
  stopOthers();
  still = link;
  player = document.createElement("iframe");
  player.allow = "autoplay; encrypted-media; fullscreen; picture-in-picture";
  player.className = "youtube";
  // YouTube refuses to play without knowing which site it is on.
  player.referrerPolicy = "strict-origin-when-cross-origin";
  player.src = `https://www.youtube-nocookie.com/embed/${encodeURIComponent(link.dataset.video)}?autoplay=1&playsinline=1`;
  player.title = link.getAttribute("aria-label");
  link.replaceWith(player);
  player.focus();
});

// YouTube sends a tiny grey picture for a video without a large still, or without any. A thumbnail
// that can't load goes, leaving its source's icon.
const stills = ".media img, .still img, .picture img";

function checkStill(picture) {
  const tiny = picture.naturalWidth === 120 && picture.src.includes("ytimg.com");
  if (tiny && picture.src.includes("hq720"))
    picture.src = picture.src.replace("hq720", "hqdefault");
  else if ((tiny || !picture.naturalWidth) && picture.closest(".still")) picture.remove();
  else if (!picture.naturalWidth && !picture.closest(".youtube"))
    picture.closest(".media, .picture").remove(); // A card does without it.
}

// These don't bubble either, and stories and pages are added later.
for (const type of ["load", "error"])
  document.addEventListener(
    type,
    ({ target }) => {
      if (target.matches?.(stills)) checkStill(target);
    },
    true,
  );

// Reddit's MP4s are silent; the sound is in the HLS source, which not every browser can play.
document.addEventListener(
  "loadedmetadata",
  (event) => {
    const source = event.target.querySelector('[type="application/vnd.apple.mpegurl"]');
    if (source && event.target.currentSrc !== source.src)
      event.target.nextElementSibling.hidden = false;
  },
  true,
);

async function summarise(link, signal) {
  const box = link.closest(".summary");
  const failed = box.cloneNode(true);
  box.textContent = "Summarising the comments…";
  try {
    const page = new DOMParser().parseFromString(
      await (await fetch(link.href, { signal })).text(),
      "text/html",
    );
    box.replaceChildren(...page.querySelector(".summary").childNodes);
  } catch {
    if (signal.aborted) return;
    failed.querySelector("a").textContent = "The summary didn't load. Retry";
    box.replaceChildren(...failed.childNodes);
  }
}

// A page to connect a service with a code asks how it went until it isn't waiting any more.
async function watchSignIn(box, signal) {
  for (;;) {
    await new Promise((done) => setTimeout(done, 5000));
    if (signal.aborted) return;
    if (document.hidden) continue;
    const text = await fetch(location, { signal })
      .then((response) => (response.ok ? response.text() : ""))
      .catch(() => "");
    const next = new DOMParser().parseFromString(text, "text/html").querySelector("main .empty");
    if (!next || next.matches("[data-waiting]")) continue;
    box.replaceChildren(...next.childNodes);
    return;
  }
}

// Settings reads its services again a few times after a sync was asked for, to show how it went. What is folded, typed or
// pressed there stays as it is.
async function watchSyncs(signal) {
  for (const seconds of [2, 3, 5, 10, 20]) {
    await new Promise((done) => setTimeout(done, seconds * 1000));
    if (signal.aborted) return;
    const text = await fetch("/settings", { signal })
      .then((response) => (response.ok ? response.text() : ""))
      .catch(() => "");
    if (signal.aborted) return;
    const page = new DOMParser().parseFromString(text, "text/html");
    for (const part of ["summary", ".status"])
      for (const next of page.querySelectorAll(`[data-service] > ${part}`)) {
        const { service } = next.parentElement.dataset;
        document
          .querySelector(`[data-service="${service}"] > ${part}`)
          ?.replaceChildren(...document.importNode(next, true).childNodes);
      }
  }
}

// Browsers only let a page copy at a secure address, so the button shows only there.
function offerCopy(copy) {
  if (!navigator.clipboard) return;
  const code = copy.previousElementSibling;
  const label = copy.textContent;
  let back;
  copy.hidden = false;
  copy.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(code.textContent);
    } catch {
      getSelection().selectAllChildren(code); // Ready to copy by hand.
      return;
    }
    copy.textContent = "Copied";
    clearTimeout(back);
    back = setTimeout(() => (copy.textContent = label), 2000);
  });
}

// begin does what each page needs once, whether it was opened or took another's place.
function begin() {
  const { signal } = stay;
  // The player at the bottom is in no page, so its episode plays on.
  signal.addEventListener("abort", () => {
    for (const each of document.querySelectorAll("main video")) {
      if (each.paused && !each.readyState) continue;
      each.pause();
      each.load(); // Which lets go of what was loaded.
    }
    player?.replaceWith(still);
    player = null;
  });
  // Some loaded before this listened, or while their page was kept.
  for (const each of document.querySelectorAll(stills)) if (each.complete) checkStill(each);
  showPlace(document.querySelector(".side"));
  const [unsummarised, signIn, copy] = [
    ".summary [data-fetch]",
    "[data-waiting]",
    "[data-copy]",
  ].map((part) => document.querySelector(part));
  if (unsummarised) summarise(unsummarised, signal);
  if (signIn) watchSignIn(signIn, signal);
  if (copy) offerCopy(copy);
  if (document.querySelector("[data-syncing]")) watchSyncs(signal);
}

begin();
document.addEventListener("today:swap", begin);
