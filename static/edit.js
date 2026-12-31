// Selecting several items to change at once. Without this the boxes and the bar are an ordinary form, whose answer is
// another page.
const most = 200; // As the server takes.
let anchored; // The box pressed last, which Shift goes on from.
let changing = false; // Whether an answer is still to come.

// What a card has when it can do what each button does.
const needs = {
  "edit-files": ".filing",
  "edit-moves": "form.move",
  "edit-picks": ".playlists",
  like: ".votes",
  remove: ".pick[data-here]",
  unqueue: '[data-on="later"][aria-pressed="true"]',
  unsave: '[action$="/save"] [aria-pressed="true"]:not(:disabled)',
};

const isSelecting = () => !!document.querySelector("#selecting:checked");
const boxes = () => [...document.querySelectorAll("main .pick")];

// selected are the stories chosen, each once, by the names the server knows them by.
const selected = () =>
  new Map(
    boxes()
      .filter((box) => box.checked)
      .map((box) => [box.value, box.closest("article")]),
  );

// setPicks chooses or leaves out items, wherever the page has them.
function setPicks(names, isOn) {
  for (const box of boxes()) if (names.has(box.value)) box.checked = isOn;
  offer();
}

// offer shows how many are chosen, and only what every one of them can do. Those read already stay so, so one that
// isn't is enough for that.
function offer() {
  const bar = document.querySelector("#edit");
  if (!bar) return;
  const stories = [...selected().values()];
  const { length } = stories;
  const isOver = length > most;
  bar.querySelector("output").textContent = isOver
    ? `${length} Selected, ${most} at Most`
    : length
      ? `${length} Selected`
      : "Select Items";
  for (const button of bar.querySelectorAll(".deeds button")) {
    const need = needs[button.name] ?? needs[button.value || button.getAttribute("popovertarget")];
    const isOffered = need
      ? stories.every((story) => story.querySelector(need))
      : !stories.every(isRead);
    button.hidden = !length || isOver || !isOffered;
  }
}

const isRead = (story) => story.matches(".read");

// A press anywhere on a card selects it, before anything on it hears of the press.
document.addEventListener(
  "click",
  (event) => {
    const story = isSelecting() && event.target.closest("main article");
    if (!story) return;
    event.stopPropagation();
    const box = story.querySelector(".pick");
    if (event.target !== box) {
      event.preventDefault();
      if (!box) return;
      box.checked = !box.checked;
    }
    const all = boxes();
    const [from, to] = [all.indexOf(anchored), all.indexOf(box)].sort((x, y) => x - y);
    const run = event.shiftKey && from >= 0 ? all.slice(from, to + 1) : [box];
    anchored = box;
    setPicks(new Set(run.map((each) => each.value)), box.checked);
  },
  true,
);

document.addEventListener("click", ({ target }) => {
  if (!target.closest("#edit .all")) return;
  const names = new Set(boxes().map((box) => box.value));
  setPicks(new Set([...names].slice(0, most)), true);
});

document.addEventListener("change", ({ target }) => {
  if (target.id !== "selecting") return;
  if (target.checked) offer();
  else target.form.reset();
});

// Done is the form's own reset, which leaves nothing chosen and turns Select off.
document.addEventListener("reset", ({ target }) => {
  if (target.id !== "edit") return;
  anchored = null;
  if (target.contains(document.activeElement))
    document.querySelector("#selecting").focus({ preventScroll: true });
});

document.addEventListener("keydown", (event) => {
  if (event.key !== "Escape" || event.defaultPrevented || !isSelecting()) return;
  if (document.querySelector(":popover-open")) return;
  document.querySelector("#edit").reset();
});

// change asks the server for one thing for several items, and gives how each went, or nothing when it didn't work.
// Again gives what tries it again by then, if its page is still here.
async function change(sent, again) {
  const response = await fetch("/edit", {
    body: sent,
    headers: { Accept: "application/json" },
    method: "POST",
  }).catch(() => null);
  try {
    if (response.ok) return await response.json();
  } catch {
    // It says so below.
  }
  if (response?.status === 400) fail(await response.text());
  else fail(unsaved, again());
}

document.addEventListener("submit", async (event) => {
  const { submitter, target: form } = event;
  if (form.id !== "edit") return;
  event.preventDefault();
  if (changing || !submitter.value) return;
  const chosen = selected();
  const { from, note } = submitter.dataset;
  const asks = from && chosen.size > 1;
  if (asks && !confirm(`Remove ${chosen.size} items from ${from}? ${note}`)) return;
  const sent = new URLSearchParams(new FormData(form, submitter));
  const isSkipping = submitter.name === "do" && submitter.value === "read";
  if (isSkipping) {
    // Undo must leave those read before as they were.
    for (const [name, story] of chosen) if (isRead(story)) sent.delete("item", name);
    for (const name of sent.getAll("item"))
      for (const each of copies(chosen.get(name))) each.dataset.skipped = true;
  }
  submitter.closest("[popover]")?.hidePopover();
  const { signal } = stay;
  changing = true;
  const answer = await change(sent, () => resend(submitter));
  changing = false;
  if (!answer) return;
  kept.clear(); // They may have what was changed, or count it.
  if (isSkipping) showRead(answer, chosen, signal);
  else if (!signal.aborted) showChanged(answer, chosen);
});

// showRead fades stories where they are, as skipping one does.
function showRead({ done, left, said }, chosen, signal) {
  for (const name of done) for (const each of copies(chosen.get(name))) each.classList.add("read");
  for (const name of left)
    for (const each of chosen.has(name) ? copies(chosen.get(name)) : [])
      delete each.dataset.skipped;
  if (signal.aborted) return;
  setPicks(new Set([...chosen.keys()].filter((name) => !left.includes(name))), false);
  recount(signal);
  tell(said, async function unread() {
    const back = undoing;
    const items = done.map((name) => ["item", name]);
    const answer = await change(new URLSearchParams([["do", "unread"], ...items]), () => unread);
    if (!answer) return;
    for (const name of answer.done) showUnread(chosen.get(name));
    kept.clear();
    if (signal.aborted) return;
    recount(signal);
    offer();
    if (undoing === back) hush();
  });
}

// recount brings the sidebar's counts up to date, leaving the stories alone.
async function recount(signal) {
  const text = await fetch(location, { signal })
    .then((response) => (response.ok ? response.text() : ""))
    .catch(() => "");
  const page = new DOMParser().parseFromString(text, "text/html");
  const side = page.querySelector(".side");
  if (signal.aborted || !side) return;
  const { open } = document.querySelector(".side");
  swapSide({ side }, true);
  document.querySelector(".side").open = open;
}

// showChanged asks for this page again, as some may have left it. Those that didn't change stay chosen.
async function showChanged({ left, said }, chosen) {
  const failed = [...chosen].filter(([name]) => left.includes(name)).map(([, story]) => story);
  const story = failed.find(pageOf) ?? topStory();
  const address = story && pageOf(story) ? holding(story).href : location.href;
  const found = await ask(address);
  if (found === null) leave(address);
  if (!found) return;
  const back = anchor(story);
  shown = found.url;
  enter(found.url);
  swapPage(found.page);
  const selecting = document.querySelector("#selecting");
  if (selecting) {
    selecting.checked = true;
    setPicks(new Set(left), true);
    document.querySelector("#edit .all").focus({ focusVisible: false, preventScroll: true });
  }
  back();
  tell(said);
}

function beginSelecting() {
  offer();
  // A page gone back to has nothing chosen.
  const bar = document.querySelector("#edit");
  if (bar) stay.signal.addEventListener("abort", () => bar.reset());
}

beginSelecting();
document.addEventListener("today:swap", beginSelecting);
