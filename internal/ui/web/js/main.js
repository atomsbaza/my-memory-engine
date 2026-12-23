import { apiRequest, bootstrapSession, buildQuery, isAbortError, setAuthHandlers } from "./api.js";
import { createBrowseView } from "./browse.js";
import { createDetailView } from "./detail.js";
import { clear, fmtNum, h, recordTitle } from "./dom.js";
import { createInboxView } from "./inbox.js";
import { createRecallView } from "./recall.js";

const $ = (id) => document.getElementById(id);
const elGate = $("gate"), elGateTitle = $("gate-title"), elGateMessage = $("gate-message"), elGateActions = $("gate-actions");
const elApp = $("app"), elViewRoot = $("view-root"), elStoreChip = $("store-chip"), elSyncStatus = $("sync-status");
const elNavInbox = $("nav-count-inbox"), elNavRecords = $("nav-count-records"), elSidebarVersion = $("sidebar-version");
const elBanners = $("system-banners"), elAnnouncer = $("announcer"), elToasts = $("toast-region");
const elSearchForm = $("global-search-form"), elSearchInput = $("global-search");
const elScopeDialog = $("scope-dialog"), elScopeForm = $("scope-form"), elScopeRecord = $("scope-dialog-record");
const elScopeWarn = $("scope-ineffective-warning"), elScopeInput = $("scope-input"), elScopeSuggestions = $("scope-suggestions");
const elScopeError = $("scope-error"), elScopeSubmit = $("scope-submit");
const elSupersedeDialog = $("supersede-dialog"), elSupersedeRecord = $("supersede-dialog-record"), elSupersedeSearch = $("supersede-search");
const elSupersedeResults = $("supersede-results"), elSupersedeError = $("supersede-error"), elSupersedeSubmit = $("supersede-submit");

let appStatus = null, scopeSuggestions = new Set(["global"]), activeView = null, activeRouteKey = "";
let serverDownShown = false, dialogOpener = null, scopeCallback = null, supersedeCallback = null;
let supersedeSelectedId = "", supersedeOldId = "", supersedeCtrl = null, supersedeSeq = 0;

function showGate(title, message, buttons = []) {
  elApp.hidden = true; elGate.hidden = false;
  elGateTitle.textContent = title; elGateMessage.textContent = message;
  clear(elGateActions); buttons.forEach((b) => elGateActions.appendChild(b));
}
const showUnauthorized = () => showGate("ต้องเปิดหน้าใหม่", "เซสชันหมดอายุหรือไม่ถูกต้อง กรุณา rerun `mem ui` เพื่อรับลิงก์ใหม่");
function showServerStopped() {
  if (serverDownShown && !elGate.hidden) return;
  serverDownShown = true;
  showGate("เชื่อมต่อเซิร์ฟเวอร์ไม่ได้", "เซิร์ฟเวอร์ `mem ui` อาจหยุดทำงานแล้ว ตรวจสอบ process แล้วลองใหม่อีกครั้ง",
    [h("button", { type: "button", className: "btn btn-primary", text: "ลองใหม่", onClick: () => window.location.reload() })]);
}

function announce(msg) { elAnnouncer.textContent = ""; window.requestAnimationFrame(() => { elAnnouncer.textContent = msg; }); }
function toast(msg, kind = "ok") {
  while (elToasts.children.length >= 2) elToasts.firstElementChild.remove();
  const node = h("div", { className: `toast${kind === "warn" ? " is-warn" : (kind === "error" ? " is-error" : "")}`, text: msg });
  elToasts.appendChild(node);
  window.setTimeout(() => node.remove(), kind === "error" ? 6000 : 4000);
}

function setScopeSuggestions(scopes) {
  for (const s of scopes || []) if (s) scopeSuggestions.add(String(s));
  clear(elScopeSuggestions);
  for (const s of [...scopeSuggestions].sort()) elScopeSuggestions.appendChild(h("option", { value: s }));
}

function renderStatus() {
  if (!appStatus) return;
  const st = appStatus.store || {};
  elStoreChip.textContent = st.name || "store";
  elNavInbox.textContent = fmtNum(appStatus.counts?.inbox || 0);
  elNavRecords.textContent = fmtNum(appStatus.counts?.records || 0);
  elSidebarVersion.textContent = appStatus.version ? `v ${appStatus.version}` : "";

  clear(elSyncStatus); elSyncStatus.className = "sync-status";
  if (!st.git) elSyncStatus.appendChild(h("span", { text: "ไม่ใช้ git" }));
  else if (!st.has_remote) elSyncStatus.appendChild(h("span", { text: "local only ไม่มี remote" }));
  else if (typeof st.ahead === "number" && st.ahead > 0) {
    elSyncStatus.classList.add("is-ahead");
    elSyncStatus.append(h("span", { text: `ค้าง sync ${fmtNum(st.ahead)} commits` }), h("span", { className: "sync-hint", text: "(รัน mem sync)" }));
  } else if (st.ahead === null || st.ahead === undefined) elSyncStatus.appendChild(h("span", { text: "ไม่มี upstream" }));
  else elSyncStatus.appendChild(h("span", { text: "sync แล้ว" }));
  if (st.git && Number(st.dirty || 0) > 0) elSyncStatus.appendChild(h("span", { className: "sync-hint", text: `· dirty ${fmtNum(st.dirty)}` }));

  clear(elBanners);
  if (appStatus.log_ignored === false) {
    elBanners.appendChild(h("div", { className: "banner is-danger", role: "alert" },
      h("span", { text: "คำเตือน: ops/recall-log.jsonl ยังไม่ถูก gitignore — git อาจ commit log ที่มีข้อความ prompt ได้" })));
  }
  if (st.git_busy) {
    elBanners.appendChild(h("div", { className: "banner", role: "alert" },
      h("span", { text: "git กำลัง merge หรือ rebase อยู่ — การเขียนข้อมูลจะถูกระงับชั่วคราว" })));
  }
  if (Number(appStatus.malformed_log_lines || 0) > 0) {
    elBanners.appendChild(h("div", { className: "banner", role: "status" },
      h("span", { text: `พบ recall log ที่อ่านไม่ได้ ${fmtNum(appStatus.malformed_log_lines)} บรรทัด (ถูกข้ามในการคำนวณ)` })));
  }
}

async function refreshStatus() {
  try { appStatus = await apiRequest("/api/status"); serverDownShown = false; renderStatus(); }
  catch (err) { if (err.status === 0) showServerStopped(); }
}
function patchStatus(patch) { if (appStatus) { appStatus = { ...appStatus, ...patch }; renderStatus(); } }

const ctx = {
  getStatus: () => appStatus, refreshStatus, patchStatus, announce, toast, setScopeSuggestions,
  setGlobalSearch(val) { elSearchInput.value = val || ""; },
  openScopeDialog({ record, opener, onSubmit }) {
    dialogOpener = opener || null; scopeCallback = onSubmit;
    elScopeRecord.textContent = `${record.id} · ปัจจุบัน: ${record.scope || "—"}`;
    elScopeWarn.hidden = Boolean(appStatus?.scope_effective);
    elScopeInput.value = record.scope === "global" ? "project:" : "global";
    elScopeError.hidden = true; elScopeError.textContent = ""; elScopeSubmit.disabled = false;
    elScopeDialog.showModal(); elScopeInput.focus(); elScopeInput.select();
  },
  openSupersedeDialog({ record, opener, onSubmit }) {
    dialogOpener = opener || null; supersedeCallback = onSubmit;
    supersedeOldId = record.id; supersedeSelectedId = "";
    elSupersedeRecord.textContent = `แทนที่ ${record.id} ด้วย record ที่ active`;
    elSupersedeSearch.value = ""; elSupersedeError.hidden = true; elSupersedeError.textContent = "";
    elSupersedeSubmit.disabled = true; elSupersedeDialog.showModal(); elSupersedeSearch.focus();
    searchSupersedeCandidates("");
  },
};

const views = { inbox: createInboxView(ctx), browse: createBrowseView(ctx), detail: createDetailView(ctx), recall: createRecallView(ctx) };

function parseRoute() {
  const hash = window.location.hash || "";
  if (!hash.startsWith("#/")) return { route: "inbox", param: "", query: new URLSearchParams() };
  const raw = hash.slice(2), qIdx = raw.indexOf("?");
  const segs = (qIdx >= 0 ? raw.slice(0, qIdx) : raw).split("/").filter(Boolean);
  const query = new URLSearchParams(qIdx >= 0 ? raw.slice(qIdx + 1) : "");
  if (segs[0] === "browse") return { route: "browse", param: "", query };
  if (segs[0] === "recall") return { route: "recall", param: "", query };
  if (segs[0] === "record" && segs[1]) {
    let id = segs.slice(1).join("/");
    try { id = decodeURIComponent(id); } catch { /* keep raw */ }
    return { route: "detail", param: id, query };
  }
  return { route: "inbox", param: "", query };
}

function mountRoute() {
  const parsed = parseRoute();
  if (activeView?.unmount) activeView.unmount();
  activeRouteKey = parsed.route; activeView = views[parsed.route];
  const highlight = parsed.route === "detail" ? "browse" : parsed.route;
  for (const link of document.querySelectorAll(".nav-item[data-route]")) {
    const active = link.dataset.route === highlight;
    link.classList.toggle("is-active", active);
    if (active) link.setAttribute("aria-current", "page"); else link.removeAttribute("aria-current");
  }
  activeView.mount(elViewRoot, parsed.query, parsed.param);
}

function restoreDialogFocus() {
  if (dialogOpener && typeof dialogOpener.focus === "function" && dialogOpener.isConnected) dialogOpener.focus();
  dialogOpener = null;
}

async function searchSupersedeCandidates(queryText) {
  if (supersedeCtrl) supersedeCtrl.abort();
  const ctrl = (supersedeCtrl = new AbortController());
  const seq = ++supersedeSeq;
  clear(elSupersedeResults);
  elSupersedeResults.appendChild(h("div", { className: "picker-empty", text: "กำลังค้นหา…" }));
  try {
    const data = await apiRequest(`/api/records${buildQuery({ q: queryText.trim(), status: "active", limit: 25 })}`, { signal: ctrl.signal });
    if (seq !== supersedeSeq || !elSupersedeDialog.open) return;
    const candidates = (data.items || []).filter((it) => it.id !== supersedeOldId);
    clear(elSupersedeResults);
    if (!candidates.length) { elSupersedeResults.appendChild(h("div", { className: "picker-empty", text: "ไม่พบ record ที่เลือกได้" })); return; }
    for (const item of candidates) {
      elSupersedeResults.appendChild(h("button", {
        type: "button", className: `picker-row${item.id === supersedeSelectedId ? " is-selected" : ""}`,
        role: "option", "aria-selected": item.id === supersedeSelectedId ? "true" : "false", dataset: { id: item.id },
        onClick: () => {
          supersedeSelectedId = item.id; elSupersedeSubmit.disabled = false;
          for (const row of elSupersedeResults.querySelectorAll(".picker-row")) {
            const sel = row.dataset.id === supersedeSelectedId;
            row.classList.toggle("is-selected", sel); row.setAttribute("aria-selected", sel ? "true" : "false");
          }
        },
      }, h("span", { className: "mono muted", text: `${item.id} · ${item.layer} · ${item.scope || "—"}` }), h("span", { text: recordTitle(item) })));
    }
  } catch (err) {
    if (isAbortError(err) || seq !== supersedeSeq || !elSupersedeDialog.open) return;
    clear(elSupersedeResults);
    elSupersedeResults.appendChild(h("div", { className: "picker-empty", text: err.message || "ค้นหาไม่สำเร็จ" }));
  }
}

const isTypingTarget = (t) => Boolean(t && (t.tagName === "INPUT" || t.tagName === "TEXTAREA" || t.tagName === "SELECT" || t.isContentEditable));

function wireEvents() {
  window.addEventListener("hashchange", () => {
    // A fresh link pasted into this tab only changes the fragment, which does
    // not reload the page; the code is exchanged at startup, so reload.
    if (window.location.hash.startsWith("#code=")) { window.location.reload(); return; }
    if (elGate.hidden) mountRoute();
  });
  elSearchForm.addEventListener("submit", (e) => { e.preventDefault(); window.location.hash = `#/browse${buildQuery({ q: elSearchInput.value.trim() })}`; });
  document.addEventListener("keydown", (e) => {
    if (!elGate.hidden || elScopeDialog.open || elSupersedeDialog.open) return;
    if (e.isComposing || e.keyCode === 229 || e.metaKey || e.ctrlKey || e.altKey || isTypingTarget(e.target)) return;
    if (e.code === "Slash") { e.preventDefault(); elSearchInput.focus(); elSearchInput.select(); return; }
    if (activeRouteKey === "inbox" && activeView?.handleKey) activeView.handleKey(e);
  });
  for (const btn of document.querySelectorAll("[data-close-dialog]")) {
    btn.addEventListener("click", () => { const dlg = $(btn.dataset.closeDialog); if (dlg?.open) dlg.close(); });
  }
  elScopeDialog.addEventListener("close", restoreDialogFocus);
  elSupersedeDialog.addEventListener("close", () => { if (supersedeCtrl) supersedeCtrl.abort(); restoreDialogFocus(); });

  elScopeForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    const nextScope = elScopeInput.value.trim();
    if (!nextScope || (nextScope !== "global" && !nextScope.startsWith("project:"))) {
      elScopeError.hidden = false; elScopeError.textContent = "กรุณาระบุ global หรือ project:<name>"; return;
    }
    elScopeSubmit.disabled = true; elScopeError.hidden = true;
    const res = scopeCallback ? await scopeCallback(nextScope) : { ok: false, error: "ไม่พบคำสั่ง" };
    elScopeSubmit.disabled = false;
    if (res?.ok) elScopeDialog.close();
    else { elScopeError.hidden = false; elScopeError.textContent = res?.error || "เปลี่ยน scope ไม่สำเร็จ"; }
  });

  let searchTimer = null;
  elSupersedeSearch.addEventListener("input", () => {
    window.clearTimeout(searchTimer);
    searchTimer = window.setTimeout(() => searchSupersedeCandidates(elSupersedeSearch.value), 160);
  });
  elSupersedeSubmit.addEventListener("click", async () => {
    if (!supersedeSelectedId) return;
    elSupersedeSubmit.disabled = true; elSupersedeError.hidden = true;
    const res = supersedeCallback ? await supersedeCallback(supersedeSelectedId) : { ok: false, error: "ไม่พบคำสั่ง" };
    elSupersedeSubmit.disabled = false;
    if (res?.ok) elSupersedeDialog.close();
    else { elSupersedeError.hidden = false; elSupersedeError.textContent = res?.error || "Supersede ไม่สำเร็จ"; }
  });
}

async function start() {
  setAuthHandlers({
    unauthorized: showUnauthorized,
    networkError: () => { if (!appStatus) showServerStopped(); else toast("เชื่อมต่อเซิร์ฟเวอร์ไม่ได้ชั่วคราว", "error"); },
  });
  wireEvents();
  let hasSession = false;
  try { hasSession = await bootstrapSession(); }
  catch (err) { if (err.status === 401) showUnauthorized(); else showServerStopped(); return; }
  if (!hasSession) { showUnauthorized(); return; }
  elGate.hidden = true; elApp.hidden = false;
  await refreshStatus();
  if (!elGate.hidden) return;
  if (!window.location.hash.startsWith("#/")) window.history.replaceState(null, "", `${window.location.pathname}${window.location.search}#/inbox`);
  mountRoute();
}
start();
