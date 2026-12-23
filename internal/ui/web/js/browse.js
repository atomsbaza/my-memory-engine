import { apiRequest, buildQuery, isAbortError } from "./api.js";
import { clear, fmtNum, fmtShare, h, layerBadge, recordHref, recordTitle, renderEmpty, renderError, renderLoading } from "./dom.js";

const PAGE_SIZE = 50;

export function createBrowseView(ctx) {
  const state = { q: "", layer: [], scope: [], source: [], status: ["active"], offset: 0, items: [], total: 0, facets: {}, loading: false, error: "" };
  let seq = 0, ctrl = null, rootEl = null;
  const isActiveView = () => Boolean(rootEl && rootEl.isConnected);

  function syncUrl() {
    const qs = buildQuery({ q: state.q, layer: state.layer, scope: state.scope, source: state.source, status: state.status.length ? state.status : "all" });
    const nextHash = `#/browse${qs}`;
    if (window.location.hash !== nextHash) window.history.replaceState(null, "", `${window.location.pathname}${window.location.search}${nextHash}`);
  }

  async function loadRecords() {
    if (ctrl) ctrl.abort();
    const nextCtrl = (ctrl = new AbortController());
    const mySeq = ++seq;
    state.loading = true; state.error = ""; render();
    const qs = buildQuery({
      q: state.q, layer: state.layer, scope: state.scope, source: state.source,
      status: state.status.length ? state.status : ["all"], limit: PAGE_SIZE, offset: state.offset,
    });
    try {
      const data = await apiRequest(`/api/records${qs}`, { signal: nextCtrl.signal });
      if (mySeq !== seq || !isActiveView()) return;
      state.items = Array.isArray(data.items) ? data.items : [];
      state.total = Number(data.total || 0);
      state.facets = data.facets || {};
      ctx.setScopeSuggestions(Object.keys(state.facets.scope || {}));
      state.loading = false;
      render();
    } catch (err) {
      if (isAbortError(err) || mySeq !== seq || !isActiveView()) return;
      state.loading = false; state.error = err.message || "โหลดรายการ record ไม่สำเร็จ"; render();
    }
  }

  function toggleFacet(key, value) {
    const list = state[key];
    const idx = list.indexOf(value);
    if (idx >= 0) list.splice(idx, 1); else list.push(value);
    state.offset = 0; syncUrl(); loadRecords();
  }

  function renderFacetGroup(key, title) {
    let entries = Object.entries(state.facets[key] || {});
    if (key === "status") entries = entries.filter(([name]) => name !== "archived");
    entries.sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
    if (!entries.length) {
      return h("div", { className: "facet-group" }, h("h3", { className: "facet-title", text: title }), h("span", { className: "muted", text: "—" }));
    }
    return h("div", { className: "facet-group" },
      h("h3", { className: "facet-title", text: title }),
      entries.map(([name, count]) => h("label", { className: "facet-option" },
        h("span", { className: "facet-option-left" },
          h("input", { type: "checkbox", checked: state[key].includes(name), onChange: () => toggleFacet(key, name) }),
          h("span", { className: `facet-option-label${key === "scope" || key === "source" ? " mono" : ""}`, text: name })
        ),
        h("span", { className: "facet-count", text: fmtNum(count) })
      ))
    );
  }

  const hasAnyFilter = () => Boolean(state.q || state.layer.length || state.scope.length || state.source.length || !(state.status.length === 1 && state.status[0] === "active"));
  function resetFilters() {
    state.q = ""; state.layer = []; state.scope = []; state.source = []; state.status = ["active"]; state.offset = 0;
    ctx.setGlobalSearch(""); syncUrl(); loadRecords();
  }

  function renderTable() {
    if (state.loading) return renderLoading("กำลังค้นหาความจำ…");
    if (state.error) return renderError("โหลดรายการไม่สำเร็จ", state.error, loadRecords);
    if (!state.items.length) {
      return renderEmpty("ไม่พบ record ที่ตรงเงื่อนไข", "ลองลบคำค้นหรือล้างตัวกรองด้านซ้าย",
        hasAnyFilter() ? h("button", { type: "button", className: "btn", text: "ล้างตัวกรอง", onClick: resetFilters }) : null);
    }
    return h("div", { className: "table-wrap" },
      h("table", { className: "data-table" },
        h("thead", null, h("tr", null,
          h("th", { text: "id" }), h("th", { text: "layer" }), h("th", { text: "title / source" }),
          h("th", { text: "scope" }), h("th", { text: "status" }),
          h("th", { className: "num", text: "inject 30 วัน" }), h("th", { className: "num", text: "cite" })
        )),
        h("tbody", null, state.items.map((rec) => h("tr", null,
          h("td", null, h("a", { href: recordHref(rec.id), className: "mono", text: rec.id })),
          h("td", null, layerBadge(rec.layer)),
          h("td", { className: "cell-title" },
            h("a", { href: recordHref(rec.id), text: recordTitle(rec) }),
            h("div", { className: "cell-sub" }, h("span", { className: "mono", text: rec.source || "—" }),
              rec.private ? " · " : null, rec.private ? h("span", { className: "tag tag-amber", text: "private" }) : null)
          ),
          h("td", { className: "mono cell-scope", text: rec.scope || "—" }),
          h("td", null, h("span", { className: `tag${rec.status === "active" ? " tag-ok" : ""}`, text: rec.status || "—" })),
          h("td", { className: "num" }, h("div", { text: fmtNum(rec.injections) }), h("div", { className: "cell-sub", text: fmtShare(rec.share) })),
          h("td", { className: "num", text: fmtNum(rec.uses) })
        )))
      )
    );
  }

  function render() {
    if (!rootEl) return;
    clear(rootEl);
    const start = state.total ? state.offset + 1 : 0;
    const end = Math.min(state.total, state.offset + state.items.length);
    const facetsCard = h("aside", { className: "card facets-panel", "aria-label": "ตัวกรอง" },
      h("div", { className: "page-header" },
        h("h2", { className: "facet-title", text: "ตัวกรอง" }),
        hasAnyFilter() ? h("button", { type: "button", className: "btn btn-ghost btn-sm", text: "ล้าง", onClick: resetFilters }) : null
      ),
      renderFacetGroup("layer", "layer"), renderFacetGroup("scope", "scope"),
      renderFacetGroup("source", "source"), renderFacetGroup("status", "status"),
      h("span", { className: "field-hint", text: "ไม่แสดง status archived ตามข้อจำกัดของ store (ไม่เลือก status = แสดงทั้งหมด)" })
    );
    const mainCol = h("div", { className: "browse-main" },
      h("div", { className: "browse-toolbar" },
        h("div", null, h("h1", { className: "page-title", text: "Browse" }),
          state.q ? h("span", { className: "muted", text: `ค้นหา: "${state.q}"` }) : null),
        h("span", { className: "muted", text: `แสดง ${fmtNum(start)}–${fmtNum(end)} จาก ${fmtNum(state.total)} records` })
      ),
      renderTable(),
      state.total > 0 ? h("div", { className: "pagination" },
        h("span", { text: `หน้า ${fmtNum(Math.floor(state.offset / PAGE_SIZE) + 1)} / ${fmtNum(Math.max(1, Math.ceil(state.total / PAGE_SIZE)))}` }),
        h("div", { className: "action-bar" },
          h("button", { type: "button", className: "btn btn-sm", disabled: state.offset <= 0 || state.loading, text: "ก่อนหน้า",
            onClick: () => { state.offset = Math.max(0, state.offset - PAGE_SIZE); loadRecords(); } }),
          h("button", { type: "button", className: "btn btn-sm", disabled: state.offset + PAGE_SIZE >= state.total || state.loading, text: "ถัดไป",
            onClick: () => { state.offset += PAGE_SIZE; loadRecords(); } })
        )
      ) : null
    );
    rootEl.appendChild(h("div", { className: "browse-layout" }, facetsCard, mainCol));
  }

  return {
    mount(el, queryParams) {
      rootEl = el;
      state.q = queryParams.get("q") || "";
      state.layer = queryParams.getAll("layer");
      state.scope = queryParams.getAll("scope");
      state.source = queryParams.getAll("source");
      const statusAll = queryParams.getAll("status").filter((s) => s !== "archived");
      state.status = statusAll.includes("all") ? [] : (statusAll.length ? statusAll : ["active"]);
      state.offset = 0;
      ctx.setGlobalSearch(state.q);
      loadRecords();
    },
    unmount() { if (ctrl) ctrl.abort(); rootEl = null; },
  };
}
