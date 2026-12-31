import assert from "node:assert/strict";
import { test } from "node:test";
import { open, pageOf, story } from "./page.js";

const episode = (id, { length = 3600, position = 0 } = {}) =>
  story(id, {
    more: `<a class="play" href="https://pca.st/episode/${id}" target="_blank" data-audio="https://audio.example/${id}.mp3"
      data-episode="${id}" data-length="${length}" data-position="${position}" data-show="A Show" data-title="Episode ${id}">Play</a>`,
  });

// at is where Today says the reader is.
const start = (t, html, { at = 0, ...more } = {}) => {
  const answer = ({ pathname }) =>
    pathname.endsWith("/position") ? { json: { position: at } } : {};
  const page = open(t, pageOf(html), { answer, ...more });
  return {
    ...page,
    fire: (type) => page.audio.dispatchEvent(new page.window.Event(type)),
    load: (duration) => {
      page.sound.duration = duration;
      page.audio.dispatchEvent(new page.window.Event("loadedmetadata"));
    },
    saved: () => JSON.parse(page.window.sessionStorage.getItem("player")),
    sent: () => page.asked.filter((each) => each.startsWith("POST /item/1/position")),
    time: () => page.find("#player output").textContent,
  };
};

test("Play opens the player where the reader was", async (t) => {
  const page = start(t, episode(1, { position: 754 }), { at: 754 });
  assert.ok(page.find("#player").hidden);
  page.click(".play");
  await page.settle();
  page.load(3725);
  assert.ok(!page.find("#player").hidden);
  assert.equal(page.audio.currentTime, 754);
  assert.equal(page.find(".playing a").textContent, "Episode 1");
  assert.equal(page.time(), "12:34");
  assert.equal(page.find(".seek span").textContent, "1:02:05");
  assert.equal(page.find("#player .left").textContent, "-49:31");
  assert.equal(page.find("#player .toggle").title, "Pause");
  assert.deepEqual(page.saved(), {
    audio: "https://audio.example/1.mp3",
    id: "1",
    length: 3600,
    link: "https://pca.st/episode/1",
    playing: true,
    position: 754,
    show: "A Show",
    title: "Episode 1",
  });
});

test("it goes on from where the reader got to elsewhere since", async (t) => {
  const page = start(t, episode(1, { position: 60 }), { at: 900 });
  page.click(".play");
  await page.settle();
  page.load(3600);
  assert.equal(page.audio.currentTime, 900);
});

test("an episode left at its end starts again", async (t) => {
  const page = start(t, episode(1, { position: 3598 }), { at: 3598 });
  page.click(".play");
  await page.settle();
  page.load(3600);
  assert.equal(page.time(), "0:00");
});

test("skipping stays within the episode", async (t) => {
  const page = start(t, episode(1));
  page.click(".play");
  await page.settle();
  page.load(100);
  page.click("[data-skip='30']");
  assert.equal(page.audio.currentTime, 30);
  for (let n = 0; n < 4; n++) page.click("[data-skip='30']");
  assert.equal(page.audio.currentTime, 100);
  page.audio.currentTime = 10;
  page.click("[data-skip='-15']");
  assert.equal(page.audio.currentTime, 0);
});

test("skipping back before the audio loads never goes below zero, even without a length", async (t) => {
  const page = start(t, episode(1, { length: 0, position: 5 }), { at: 5 });
  page.click(".play");
  await page.settle();
  page.click("[data-skip='-15']");
  assert.equal(page.time(), "0:00");
  assert.equal(page.saved().position, 0);
  page.click("#player .toggle");
  await page.settle();
  assert.deepEqual(page.sent(), ["POST /item/1/position position=0"]);
});

test("pausing sends the place once, and again if that failed", async (t) => {
  let isDown = true;
  const page = start(t, episode(1), { answer: () => ({ json: { position: 0 }, ok: !isDown }) });
  page.click(".play");
  await page.settle();
  page.load(3600);
  page.audio.currentTime = 42.7;
  page.click("#player .toggle");
  await page.settle();
  isDown = false;
  for (let n = 0; n < 2; n++) {
    page.click("#player .toggle");
    page.click("#player .toggle");
    await page.settle();
  }
  assert.deepEqual(page.sent(), Array(2).fill("POST /item/1/position position=42"));
});

test("the end marks the episode as played and closes the player", async (t) => {
  const page = start(t, episode(1));
  page.click(".play");
  await page.settle();
  page.load(100);
  page.audio.currentTime = 100;
  page.fire("ended");
  await page.settle();
  assert.deepEqual(page.sent(), ["POST /item/1/position ended=1&position=100"]);
  assert.ok(page.find("#player").hidden);
  assert.equal(page.saved(), null);
});

test("the next page carries on, and nothing but a secure address is played", (t) => {
  const kept = {
    id: "1",
    length: 90,
    link: "https://pca.st/episode/1",
    playing: true,
    position: 30,
  };
  const player = (audio) => ({ kept: { player: JSON.stringify({ ...kept, audio }) } });
  const page = start(t, story(2), player("https://audio.example/1.mp3"));
  assert.equal(page.time(), "0:30");
  assert.ok(!page.sound.paused);
  const refused = start(t, story(2), player("javascript:alert(1)"));
  assert.ok(refused.find("#player").hidden);
});

test("the speed is remembered", (t) => {
  const page = start(t, episode(1));
  page.click('.speeds [value="1.5"]');
  assert.equal(page.audio.playbackRate, 1.5);
  assert.equal(page.window.localStorage.getItem("speed"), "1.5");
  assert.equal(page.find('.speeds [value="1"]').getAttribute("aria-pressed"), "false");
});
