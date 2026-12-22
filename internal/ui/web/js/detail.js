import { apiRequest, isAbortError } from "./api.js";
import { clear, fmtDateTime, fmtNum, fmtShare, h, inboxHref, layerBadge, reasonLabel, recordHref, recordTitle, renderAgentBars, renderError, renderLoading } from "./dom.js";

export function createDetailView(ctx) {
  const state = { id: "", record: null, history: [], historyLoading: false, historyError: "", revealed: null, revealError: "", revealing: false, loading: false, error: "" };
  let seq = 0, ctrl = null, histCtrl = null, rootEl = null;
  const isActiveView = () => Boolean(rootEl && rootEl.isConnected);

  async function loadRecord(id) {
    if (ctrl) ctrl.abort();
    if (histCtrl) histCtrl.abort();
    const myCtrl = (ctrl = new AbortController());
    const myHistCtrl = (histCtrl = new AbortController());
    const mySeq = ++seq;
    Object.assign(state, { id, record: null, history: [], revealed: null, revealError: "", revealing: false, loading: true, historyLoading: true, error: "", historyError: "" });
    render();
    try {
      const rec = await apiRequest(`/api/records/${encodeURIComponent(id)}`, { signal: myCtrl.signal });
      if (mySeq !== seq || !isActiveView()) return;
      state.record = rec; state.loading = false; render();
    } catch (err) {
      if (isAbortError(err) || mySeq !== seq || !isActiveView()) return;
      state.loading = false; state.error = err.message || "โหลด record ไม่สำเร็จ"; render(); return;
    }
    try {
      const hist = await apiRequest(`/api/records/${encodeURIComponent(id)}/history`, { signal: myHistCtrl.signal });
      if (mySeq !== seq || !isActiveView()) return;
      state.history = Array.isArray(hist.commits) ? hist.commits : [];
      state.historyLoading = false; render();
    } catch (err) {
      if (isAbortError(err) || mySeq !== seq || !isActiveView()) return;
      state.historyLoading = false; state.historyError = err.message || "โหลดประวัติ git ไม่สำเร็จ"; render();
    }
  }

  async function reveal() {
    if (!state.record || state.revealing) return;
    const mySeq = seq; // the answer belongs to this record only
    state.revealing = true; state.revealError = ""; render();
    try {
      const res = await apiRequest(`/api/records/${encodeURIComponent(state.id)}/reveal`, { method: "POST" });
      if (mySeq !== seq || !isActiveView()) return;
      state.revealed = res; state.revealing = false;
      ctx.announce("แสดงเนื้อหาส่วนตัวแล้ว"); render();
    } catch (err) {
      if (mySeq !== seq || !isActiveView()) return;
      state.revealing = false; state.revealError = err.message || "ไม่สามารถแสดงเนื้อหาได้";
      ctx.announce(state.revealError); render();
    }
  }

  function renderLinks(items) {
    const arr = Array.isArray(items) ? items : (items ? [items] : []);
    if (!arr.length) return h("span", { className: "muted", text: "—" });
    return h("ul", { className: "link-list" }, arr.map((ref) => h("li", null,
      h("a", { href: recordHref(ref.id), className: "mono", text: ref.id }), " ",
      h("span", { text: recordTitle(ref) }), ref.status ? " " : null,
      ref.status ? h("span", { className: "tag", text: ref.status }) : null
    )));
  }

  const fmtFront = (v) => Array.isArray(v) ? v.join(", ") : (v && typeof v === "object" ? JSON.stringify(v) : String(v));

  function render() {
    if (!rootEl) return;
    clear(rootEl);
    if (state.loading) { rootEl.appendChild(renderLoading("กำลังโหลดรายละเอียด record…")); return; }
    if (state.error) { rootEl.appendChild(renderError("โหลด record ไม่สำเร็จ", state.error, () => loadRecord(state.id))); return; }
    const rec = state.record;
    if (!rec) return;

    const reasons = Array.isArray(rec.reasons) ? rec.reasons : [];
    const inboxReason = reasons.length === 1 && reasons[0] === "no_evidence" ? "no_evidence" : "";
    const front = state.revealed?.front && Object.keys(state.revealed.front).length ? { ...(rec.front || {}), ...state.revealed.front } : (rec.front || {});

    const bodySection = h("section", { className: "card" },
      h("h2", { className: "section-label", text: "เนื้อหา" }),
      rec.body_hidden && !state.revealed
        ? h("div", { className: "private-box" },
            h("span", { className: "muted", text: rec.revealable ? "เนื้อหาส่วนตัวถูกซ่อนอยู่ กดเพื่อถอดรหัส/แสดง" : "เนื้อหาส่วนตัวถูกซ่อนและไม่สามารถเปิดดูได้" }),
            rec.revealable ? h("button", { type: "button", className: "btn btn-primary btn-sm", disabled: state.revealing, text: state.revealing ? "กำลังแสดง…" : "แสดงเนื้อหา", onClick: reveal }) : null,
            state.revealError ? h("p", { className: "form-error", text: state.revealError }) : null
          )
        : h("pre", { className: "record-body", text: (state.revealed ? state.revealed.body : rec.body) || "(ไม่มีเนื้อหา)" })
    );

    const historySection = h("section", { className: "card" },
      h("h2", { className: "section-label", text: "ประวัติ git" }),
      state.historyLoading ? h("p", { className: "muted", text: "กำลังโหลดประวัติ…" })
        : state.historyError ? h("p", { className: "form-error", text: state.historyError })
          : !state.history.length ? h("p", { className: "muted", text: "ไม่มีประวัติ commit สำหรับ record นี้" })
            : h("ul", { className: "history-list" }, state.history.map((c) => h("li", { className: "history-item" },
                h("span", { className: "mono muted", text: c.sha || "—" }),
                h("span", { className: "mono muted", text: c.date || "—" }),
                h("span", { className: "wrap", text: c.subject || "—" })
              )))
    );

    const kvRows = [
      ["id", h("span", { className: "mono", text: rec.id })],
      ["layer", layerBadge(rec.layer)],
      ["scope", h("span", { className: "mono", text: rec.scope || "—" })],
      ["status", h("span", { className: "tag", text: rec.status || "—" })],
      ["sensitivity", h("span", { className: `tag${rec.private ? " tag-amber" : ""}`, text: rec.sensitivity || "—" })],
      ["source", h("span", { className: "mono", text: rec.source || "—" })],
      ["created", rec.created || "—"], ["last_used", rec.last_used || "—"],
      ["expires", rec.expires || "—"], ["reviewed_at", rec.reviewed_at || "—"],
      ["confidence", rec.confidence ?? "—"], ["uses (cite)", fmtNum(rec.uses)],
      ["share", fmtShare(rec.share)], ["last_injected", fmtDateTime(rec.last_injected)],
      ["tags", Array.isArray(rec.tags) && rec.tags.length ? rec.tags.join(", ") : "—"],
      ...Object.entries(front).map(([k, v]) => [k, fmtFront(v)]),
    ];

    rootEl.appendChild(h("div", { className: "detail-page" },
      h("div", { className: "page-header" },
        h("div", null,
          h("div", { className: "detail-meta-row" },
            h("a", { href: "#/browse", className: "btn btn-ghost btn-sm", text: "← Browse" }),
            layerBadge(rec.layer), h("span", { className: "mono", text: rec.id }),
            reasons.map((r) => h("span", { className: "tag tag-amber", text: reasonLabel(r) }))
          ),
          h("h1", { className: "detail-title", text: state.revealed?.title || recordTitle(rec) })
        ),
        reasons.length ? h("a", { href: inboxHref(rec.id, inboxReason), className: "btn btn-primary", text: "จัดการใน Inbox" }) : null
      ),
      h("div", { className: "detail-grid" },
        h("div", { className: "inbox-detail" },
          bodySection,
          h("section", { className: "card" },
            h("h2", { className: "section-label", text: `ถูกเลือกแยกตาม agent (${fmtNum(rec.injections)} / ${fmtNum(rec.recalls)} recalls · ${fmtNum(rec.window_days)} วัน)` }),
            renderAgentBars(rec.by_agent)
          ),
          h("section", { className: "card" },
            h("h2", { className: "section-label", text: "ความเชื่อมโยง supersede" }),
            h("div", { className: "kv-grid" },
              h("span", { className: "kv-key", text: "supersedes" }), h("div", { className: "kv-val" }, renderLinks(rec.supersedes)),
              h("span", { className: "kv-key", text: "superseded_by" }), h("div", { className: "kv-val" }, renderLinks(rec.superseded_by))
            )
          ),
          historySection
        ),
        h("aside", { className: "card" },
          h("h2", { className: "section-label", text: "metadata" }),
          h("div", { className: "kv-grid" }, kvRows.flatMap(([k, v]) => [
            h("span", { className: "kv-key mono", text: k }),
            h("span", { className: "kv-val" }, v),
          ]))
        )
      )
    ));
  }

  return {
    mount(el, _q, id) { rootEl = el; loadRecord(id); },
    unmount() { if (ctrl) ctrl.abort(); if (histCtrl) histCtrl.abort(); seq++; state.revealed = null; rootEl = null; },
  };
}
