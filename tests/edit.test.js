import assert from "node:assert/strict";
import { test } from "node:test";
import { open, pageOf, story } from "./page.js";

const four = story(1) + story(2, { isRead: true }) + story(3, { isSaved: true }) + story(4);

const select = (t, html = pageOf(four), more = {}) => {
  const page = open(t, html, more);
  page.click("#selecting");
  return {
    ...page,
    chosen: () => [...page.document.querySelectorAll(".pick:checked")].map(({ value }) => value),
    offered: () =>
      [...page.document.querySelectorAll(".deeds button")]
        .filter((button) => !button.hidden)
        .map(({ value }) => value),
    said: () => page.find("#edit output").textContent,
  };
};

test("a press anywhere on a story chooses it, and opens nothing", (t) => {
  const page = select(t);
  assert.equal(page.said(), "Select Items");
  assert.deepEqual(page.offered(), []);
  page.click("[id='1'] .title");
  page.click("[id='3'] .title");
  assert.deepEqual(page.chosen(), ["1", "3"]);
  assert.equal(page.said(), "2 Selected");
  page.click("[id='1'] .title");
  assert.deepEqual(page.chosen(), ["3"]);
  assert.deepEqual(page.asked, []);
});

test("Shift chooses all between two, either way", (t) => {
  const page = select(t);
  page.click("[id='4'] .title");
  page.click("[id='2'] .title", { shiftKey: true });
  assert.deepEqual(page.chosen(), ["2", "3", "4"]);
});

test("only what every chosen story can do is offered", (t) => {
  const page = select(t);
  page.click("[id='3'] .title");
  assert.deepEqual(page.offered(), ["read", "like", "unsave"]);
  page.click("[id='1'] .title");
  assert.deepEqual(page.offered(), ["read", "like"]);
  page.click("[id='1'] .title");
  page.click("[id='3'] .title");
  page.click("[id='2'] .title");
  assert.deepEqual(page.offered(), ["like"]);
});

test("Select All takes as many as the server does", (t) => {
  const many = Array.from({ length: 203 }, (_, n) => story(n + 1)).join("");
  const page = select(t, pageOf(many));
  page.click("#edit .all");
  assert.equal(page.said(), "200 Selected");
  page.click("[id='201'] .title");
  assert.equal(page.said(), "201 Selected, 200 at Most");
  assert.deepEqual(page.offered(), []);
});

test("keys for one story do nothing while selecting", (t) => {
  const page = select(t);
  page.find(".title").focus();
  for (const key of "cdlmqs") page.key(key);
  assert.deepEqual(page.asked, []);
});

test("Escape closes only the sidebar when that is open, and then ends selecting", (t) => {
  const page = select(t);
  page.layout.isPhone = true;
  page.click("[id='1'] .title");
  page.find(".side").open = true;
  page.key("Escape");
  assert.ok(!page.find(".side").open);
  assert.deepEqual(page.chosen(), ["1"]);
  page.key("Escape");
  assert.deepEqual(page.chosen(), []);
  assert.ok(!page.find("#selecting").checked);
});

test("marking several as read leaves out those read before, and can be undone", async (t) => {
  const page = select(t, pageOf(four), {
    answer: ({ pathname }, body) => {
      const done = pathname === "/edit" ? new URLSearchParams(String(body)).getAll("item") : [];
      return { json: { done, left: [], said: `${done.length} Marked as Read` } };
    },
  });
  const read = () => [...page.document.querySelectorAll("article.read")].map(({ id }) => id);
  page.click("#edit .all");
  page.click('.deeds [value="read"]');
  await page.settle();
  const edits = () => page.asked.filter((each) => each.startsWith("POST"));
  assert.deepEqual(edits(), ["POST /edit do=read&item=1&item=3&item=4"]);
  assert.deepEqual(read(), ["1", "2", "3", "4"]);
  assert.equal(page.find("#undo span").textContent, "3 Marked as Read");
  assert.deepEqual(page.chosen(), []);
  page.click("#undo .again");
  await page.settle();
  assert.equal(edits().at(-1), "POST /edit do=unread&item=1&item=3&item=4");
  assert.deepEqual(read(), ["2"]);
});

test("removing several is asked about first, and one that is refused says why", async (t) => {
  const page = select(t, pageOf(story(1, { isSaved: true }) + story(2, { isSaved: true })), {
    answer: () => ({ ok: false, status: 400, text: "Nothing Was Chosen" }),
  });
  const questions = [];
  let isSure = false;
  page.window.confirm = (question) => {
    questions.push(question);
    return isSure;
  };
  page.click("#edit .all");
  page.click('.deeds [value="unsave"]');
  await page.settle();
  assert.deepEqual(questions, ["Remove 2 items from Saved? They go."]);
  assert.deepEqual(page.asked, []);
  isSure = true;
  page.click('.deeds [value="unsave"]');
  await page.settle();
  assert.deepEqual(page.asked, ["POST /edit do=unsave&item=1&item=2"]);
  assert.equal(page.find("#undo span").textContent, "Nothing Was Chosen");
  assert.deepEqual(page.chosen(), ["1", "2"]);
});

test("a change that fails once its page is gone can't be tried again there", async (t) => {
  let answered;
  const page = select(t, pageOf(`${four}<a id="next" href="/reddit">Reddit</a>`), {
    answer: ({ pathname }) =>
      pathname === "/edit"
        ? new Promise((done) => (answered = () => done({ ok: false, status: 500 })))
        : { text: pageOf(story(5)) },
  });
  page.click("#edit .all");
  page.click('.deeds [value="like"]');
  page.click("#edit [type=reset]");
  page.click("#next");
  await page.settle();
  answered();
  await page.settle();
  assert.equal(page.find("#undo span").textContent, "That didn't save.");
  assert.ok(page.find("#undo .again").hidden);
});
