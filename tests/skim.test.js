import assert from "node:assert/strict";
import { test } from "node:test";
import { open, pageOf, story } from "./page.js";

const three = pageOf(story(1) + story(2) + story(3));
const focused = ({ document }) => document.activeElement.closest("article")?.id;

test("J and K go through the stories and stop at the ends", (t) => {
  const page = open(t, three);
  const visited = [];
  for (const key of ["j", "j", "j", "j", "k", "k", "k"]) {
    page.key(key);
    visited.push(focused(page));
  }
  assert.deepEqual(visited, ["1", "2", "3", "3", "2", "1", "1"]);
});

test("J starts from what is in sight once the last story isn't", (t) => {
  const page = open(t, pageOf([1, 2, 3, 4, 5, 6, 7, 8, 9].map((id) => story(id)).join("")));
  page.key("j");
  assert.equal(focused(page), "1");
  page.layout.scrolled = 310;
  page.key("j");
  assert.equal(focused(page), "4");
});

test("J and K go through a story's threads", (t) => {
  const page = open(
    t,
    pageOf(`<article id="1" class="story"><h1><a href="https://news.example/1">Story</a></h1></article>
      <section class="thread"><details class="comment" id="a"><summary>A</summary></details>
      <details class="comment" id="b"><summary>B</summary></details></section>`),
  );
  const tops = { 1: 60, a: 200, b: 400 };
  page.window.Element.prototype.getBoundingClientRect = function () {
    return { top: tops[this.id] };
  };
  const visited = [];
  for (const key of ["j", "j", "j", "k", "k"]) {
    page.key(key);
    visited.push(page.document.activeElement.parentElement.id || "story");
  }
  assert.deepEqual(visited, ["a", "b", "b", "a", "story"]);
});

test("keys do nothing while typing, with a modifier or in a menu", (t) => {
  const page = open(t, three);
  for (const more of [{ altKey: true }, { ctrlKey: true }, { metaKey: true }, { shiftKey: true }])
    page.key("j", more);
  page.find("#views").showPopover();
  page.key("j");
  page.find("#views").hidePopover();
  assert.equal(focused(page), undefined);
  page.find(".pick").focus();
  page.key("m");
  assert.deepEqual(page.asked, []);
});

test("M marks the story as read, and U takes that back", async (t) => {
  const page = open(t, three);
  page.key("j");
  page.key("m");
  await page.settle();
  assert.ok(page.find("[id='1']").matches(".read[data-skipped]"));
  assert.equal(page.find("#undo span").textContent, "1 Story Marked as Read");
  page.key("m"); // It is read already.
  page.key("u");
  await page.settle();
  assert.ok(!page.find("[id='1']").matches(".read, [data-skipped]"));
  assert.ok(page.find("#undo").hidden);
  assert.deepEqual(page.asked, ["POST /item/1/skip", "POST /item/1/unskip"]);
});

test("a story that didn't save stays unread, with a way to try again", async (t) => {
  let isDown = true;
  const page = open(t, three, { answer: () => ({ ok: !isDown }) });
  page.key("j");
  page.key("m");
  await page.settle();
  assert.ok(!page.find("[id='1']").matches(".read"));
  assert.equal(page.find("#undo .again").textContent, "Retry");
  page.key("u"); // There is nothing to undo.
  isDown = false;
  page.click("#undo .again");
  await page.settle();
  assert.ok(page.find("[id='1']").matches(".read"));
  assert.deepEqual(page.asked, ["POST /item/1/skip", "POST /item/1/skip"]);
});

test("undoing leaves a story read that was opened since", async (t) => {
  const page = open(t, three);
  page.key("j");
  page.key("m");
  await page.settle();
  page.click("[id='1'] .title");
  page.key("u");
  await page.settle();
  assert.ok(page.find("[id='1']").matches(".read"));
  assert.ok(page.asked.includes("POST /item/1/read"));
});

test("a second press before the answer leaves the button as the server has it", async (t) => {
  const page = open(t, three, { answer: () => new Promise((done) => setTimeout(done, 5)) });
  page.key("j");
  page.key("l");
  page.key("l");
  await page.settle();
  assert.deepEqual(page.asked, ["POST /item/1/rating value=1", "POST /item/1/rating value=1"]);
  assert.equal(page.find('.votes [data-on="1"]').getAttribute("aria-pressed"), "true");
  // Liking saves too.
  assert.equal(page.find('[title="Save"]').getAttribute("aria-pressed"), "true");
  page.key("l");
  await page.settle();
  assert.equal(page.asked.at(-1), "POST /item/1/rating value=0");
  assert.equal(page.find('.votes [data-on="1"]').getAttribute("aria-pressed"), "false");
});

test("More starts after the stories that are still unread, and adds only new ones", async (t) => {
  const page = open(t, pageOf(story(1) + story(2), "/hn?unread=1&from=2"), {
    answer: ({ pathname }) =>
      pathname === "/hn" ? { text: pageOf(story(2) + story(3) + story(4)) } : {},
    at: "/hn?unread=1",
  });
  page.key("j");
  page.key("m");
  await page.settle();
  assert.equal(page.find(".more").getAttribute("href"), "https://today.example/hn?unread=1&from=1");
  page.click(".more");
  await page.settle();
  assert.equal(page.asked.at(-1), "GET /hn?unread=1&from=1");
  const ids = [...page.document.querySelectorAll("article")].map(({ id }) => id);
  assert.deepEqual(ids, ["1", "2", "3", "4"]);
  assert.equal(page.find(".more"), null);
  assert.equal(page.find(".news").textContent, "");
});

test("More that gets another page, such as a sign-in, can be tried again", async (t) => {
  const page = open(t, pageOf(story(1), "/hn?from=1"), {
    answer: () => ({ text: "<main>Sign In</main>" }),
  });
  page.click(".more");
  await page.settle();
  assert.equal(page.find(".more").textContent, "Stories Didn't Load. Try Again");
  assert.equal(page.document.querySelectorAll("article").length, 1);
});
