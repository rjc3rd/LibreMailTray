"use strict";

const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => [...root.querySelectorAll(sel)];

let state = null;
let editingId = null; // account being edited; "" for a new one
let openFolders = null; // account whose folder list is open

async function api(path, body) {
  const opts = body === undefined ? {} : {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  };
  let res;
  try {
    res = await fetch(path, opts);
  } catch (e) {
    throw new Error("Libre Mail Tray is not answering. It may have been closed; start it again from the menu.");
  }
  let data = null;
  try { data = await res.json(); } catch (e) { /* not JSON */ }
  if (res.status === 403) {
    throw new Error("This page has expired because Libre Mail Tray was restarted. Open Settings again from the tray menu.");
  }
  if (!res.ok) throw new Error((data && data.error) || "Something went wrong. Reload the page and try again.");
  return data;
}

function el(tag, attrs = {}, ...children) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k === "class") e.className = v;
    else if (k.startsWith("on")) e.addEventListener(k.slice(2), v);
    else if (v !== false && v != null) e.setAttribute(k, v === true ? "" : v);
  }
  for (const c of children.flat()) {
    if (c == null || c === false) continue;
    e.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return e;
}

function plural(n, one, many) { return n === 1 ? `1 ${one}` : `${n} ${many}`; }

function statusParts(a) {
  const noun = state.mode === "unread" ? "unread" : "new";
  if (!a.enabled) return ["off", "Not watched. Edit the account and tick “Watch this account” to watch it again."];
  if (a.problem) {
    let text = a.problem.plain;
    const u = state.update;
    if (state.prefs && !state.prefs.autoUpdate && u && u.possible) {
      text += u.available
        ? ` Version ${u.latest} of Libre Mail Tray is available and may fix this; see Updates below.`
        : " Automatic updates are turned off. A newer version may fix this, so click Check for updates below.";
    }
    return [a.problem.stopped ? "problem stopped" : "problem", text];
  }
  if (a.status === "ok") {
    const missing = (a.folderStatus || []).filter(f => f.problem);
    if (missing.length) return ["problem", missing[0].problem];
    return ["ok", a.count ? `Connected. ${plural(a.count, noun + " message", noun + " messages")}.` : `Connected. No ${noun} mail.`];
  }
  return ["connecting", "Connecting…"];
}

function folderLine(a) {
  const fs = a.folderStatus || [];
  if (!a.enabled || fs.length < 2) return null;
  return fs.map(f => `${displayFolder(f.name)}: ${f.problem ? "not found" : f.count}`).join(" · ");
}

function displayFolder(name) { return name.toUpperCase() === "INBOX" ? "Inbox" : name; }

function renderStatus(card, a) {
  const [cls, text] = statusParts(a);
  const st = $(".status", card);
  st.className = "status " + cls;
  st.textContent = text;
  const fl = $(".folders-line", card);
  const line = folderLine(a);
  fl.textContent = line || "";
  fl.hidden = !line;
  const det = $("details", card);
  const detail = a.problem && a.problem.detail;
  det.hidden = !detail;
  if (detail) $("code", det).textContent = detail;
}

function renderAccounts() {
  const list = $("#account-list");
  list.replaceChildren();
  for (const a of state.accounts) {
    const card = el("div", { class: "card", "data-id": a.id },
      el("div", { class: "acct-head" },
        el("div", {},
          el("div", { class: "acct-name" }, a.name || a.username),
          el("div", { class: "acct-addr" }, `${a.username} on ${a.host}, port ${a.port}`)),
        el("div", { class: "acct-buttons" },
          el("button", { type: "button", onclick: () => toggleFolders(a.id) }, "Choose folders"),
          el("button", { type: "button", onclick: () => openForm(a.id) }, "Edit"),
          el("button", { type: "button", class: "quiet", onclick: () => removeAccount(a) }, "Remove"))),
      el("p", { class: "status", role: "status" }),
      el("p", { class: "folders-line" }),
      el("details", {}, el("summary", {}, "The server's own words"), el("code")),
      el("div", { class: "folder-box", hidden: true }));
    renderStatus(card, a);
    list.append(card);
    if (a.enabled && !a.hasPassword && !a.problem) {
      $(".status", card).className = "status problem";
      $(".status", card).textContent = "No password is saved for this account. Edit the account and enter the password.";
    }
  }
  $("#no-accounts").hidden = state.accounts.length > 0 || editingId === "";
  if (openFolders) {
    const id = openFolders;
    openFolders = null;
    if (state.accounts.some(a => a.id === id)) toggleFolders(id);
  }
}

function renderUndo() {
  const box = $("#undo");
  const r = state.removed;
  box.hidden = !r;
  if (r) {
    $("#undo-text").textContent = `The account “${r.name || r.username}” was removed.`;
    $("#undo-btn").onclick = async () => {
      try {
        state = await api("/api/account/undo", { id: r.id });
        renderAll();
      } catch (e) {
        $("#undo-text").textContent = e.message;
        $("#undo-btn").hidden = true;
      }
    };
    $("#undo-btn").hidden = false;
  }
}

function renderPrefs() {
  const p = state.prefs;
  for (const r of $$('input[name="badgeMode"]')) r.checked = r.value === p.badgeMode;
  for (const r of $$('input[name="clickWhenOpen"]')) r.checked = r.value === p.clickWhenOpen;
  $('input[name="notify"]').checked = p.notify;
  $('input[name="notifyStay"]').checked = p.notifyStay;
  $('input[name="notifyDetails"]').checked = p.notifyDetails;
  $('input[name="notifyStay"]').disabled = !p.notify;
  $('input[name="notifyDetails"]').disabled = !p.notify;
  $('input[name="autostart"]').checked = state.autostart;

  const sel = $("#mailapp-select");
  sel.replaceChildren();
  const def = state.mailApps.find(m => m.id === state.defaultApp);
  sel.append(el("option", { value: "" }, def ? `The system's default mail program (${def.name})` : "The system's default mail program"));
  for (const m of state.mailApps) sel.append(el("option", { value: m.id }, m.name));
  if (p.mailApp && !state.mailApps.some(m => m.id === p.mailApp)) {
    sel.append(el("option", { value: p.mailApp }, p.mailApp));
  }
  sel.value = p.mailApp || "";
  const issue = $("#mailapp-issue");
  issue.hidden = !state.mailAppIssue;
  issue.textContent = state.mailAppIssue || "";
}

// ---- Updates ----

let updatePoll = null;

function when(iso) {
  const d = new Date(iso);
  if (isNaN(d) || d.getFullYear() < 2000) return "";
  const today = new Date();
  const time = d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
  if (d.toDateString() === today.toDateString()) return `today at ${time}`;
  return `on ${d.toLocaleDateString([], { month: "long", day: "numeric" })} at ${time}`;
}

function renderUpdate() {
  const u = state.update;
  const box = $("#update-box");
  const status = $("#update-status");
  const auto = $('input[name="autoUpdate"]');
  auto.checked = state.prefs.autoUpdate;
  if (!u) { box.hidden = true; return; }
  box.hidden = false;
  auto.disabled = !u.possible;
  const check = $("#update-check");
  const install = $("#update-install");
  check.hidden = !u.possible;
  check.disabled = !!u.busy;
  install.hidden = !(u.possible && u.available && !u.busy);
  if (u.available) install.textContent = `Install version ${u.latest}`;
  status.className = "update-status";
  if (!u.possible) {
    status.classList.add("problem");
    status.textContent = u.reason;
  } else if (u.busy) {
    status.textContent = u.busy;
  } else if (u.error) {
    status.classList.add("problem");
    status.textContent = u.error;
  } else if (u.available) {
    status.textContent = `Version ${u.latest} is available. You are using version ${state.version}.`;
  } else if (u.latest) {
    const w = when(u.checked);
    status.textContent = `You have the newest version, ${state.version}` + (w ? `. Last checked ${w}.` : ".");
  } else {
    status.textContent = `You are using version ${state.version}. Libre Mail Tray has not checked for updates yet.`;
  }
  $("#update-origin").textContent = u.possible && u.origin ? `Updates come from ${u.origin}.` : "";
  $("#update-origin").hidden = !(u.possible && u.origin);

  const ch = $("#update-changes");
  ch.replaceChildren();
  ch.hidden = !u.updatedFrom;
  if (u.updatedFrom) {
    const w = when(u.updatedAt);
    ch.append(el("h3", {}, `Updated from version ${u.updatedFrom} to ${state.version}` + (w ? ` ${w}` : "")));
    for (const c of u.changes || []) {
      if ((u.changes || []).length > 1) ch.append(el("p", { class: "change-version" }, `Version ${c.version}`));
      ch.append(el("ul", {}, c.items.map(i => el("li", {}, i))));
    }
  }

  // While something is happening, follow it; stop when it is done.
  if (u.busy && !updatePoll) updatePoll = setInterval(followUpdate, 2000);
  if (!u.busy && updatePoll) { clearInterval(updatePoll); updatePoll = null; }
}

async function followUpdate() {
  // While an update is under way, Libre Mail Tray stops answering only
  // because the install has restarted it (with a new Settings address).
  const updating = state.update && (state.update.restarting || state.update.installing);
  try {
    const res = await fetch("/api/update");
    if (!res.ok) throw new Error();
    state.update = await res.json();
    renderUpdate();
  } catch (e) {
    if (updating) {
      clearInterval(updatePoll);
      updatePoll = null;
      const s = $("#update-status");
      s.className = "update-status";
      s.textContent = "Libre Mail Tray is restarting with the new version. To continue, open Settings again from the tray menu.";
      $("#update-check").disabled = true;
      $("#update-install").hidden = true;
    }
  }
}

async function checkForUpdates() {
  const s = $("#update-status");
  $("#update-check").disabled = true;
  $("#update-install").hidden = true;
  s.className = "update-status";
  s.textContent = "Checking for updates…";
  try {
    state.update = await api("/api/update/check", {});
  } catch (e) {
    try { state.update = await api("/api/update"); } catch (e2) { /* keep the old state */ }
    renderUpdate();
    s.className = "update-status problem";
    s.textContent = e.message;
    return;
  }
  renderUpdate();
}

async function installUpdate() {
  $("#update-install").hidden = true;
  $("#update-check").disabled = true;
  try {
    await api("/api/update/install", {});
    state.update = await api("/api/update");
    renderUpdate();
  } catch (e) {
    const s = $("#update-status");
    s.className = "update-status problem";
    s.textContent = e.message;
    $("#update-check").disabled = false;
  }
}

function renderAll() {
  $("#version").textContent = state.version ? `· version ${state.version}` : "";
  const w = $("#warning");
  w.hidden = !state.warning;
  w.textContent = state.warning || "";
  renderAccounts();
  renderUndo();
  renderPrefs();
  renderUpdate();
}

// ---- Account form ----

// The form has three modes, like Thunderbird's account setup:
// "auto"   email address and password; Continue looks up the settings;
// "found"  the settings were found (and the login checked); Save or change them;
// "manual" the server fields, for editing or when nothing was found.
let formMode = "auto";
let lookedUp = null; // email address of the last lookup, and whether its login worked
let loginOK = false;

function setMode(mode) {
  formMode = mode;
  const isNew = editingId === "";
  $("#auto-hint").hidden = !isNew || mode === "manual";
  $("#email-row").hidden = !isNew;
  $("#found").hidden = mode !== "found";
  $("#server-fields").hidden = mode !== "manual";
  const cont = $("#continue-btn");
  cont.hidden = (mode === "manual" && !isNew) || (mode === "found" && loginOK);
  cont.textContent = mode === "manual" ? "Look up again" : mode === "found" ? "Try again" : "Continue";
  cont.classList.toggle("primary", mode !== "manual");
  cont.style.order = mode === "manual" ? "3" : ""; // after Save and Test connection
  $("#save-btn").hidden = !(mode === "manual" || (mode === "found" && loginOK));
  $("#test-btn").hidden = mode !== "manual";
  $("#manual-btn").hidden = mode === "manual";
  $("#manual-btn").textContent = mode === "found" ? "Change settings" : "Set up manually";
}

function openForm(id) {
  const f = $("#account-form");
  editingId = id;
  f.reset();
  lookedUp = null;
  loginOK = false;
  $("#form-result").textContent = "";
  $("#form-result").className = "result";
  const a = state.accounts.find(x => x.id === id);
  $("#form-title").textContent = a ? `Edit “${a.name || a.username}”` : "Add an account";
  $("#enabled-row").hidden = !a;
  if (a) {
    f.name.value = a.name;
    f.host.value = a.host;
    f.security.value = a.security;
    f.port.value = a.port;
    f.username.value = a.username;
    f.enabled.checked = a.enabled;
    f.password.placeholder = a.hasPassword ? "Saved. Leave empty to keep it." : "";
    $("#pw-note").textContent = a.hasPassword
      ? "Type a new password only if it has changed. It is kept in your system's password store, not in a file."
      : "No password is saved yet. It is kept in your system's password store, not in a file.";
  } else {
    f.password.placeholder = "";
    $("#pw-note").textContent = "The password is kept in your system's password store, not in a file.";
  }
  setMode(a ? "manual" : "auto");
  f.hidden = false;
  $("#add-account").hidden = true;
  $("#no-accounts").hidden = true;
  (a ? f.name : f.email).focus();
  f.scrollIntoView({ block: "nearest", behavior: "smooth" });
}

function closeForm() {
  editingId = null;
  $("#account-form").hidden = true;
  $("#add-account").hidden = false;
  $("#no-accounts").hidden = state.accounts.length > 0;
}

function formValues() {
  const f = $("#account-form");
  return {
    id: editingId || "",
    // A new account without a name is shown in the tray menu by its email address.
    name: f.name.value.trim() || (editingId ? "" : f.email.value.trim()),
    host: f.host.value.trim(),
    security: f.security.value,
    port: parseInt(f.port.value, 10) || 0,
    username: f.username.value.trim(),
    password: f.password.value,
    enabled: editingId ? f.enabled.checked : true,
  };
}

function showResult(text, ok, detail) {
  const r = $("#form-result");
  r.className = "result " + (ok ? "ok" : "bad");
  r.replaceChildren(text);
  if (detail) {
    r.append(el("details", {}, el("summary", {}, "The server's own words"), el("code", {}, detail)));
  }
}

function securityName(sec) { return sec === "starttls" ? "STARTTLS" : "SSL/TLS"; }

// Continue: look up the settings for the email address, then log in once.
async function continueSetup() {
  const f = $("#account-form");
  const email = f.email.value.trim();
  if (!email) { showResult("Enter your email address.", false); f.email.focus(); return; }
  if (!f.password.value) { showResult("Enter the password for this mailbox.", false); f.password.focus(); return; }
  const btn = $("#continue-btn");
  btn.disabled = true;
  $("#manual-btn").disabled = true;
  const domain = email.slice(email.lastIndexOf("@") + 1);
  showResult(lookedUp === email ? "Logging in…" : `Looking up the settings for ${domain}. This can take up to half a minute…`, true);
  $("#form-result").className = "result";
  try {
    const res = await api("/api/account/discover", { email, password: f.password.value });
    lookedUp = email;
    if (!res.found) {
      loginOK = false;
      if (!f.username.value) f.username.value = email;
      setMode("manual");
      showResult(res.plain, false);
      f.host.focus();
      return;
    }
    const s = res.settings;
    f.host.value = s.host;
    f.port.value = s.port;
    f.security.value = s.security;
    f.username.value = s.username;
    loginOK = !!res.ok;
    $("#found-where").textContent = res.where;
    $("#found-summary").textContent = `IMAP server ${s.host}, port ${s.port}, ${securityName(s.security)}, user name ${s.username}.`;
    setMode("found");
    showResult(res.plain, res.ok, res.detail);
    (loginOK ? $("#save-btn") : f.password).focus();
  } catch (e) {
    showResult(e.message, false);
  } finally {
    btn.disabled = false;
    $("#manual-btn").disabled = false;
  }
}

function setUpManually() {
  const f = $("#account-form");
  const email = f.email.value.trim();
  if (!f.username.value && email) f.username.value = email;
  setMode("manual");
  $("#form-result").textContent = "";
  $("#form-result").className = "result";
  (f.host.value ? f.username : f.host).focus();
}

async function saveAccount(ev) {
  ev.preventDefault();
  // Enter in the email or password field means Continue until the settings are known.
  if (formMode === "auto" || (formMode === "found" && !loginOK)) {
    if (!$("#continue-btn").disabled) continueSetup();
    return;
  }
  const btn = $("#save-btn");
  btn.disabled = true;
  try {
    const res = await api("/api/account/save", formValues());
    state = res.state;
    closeForm();
    renderAll();
  } catch (e) {
    showResult(e.message, false);
  } finally {
    btn.disabled = false;
  }
}

async function testAccount() {
  const btn = $("#test-btn");
  btn.disabled = true;
  showResult("Testing the connection…", true);
  $("#form-result").className = "result";
  try {
    const res = await api("/api/account/test", formValues());
    showResult(res.plain, res.ok, res.detail);
  } catch (e) {
    showResult(e.message, false);
  } finally {
    btn.disabled = false;
  }
}

async function removeAccount(a) {
  try {
    state = await api("/api/account/delete", { id: a.id });
    if (editingId === a.id) closeForm();
    renderAll();
  } catch (e) {
    showPageError(e.message);
  }
}

// A problem that belongs to no form is shown at the top of the page.
function showPageError(msg) {
  const w = $("#warning");
  w.textContent = msg;
  w.hidden = false;
  w.scrollIntoView({ block: "nearest", behavior: "smooth" });
}

// ---- Folders ----

async function toggleFolders(id) {
  const card = $(`.card[data-id="${CSS.escape(id)}"]`);
  if (!card) return;
  const box = $(".folder-box", card);
  if (!box.hidden) { box.hidden = true; return; }
  box.hidden = false;
  box.replaceChildren(el("p", { class: "hint", role: "status" }, "Asking the server for the list of folders…"));
  try {
    const res = await api("/api/folders?id=" + encodeURIComponent(id));
    if (res.error) {
      box.replaceChildren(el("p", { class: "result bad" }, res.error),
        res.detail ? el("details", {}, el("summary", {}, "The server's own words"), el("code", {}, res.detail)) : "");
      return;
    }
    const list = el("div", { class: "folder-list" });
    for (const f of res.folders) {
      list.append(el("label", { class: "check" },
        el("input", { type: "checkbox", value: f.name, checked: f.watched }),
        el("span", {}, displayFolder(f.name),
          f.missing ? el("span", { class: "missing" }, " (no longer on the server)") : "")));
    }
    const result = el("div", { class: "result", role: "status", "aria-live": "polite" });
    box.replaceChildren(
      el("h3", {}, "Folders to watch"),
      el("p", { class: "hint" }, "New mail in the ticked folders is counted on the tray icon. The inbox is watched instantly; other folders are checked about once a minute."),
      list,
      el("div", { class: "actions" },
        el("button", { type: "button", class: "primary", onclick: async () => {
          const chosen = $$("input:checked", list).map(i => i.value);
          try {
            state = await api("/api/folders", { id, folders: chosen });
            renderAll();
          } catch (e) {
            result.className = "result bad";
            result.textContent = e.message;
          }
        } }, "Save folders"),
        el("button", { type: "button", class: "quiet", onclick: () => { box.hidden = true; } }, "Cancel")),
      result);
  } catch (e) {
    box.replaceChildren(el("p", { class: "result bad" }, e.message));
  }
}

// ---- Preferences ----

function flashSaved(section) {
  const s = $(".saved", section);
  if (!s) return;
  s.textContent = "Saved";
  clearTimeout(s._t);
  s._t = setTimeout(() => { s.textContent = ""; }, 2500);
}

async function savePrefs(ev) {
  const t = ev.target;
  if (!t.name || t.closest("#account-form") || t.closest(".folder-box")) return;
  const prefs = { ...state.prefs };
  const body = { prefs };
  if (t.name === "autostart") body.autostart = t.checked;
  else if (t.type === "checkbox") prefs[t.name] = t.checked;
  else prefs[t.name] = t.value;
  try {
    state = await api("/api/prefs", body);
    renderPrefs();
    renderAccounts();
    renderUpdate();
    flashSaved(t.closest("section"));
  } catch (e) {
    showPageError(e.message);
    renderPrefs();
  }
}

// ---- Status updates in place (small items only, never the forms) ----

async function pollStatus() {
  if (document.hidden) return;
  try {
    const s = await api("/api/status");
    const sameAccounts = s.accounts.length === state.accounts.length &&
      s.accounts.every((a, i) => a.id === state.accounts[i].id);
    for (const a of s.accounts) {
      const old = state.accounts.find(x => x.id === a.id);
      if (old) Object.assign(old, { status: a.status, problem: a.problem, count: a.count, folderStatus: a.folderStatus });
    }
    state.mode = s.mode;
    if (sameAccounts) {
      for (const a of state.accounts) {
        const card = $(`.card[data-id="${CSS.escape(a.id)}"]`);
        if (card && !(a.enabled && !a.hasPassword && !a.problem)) renderStatus(card, a);
      }
    }
    if (!!s.removed !== !!state.removed) {
      state.removed = s.removed;
      renderUndo();
    }
  } catch (e) {
    /* the next poll tries again */
  }
}

async function init() {
  try {
    state = await api("/api/state");
  } catch (e) {
    $("main").replaceChildren(el("div", { class: "notice warn", role: "alert" }, e.message));
    return;
  }
  renderAll();
  $("#add-account").addEventListener("click", () => openForm(""));
  $("#cancel-btn").addEventListener("click", closeForm);
  $("#test-btn").addEventListener("click", testAccount);
  $("#continue-btn").addEventListener("click", continueSetup);
  $("#manual-btn").addEventListener("click", setUpManually);
  // A changed email address means the settings must be looked up again.
  $('#account-form input[name="email"]').addEventListener("input", () => {
    if (formMode === "found") { loginOK = false; setMode("auto"); $("#form-result").textContent = ""; }
  });
  $("#account-form").addEventListener("submit", saveAccount);
  const sec = $('#account-form select[name="security"]');
  sec.addEventListener("change", () => {
    const port = $('#account-form input[name="port"]');
    if (sec.value === "starttls" && port.value === "993") port.value = "143";
    if (sec.value === "tls" && port.value === "143") port.value = "993";
  });
  for (const s of ["#count", "#mailapp", "#startup", "#updates"]) $(s).addEventListener("change", savePrefs);
  $("#update-check").addEventListener("click", checkForUpdates);
  $("#update-install").addEventListener("click", installUpdate);

  const hash = location.hash.slice(1);
  if (hash === "folders") {
    if (state.accounts.length === 1) toggleFolders(state.accounts[0].id);
    $("#accounts").scrollIntoView();
  } else if (hash === "mailapp") {
    $("#mailapp").scrollIntoView();
  } else if (hash === "updates") {
    $("#updates").scrollIntoView();
  } else if (state.accounts.length === 0) {
    openForm("");
  }
  history.replaceState(null, "", "/");
  setInterval(pollStatus, 4000);
}

init();
