// The pages work without this; it saves votes in place, fades stories as they are opened, fetches
// summaries and scrolls the filters.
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
  const article = link && link.closest("article");
  if (!article || article.classList.contains("read")) return;
  article.classList.add("read");
  fetch(`/item/${article.id}/read`, {
    body: new URLSearchParams({ value: "1" }),
    keepalive: true,
    method: "POST",
  });
}

document.addEventListener("click", opened);
document.addEventListener("auxclick", opened);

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
