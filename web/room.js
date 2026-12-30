"use strict";

const status = document.querySelector("#status");
const chat = document.querySelector("#chat");
const leave = document.querySelector("#leave");
const form = document.querySelector("#send");
const text = document.querySelector("#text");
const bot = document.querySelector("#bot");
const timeline = document.querySelector("#messages");
let key = sessionStorage.getItem("room-key");
let lastID;
let messageID;
let stopped = false;

if (location.hash.length > 1) {
  key = location.hash.slice(1);
  sessionStorage.setItem("room-key", key);
  history.replaceState(null, "", location.pathname);
}

async function request(path, options = {}) {
  const response = await fetch(path, {
    ...options,
    headers: { Authorization: "Bearer " + key, "Content-Type": "application/json" },
  });
  if (response.status === 401) {
    sessionStorage.removeItem("room-key");
    key = null;
    chat.hidden = true;
    leave.hidden = true;
    throw new Error("Open a valid invite link to join this room.");
  }
  if (!response.ok) throw new Error((await response.text()).trim());
  return response.json();
}

function render(room) {
  const waiting = Object.entries(room.waiting).map(([name, count]) => `@${name}: ${count} waiting`);
  status.textContent = `Joined as ${room.you}${waiting.length ? " · " + waiting.join(", ") : ""}`;
  const handles = Array.from(bot.options).slice(1).map((option) => option.value);
  if (JSON.stringify(handles) !== JSON.stringify(room.bots)) {
    const selected = bot.value;
    bot.length = 1;
    for (const handle of room.bots) bot.add(new Option("@" + handle, handle));
    bot.value = room.bots.includes(selected) ? selected : "";
  }
  chat.hidden = false;
  leave.hidden = false;
  const messages = room.messages || [];
  const newest = messages.at(-1)?.id;
  if (newest === lastID) return;
  const follow = lastID === undefined || timeline.scrollHeight - timeline.scrollTop - timeline.clientHeight < 70;
  lastID = newest;
  const entries = messages.map((message) => {
    const row = document.createElement("li");
    row.dataset.kind = message.kind;
    const author = document.createElement("strong");
    author.textContent = (message.kind === "human" ? message.author : "@" + message.author) +
      (message.bot ? " → @" + message.bot : "");
    const time = document.createElement("time");
    time.dateTime = message.at;
    time.textContent = new Date(message.at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
    const body = document.createElement("p");
    body.textContent = message.text;
    row.append(author, time, body);
    return row;
  });
  timeline.replaceChildren(...entries);
  if (follow) timeline.scrollTop = timeline.scrollHeight;
}

async function refresh() {
  if (!key || stopped) {
    status.textContent = "Open your invite link to join this room.";
    return;
  }
  try {
    const room = await request("/api/room");
    if (!stopped) render(room);
  } catch (error) {
    status.textContent = error.message || "Connection interrupted. Retrying…";
  }
  if (key && !stopped) setTimeout(refresh, 1500);
}

form.addEventListener("input", () => { messageID = undefined; });
form.addEventListener("submit", async (event) => {
  event.preventDefault();
  const button = form.querySelector("button");
  button.disabled = true;
  text.readOnly = true;
  bot.disabled = true;
  messageID ||= crypto.randomUUID();
  try {
    await request("/api/messages", {
      method: "POST",
      body: JSON.stringify({ id: messageID, text: text.value, bot: bot.value }),
    });
    text.value = "";
    messageID = undefined;
    render(await request("/api/room"));
  } catch (error) {
    status.textContent = error.message || "Could not send. Try again.";
  } finally {
    button.disabled = false;
    text.readOnly = false;
    bot.disabled = false;
    text.focus();
  }
});
leave.addEventListener("click", () => {
  stopped = true;
  sessionStorage.removeItem("room-key");
  key = null;
  timeline.replaceChildren();
  chat.hidden = true;
  leave.hidden = true;
  status.textContent = "You left the room. Open your invite link to join again.";
});
refresh();
