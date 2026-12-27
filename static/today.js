// The pages work without this; it saves votes in place, fades stories as they are opened, plays
// videos in place, fetches summaries and scrolls the filters.
document.addEventListener("submit", async (event) => {
  const button = event.submitter;
  if (!button.dataset.on) return;
  event.preventDefault();
  const response = await fetch(event.target.action, {
    body: new URLSearchParams({ value: button.value }),
    method: "POST",
  }).catch(() => null);
  if (!response?.ok) {
    alert("That didn't save. Try again.");
    return;
  }
  const on = button.getAttribute("aria-pressed") !== "true";
  for (const each of event.target.querySelectorAll("button")) {
    const pressed = each === button && on;
    each.setAttribute("aria-pressed", pressed);
    each.value = pressed ? (each.dataset.on.match(/\d/) ? "0" : "") : each.dataset.on;
  }
});

function opened(event) {
  const link = event.button < 2 && event.target.closest("article a[target]");
  if (link) markRead(link.closest("article"));
}

function markRead(article) {
  if (article.classList.contains("read")) return;
  article.classList.add("read");
  fetch(`/item/${article.id}/read`, {
    body: new URLSearchParams({ value: "1" }),
    keepalive: true,
    method: "POST",
  });
}

document.addEventListener("click", opened);
document.addEventListener("auxclick", opened);

// Only one video plays at a time. YouTube's player gives way to its still when another starts.
let player, still;
const hls = '[type="application/vnd.apple.mpegurl"]';

function stopOthers(playing) {
  for (const video of document.querySelectorAll("video")) if (video !== playing) video.pause();
  player?.replaceWith(still);
  player = null;
}

// Media events don't bubble, so this listens on the way down.
document.addEventListener(
  "play",
  (event) => {
    stopOthers(event.target);
    markRead(event.target.closest("article"));
  },
  true,
);

// Chrome plays HLS from another site only with crossorigin, which would hide the still if it were
// set from the start, so this tries again with it before the browser settles for the MP4.
document.addEventListener(
  "error",
  (event) => {
    if (!event.target.matches?.(hls)) return;
    const video = event.target.parentElement;
    if (video.crossOrigin) return;
    video.crossOrigin = "anonymous";
    video.load();
    video.play();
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

// YouTube sends a tiny grey picture for a video without a large still.
for (const picture of document.querySelectorAll(".youtube img")) {
  const check = () => {
    if (picture.naturalWidth === 120) picture.src = picture.src.replace("hq720", "hqdefault");
  };
  picture.addEventListener("load", check);
  check();
}

// Reddit's MP4s are silent; the sound is in the HLS source, which not every browser can play.
document.addEventListener(
  "loadedmetadata",
  (event) => {
    const source = event.target.querySelector(hls);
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

// On a phone, show the last filter that was changed from its default.
const filter = [...document.querySelectorAll(".choices :not(:first-child)[aria-current]")].at(-1);
if (filter) {
  const tools = filter.closest(".tools");
  const end = filter.offsetLeft + filter.offsetWidth - tools.offsetLeft;
  tools.scrollLeft = end - tools.clientWidth + 24;
}
