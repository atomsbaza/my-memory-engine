import { apiRequest, isAbortError } from "./api.js";
import { CUT_REASON_LABELS, clear, fmtDateTime, fmtNum, fmtScore, h, layerBadge, recordHref, recordTitle, renderEmpty, renderError, renderLoading } from "./dom.js";

const SMALL_PART_THRESHOLD = 0.5;

export function createRecallView(ctx) {
  const state = { prompt: "", scope: "", result: null, running: false, error: "", showAllParts: false, sessions: [], sessionsLoading: false, sessionsError: "" };
  let recallSeq = 0, sessionsSeq = 0, recallCtrl = null, sessionsCtrl = null, rootEl = null;
  const isActiveView = () => Boolean(rootEl && rootEl.isConnected);

  async function loadSessions() {
    if (sessionsCtrl) sessionsCtrl.abort();
    const ctrl = (sessionsCtrl = new AbortController());
    const seq = ++sessionsSeq;
    state.sessionsLoading = true; state.sessionsError = ""; render();
    try {
      const data = await apiRequest("/api/sessions?limit=30", { signal: ctrl.signal });
      if (seq !== sessionsSeq || !isActiveView()) return;
      state.sessions = Array.isArray(data.items) ? data.items : [];
      state.sessionsLoading = false; render();
    } catch (err) {
      if (isAbortError(err) || seq !== sessionsSeq || !isActiveView()) return;
      state.sessionsLoading = false; state.sessionsError = err.message || "โหลดรายการ session ไม่สำเร็จ"; render();
    }
  }

  async function runRecall(promptVal = state.prompt, scopeVal = state.scope) {
    state.prompt = promptVal; state.scope = scopeVal;
    if (!state.prompt.trim()) { state.error = "กรุณาพิมพ์ prompt ก่อนทดลอง recall"; render(); return; }
    if (recallCtrl) recallCtrl.abort();
    const ctrl = (recallCtrl = new AbortController());
    const seq = ++recallSeq;
    state.running = true; state.error = ""; render();
    try {
      const res = await apiRequest("/api/recall", { method: "POST", body: { prompt: state.prompt, scope: state.scope }, signal: ctrl.signal });
      if (seq !== recallSeq || !isActiveView()) return;
      state.result = res; state.running = false;
      ctx.announce(`Recall เสร็จสิ้น ถูกเลือก ${fmtNum((res.picked || []).length)} รายการ`);
      render();
    } catch (err) {
      if (isAbortError(err) || seq !== recallSeq || !isActiveView()) return;
      state.running = false; state.error = err.message || "เรียก recall ไม่สำเร็จ"; render();
    }
  }

  function computePartColumns(rows) {
    const names = [], seen = new Set(), maxAbs = new Map();
    for (const row of rows) {
      for (const p of row.parts || []) {
        const name = String(p.name);
        if (!seen.has(name)) { seen.add(name); names.push(name); }
        const abs = Math.abs(Number(p.value) || 0);
        if (abs > (maxAbs.get(name) || 0)) maxAbs.set(name, abs);
      }
    }
    if (state.showAllParts) return { mainCols: names, groupedCols: [] };
    const mainCols = [], groupedCols = [];
    for (const name of names) ((maxAbs.get(name) || 0) >= SMALL_PART_THRESHOLD ? mainCols : groupedCols).push(name);
    return mainCols.length ? { mainCols, groupedCols } : { mainCols: names, groupedCols: [] };
  }

  function renderScoreTable(rows, isOthers) {
    const { mainCols, groupedCols } = computePartColumns(rows);
    return h("div", { className: "table-wrap" },
      h("table", { className: "data-table" },
        h("thead", null, h("tr", null,
          h("th", { text: "record" }), h("th", { text: "layer" }), h("th", { className: "num", text: "score" }),
          mainCols.map((name) => h("th", { className: "num mono", text: name })),
          groupedCols.length ? h("th", { className: "num", text: `อื่นๆ (${groupedCols.length})` }) : null,
          h("th", { className: "num", text: "decay" }),
          h("th", { text: isOthers ? "เหตุผลที่ไม่ถูกเลือก" : "rendered" })
        )),
        h("tbody", null, rows.map((row) => {
          const vals = new Map((row.parts || []).map((p) => [String(p.name), Number(p.value) || 0]));
          const groupedSum = groupedCols.reduce((a, k) => a + (vals.get(k) || 0), 0);
          const rawSum = (row.parts || []).reduce((a, p) => a + (Number(p.value) || 0), 0);
          const rCls = row.rendered === "full" ? "tag-ok" : (row.rendered === "partial" ? "tag-amber" : "");
          return h("tr", null,
            h("td", { className: "cell-title" },
              h("a", { href: recordHref(row.id), text: recordTitle(row) }),
              h("div", { className: "cell-sub mono", text: `${row.id} · ${row.scope || "—"}` }),
              h("details", { className: "parts-details" },
                h("summary", { text: `ดู parts ทั้งหมด (${(row.parts || []).length})` }),
                h("div", { className: "parts-grid" }, (row.parts || []).map((p) => h("span", { className: "tag mono", text: `${p.name}: ${fmtScore(p.value)}` }))),
                h("p", { className: "cell-sub", text: `(${fmtScore(rawSum)}) × decay ${fmtScore(row.decay)} = ${fmtScore(row.score)}` })
              )
            ),
            h("td", null, layerBadge(row.layer)),
            h("td", { className: "num" }, h("strong", { text: fmtScore(row.score) })),
            mainCols.map((name) => h("td", { className: "num", text: fmtScore(vals.get(name) || 0) })),
            groupedCols.length ? h("td", { className: "num", text: fmtScore(groupedSum) }) : null,
            h("td", { className: "num", text: fmtScore(row.decay) }),
            h("td", null, isOthers
              ? h("span", { className: `tag${row.cut_reason === "over_limit" ? " tag-amber" : ""}`, text: CUT_REASON_LABELS[row.cut_reason] || row.cut_reason || "—" })
              : h("span", { className: `tag ${rCls}`, text: row.rendered || "—" }))
          );
        }))
      )
    );
  }

  function renderResult() {
    if (state.running) return renderLoading("กำลังจำลอง recall…");
    if (state.error) return renderError("จำลอง recall ไม่สำเร็จ", state.error, () => runRecall());
    const res = state.result;
    if (!res) return renderEmpty("ยังไม่ได้รัน recall", "กรอก prompt ด้านบน หรือกด Replay จากรายการ sessions ด้านล่าง");
    const picked = Array.isArray(res.picked) ? res.picked : [];
    const others = Array.isArray(res.others) ? res.others : [];
    const usedChars = Number(res.used_chars || 0), budgetChars = Number(res.budget_chars || 1);
    const hasOverLimit = others.some((row) => row.cut_reason === "over_limit");
    const hasParts = [...picked, ...others].some((r) => (r.parts || []).length > 0);

    return h("div", { className: "inbox-detail" },
      res.too_short ? h("div", { className: "amber-panel" },
        h("strong", { className: "amber-title", text: "Prompt สั้นเกินไป" }),
        h("p", { text: "hook ต้องมีอย่างน้อย 2 content tokens จึงจะเลือกความจำ" })
      ) : null,
      h("div", { className: "card inbox-detail" },
        h("div", { className: "recall-meta-row" },
          h("span", { className: `tag${res.dense === "on" ? " tag-ok" : (res.dense === "skipped_remote" ? " tag-amber" : "")}`, text: `dense: ${res.dense || "off"}` }),
          h("span", { className: `tag${res.indexed ? " tag-ok" : " tag-amber"}`, text: res.indexed ? "indexed" : "ยังไม่มี index" }),
          h("span", { className: "tag mono", text: `threshold: ${fmtScore(res.threshold)}` }),
          h("span", { className: "tag mono", text: `limit: ${fmtNum(res.limit)}` }),
          hasParts ? h("button", { type: "button", className: "btn btn-sm",
            text: state.showAllParts ? "ยุบส่วนคะแนนเล็ก/ศูนย์" : "แสดงทุกคอลัมน์คะแนน",
            onClick: () => { state.showAllParts = !state.showAllParts; render(); } }) : null
        ),
        h("div", { className: "budget-row" },
          h("div", { className: "budget-label" },
            h("span", { text: "งบตัวอักษร (character budget)" }),
            h("span", { className: "mono", text: `${fmtNum(usedChars)} / ${fmtNum(budgetChars)} chars` })
          ),
          h("progress", { className: "progress-bar", max: String(Math.max(1, budgetChars)), value: String(Math.min(budgetChars, usedChars)), "aria-label": "งบตัวอักษรที่ใช้" })
        ),
        h("details", null,
          h("summary", { text: "ดูข้อความที่ถูก render จริง (rendered_text)" }),
          h("pre", { className: "rendered-pre", text: res.rendered_text || "(ว่าง)" })
        )
      ),
      h("section", { className: "inbox-detail" },
        h("h2", { className: "page-title", text: `ถูกเลือก (${fmtNum(picked.length)})` }),
        picked.length ? renderScoreTable(picked, false) : renderEmpty("ไม่มี record ที่ถูกเลือก", "ลองปรับ prompt หรือตรวจดูรายการไม่ถูกเลือกด้านล่าง")
      ),
      h("section", { className: "inbox-detail" },
        h("h2", { className: "page-title", text: `ไม่ถูกเลือก (${fmtNum(others.length)})` }),
        hasOverLimit ? h("div", { className: "amber-panel" },
          h("strong", { className: "amber-title", text: "หมายเหตุเรื่องลำดับคะแนน" }),
          h("p", { text: "แต่ละ layer ถูกตัดตาม fused rank ดังนั้น record ที่ระบุว่า over_limit อาจมีคะแนนรวมสูงกว่า record ที่ถูกเลือกได้" })
        ) : null,
        others.length ? renderScoreTable(others, true) : h("p", { className: "muted", text: "ไม่มี record ใกล้เคียงที่ไม่ถูกเลือก" })
      )
    );
  }

  function renderSessions() {
    if (state.sessionsLoading) return renderLoading("กำลังโหลดรายการ sessions…");
    if (state.sessionsError) return renderError("โหลด sessions ไม่สำเร็จ", state.sessionsError, loadSessions);
    if (!state.sessions.length) return renderEmpty("ยังไม่มี recall log", "เมื่อ hook ทำงานและเลือกความจำ รายการจะปรากฏที่นี่");
    return h("div", { className: "session-list" }, state.sessions.map((s) => h("article", { className: "session-card" },
      h("div", { className: "session-head" },
        h("div", { className: "recall-meta-row" },
          h("span", { className: "mono", text: fmtDateTime(s.time) }),
          h("span", { className: "tag", text: s.agent || "—" }),
          s.scope ? h("span", { className: "tag mono", text: s.scope }) : h("span", { className: "muted", text: "scope ว่าง" })
        ),
        h("button", { type: "button", className: "btn btn-sm", text: "Replay", onClick: () => runRecall(s.prompt || "", s.scope || "") })
      ),
      h("p", { className: "session-prompt", text: s.prompt || "(ไม่มีข้อความ prompt)" }),
      h("div", { className: "session-records" },
        h("span", { className: "muted", text: "ถูกเลือก:" }),
        (s.records || []).map((rec) => rec.exists
          ? h("a", { href: recordHref(rec.id), className: "tag", text: `${rec.id} (${fmtScore(rec.score)})` })
          : h("span", { className: "tag", text: `${rec.id} (${fmtScore(rec.score)} · ไม่พบแล้ว)` }))
      )
    )));
  }

  function render() {
    if (!rootEl) return;
    clear(rootEl);
    const promptInput = h("textarea", { id: "recall-prompt", className: "textarea", placeholder: "พิมพ์ prompt เพื่อดูว่า hook จะเลือกความจำใด…", onInput: (e) => { state.prompt = e.target.value; } });
    promptInput.value = state.prompt;
    const scopeInput = h("input", { id: "recall-scope", className: "input mono", type: "text", placeholder: "(ว่าง = เหมือน hook)", onInput: (e) => { state.scope = e.target.value; } });
    scopeInput.value = state.scope;

    rootEl.appendChild(h("div", { className: "recall-page" },
      h("div", { className: "page-header" },
        h("h1", { className: "page-title", text: "Recall Inspector" }),
        h("span", { className: "muted", text: "โหมดอ่านอย่างเดียว ไม่บันทึก log และไม่แก้ last_used" })
      ),
      h("form", { className: "card recall-form-grid", onSubmit: (e) => { e.preventDefault(); runRecall(promptInput.value, scopeInput.value); } },
        h("label", { className: "field", for: "recall-prompt" }, h("span", { className: "field-label", text: "Prompt (ใช้ 1,000 ตัวอักษรแรกเหมือน hook)" }), promptInput),
        h("label", { className: "field", for: "recall-scope" }, h("span", { className: "field-label", text: "Scope" }), scopeInput),
        h("button", { type: "submit", className: "btn btn-primary", disabled: state.running, text: state.running ? "กำลังรัน…" : "รัน Recall" })
      ),
      renderResult(),
      h("section", { className: "inbox-detail" },
        h("h2", { className: "page-title", text: "Sessions ล่าสุด (รายการที่ถูกเลือก)" }),
        h("p", { className: "muted", text: "log เก็บ prompt แค่ 120 ตัวอักษรแรก Replay จึงอาจได้ผลต่างจากครั้งจริง · แสดง record ที่ถูกเลือกในรอบนั้นเท่านั้น — ไม่ยืนยันว่าอยู่ใน character budget ครบทุกตัว" }),
        renderSessions()
      )
    ));
  }

  return {
    mount(el) { rootEl = el; render(); loadSessions(); },
    unmount() { if (recallCtrl) recallCtrl.abort(); if (sessionsCtrl) sessionsCtrl.abort(); state.running = false; rootEl = null; },
  };
}
