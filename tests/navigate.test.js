import assert from "node:assert/strict";
import { test } from "node:test";
import { open, pageOf, story } from "./page.js";

test("a link shows its page in place of this one, and Back puts this one back", async (t) => {
  const page = open(t, pageOf(`${story(1)}<a id="next" href="/reddit">Reddit</a>`), {
    answer: () => ({ text: pageOf(story(2)) }),
  });
  const before = page.find("main");
  page.click("#next");
  await page.settle();
  assert.equal(page.window.location.pathname, "/reddit");
  assert.deepEqual(page.asked, ["GET /reddit"]);
  assert.ok(page.find("[id='2']") && !page.find("[id='1']"));
  page.key("j");
  assert.equal(page.document.activeElement.closest("article").id, "2");
  page.window.history.back();
  await page.settle();
  assert.equal(page.window.location.pathname, "/hn");
  assert.equal(page.find("main"), before);
  assert.deepEqual(page.asked, ["GET /reddit"]);
});

test("the player's own requests, other sites and new tabs are left to the browser", (t) => {
  const page = open(
    t,
    pageOf(`<a href="/static/icon.svg"></a><a href="https://elsewhere.example/"></a>
      <a href="/reddit" target="_blank"></a><a href="/hn#part"></a><a href="/reddit" data-ctrl></a>`),
  );
  for (const link of page.document.querySelectorAll("main > a"))
    page.click(link, { ctrlKey: "ctrl" in link.dataset });
  assert.deepEqual(page.asked, []);
});

test("a press sent twice before the answer adds only one", async (t) => {
  const page = open(
    t,
    pageOf(
      `<form method="post" action="/lists"><input name="title" value="New" /><button>Add</button></form>`,
    ),
    { answer: () => ({ ok: false, status: 500, text: "" }) },
  );
  page.click('[action="/lists"] button');
  page.click('[action="/lists"] button');
  await page.settle();
  assert.deepEqual(page.asked, ["POST /lists title=New"]);
});
