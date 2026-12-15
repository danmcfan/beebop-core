"use strict";
const el = id => document.getElementById(id);
const messages = el("messages");
const input = el("text");
const prompts = {
  leave: "When should I leave?", sandworm: "What if I ride a sandworm?", foot: "What if I walk?",
  ornithopter: "What if I fly?", save: "Remind me then", notes: "Show reminders",
  profile: "What do you know about me?", next: "What’s next?", weather: "Forecast",
  pack: "What’s in my pack?", prep: "Remember I need 20 minutes for my stillsuit", mentat: "Who are you?"
};

function node(tag, text, cls) {
  const n = document.createElement(tag);
  if (text !== undefined) n.textContent = text;
  if (cls) n.className = cls;
  return n;
}

function icon(name) {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns,"svg");
  svg.setAttribute("aria-hidden","true");
  svg.setAttribute("class", name === "seal" ? "seal" : "icon");
  const use = document.createElementNS(ns,"use");
  use.setAttribute("href","#" + name);
  svg.append(use);
  return svg;
}

function choose(keys, prep) {
  const labels = {
    sandworm: "Ride a sandworm", foot: "Go on foot", ornithopter: "Fly instead",
    prep: prep === 20 ? "Allow 10 min for my stillsuit" : "Allow 20 min for my stillsuit"
  };
  const focused = el("suggestions").contains(document.activeElement);
  el("suggestions").replaceChildren(...keys.map(key => {
    const question = key === "prep" && prep === 20 ? prompts.prep.replace("20","10") : prompts[key];
    const button = node("button", labels[key] || question);
    button.dataset.prompt = key;
    button.onclick = () => ask(question);
    return button;
  }));
  if (focused) el("suggestions").firstElementChild.focus({preventScroll:true});
}

function showResponse(q, reply) {
  const request = node("div", q, "request");
  request.prepend(node("span","Paul: ","sr-only"));
  const response = node("div", undefined, "response");
  const text = node("p");
  text.append(node("span","BeeBop: ","sr-only"));
  reply.split(/(\d{1,2}:\d\d [AP]M)/g).forEach((part,i) =>
    text.append(i%2 ? node("strong",part) : document.createTextNode(part)));
  response.append(icon("seal"), text);
  messages.append(request, response);
  while (messages.childElementCount > 20) {
    messages.firstElementChild.remove();
    messages.firstElementChild.remove();
  }
}

function time(minutes) {
  const hour = Math.floor(minutes / 60);
  return (hour % 12 || 12) + ":" + String(minutes % 60).padStart(2,"0") + (hour < 12 ? " AM" : " PM");
}

function showPlan(plan, profile) {
  el("departure").hidden = !plan;
  el("plan").hidden = !!plan;
  if (!plan) return;
  const [digits,meridian] = time(plan.leave).split(" ");
  el("hand").setAttribute("transform","rotate(" + plan.leave / 2 + ")");
  el("depart").textContent = digits;
  el("meridian").textContent = meridian;
  el("route").textContent = {ornithopter:"Ornithopter",sandworm:"Sandworm",foot:"On foot"}[plan.by];
  el("duration").textContent = plan.travel + " min";
  el("check").textContent = profile.prepMinutes + " min";
  el("total").textContent = (plan.travel + profile.prepMinutes) + " min";
}

function describe(call) {
  if (call.name === "forecast") return call.result + " Fetched before the first model round.";
  const value = JSON.parse(call.result);
  if (value.error) return value.error;
  switch (call.name) {
    case "remember_prep": return "Stillsuit check · " + value.minutes + " min";
    case "check_pack": return value.join(" · ");
    case "next_event":
      el("event").textContent = value.title;
      el("place").textContent = value.place;
      el("when").textContent = time(value.startMinutes);
      return value.title + " at " + value.place + ", " + time(value.startMinutes);
    case "travel_time":
      return value.to + " · " + value.minutes + " min " + (value.by === "foot" ? "on foot" : "by " + value.by);
    case "add_reminder": return value.at + " · " + value.text;
    case "list_reminders": return value.length + (value.length === 1 ? " saved reminder" : " saved reminders");
  }
}

function inspect(turn) {
  const p = turn.profile;
  el("name").textContent = p.name;
  el("prefs").replaceChildren(node("b",p.alias), " prefers an " + p.transport + " and allows " +
    p.prepMinutes + " minutes for a stillsuit check.");
  showPlan(turn.plan,p);
  el("rounds").textContent = turn.rounds + (turn.rounds === 1 ? " model round" : " model rounds");
  const calls = el("calls");
  calls.replaceChildren();
  for (const call of turn.calls) {
    const raw = node("details");
    const summary = node("summary");
    summary.append(icon("cube"),node("code",call.name),icon("angle"));
    const output = node("pre","Input   " + call.args + "\nOutput  " + call.result);
    raw.append(summary,node("p",describe(call)),output);
    calls.append(raw);
  }
  if (!turn.calls.length) calls.append(node("p","Answered without a tool call."));
  el("notes").replaceChildren(...turn.reminders.map(reminder => {
    const line = node("p");
    line.append(node("b", reminder.at), " · " + reminder.text);
    return line;
  }));
  if (!turn.reminders.length) el("notes").append(node("p","No reminders set"));
  const last = turn.calls.at(-1);
  switch (last?.name) {
    case "next_event": choose(["leave","profile","pack","weather"]); break;
    case "remember_prep": choose(["leave","sandworm","profile","prep"],p.prepMinutes); break;
    case "travel_time":
      choose([...["sandworm","ornithopter","foot"].filter(mode => mode !== turn.plan.by),
        "save","pack","prep"],p.prepMinutes);
      break;
    case "add_reminder": choose(["notes","next","pack","profile","prep"],p.prepMinutes); break;
    default: choose(["leave","next","profile","notes","weather","mentat","pack"]);
  }
}

function ask(q) {
  if (!q.trim()) return;
  const turn = JSON.parse(askBeeBop(q.trim()));
  if (turn.error) { el("error").textContent = turn.error; return; }
  showResponse(q.trim(), turn.reply);
  inspect(turn);
  messages.scrollTop = messages.scrollHeight;
}

function reset() {
  resetBeeBop();
  messages.replaceChildren();
  input.value = "";
  el("error").textContent = "";
  ask(prompts.next);
  ask(prompts.leave);
}

input.form.onsubmit = event => {
  event.preventDefault();
  ask(input.value);
  input.value = "";
  input.focus();
};
el("explain").onclick = () => el("guide").showModal();
el("reset").onclick = reset;
el("plan").onclick = () => ask(prompts.leave);
el("available").onclick = () => {
  ask("What tools can you use?");
  if (matchMedia("(max-width: 800px)").matches) messages.scrollIntoView({block:"center"});
};

async function start() {
  const zipped = Uint8Array.from(atob("__DEMO_WASM__"), c => c.charCodeAt(0));
  const stream = new Blob([zipped]).stream().pipeThrough(new DecompressionStream("gzip"));
  const go = new Go();
  const {instance} = await WebAssembly.instantiate(await new Response(stream).arrayBuffer(), go.importObject);
  go.run(instance);
  reset();
  for (const id of ["reset","send","text","available"]) el(id).disabled = false;
}
start().catch(err => {
  el("error").textContent = "Could not start the demo. Use a recent browser with WebAssembly enabled.";
  messages.replaceChildren();
  console.error(err);
});
