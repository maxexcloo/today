// The small player for podcast episodes. The browser's own audio player does the work. What is playing is kept
// for this tab, so that the next page carries on with it, and Today is told how far the reader is.
const box = document.querySelector("#player");
const audio = box.querySelector("audio");
const toggle = box.querySelector(".toggle");
const title = box.querySelector(".playing a");
const about = box.querySelector(".playing small");
const seek = box.querySelector("input");
const [elapsed, total] = [box.querySelector("output"), box.querySelector(".seek span")];
const saveEvery = 30000;

let episode; // What the bar is open for, or undefined.
let start; // Where to begin once the audio is known, or undefined after that.
let told; // The last position Today has.
let toldAt = 0;
let leaving = false;
let dragging = false;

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
  seek.setAttribute("aria-valuetext", `${clock(at)} of ${clock(end)}`);
  elapsed.textContent = clock(at);
  total.textContent = clock(end);
  const name = audio.paused ? "Play" : "Pause";
  if (toggle.title === name) return;
  toggle.title = name;
  toggle.setAttribute("aria-label", name);
}

// remember keeps the episode for the next page.
function remember(playing) {
  sessionStorage.setItem("player", JSON.stringify({ ...episode, playing, position: position() }));
}

// tell sends how far the reader is, if that is news. One that fails is sent again with the next.
async function tell(ended = false) {
  const { id } = episode;
  const [at, before] = [position(), told];
  if (at === before && !ended) return;
  told = at;
  toldAt = Date.now();
  const body = new URLSearchParams({ position: at });
  if (ended) body.set("ended", "1");
  const response = await fetch(`/item/${id}/position`, {
    body,
    keepalive: true, // It is still sent when the page is left.
    method: "POST",
  }).catch(() => null);
  if (!response?.ok && episode?.id === id && told === at) told = before;
  return response?.ok;
}

async function play() {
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
  box.hidden = false;
  draw();
  if (next.playing) play();
}

function close() {
  episode = undefined;
  start = undefined;
  box.hidden = true;
  sessionStorage.removeItem("player");
  audio.pause();
  audio.removeAttribute("src");
  audio.load();
}

function moveTo(at) {
  const to = Math.min(Math.max(at, 0), length() || at);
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
  if (episode) tell();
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
  tell();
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
  tell();
  draw();
});

audio.addEventListener("timeupdate", () => {
  if (!episode || leaving) return;
  remember(!audio.paused);
  if (!audio.paused && Date.now() - toldAt >= saveEvery) tell();
  draw();
});

audio.addEventListener("ended", async () => {
  const { id } = episode;
  const played = tell(true);
  close();
  if (!(await played)) {
    alert("That didn't save. Mark the episode as played yourself.");
    return;
  }
  const button = document.getElementById(id)?.querySelector('[data-on="watched"]');
  if (button) show(button, true);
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
  tell();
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
