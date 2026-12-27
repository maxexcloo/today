// The pages work without this; it saves votes in place and fades stories as they are opened.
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
  const link = event.button < 2 && event.target.closest(".title");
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
