const TOKEN_KEY = "mem_ui_token";
let memoryToken = "";
let onUnauthorized = null;
let onNetworkError = null;

export class ApiError extends Error {
  constructor(status, code, message) {
    super(message || `HTTP ${status}`);
    this.name = "ApiError";
    this.status = status;
    this.code = code || "internal";
  }
}

export function setAuthHandlers({ unauthorized, networkError }) {
  onUnauthorized = unauthorized || null;
  onNetworkError = networkError || null;
}

export function readStoredToken() {
  if (memoryToken) return memoryToken;
  try { memoryToken = window.sessionStorage.getItem(TOKEN_KEY) || ""; } catch { memoryToken = ""; }
  return memoryToken;
}

export function saveToken(token) {
  memoryToken = token || "";
  try {
    if (memoryToken) window.sessionStorage.setItem(TOKEN_KEY, memoryToken);
    else window.sessionStorage.removeItem(TOKEN_KEY);
  } catch { /* sessionStorage unavailable; keep in-memory copy */ }
}

export function clearToken() { saveToken(""); }

export function extractFragmentCode() {
  const hash = window.location.hash || "";
  if (!hash.startsWith("#")) return "";
  const raw = hash.slice(1);
  if (raw.startsWith("/")) return "";
  return new URLSearchParams(raw).get("code") || "";
}

export async function bootstrapSession() {
  const code = extractFragmentCode();
  if (code) {
    window.history.replaceState(null, "", `${window.location.pathname}${window.location.search}#/inbox`);
    const res = await exchangeCode(code);
    saveToken(res.token);
    return true;
  }
  return Boolean(readStoredToken());
}

async function exchangeCode(code) {
  let response;
  try {
    response = await fetch("/api/session", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ code }),
      cache: "no-store",
    });
  } catch (err) {
    if (onNetworkError) onNetworkError(err);
    throw err;
  }
  const data = await parseJsonSafe(response);
  if (!response.ok) {
    const apiErr = toApiError(response.status, data);
    if (apiErr.status === 401 && onUnauthorized) onUnauthorized(apiErr);
    throw apiErr;
  }
  if (!data || typeof data.token !== "string" || !data.token) {
    throw new ApiError(500, "internal", "ไม่ได้รับ session token");
  }
  return data;
}

export async function apiRequest(path, { method = "GET", body, signal } = {}) {
  const token = readStoredToken();
  if (!token) {
    const err = new ApiError(401, "unauthorized", "ไม่มี session token");
    if (onUnauthorized) onUnauthorized(err);
    throw err;
  }
  const headers = { Authorization: `Bearer ${token}` };
  let payload;
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    payload = JSON.stringify(body);
  }
  let response;
  try {
    response = await fetch(path, { method, headers, body: payload, signal, cache: "no-store" });
  } catch (err) {
    if (err && err.name === "AbortError") throw err;
    if (onNetworkError) onNetworkError(err);
    throw new ApiError(0, "network_error", "ไม่สามารถเชื่อมต่อเซิร์ฟเวอร์ได้");
  }
  const data = await parseJsonSafe(response);
  if (!response.ok) {
    const apiErr = toApiError(response.status, data);
    if (apiErr.status === 401) {
      clearToken();
      if (onUnauthorized) onUnauthorized(apiErr);
    }
    throw apiErr;
  }
  return data;
}

async function parseJsonSafe(response) {
  const text = await response.text();
  if (!text) return null;
  try { return JSON.parse(text); } catch { return null; }
}

function toApiError(status, data) {
  const errObj = data && typeof data === "object" && data.error && typeof data.error === "object" ? data.error : null;
  return new ApiError(
    status,
    errObj && typeof errObj.code === "string" ? errObj.code : "internal",
    errObj && typeof errObj.message === "string" ? errObj.message : `HTTP ${status}`
  );
}

export const isAbortError = (err) => Boolean(err && err.name === "AbortError");

export function buildQuery(params) {
  const sp = new URLSearchParams();
  for (const [key, value] of Object.entries(params || {})) {
    if (Array.isArray(value)) {
      for (const v of value) {
        if (v !== undefined && v !== null && v !== "") sp.append(key, String(v));
      }
    } else if (value !== undefined && value !== null && value !== "") {
      sp.set(key, String(value));
    }
  }
  const qs = sp.toString();
  return qs ? `?${qs}` : "";
}
