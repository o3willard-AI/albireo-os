// The whole frontend: no framework, no build step, one page. It talks only to
// the client's own JSON API, never to subiquity or provd directly.
"use strict";

const TOKEN = window.ALBIREO_TOKEN;
let selected = { install: null, firstboot: null };
let state = { install: [], firstboot: [], install_error: null, firstboot_reachable: false };
// Step messages that must survive the periodic refresh (see submit).
const pendingMessages = { install: "", firstboot: "" };

async function call(path, body) {
  const options = {
    method: body === undefined ? "GET" : "POST",
    headers: { "X-Albireo-Client": TOKEN },
  };
  if (body !== undefined) {
    options.headers["Content-Type"] = "application/json";
    options.body = JSON.stringify(body);
  }
  const response = await fetch(path, options);
  const payload = await response.json().catch(() => ({ error: response.statusText }));
  if (!response.ok) {
    throw new Error(payload.error || response.statusText);
  }
  return payload;
}

function el(tag, attrs, children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(attrs || {})) {
    if (key === "text") node.textContent = value;
    else if (key === "onclick") node.onclick = value;
    else node.setAttribute(key, value);
  }
  for (const child of children || []) node.appendChild(child);
  return node;
}

function renderSteps(kind, steps) {
  const list = document.getElementById(kind + "-steps");
  list.replaceChildren();
  steps.forEach((step) => {
    const classes = ["step"];
    if (step.done) classes.push("done");
    if (step.backend === "later") classes.push("later");
    if (!step.available) classes.push("unavailable");
    if (selected[kind] === step.id) classes.push("selected");
    const item = el("li", { class: classes.join(" "), "data-step": step.id });
    const button = el("button", {
      type: "button",
      onclick: () => { selected[kind] = step.id; renderForm(kind, step); renderSteps(kind, steps); },
    });
    button.appendChild(el("strong", { text: step.title }));
    let suffix = step.done ? "done" : step.backend === "later" ? "later" : step.available ? "" : "backend not present";
    if (suffix) button.appendChild(el("span", { class: "badge", text: suffix }));
    button.appendChild(el("span", { class: "help", text: step.help }));
    item.appendChild(button);
    list.appendChild(item);
  });
}

function field(name, label, value, type) {
  const wrapper = el("label", { class: "field" });
  wrapper.appendChild(el("span", { text: label }));
  const input = el("input", { name: name, type: type || "text", value: value || "" });
  wrapper.appendChild(input);
  return wrapper;
}

function checkbox(name, label, checked) {
  const wrapper = el("label", { class: "field checkbox" });
  const input = el("input", { name: name, type: "checkbox" });
  input.checked = !!checked;
  wrapper.appendChild(input);
  wrapper.appendChild(el("span", { text: label }));
  return wrapper;
}

function renderForm(kind, step) {
  const form = document.getElementById(kind + "-form");
  form.replaceChildren();
  if (!step) return;

  const heading = el("h3", { text: step.title });
  const help = el("p", { class: "help", text: step.help });
  const status = el("p", { class: "status", text: pendingMessages[kind] || "" });
  const formEl = el("form", {});
  const current = step.current || {};

  if (step.backend === "later") {
    form.append(heading, help, el("p", { class: "error", text: "Not built yet: this step belongs to a later slice." }));
    return;
  }
  if (!step.available) {
    form.append(heading, help, el("p", { class: "error", text: "Its backend is not present on this machine." }));
    return;
  }

  const add = (node) => formEl.appendChild(node);
  if (kind === "install" && step.id === "locale") add(field("locale", "Locale", current.locale || "en_US.UTF-8"));
  if (kind === "install" && step.id === "keyboard") {
    add(field("layout", "Layout", current.layout || "us"));
    add(field("variant", "Variant", current.variant || ""));
  }
  if (kind === "install" && step.id === "network") {
    const devices = (step.devices || []).map((device) => device.name + (device.connected ? " (connected)" : "")).join(", ");
    form.append(heading, help, el("p", { class: "help", text: "Devices: " + (devices || "none reported") }));
    add(el("p", { class: "help", text: "Confirming this step accepts the addresses above." }));
  }
  if (kind === "install" && step.id === "proxy") {
    add(field("proxy", "Proxy URL (empty for none)", current.proxy || ""));
    add(el("p", { class: "help", text: "The installer's mirror step waits for this answer, so it is not skippable." }));
  }
  if (kind === "install" && step.id === "storage") {
    const choices = el("label", { class: "field" });
    choices.appendChild(el("span", { text: "Disk to erase and install onto" }));
    const select = el("select", { name: "disk_id" });
    select.appendChild(el("option", { value: "", text: "choose a disk" }));
    for (const disk of step.disks || []) {
      const label = disk.id + " - " + disk.label + " (" + Math.round(disk.size / 1e9) + " GB)";
      select.appendChild(el("option", { value: disk.id, text: label }));
    }
    choices.appendChild(select);
    add(choices);
    add(el("p", { class: "error", text: "Everything on the chosen disk is erased." }));
  }
  if (kind === "install" && step.id === "identity") {
    add(field("realname", "Full name"));
    add(field("username", "Username"));
    add(field("hostname", "Hostname"));
    add(field("password", "Password", "", "password"));
  }
  if (kind === "install" && step.id === "ssh") {
    add(checkbox("install_server", "Install the OpenSSH server", true));
    add(checkbox("allow_pw", "Allow password authentication", true));
    add(field("authorized_key", "SSH public key (optional)"));
  }
  if (kind === "install" && step.id === "source") add(field("source_id", "Source", current.source_id || "ubuntu-server"));
  if (kind === "install" && step.id === "confirm") {
    add(el("p", { class: "help", text: "This starts the install. Afterwards the machine reboots into the installed system." }));
  }
  if (kind === "install" && step.id === "done") {
    formEl.appendChild(el("button", { type: "button", text: "Reboot into the installed system", onclick: () => submit(kind, step.id, { action: "reboot" }) }));
  }
  if (kind === "firstboot" && step.id === "account") {
    add(field("realname", "Full name"));
    add(field("username", "Username"));
    add(field("hostname", "Hostname", current.hostname || "albireo"));
    add(field("password", "Password", "", "password"));
    if (step.verdict) add(el("p", { class: "help", text: "provd says: " + step.verdict }));
  }
  if (kind === "firstboot" && step.id === "locale") add(field("locale", "Locale", current.locale || "en_US.UTF-8"));
  if (kind === "firstboot" && step.id === "timezone") add(field("timezone", "Time zone", current.timezone || "UTC"));

  if (formEl.childElementCount > 0) {
    const submitButton = el("button", { type: "submit", text: step.id === "confirm" ? "Confirm and install" : "Apply" });
    formEl.appendChild(submitButton);
    formEl.addEventListener("submit", (event) => {
      event.preventDefault();
      const fields = {};
      for (const input of formEl.querySelectorAll("input, select")) {
        if (input.type === "checkbox") {
          fields[input.name] = input.checked;
          continue;
        }
        if (input.value !== "") fields[input.name] = input.value;
      }
      submit(kind, step.id, fields);
    });
  }
  form.append(heading, help, status, formEl);
}

async function submit(kind, stepID, fields) {
  const form = document.getElementById(kind + "-form");
  const status = form.querySelector(".status");
  pendingMessages[kind] = "";
  if (status) status.textContent = "working...";
  try {
    const payload = await call("/api/" + kind + "/" + stepID, fields);
    apply(payload);
  } catch (failure) {
    // Kept outside the DOM: the periodic refresh re-renders the form, and an
    // error that vanishes after three seconds is worse than no error at all -
    // a failed storage step looked like a hung one for exactly that reason.
    pendingMessages[kind] = failure.message;
    if (status) status.textContent = failure.message;
  }
  refresh();
}

function apply(payload) {
  if (payload.install) state.install = payload.install;
  if (payload.firstboot) state.firstboot = payload.firstboot;
  if (payload.firstboot_reachable !== undefined) state.firstboot_reachable = payload.firstboot_reachable;
  if (payload.installer_state) state.installer_state = payload.installer_state;
  if (payload.error) state.install_error = payload.error;
  paint();
}

function paint() {
  renderSteps("install", state.install || []);
  renderSteps("firstboot", state.firstboot || []);
  const selectedInstall = (state.install || []).find((step) => step.id === selected.install);
  if (selectedInstall) renderForm("install", selectedInstall);
  const selectedFirstBoot = (state.firstboot || []).find((step) => step.id === selected.firstboot);
  if (selectedFirstBoot) renderForm("firstboot", selectedFirstBoot);
  const health = document.getElementById("health");
  const parts = [];
  if (state.installer_state) parts.push("installer state: " + state.installer_state);
  if (state.install_error) parts.push("subiquity: " + state.install_error);
  if (state.firstboot_reachable === false) parts.push("provd: not running on this machine");
  health.textContent = parts.join(" | ") || "ready";
  const log = document.getElementById("log");
  log.replaceChildren();
  for (const entry of state.log || []) {
    log.appendChild(el("li", { text: entry.time.slice(11, 19) + " " + entry.action + " " + entry.reason }));
  }
}

async function refresh() {
  try {
    apply(await call("/api/state"));
    const logPayload = await call("/api/log");
    state.log = logPayload.entries;
    paint();
  } catch (failure) {
    document.getElementById("health").textContent = failure.message;
  }
}

refresh();
setInterval(refresh, 3000);
