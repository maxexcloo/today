// The pages work without this; it saves votes in place, fades stories as they are opened, plays
// videos in place, fetches summaries and scrolls the filters.
document.addEventListener("submit", async (event) => {
  const button = event.submitter;
  if (event.target.matches('.menu [action$="/lists"]')) {
    event.preventDefault();
    file(button);
    return;
  }
  if (!button.dataset.on) {
    // The server goes back to the address this came from, which an added story isn't at.
    const page = pageOf(event.target.closest("article"));
    if (page) history.replaceState(null, "", page);
    return;
  }
  event.preventDefault();
  const response = await fetch(event.target.action, {
    body: new URLSearchParams(new FormData(event.target, button)),
    method: "POST",
  }).catch(() => null);
  if (!response?.ok) {
    // A list may have come to hold it since the page was loaded.
    alert(response?.status === 409 ? await response.text() : "That didn't save. Try again.");
    return;
  }
  const on = button.getAttribute("aria-pressed") !== "true";
  show(button, on);
  if (on && event.target.matches('[action$="/save"]')) showLiked(event.target);
});

// show turns a button on or off, and the others in its form off. A thumbnail has some in its menu too.
function show(button, on) {
  const action = button.form.getAttribute("action");
  const same = button.closest("article").querySelectorAll(`form[action="${action}"] [data-on]`);
  for (const each of same) {
    const pressed = each.dataset.on === button.dataset.on && on;
    each.setAttribute("aria-pressed", pressed);
    each.value = pressed ? (each.dataset.on.match(/\d/) ? "0" : "") : each.dataset.on;
  }
  showListed(button.closest("article"));
}

// showListed turns a story's Playlists or Lists button on while anything in its menu is, or Save while it is
// saved. Smart lists hold only what is saved.
function showListed(article) {
  const button = article.querySelector(".lists");
  if (!button) return;
  const menu = button.popoverTargetElement;
  const save = menu.querySelector('[action$="/save"] button');
  const on = !!(save
    ? save.matches('[aria-pressed="true"]')
    : menu.querySelector('[aria-pressed="true"]'));
  button.setAttribute("aria-pressed", on);
  if (!save) return;
  button.title = on ? "Saved" : "Save";
  if (!on)
    for (const list of menu.querySelectorAll("[name=remove]"))
      list.setAttribute("aria-pressed", false);
}

// Saving a story, or adding a video to a playlist, likes it too. One found on all of Hacker News has no Like button.
function showLiked(form) {
  const like = form.closest("article").querySelector('.votes [data-on="1"]');
  if (like) show(like, true);
}

// file adds a story to a list or removes it, keeping the menu open for others.
async function file(button) {
  const menu = button.form;
  const adding = button.name === "add";
  const response = await fetch(menu.action, {
    body: new URLSearchParams(new FormData(menu, button)),
    method: "POST",
  }).catch(() => null);
  if (!response?.ok) {
    alert("That didn't save. Try again.");
    return;
  }
  button.name = adding ? "remove" : "add";
  button.setAttribute("aria-pressed", adding);
  const article = menu.closest("article");
  // Adding to a Karakeep list or a YouTube playlist likes it too, and removing it leaves the like.
  if (adding) showLiked(menu);
  if (menu.dataset.service !== "karakeep") {
    showListed(article);
    return;
  }
  // Karakeep's lists hold only bookmarks, so adding to one saves the story too, and keeps it so.
  const save = article.querySelector('[action$="/save"] button');
  save.setAttribute("aria-pressed", true);
  save.value = "0";
  save.disabled = !!menu.querySelector("[name=remove][data-holds]");
  save.title = save.disabled ? "Saved, as a Karakeep List Holds It" : "Save";
  if (save.disabled) save.setAttribute("aria-label", save.title);
  else save.removeAttribute("aria-label");
  showListed(article);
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
  const link = event.button < 2 && event.target.closest(":is(article[id], .briefing li) a[target]");
  if (link) markRead(link.closest("article, li"));
}

// A story in the briefing can have a card here too.
function entries({ dataset, id }) {
  return document.querySelectorAll(
    `article[id="${id || dataset.id}"], .briefing [data-id="${id || dataset.id}"]`,
  );
}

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
for (const details of document.querySelectorAll("[data-fold]")) {
  details.addEventListener("toggle", () => {
    const value = details.open ? "open" : "folded";
    document.cookie = `${details.dataset.fold}=${value}; max-age=31536000; path=/; samesite=lax`;
  });
}

// Show the current subreddit in the middle of its own list, on a phone once the menu is opened. The sidebar
// around that moves only when it is out of sight there. Opening a page never moves the page, nor does
// unfolding a list without it.
const side = document.querySelector(".side");

function showPlace(within) {
  const place = within.querySelector("[aria-current=page]");
  if (!place?.checkVisibility({ contentVisibilityAuto: true })) return;
  const list = place.closest(".source details .places");
  if (list) {
    const [row, box] = [place, list].map((each) => each.getBoundingClientRect());
    list.scrollTop += row.top - box.top - (list.clientHeight - row.height) / 2;
  }
  const nav = side.querySelector("nav");
  const [row, source, box] = [place, place.closest(".source"), nav].map((each) =>
    each.getBoundingClientRect(),
  );
  if (row.top < box.top) nav.scrollTop += source.top - box.top;
  else if (row.bottom > box.bottom)
    nav.scrollTop += Math.min(source.top - box.top, source.bottom - box.bottom);
}

for (const details of [side, ...side.querySelectorAll("details")])
  details.addEventListener("toggle", () => {
    if (details.open) showPlace(details);
    // Closed from far down its list, a source would be left out of sight above.
    else details.closest(".source")?.scrollIntoView({ block: "nearest" });
  });
showPlace(side);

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
const stills = ".youtube img, .still img, .cover img";

function checkStill(picture) {
  const tiny = picture.naturalWidth === 120 && picture.src.includes("ytimg.com");
  if (tiny && picture.src.includes("hq720"))
    picture.src = picture.src.replace("hq720", "hqdefault");
  else if ((tiny || !picture.naturalWidth) && picture.closest(".still")) picture.remove();
  else if (!picture.naturalWidth) picture.closest(".cover")?.remove(); // A card does without it.
}

// These don't bubble either, and stories are added later.
for (const type of ["load", "error"])
  document.addEventListener(
    type,
    ({ target }) => {
      if (target.matches?.(stills)) checkStill(target);
    },
    true,
  );
for (const picture of document.querySelectorAll(stills)) if (picture.complete) checkStill(picture);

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

async function summarise(link) {
  const box = link.closest(".summary");
  const failed = box.cloneNode(true);
  box.textContent = "Summarising the comments…";
  try {
    const page = new DOMParser().parseFromString(
      await (await fetch(link.href)).text(),
      "text/html",
    );
    box.replaceChildren(...page.querySelector(".summary").childNodes);
  } catch {
    failed.querySelector("a").textContent = "The summary didn't load. Try again";
    box.replaceChildren(...failed.childNodes);
  }
}

const unsummarised = document.querySelector(".summary [data-fetch]");
if (unsummarised) summarise(unsummarised);

// A page to connect a service with a code asks how it went until it isn't waiting any more.
async function watchSignIn(box) {
  for (;;) {
    await new Promise((done) => setTimeout(done, 5000));
    if (document.hidden) continue;
    const text = await fetch(location)
      .then((response) => (response.ok ? response.text() : ""))
      .catch(() => "");
    const next = new DOMParser().parseFromString(text, "text/html").querySelector("main .empty");
    if (!next || next.matches("[data-waiting]")) continue;
    box.replaceChildren(...next.childNodes);
    return;
  }
}

const signIn = document.querySelector("[data-waiting]");
if (signIn) watchSignIn(signIn);

// Browsers only let a page copy at a secure address, so the button shows only there.
const copy = document.querySelector("[data-copy]");
if (copy && navigator.clipboard) {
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

// Show each filter that was changed from its default. Phones scroll a row's filters together, to its last.
for (const filter of document.querySelectorAll(
  ".tools .choices :not(:first-child)[aria-current]",
)) {
  for (const row of [filter.closest(".choices"), filter.closest(".tools")]) {
    const end = filter.offsetLeft + filter.offsetWidth - row.offsetLeft;
    row.scrollLeft = end - row.clientWidth + 24;
  }
}

// After a choice in the View menu, the page comes back at the same place with the menu still open. From
// a story added below, that is the page it came from, rather than every page before it.
const views = document.querySelector("#views");
const links = [...views.querySelectorAll(".setting a")];
const choice = JSON.parse(sessionStorage.getItem("choice"));
sessionStorage.removeItem("choice");
if (choice?.path === location.pathname) {
  if (choice.story) document.getElementById(choice.story)?.scrollIntoView();
  else scrollTo(0, choice.top);
  document.querySelector("[popovertarget=views]").click(); // Its button is what it opens beside.
  // The end of the zoom has no link.
  const link = links[choice.at].href
    ? links[choice.at]
    : links[choice.at].parentElement.querySelector("a[href]");
  link.focus({ focusVisible: choice.keyboard, preventScroll: true });
}
views.addEventListener("click", (event) => {
  const link = event.target.closest(".setting a[href]");
  if (!link || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
  const story = topStory();
  const page = pageOf(story);
  if (page) {
    const to = new URL(page);
    const here = new URLSearchParams(location.search);
    for (const [name, value] of new URL(link.href).searchParams)
      if (!here.has(name)) to.searchParams.set(name, value);
    link.href = to;
  }
  sessionStorage.setItem(
    "choice",
    JSON.stringify({
      at: links.indexOf(link),
      keyboard: !event.detail,
      path: new URL(link.href).pathname,
      story: page && story.id,
      top: page ? 0 : scrollY,
    }),
  );
});
