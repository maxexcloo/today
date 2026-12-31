// The small player for podcast episodes. The browser's own audio player does the work. What is playing is kept
// for this tab, so that the next page carries on with it, and Today is told how far the reader is.
const box = document.querySelector("#player");
const audio = box.querySelector("audio");
const toggle = box.querySelector(".toggle");
const title = box.querySelector(".playing a");
const about = box.querySelector(".playing small");
const seek = box.querySelector("input");
const [elapsed, total] = [box.querySelector("output"), box.querySelector(".seek span")];
const left = box.querySelector(".left");
const queue = box.querySelector("#player-queue");
const upNext = queue.querySelector(".next");
const speeds = [...queue.querySelectorAll(".speeds button")];
const saveEvery = 30000;

let episode; // What the bar is open for, or undefined.
let start; // Where to begin once the audio is known, or undefined after that.
let told; // The last position Today has.
let toldAt = 0;
let leaving = false;
let dragging = false;
let asked; // The last request for the queue, as an earlier one can answer after it.

const position = () => Math.floor(start ?? audio.currentTime);
const length = () => (Number.isFinite(audio.duration) ? audio.duration : episode.length);

function clock(seconds) {
  const [hours, minutes] = [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60];
  const rest = String(Math.floor(seconds % 60)).padStart(2, "0");
  return hours ? `${hours}:${String(minutes).padStart(2, "0")}:${rest}` : `${minutes}:${rest}`;
}

function draw() {
  const at = dragging ? Number(seek.value) : position();
  const end = Math.max(Math.floor(length()), at);
  seek.max = end;
  seek.value = at;
  seek.style.setProperty("--at", end ? at / end : 0);
  seek.setAttribute("aria-valuetext", `${clock(at)} of ${clock(end)}`);
  elapsed.textContent = clock(at);
  total.textContent = clock(end);
  left.textContent = `-${clock(end - at)}`;
  const name = audio.paused ? "Play" : "Pause";
  if (toggle.title === name) return;
  toggle.title = name;
  toggle.setAttribute("aria-label", name);
}

// remember keeps the episode for the next page.
function remember(playing) {
  sessionStorage.setItem("player", JSON.stringify({ ...episode, playing, position: position() }));
}

// sendPlace sends how far the reader is, if that is news. One that fails is sent again with the next.
async function sendPlace() {
  const { id } = episode;
  const [at, before] = [position(), told];
  if (at === before) return;
  told = at;
  toldAt = Date.now();
  if (!(await send(id, { position: at })) && episode?.id === id && told === at) told = before;
}

async function send(id, place) {
  const response = await fetch(`/item/${id}/position`, {
    body: new URLSearchParams(place),
    keepalive: true, // It is still sent when the page is left.
    method: "POST",
  }).catch(() => null);
  return response?.ok;
}

// finish marks an episode as played, once it ends.
async function finish(id, at) {
  if (!(await send(id, { ended: 1, position: at }))) {
    fail("The episode wasn't marked as played.", () => finish(id, at));
    return;
  }
  const button = buttonOf(id, "watched");
  if (button) turn(button, true);
}

// setSpeed plays this and every later episode at a speed, remembered on this device.
function setSpeed(speed) {
  audio.defaultPlaybackRate = audio.playbackRate = speed;
  for (const each of speeds) each.setAttribute("aria-pressed", Number(each.value) === speed);
}

const speed = Number(localStorage.getItem("speed"));
setSpeed(speeds.some((each) => Number(each.value) === speed) ? speed : 1);

for (const each of speeds)
  each.addEventListener("click", () => {
    setSpeed(Number(each.value));
    localStorage.setItem("speed", each.value);
  });

async function play() {
  box.classList.remove("failed");
  about.textContent = episode.show;
  if (audio.error) {
    start = position();
    audio.load();
  }
  try {
    await audio.play();
  } catch (error) {
    // A browser that won't start sound by itself leaves the bar waiting for Play.
    if (episode && error.name === "NotSupportedError") failed();
  }
}

function failed() {
  box.classList.add("failed"); // Which makes room for why.
  about.textContent = "Audio Didn't Load. Try Again";
}

function open(next) {
  // Only what a page of Today put there gets here, but nothing else should ever be played.
  if (!URL.canParse(next.audio) || new URL(next.audio).protocol !== "https:") return;
  episode = next;
  start = told = next.position;
  toldAt = Date.now();
  title.textContent = title.title = next.title;
  title.href = next.link;
  about.textContent = next.show;
  audio.src = next.audio;
  box.classList.remove("failed");
  box.hidden = false;
  draw();
  if (next.playing) play();
}

function close() {
  episode = undefined;
  start = undefined;
  queue.hidePopover();
  box.hidden = true;
  sessionStorage.removeItem("player");
  audio.pause();
  audio.removeAttribute("src");
  audio.load();
}

function moveTo(at) {
  const to = Math.max(Math.min(at, length() || at), 0);
  if (start === undefined) audio.currentTime = to;
  else start = to;
  remember(!audio.paused);
  draw();
}

// latest goes to where the reader is by now, as the page may have been open since before they listened elsewhere.
async function latest(chosen) {
  const answer = await fetch(`/item/${chosen.id}/position`)
    .then((response) => (response.ok ? response.json() : null))
    .catch(() => null);
  if (!answer || episode !== chosen || answer.position === chosen.position) return;
  if (position() > chosen.position + 10 || position() < chosen.position) return; // They have moved it since.
  told = answer.position;
  moveTo(nearEnd(answer.position) ? 0 : answer.position);
}

// An episode left at its end starts again.
const nearEnd = (at) => Number.isFinite(audio.duration) && at >= audio.duration - 5;

document.addEventListener("click", (event) => {
  const link = event.target.closest("[data-audio]");
  if (!link || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
  event.preventDefault();
  const chosen = link.dataset;
  if (episode?.id === chosen.episode) {
    play();
    return;
  }
  if (episode) sendPlace();
  open({
    audio: chosen.audio,
    id: chosen.episode,
    length: Number(chosen.length),
    link: link.href,
    playing: true,
    position: Number(chosen.position),
    show: chosen.show,
    title: chosen.title,
  });
  if (episode) latest(episode);
});

// element makes one with only text in it, as titles come from the shows.
function element(name, text = "") {
  const made = document.createElement(name);
  made.textContent = text;
  return made;
}

// queueRow has a link that plays as Play does or, for an episode without audio, opens in Pocket Casts.
function queueRow({ audio: sound, id, length: long, link, position: at, show: from, title: name }) {
  const row = element("li");
  const open = element("a");
  open.href = link;
  open.rel = "noopener noreferrer";
  open.target = "_blank";
  open.title = name;
  if (sound)
    Object.assign(open.dataset, {
      audio: sound,
      episode: id,
      length: long,
      position: at,
      show: from,
      title: name,
    });
  if (episode?.id === String(id)) open.setAttribute("aria-current", "true");
  const details = [from, long > 0 && clock(long)].filter(Boolean).join(" · ");
  open.append(element("span", name), element("small", details));
  const remove = element("button");
  remove.type = "button";
  remove.title = "Remove From Queue";
  remove.setAttribute("aria-label", `Remove ${name} From Queue`);
  remove.append(box.querySelector(".close svg").cloneNode(true));
  remove.addEventListener("click", () => takeOut(id, row, remove));
  row.append(open, remove);
  return row;
}

function drawQueue(rows) {
  const heading = element("h2", "Up Next");
  if (!rows.length) {
    upNext.replaceChildren(heading, element("p", "Nothing in Up Next"));
    return;
  }
  heading.append(" ", element("small", rows.length));
  const list = element("ul");
  list.append(...rows);
  upNext.replaceChildren(heading, list);
}

// buttonOf is one of an episode's buttons, on this page or one that is kept.
function buttonOf(id, name) {
  return entries({ id })
    .map((each) => each.querySelector(`[data-on="${name}"]`))
    .find(Boolean);
}

async function takeOut(id, row, button) {
  button.disabled = true;
  const response = await fetch(`/item/${id}/watch`, {
    body: new URLSearchParams({ value: "" }),
    method: "POST",
  }).catch(() => null);
  if (!response?.ok) {
    button.disabled = false;
    queue.hidePopover(); // It lies over the bar.
    fail(unsaved, () => takeOut(id, row, button));
    return;
  }
  const later = buttonOf(id, "later");
  if (later) turn(later, false);
  if (!row.isConnected) return; // The queue was opened again since.
  const beside = row.nextElementSibling ?? row.previousElementSibling;
  drawQueue([...queue.querySelectorAll("li")].filter((each) => each !== row));
  if (queue.matches(":popover-open"))
    (beside?.querySelector("button") ?? box.querySelector("[popovertarget]")).focus();
}

queue.addEventListener("toggle", async ({ newState }) => {
  if (newState !== "open") return;
  upNext.replaceChildren(element("h2", "Up Next"));
  const request = (asked = fetch("/player/queue"));
  const episodes = await request
    .then((response) => (response.ok ? response.json() : null))
    .catch(() => null);
  if (request !== asked) return;
  if (episodes) drawQueue(episodes.map(queueRow));
  else upNext.replaceChildren(element("h2", "Up Next"), element("p", "Couldn't Load Queue"));
});

// The link itself is played as any other is.
queue.addEventListener("click", (event) => {
  if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
  if (event.target.closest("a")) queue.hidePopover();
});

toggle.addEventListener("click", () => {
  if (audio.paused) play();
  else audio.pause();
});

for (const button of box.querySelectorAll("[data-skip]"))
  button.addEventListener("click", () => moveTo(position() + Number(button.dataset.skip)));

seek.addEventListener("input", () => {
  dragging = true;
  draw();
});
seek.addEventListener("change", () => {
  dragging = false;
  moveTo(Number(seek.value));
});

box.querySelector(".close").addEventListener("click", () => {
  sendPlace();
  close();
});

audio.addEventListener("loadedmetadata", () => {
  if (!episode) return;
  if (start) audio.currentTime = nearEnd(start) ? 0 : start;
  start = undefined;
  draw();
});

audio.addEventListener("play", () => {
  if (!episode) return;
  remember(true);
  draw();
});

audio.addEventListener("pause", () => {
  // Leaving the page isn't the reader's pause, and the end is told by itself.
  if (!episode || leaving || !audio.paused || audio.ended) return;
  remember(false);
  sendPlace();
  draw();
});

audio.addEventListener("timeupdate", () => {
  if (!episode || leaving) return;
  remember(!audio.paused);
  if (!audio.paused && Date.now() - toldAt >= saveEvery) sendPlace();
  draw();
});

audio.addEventListener("ended", () => {
  finish(episode.id, position());
  close();
});

audio.addEventListener("error", () => {
  if (!episode) return;
  failed();
  draw();
});

// The next page opens the bar again from what is kept here.
addEventListener("pagehide", () => {
  if (!episode) return;
  remember(!audio.paused);
  sendPlace();
  leaving = true;
  audio.pause();
});

function carryOn() {
  const kept = JSON.parse(sessionStorage.getItem("player"));
  if (kept) open(kept);
  else if (episode) close();
}

// Going back can show a page as it was left, though the episode has moved on since.
addEventListener("pageshow", (event) => {
  if (!event.persisted) return;
  leaving = false;
  carryOn();
});

carryOn();
