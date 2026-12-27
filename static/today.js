const message = document.querySelector("#message");
let hiding;

function say(text) {
  message.textContent = text;
  message.hidden = false;
  clearTimeout(hiding);
  hiding = setTimeout(() => (message.hidden = true), 5000);
}

async function save(article, field, value) {
  const response = await fetch(`/items/${article.dataset.id}/${field}`, {
    body: new URLSearchParams({ value }),
    keepalive: true,
    method: "POST",
  });
  if (!response.ok) throw new Error(response.statusText);
}

function markRead(article) {
  if (article.classList.contains("read")) return;
  article.classList.add("read");
  save(article, "read", "1").catch(() => article.classList.remove("read"));
}

async function choose(button, article) {
  const { field, value } = button.dataset;
  const pressed = button.getAttribute("aria-pressed") === "true";
  try {
    await save(article, field, pressed ? { rating: "0", watch: "" }[field] : value);
  } catch {
    say("That didn't save. Try again.");
    return;
  }
  for (const other of article.querySelectorAll(`[data-field="${field}"]`)) {
    other.setAttribute("aria-pressed", other === button && !pressed);
  }
}

async function toggleComments(button, article) {
  const shown = article.querySelector(".thread");
  if (shown) {
    shown.remove();
    button.setAttribute("aria-expanded", "false");
    return;
  }
  const thread = document.createElement("div");
  thread.className = "thread";
  thread.textContent = "Loading comments…";
  article.append(thread);
  button.setAttribute("aria-expanded", "true");
  markRead(article);
  try {
    const response = await fetch(`/items/${article.dataset.id}/comments`);
    const content = await response.text();
    if (response.ok) thread.innerHTML = content;
    else thread.textContent = content;
  } catch {
    thread.textContent = "The comments didn't load. Close and open them to try again.";
  }
}

function clicked(event) {
  const article = event.target.closest("article");
  if (!article) return;
  const button = event.target.closest("button");
  if (event.type === "click" && button) {
    if (button.dataset.field) choose(button, article);
    else toggleComments(button, article);
  } else if (event.button < 2 && event.target.closest(".story a")) {
    markRead(article);
  }
}

document.addEventListener("click", clicked);
document.addEventListener("auxclick", clicked);
