import { apiRequest, buildQuery, isAbortError } from "./api.js";
import { actionLabel, clear, daysSince, fmtNum, fmtShare, h, layerBadge, reasonLabel, recordHref, recordTitle, renderAgentBars, renderEmpty, renderError, renderLoading } from "./dom.js";

const FILTERS = [
  { key: "", label: "ทั้งหมด" },
  { key: "expired", label: "หมดอายุแล้ว" },
  { key: "over_injected", label: "ถูก inject บ่อยผิดปกติ" },
  { key: "never_injected", label: "ไม่เคยถูก inject" },
  { key: "no_evidence", label: "ไม่มี evidence" },
];

export function createInboxView(ctx) {
  const state = {
    reason: "", items: [], total: 0, defaultTotal: 0, byReason: {}, recalls: 0, windowDays: 30,
    selectedId: "", detailCache: new Map(), revealedCache: new Map(),
    detailLoading: false, detailError: "", loading: false, error: "", busy: false, focusAfterRender: false,
  };
  let listSeq = 0, detailSeq = 0, listCtrl = null, detailCtrl = null, rootEl = null;
  const isActiveView = () => Boolean(rootEl && rootEl.isConnected);
  const selectedItem = () => state.items.find((it) => it.id === state.selectedId) || null;
  const filterCount = (key) => key ? Number(state.byReason?.[key] || 0) : (state.defaultTotal || ctx.getStatus()?.counts?.inbox || 0);
  const progressTotals = () => {
    const handled = Number(ctx.getStatus()?.handled || 0);
    const remaining = state.reason === "" ? state.total : (state.defaultTotal || ctx.getStatus()?.counts?.inbox || 0);
    return { handled, total: handled + remaining };
  };

  async function loadInbox({ preferredId = "", keepSelection = true, focusList = false } = {}) {
    if (listCtrl) listCtrl.abort();
    const ctrl = (listCtrl = new AbortController());
    const seq = ++listSeq;
    state.loading = true;
    state.error = "";
    render();
    try {
      const data = await apiRequest(`/api/inbox${buildQuery({ reason: state.reason })}`, { signal: ctrl.signal });
      if (seq !== listSeq || !isActiveView()) return;
      state.items = Array.isArray(data.items) ? data.items : [];
      state.total = Number(data.total || 0);
      if (state.reason === "") state.defaultTotal = state.total;
      state.byReason = data.by_reason || {};
      state.recalls = Number(data.recalls || 0);
      state.windowDays = Number(data.window_days || 30);
      if (preferredId && state.items.some((it) => it.id === preferredId)) state.selectedId = preferredId;
      else if (keepSelection && state.selectedId && state.items.some((it) => it.id === state.selectedId)) { /* keep */ }
      else state.selectedId = state.items[0]?.id || "";
      state.loading = false;
      state.focusAfterRender = focusList;
      render();
      if (state.selectedId) await loadDetail(state.selectedId);
    } catch (err) {
      if (isAbortError(err) || seq !== listSeq || !isActiveView()) return;
      state.loading = false;
      state.error = err.message || "โหลด Inbox ไม่สำเร็จ";
      render();
    }
  }

  async function loadDetail(id, { force = false } = {}) {
    if (!id) return;
    if (!force && state.detailCache.has(id)) {
      state.detailLoading = false; state.detailError = ""; renderDetailOnly(); return;
    }
    if (detailCtrl) detailCtrl.abort();
    const ctrl = (detailCtrl = new AbortController());
    const seq = ++detailSeq;
    state.detailLoading = true; state.detailError = ""; renderDetailOnly();
    try {
      const detail = await apiRequest(`/api/records/${encodeURIComponent(id)}`, { signal: ctrl.signal });
      if (seq !== detailSeq || state.selectedId !== id || !isActiveView()) return;
      state.detailCache.set(id, detail);
      state.detailLoading = false;
      renderDetailOnly();
    } catch (err) {
      if (isAbortError(err) || seq !== detailSeq || state.selectedId !== id || !isActiveView()) return;
      state.detailLoading = false;
      state.detailError = err.message || "โหลดรายละเอียด record ไม่สำเร็จ";
      renderDetailOnly();
    }
  }

  function selectItem(id, { focusButton = false } = {}) {
    if (!id || id === state.selectedId) return;
    state.selectedId = id;
    state.focusAfterRender = focusButton;
    render();
    loadDetail(id);
  }

  function moveSelection(delta) {
    if (!state.items.length || state.busy) return;
    const idx = Math.max(0, state.items.findIndex((it) => it.id === state.selectedId));
    const target = state.items[Math.max(0, Math.min(state.items.length - 1, idx + delta))];
    if (target) selectItem(target.id, { focusButton: true });
  }

  async function revealItem(id) {
    if (state.busy) return;
    try {
      const res = await apiRequest(`/api/records/${encodeURIComponent(id)}/reveal`, { method: "POST" });
      if (!isActiveView()) return;
      state.revealedCache.set(id, res);
      ctx.announce("แสดงเนื้อหาส่วนตัวแล้ว");
      renderDetailOnly();
    } catch (err) {
      if (isActiveView()) ctx.toast(err.message || "ไม่สามารถแสดงเนื้อหาได้", "error");
    }
  }

  async function performAction(action, extra = {}) {
    const item = selectedItem();
    if (!item) return { ok: false, error: "ไม่มีรายการที่เลือก" };
    if (state.busy || state.loading) return { ok: false, error: "กำลังทำรายการก่อนหน้าอยู่" };
    const idx = state.items.findIndex((it) => it.id === item.id);
    const fallbackNext = state.items[idx + 1]?.id || state.items[idx - 1]?.id || "";
    state.busy = true;
    render();
    try {
      const res = await apiRequest(`/api/records/${encodeURIComponent(item.id)}/action`, {
        method: "POST", body: { action, ...extra },
      });
      state.busy = false;
      state.detailCache.delete(item.id);
      ctx.patchStatus({ handled: res.handled, can_undo: res.can_undo });
      const committed = res.change?.committed !== false;
      const summary = committed
        ? `${actionLabel(action)} ${item.id} เรียบร้อย`
        : `${actionLabel(action)} ${item.id}: บันทึกแล้ว แต่ยังไม่ commit${res.change?.reason ? ` (${res.change.reason})` : ""}`;
      ctx.announce(summary);
      ctx.toast(summary, committed ? "ok" : "warn");
      const statusDone = ctx.refreshStatus();
      if (!isActiveView()) return { ok: true };
      if (res.leaves_inbox) {
        await loadInbox({ preferredId: fallbackNext, keepSelection: false, focusList: true });
      } else {
        await loadInbox({ preferredId: item.id, keepSelection: true });
        await loadDetail(item.id, { force: true });
      }
      await statusDone;
      return { ok: true };
    } catch (err) {
      state.busy = false;
      const msg = err.message || "ดำเนินการไม่สำเร็จ";
      ctx.announce(msg);
      ctx.toast(msg, "error");
      render();
      return { ok: false, error: msg };
    }
  }

  async function performUndo() {
    if (state.busy || state.loading || !ctx.getStatus()?.can_undo) return;
    state.busy = true;
    render();
    try {
      const res = await apiRequest("/api/undo", { method: "POST" });
      state.busy = false;
      const undoneId = res.undone?.id || "";
      state.detailCache.delete(undoneId);
      ctx.patchStatus({ handled: res.handled, can_undo: res.can_undo });
      const committed = res.undone?.committed !== false;
      const msg = committed
        ? `ยกเลิก ${actionLabel(res.undone?.action || "")} ${undoneId} แล้ว`
        : `ยกเลิก ${undoneId}: บันทึกแล้ว แต่ยังไม่ commit${res.undone?.reason ? ` (${res.undone.reason})` : ""}`;
      ctx.announce(msg);
      ctx.toast(msg, committed ? "ok" : "warn");
      const statusDone = ctx.refreshStatus();
      if (isActiveView()) await loadInbox({ preferredId: undoneId, keepSelection: true, focusList: true });
      await statusDone;
    } catch (err) {
      state.busy = false;
      const msg = err.code === "changed" ? `ยกเลิกไม่ได้: ${err.message}` : (err.message || "ยกเลิกไม่สำเร็จ");
      ctx.toast(msg, err.code === "changed" ? "warn" : "error");
      if (err.code === "changed") await ctx.refreshStatus();
      ctx.announce(msg);
      render();
    }
  }

  const openScope = (opener) => {
    const item = selectedItem();
    if (item && !state.busy) ctx.openScopeDialog({ record: item, opener, onSubmit: (s) => performAction("scope", { scope: s }) });
  };
  const openSupersede = (opener) => {
    const item = selectedItem();
    if (item && !state.busy) ctx.openSupersedeDialog({ record: item, opener, onSubmit: (w) => performAction("supersede", { with: w }) });
  };

  function buildFlagPanel(item) {
    const reasons = Array.isArray(item.reasons) ? item.reasons : [];
    if (!reasons.length) return null;
    const lines = reasons.map((reason) => {
      if (reason === "expired") {
        const d = daysSince(item.expires);
        return h("p", { text: `หมดอายุแล้ว: expires = ${item.expires || "—"}${d !== null && d >= 0 ? ` (${fmtNum(d)} วันที่แล้ว)` : ""}` });
      }
      if (reason === "over_injected") {
        return h("p", { text: `ถูกเลือกบ่อยผิดปกติ: ${fmtNum(item.injections)} / ${fmtNum(state.recalls)} recalls (${fmtShare(item.share)}) ในช่วง ${fmtNum(state.windowDays)} วันล่าสุด` });
      }
      if (reason === "never_injected") {
        const age = daysSince(item.created);
        return h("p", { text: `ไม่เคยถูกเลือกใน recall log ตั้งแต่สร้าง ${item.created || "—"}${age !== null ? ` (อายุ ${fmtNum(age)} วัน)` : ""} (ช่วง ${fmtNum(state.windowDays)} วัน)` });
      }
      if (reason === "no_evidence") {
        return h("p", { text: `ไม่มี evidence และ confidence = ${item.confidence ?? "—"} (ไม่นับรวมในคิวหลักทั้งหมด)` });
      }
      return h("p", { text: reasonLabel(reason) });
    });
    return h("section", { className: "amber-panel", "aria-label": "เหตุผลที่ถูกตั้งค่าสถานะ" },
      h("strong", { className: "amber-title", text: `สาเหตุที่ถูกตั้ง flag: ${reasons.map(reasonLabel).join(" · ")}` }), lines
    );
  }

  function buildDetailPane() {
    const container = h("div", { className: "card inbox-detail", id: "inbox-detail-pane" });
    const item = selectedItem();
    if (!item) {
      container.appendChild(renderEmpty("ยังไม่ได้เลือก record", "เลือกรายการทางซ้ายเพื่อดูรายละเอียดและจัดการ"));
      return container;
    }
    const detail = state.detailCache.get(item.id) || null;
    const revealed = state.revealedCache.get(item.id) || null;
    const recommended = Array.isArray(item.recommended) ? item.recommended : [];
    const primaryRec = recommended[0] || "";
    const actions = [
      ["keep", "K", "เก็บไว้", () => performAction("keep")],
      ["cite", "C", "Cite", () => performAction("cite")],
      ["archive", "A", "Archive", () => performAction("archive")],
      ["supersede", "S", "Supersede", (e) => openSupersede(e.currentTarget)],
      ["scope", "G", "เปลี่ยน scope", (e) => openScope(e.currentTarget)],
    ];

    container.append(
      h("div", { className: "detail-meta-row" },
        layerBadge(item.layer), h("span", { className: "mono", text: item.id }),
        h("span", { className: "tag", text: item.scope || "—" }),
        item.private ? h("span", { className: "tag tag-amber", text: "private" }) : null,
        h("span", { className: "muted", text: `source: ${item.source || "—"}` }),
        h("a", { href: recordHref(item.id), className: "btn btn-ghost btn-sm", text: "ดูรายละเอียดเต็ม" })
      ),
      h("h2", { className: "detail-title", text: revealed?.title || recordTitle(detail || item) }),
      buildFlagPanel(item)
    );

    if (state.detailLoading && !detail) container.appendChild(renderLoading("กำลังโหลดเนื้อหา…"));
    else if (state.detailError && !detail) container.appendChild(renderError("โหลดเนื้อหาไม่สำเร็จ", state.detailError, () => loadDetail(item.id, { force: true })));
    else if (detail) {
      if (detail.body_hidden && !revealed) {
        container.appendChild(h("div", { className: "private-box" },
          h("span", { className: "muted", text: detail.revealable ? "เนื้อหาส่วนตัวถูกซ่อนอยู่" : "เนื้อหาส่วนตัวถูกซ่อน (ไม่สามารถเปิดดูได้)" }),
          detail.revealable ? h("button", { type: "button", className: "btn btn-sm", text: "แสดงเนื้อหา", disabled: state.busy, onClick: () => revealItem(item.id) }) : null
        ));
      } else {
        container.appendChild(h("pre", { className: "record-body", text: (revealed ? revealed.body : detail.body) || "(ไม่มีเนื้อหา)" }));
      }
    }

    container.append(
      h("div", { className: "recommended-note" },
        h("span", { text: "แนะนำ:" }),
        recommended.length ? recommended.map((act) => h("span", { className: "tag tag-accent", text: actionLabel(act) })) : h("span", { className: "muted", text: "ไม่มีคำแนะนำเฉพาะ" })
      ),
      h("div", { className: "action-bar", role: "group", "aria-label": "การจัดการ record" },
        actions.map(([key, kbd, label, onClick]) => h("button", {
          type: "button", className: key === primaryRec ? "btn btn-primary" : "btn",
          disabled: state.busy, dataset: { action: key }, onClick,
        }, h("span", { className: "kbd", text: kbd }), h("span", { text: label })))
      ),
      h("section", null,
        h("h3", { className: "section-label", text: `ถูกเลือกแยกตาม agent (${fmtNum(item.injections)} ครั้ง / ${fmtNum(state.windowDays)} วัน)` }),
        detail ? renderAgentBars(detail.by_agent) : h("p", { className: "muted", text: "กำลังโหลดสถิติแยกตาม agent…" })
      )
    );
    return container;
  }

  function renderDetailOnly() {
    if (!rootEl) return;
    const existing = rootEl.querySelector("#inbox-detail-pane");
    if (existing) existing.replaceWith(buildDetailPane());
    else render();
  }

  function render() {
    if (!rootEl) return;
    clear(rootEl);
    const { handled, total } = progressTotals();
    const canUndo = Boolean(ctx.getStatus()?.can_undo);
    const listWrap = h("div", { className: "inbox-list", role: "listbox", "aria-label": "รายการ Inbox" });

    if (state.loading) listWrap.appendChild(renderLoading("กำลังโหลด Inbox…"));
    else if (state.error) listWrap.appendChild(renderError("โหลด Inbox ไม่สำเร็จ", state.error, () => loadInbox()));
    else if (!state.items.length) {
      listWrap.appendChild(renderEmpty(
        state.reason ? "ไม่มีรายการในตัวกรองนี้" : "Inbox ว่างแล้ว",
        state.reason ? "ลองเลือกตัวกรองอื่นหรือดูรายการทั้งหมด" : "ไม่มี record ที่ต้องตรวจสอบในตอนนี้"
      ));
    } else {
      for (const item of state.items) {
        const selected = item.id === state.selectedId;
        listWrap.appendChild(h("button", {
          type: "button", className: `inbox-item${selected ? " is-selected" : ""}`,
          role: "option", "aria-selected": selected ? "true" : "false",
          dataset: { id: item.id }, onClick: () => selectItem(item.id),
        },
        h("div", { className: "inbox-item-top" }, layerBadge(item.layer), h("span", { className: "mono muted", text: item.id })),
        h("div", { className: "inbox-item-title", text: recordTitle(item) }),
        h("div", { className: "inbox-item-meta" },
          h("span", { text: item.scope || "—" }),
          item.reasons?.map((r) => h("span", { className: "tag tag-amber", text: reasonLabel(r) })),
          item.injections > 0 ? h("span", { text: `ถูกเลือก ${fmtNum(item.injections)} (${fmtShare(item.share)})` }) : null
        )));
      }
    }

    const leftCol = h("div", { className: "inbox-left" },
      h("div", { className: "page-header" },
        h("h1", { className: "page-title", text: "Inbox" }),
        h("span", { className: "progress-text", text: `จัดการแล้ว ${fmtNum(handled)} จาก ${fmtNum(total)}` })
      ),
      h("progress", { className: "progress-bar", max: String(Math.max(1, total)), value: String(Math.min(total, handled)), "aria-label": "ความคืบหน้าในการจัดการ Inbox" }),
      h("div", { className: "filter-chips", role: "group", "aria-label": "กรองตามเหตุผล" },
        FILTERS.map((f) => h("button", {
          type: "button", className: `filter-chip${state.reason === f.key ? " is-active" : ""}`,
          "aria-pressed": state.reason === f.key ? "true" : "false",
          onClick: () => { if (state.reason !== f.key) { state.reason = f.key; loadInbox({ keepSelection: false }); } },
        }, h("span", { text: f.label }), h("span", { className: "chip-count", text: fmtNum(filterCount(f.key)) })))
      ),
      h("div", { className: "undo-bar" },
        h("span", { className: "muted", text: canUndo ? "ยกเลิกการกระทำล่าสุดได้" : "ยังไม่มีรายการให้ยกเลิก" }),
        h("button", { type: "button", className: "btn btn-sm", disabled: state.busy || !canUndo, onClick: performUndo },
          h("span", { className: "kbd", text: "Z" }), h("span", { text: "Undo" }))
      ),
      listWrap
    );

    rootEl.appendChild(h("div", { className: "inbox-layout" }, leftCol, buildDetailPane()));
    if (state.focusAfterRender) {
      state.focusAfterRender = false;
      const selBtn = state.selectedId ? rootEl.querySelector(`.inbox-item[data-id="${CSS.escape(state.selectedId)}"]`) : null;
      if (selBtn) selBtn.focus();
      else rootEl.focus();
    }
  }

  return {
    mount(el, queryParams) {
      rootEl = el;
      const filterParam = queryParams.get("reason") || "";
      state.reason = FILTERS.some((f) => f.key === filterParam) ? filterParam : "";
      loadInbox({ preferredId: queryParams.get("item") || "", keepSelection: true });
    },
    unmount() {
      if (listCtrl) listCtrl.abort();
      if (detailCtrl) detailCtrl.abort();
      state.loading = false;
      state.revealedCache.clear(); // private text must not outlive the view
      rootEl = null;
    },
    handleKey(e) {
      if (!isActiveView() || state.busy) return false;
      const map = {
        ArrowDown: () => moveSelection(1),
        ArrowUp: () => moveSelection(-1),
        KeyK: () => performAction("keep"),
        KeyC: () => performAction("cite"),
        KeyA: () => performAction("archive"),
        KeyS: () => openSupersede(rootEl.querySelector('button[data-action="supersede"]')),
        KeyG: () => openScope(rootEl.querySelector('button[data-action="scope"]')),
        KeyZ: () => performUndo(),
      };
      if (!map[e.code]) return false;
      e.preventDefault();
      if (e.repeat && !e.code.startsWith("Arrow")) return true; // a held key must not act on several records
      map[e.code]();
      return true;
    },
  };
}
