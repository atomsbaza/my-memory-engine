export const LAYERS = new Set(["rule", "project", "lesson", "decision", "handoff", "knowledge"]);

export const REASON_META = {
  expired: "หมดอายุแล้ว",
  over_injected: "ถูก inject บ่อยผิดปกติ",
  never_injected: "ไม่เคยถูก inject",
  no_evidence: "ไม่มี evidence",
};

export const ACTION_LABELS = {
  keep: "เก็บไว้",
  cite: "Cite",
  archive: "Archive",
  supersede: "Supersede",
  scope: "เปลี่ยน scope",
};

export const CUT_REASON_LABELS = {
  below_threshold: "คะแนนต่ำกว่า threshold",
  over_limit: "เกิน limit หลังจัดอันดับรวม (fused rank)",
};

export function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  if (attrs) {
    for (const [key, val] of Object.entries(attrs)) {
      if (val === undefined || val === null || val === false) continue;
      if (key === "className") el.className = val;
      else if (key === "text") el.textContent = String(val);
      else if (key === "checked" || key === "value" || key === "disabled") el[key] = key === "value" ? String(val) : Boolean(val);
      else if (key === "dataset") {
        for (const [dk, dv] of Object.entries(val)) {
          if (dv !== undefined && dv !== null) el.dataset[dk] = String(dv);
        }
      } else if (key.startsWith("on") && typeof val === "function") el.addEventListener(key.slice(2).toLowerCase(), val);
      else if (val === true) el.setAttribute(key, "");
      else el.setAttribute(key, String(val));
    }
  }
  appendChildren(el, children);
  return el;
}

export function appendChildren(parent, children) {
  for (const child of children) {
    if (child === undefined || child === null || child === false) continue;
    if (Array.isArray(child)) appendChildren(parent, child);
    else if (child instanceof Node) parent.appendChild(child);
    else parent.appendChild(document.createTextNode(String(child)));
  }
}

export const clear = (el) => el.replaceChildren();
export const safeIdPath = (id) => encodeURIComponent(String(id || ""));
export const recordHref = (id) => `#/record/${safeIdPath(id)}`;
export const inboxHref = (id, reason) => {
  const sp = new URLSearchParams();
  if (reason) sp.set("reason", reason);
  if (id) sp.set("item", id);
  const qs = sp.toString();
  return qs ? `#/inbox?${qs}` : "#/inbox";
};
export const recordTitle = (rec) => (rec && rec.title && String(rec.title).trim()) ? String(rec.title) : "(ซ่อน title)";
export const reasonLabel = (reason) => REASON_META[reason] || reason;
export const actionLabel = (action) => ACTION_LABELS[action] || action;

export function layerBadge(layer) {
  const safe = LAYERS.has(layer) ? layer : "unknown";
  return h("span", { className: `layer-badge layer-${safe}` },
    h("span", { className: "layer-square", "aria-hidden": "true" }),
    h("span", { text: layer || "—" })
  );
}

export function fmtNum(n) {
  return (n === null || n === undefined || Number.isNaN(Number(n))) ? "—" : Number(n).toLocaleString("en-US");
}

export function fmtShare(share) {
  return (share === null || share === undefined || Number.isNaN(Number(share))) ? "—" : `${(Number(share) * 100).toFixed(1)}%`;
}

export function fmtScore(val) {
  if (val === null || val === undefined || Number.isNaN(Number(val))) return "0";
  const num = Number(val);
  return Number.isInteger(num) ? String(num) : num.toFixed(2).replace(/\.?0+$/, "");
}

// Calendar days between a front-matter date and today here. Both are counted
// at midnight UTC, so neither the timezone nor a clock change moves the result.
export function daysSince(dateStr) {
  const date = Date.parse(String(dateStr || "").slice(0, 10));
  if (Number.isNaN(date)) return null;
  const now = new Date();
  return Math.round((Date.UTC(now.getFullYear(), now.getMonth(), now.getDate()) - date) / 86400000);
}

export function fmtDateTime(str) {
  if (!str) return "—";
  return Number.isNaN(new Date(str).getTime()) ? String(str) : str.slice(0, 16).replace("T", " ");
}

export const renderLoading = (text = "กำลังโหลดข้อมูล…") =>
  h("div", { className: "state-box", role: "status" }, h("p", { className: "state-text", text }));

export const renderEmpty = (title, text, actionEl) =>
  h("div", { className: "state-box" },
    h("h2", { className: "state-title", text: title }),
    text ? h("p", { className: "state-text", text }) : null,
    actionEl || null
  );

export const renderError = (title, message, onRetry) =>
  h("div", { className: "state-box", role: "alert" },
    h("h2", { className: "state-title", text: title }),
    h("p", { className: "state-text wrap", text: message || "เกิดข้อผิดพลาด" }),
    onRetry ? h("button", { type: "button", className: "btn", text: "ลองใหม่", onClick: onRetry }) : null
  );

export function renderAgentBars(byAgent) {
  const entries = Object.entries(byAgent || {}).sort((a, b) => b[1] - a[1]);
  if (!entries.length) return h("p", { className: "muted", text: "ไม่มีข้อมูลการถูกเลือกแยกตาม agent" });
  const maxVal = Math.max(...entries.map(([, c]) => Number(c) || 0), 1);
  return h("div", { className: "agent-list" }, entries.map(([agent, count]) => {
    const fill = h("div", { className: "bar-fill" });
    fill.style.width = `${Math.max(0, Math.min(100, ((Number(count) || 0) / maxVal) * 100))}%`;
    return h("div", { className: "agent-row" },
      h("span", { className: "mono wrap", text: agent }),
      h("div", { className: "bar-track" }, fill),
      h("span", { className: "agent-count", text: fmtNum(count) })
    );
  }));
}
