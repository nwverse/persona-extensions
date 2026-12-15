// Personal Profile — Privileged Rich WebUI v2 Workbench
// Approved Titanium-Minimal (Apple Card + macOS Passwords) single-canvas workspace.
// Zero external dependencies, pure DOM construction, memory-only ephemeral state.

import {
  copyText,
  invokeAction,
  queryOverview,
  queryRecord,
  subscribeInvalidate,
  subscribeTheme,
} from "./bridge.js";
import { createI18n, htmlLangForLocale } from "./i18n.js";
import { createIcon, templateIconName } from "./icons.js";

const appRoot = document.getElementById("app");
const sheetRoot = document.getElementById("sheet-root");
const toastRoot = document.getElementById("toast-root");

const MONO_FIELD_KEYS = new Set([
  "phone",
  "alt_phone",
  "company_phone",
  "emergency_contact_phone",
  "postal_code",
  "tax_id",
  "bank_account",
  "card_number",
  "doc_number",
  "account_number",
  "issue_date",
  "expiry_date",
  "birthday",
]);

const MULTILINE_FIELD_KEYS = new Set([
  "entries",
  "detail",
  "company_address",
  "address",
  "note",
  "allergies",
  "medical_notes",
]);

const DATE_FIELD_KEYS = new Set(["issue_date", "expiry_date", "birthday"]);

const QUICK_START_TEMPLATES = [
  "address",
  "invoice",
  "document",
  "bank_card",
  "emergency_health",
  "custom",
];

const ADDRESS_DEFAULT_COPY_FIELDS = [
  "recipient",
  "phone",
  "province",
  "city",
  "district",
  "detail",
];

const state = {
  loading: true,
  loadError: "",
  overview: null,
  inspectorId: "", // Record ID currently shown in the slide-over Inspector drawer
  recordLoading: false,
  record: null,
  recordCache: new Map(), // Ephemeral masked record cache; cleared on lock/invalidate/reload
  revealedRecordId: "",
  revealedFields: null, // Ephemeral in-memory map only; cleared on close/switch/lock/invalidate
  selectMode: false,
  selectRecordId: "",
  selectedFields: [],
  search: "",
  filter: "all", // "all" | "pinned" | template_id
  busyAction: "",
  copiedKey: "",
  pendingCopy: null, // { text, label } fallback for strict single-gesture hosts
  protectedCopy: null, // { label, expiresAt, totalSeconds }
  drawer: null, // Active modal form: { kind: "mycard" | "record" | "sensitivity" | "subjects" | "security", ... }
  theme: { dark: false, vars: {} },
  unlockError: "",
  unlockPass: "",
  unlockVisible: false,
};

let copiedResetTimer = null;
let protectedTicker = null;
let pendingCopyTimer = null;
let toastTimer = null;
let loadSeq = 0;
let recordSeq = 0;
let renderedInspectorId = "";
let renderedDrawerKind = "";

function t() {
  return createI18n(state.overview?.locale || "zh-Hans");
}

function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined && text !== null) node.textContent = String(text);
  return node;
}

function clearEphemeralSecrets() {
  state.revealedRecordId = "";
  state.revealedFields = null;
  state.pendingCopy = null;
  state.unlockPass = "";
  state.recordCache.clear();
  if (pendingCopyTimer) {
    clearTimeout(pendingCopyTimer);
    pendingCopyTimer = null;
  }
}

function exitSelectMode() {
  state.selectMode = false;
  state.selectRecordId = "";
  state.selectedFields = [];
}

function savedCopyPreference(templateId) {
  const pref = state.overview?.copy_preferences?.[templateId];
  return Array.isArray(pref) && pref.length > 0 ? pref : null;
}

function arraysEqual(a, b) {
  if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false;
  for (let i = 0; i < a.length; i += 1) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function resolveOrderedSelection(allKeys, selectedSet, savedPref) {
  const out = [];
  const seen = new Set();
  if (Array.isArray(savedPref)) {
    for (const key of savedPref) {
      if (selectedSet.has(key) && !seen.has(key)) {
        out.push(key);
        seen.add(key);
      }
    }
  }
  for (const key of allKeys) {
    if (selectedSet.has(key) && !seen.has(key)) {
      out.push(key);
      seen.add(key);
    }
  }
  return out;
}

function addressTemplateFields() {
  const s = t();
  const tpl = (state.overview?.templates || []).find((item) => item.id === "address");
  if (tpl && Array.isArray(tpl.fields) && tpl.fields.length > 0) {
    return tpl.fields.map((f) => ({ key: f.key, label: f.label }));
  }
  return [
    { key: "recipient", label: s.addrFieldRecipient },
    { key: "phone", label: s.addrFieldPhone },
    { key: "province", label: s.addrFieldProvince },
    { key: "city", label: s.addrFieldCity },
    { key: "district", label: s.addrFieldDistrict },
    { key: "detail", label: s.addrFieldDetail },
    { key: "postal_code", label: s.addrFieldPostalCode },
    { key: "address_type", label: s.addrFieldAddressType },
  ];
}

function defaultSelectionForRecord(rec) {
  const existingKeys = (rec?.fields || []).map((f) => f.key);
  const existingSet = new Set(existingKeys);
  const saved = savedCopyPreference(rec?.template_id);
  if (saved) {
    const matched = saved.filter((k) => existingSet.has(k));
    if (matched.length > 0) return matched;
  }
  if (rec?.template_id === "address") {
    const delivery = ADDRESS_DEFAULT_COPY_FIELDS.filter((k) => existingSet.has(k));
    if (delivery.length > 0) return delivery;
  }
  return existingKeys.slice();
}

function toggleSelectMode(rec) {
  if (!rec || !(rec.fields || []).length) return;
  if (state.selectMode && state.selectRecordId === rec.id) {
    exitSelectMode();
  } else {
    state.selectMode = true;
    state.selectRecordId = rec.id;
    state.selectedFields = defaultSelectionForRecord(rec);
  }
  renderSheet();
}

function toggleSelectedField(key, rec) {
  if (!state.selectMode || !rec || state.selectRecordId !== rec.id) return;
  const set = new Set(state.selectedFields);
  if (set.has(key)) {
    set.delete(key);
  } else {
    set.add(key);
  }
  const allKeys = (rec.fields || []).map((f) => f.key);
  state.selectedFields = resolveOrderedSelection(allKeys, set, savedCopyPreference(rec.template_id));
  renderSheet();
}

function clearProtectedCountdown() {
  state.protectedCopy = null;
  if (protectedTicker) {
    clearInterval(protectedTicker);
    protectedTicker = null;
  }
}

function startProtectedCountdown(label, seconds = 60) {
  clearProtectedCountdown();
  const totalSeconds = Math.max(5, Number(seconds) || 60);
  state.protectedCopy = {
    label: label || "",
    totalSeconds,
    expiresAt: Date.now() + totalSeconds * 1000,
  };
  protectedTicker = setInterval(() => {
    if (!state.protectedCopy) {
      clearProtectedCountdown();
      return;
    }
    const left = Math.ceil((state.protectedCopy.expiresAt - Date.now()) / 1000);
    if (left <= 0) {
      clearProtectedCountdown();
      render();
      return;
    }
    const bars = document.querySelectorAll("[data-protected-countdown]");
    if (bars.length > 0) {
      const pct = Math.max(0, Math.min(100, (left / state.protectedCopy.totalSeconds) * 100));
      const text = t().protectedCopyTitle(state.protectedCopy.label, left);
      bars.forEach((bar) => {
        const titleEl = bar.querySelector("[data-pc-title]");
        const fillEl = bar.querySelector("[data-pc-fill]");
        if (titleEl) titleEl.textContent = text;
        if (fillEl) fillEl.style.width = `${pct}%`;
      });
    } else {
      render();
    }
  }, 500);
  render();
}

function setPendingCopy(text, label) {
  state.pendingCopy = { text, label };
  if (pendingCopyTimer) clearTimeout(pendingCopyTimer);
  pendingCopyTimer = setTimeout(() => {
    state.pendingCopy = null;
    render();
  }, 15000);
  render();
}

function flashCopiedKey(key) {
  state.copiedKey = key;
  if (copiedResetTimer) clearTimeout(copiedResetTimer);
  copiedResetTimer = setTimeout(() => {
    state.copiedKey = "";
    render();
  }, 1600);
  render();
}

function showToast(message, isError = false) {
  if (!message) return;
  toastRoot.replaceChildren();
  const item = el("div", isError ? "pp-toast is-error" : "pp-toast");
  if (!isError) {
    item.appendChild(createIcon("check", 13));
  }
  item.appendChild(el("span", "", message));
  toastRoot.appendChild(item);
  requestAnimationFrame(() => item.classList.add("is-visible"));
  if (toastTimer) clearTimeout(toastTimer);
  toastTimer = setTimeout(() => {
    item.classList.remove("is-visible");
  }, 2400);
}

function mapActionError(err) {
  const s = t();
  const code = err?.code || "";
  if (code === "conflict") return s.errConflict;
  if (code === "in_use") return s.errInUse;
  if (code === "locked") return s.errLocked;
  if (code === "too_large") return s.errTooLarge;
  if (code === "invalid_key") return s.lockedErrorWrong;
  if (code === "invalid" || code === "forbidden") return s.errInvalid;
  return err?.message || s.errGeneric;
}

function templateLabel(templateId) {
  const list = state.overview?.templates || [];
  const found = list.find((item) => item.id === templateId);
  return found ? found.label : templateId;
}

function subjectTitle(subjectId) {
  const list = state.overview?.subjects || [];
  const found = list.find((item) => item.id === subjectId);
  return found ? found.title : "";
}

function parseEntryLines(text) {
  const lines = String(text || "").split("\n");
  const out = [];
  for (const raw of lines) {
    const line = raw.trim();
    if (!line) continue;
    const idx = line.search(/[:：]/);
    if (idx < 0) {
      out.push({ k: "•", v: line });
    } else {
      out.push({ k: line.slice(0, idx).trim(), v: line.slice(idx + 1).trim() });
    }
  }
  return out;
}

// Pure My Card backing records (identity & contact) are folded into the top Titanium card
// on the default unfiltered list, while remaining searchable and accessible via category filter.
// Default shipping address (my_card.address_id) always stays in the vault list.
function cardBackingIdSet(overview) {
  const card = overview?.my_card || {};
  const ids = new Set();
  if (card.identity_id) ids.add(card.identity_id);
  if (card.contact_id) ids.add(card.contact_id);
  return ids;
}

function vaultRecords(overview) {
  const records = overview?.records || [];
  const backing = cardBackingIdSet(overview);
  return records.filter((rec) => !backing.has(rec.id));
}

function filteredRecords() {
  const overview = state.overview;
  const all = overview?.records || [];
  const backing = cardBackingIdSet(overview);
  const q = state.search.trim().toLowerCase();

  return all.filter((rec) => {
    if (q) {
      if (state.filter === "pinned" && !rec.pinned) return false;
      if (state.filter !== "all" && state.filter !== "pinned" && rec.template_id !== state.filter) {
        return false;
      }
      const hay = [
        rec.title,
        rec.preview,
        templateLabel(rec.template_id),
        subjectTitle(rec.subject_id),
      ]
        .join(" ")
        .toLowerCase();
      return hay.includes(q);
    }
    if (state.filter === "all") {
      return !backing.has(rec.id);
    }
    if (state.filter === "pinned") {
      return Boolean(rec.pinned);
    }
    return rec.template_id === state.filter;
  });
}

function expiryAlertMap(overview) {
  const map = new Map();
  for (const alert of overview?.expiry_alerts || []) {
    if (alert.record_id && !map.has(alert.record_id)) {
      map.set(alert.record_id, alert);
    }
  }
  return map;
}

function formatExpiryDays(alert) {
  const s = t();
  if (alert.days_left < 0) return s.expiryExpired(alert.days_left);
  if (alert.days_left === 0) return s.expiryToday;
  return s.expiryDays(alert.days_left);
}

/* ============================================================
   Data Loading & Actions
   ============================================================ */

async function loadOverview(preferredInspectorId = "") {
  const seq = ++loadSeq;
  try {
    const data = await queryOverview();
    if (seq !== loadSeq) return;
    state.overview = data;
    state.loading = false;
    state.loadError = "";
    state.recordCache.clear();
    const locale = data?.locale || "zh-Hans";
    document.title = createI18n(locale).appTitle;
    document.documentElement.lang = htmlLangForLocale(locale);

    if (data.status !== "ready") {
      clearEphemeralSecrets();
      clearProtectedCountdown();
      exitSelectMode();
      state.inspectorId = "";
      state.record = null;
      state.drawer = null;
      render();
      return;
    }

    const records = data.records || [];
    const nonCard = vaultRecords(data);
    // Reset stale category filter if no matching records remain
    if (state.filter !== "all" && state.filter !== "pinned") {
      const stillHas = records.some((r) => r.template_id === state.filter);
      if (!stillHas) state.filter = "all";
    } else if (state.filter === "pinned" && !records.some((r) => r.pinned)) {
      state.filter = "all";
    }
    if (nonCard.length === 0 && state.filter === "all") {
      // Keep filter cleanly on "all"
    }

    const nextInspectorId =
      preferredInspectorId && records.some((r) => r.id === preferredInspectorId)
        ? preferredInspectorId
        : state.inspectorId && records.some((r) => r.id === state.inspectorId)
          ? state.inspectorId
          : "";

    state.inspectorId = nextInspectorId;
    if (state.selectMode && state.selectRecordId !== nextInspectorId) {
      exitSelectMode();
    }
    if (!nextInspectorId) {
      state.record = null;
      render();
      return;
    }
    render();
    await loadRecord(nextInspectorId, { keepReveal: true });
  } catch (err) {
    if (seq !== loadSeq) return;
    state.loading = false;
    state.loadError = err?.message || "Failed to load Personal Profile";
    render();
  }
}

async function loadRecord(id, { keepReveal = false } = {}) {
  if (!id) return;
  const seq = ++recordSeq;
  if (!keepReveal && state.revealedRecordId !== id) {
    state.revealedRecordId = "";
    state.revealedFields = null;
  }
  state.recordLoading = true;
  renderSheet();
  try {
    const rec = await queryRecord(id);
    if (seq !== recordSeq) return;
    state.record = rec;
    state.recordCache.set(rec.id, rec);
    state.recordLoading = false;
    if (state.selectMode) {
      if (state.selectRecordId === rec.id) {
        const allKeys = (rec.fields || []).map((f) => f.key);
        const existingSet = new Set(allKeys);
        const nextSet = new Set(state.selectedFields.filter((k) => existingSet.has(k)));
        state.selectedFields = resolveOrderedSelection(allKeys, nextSet, savedCopyPreference(rec.template_id));
      } else {
        exitSelectMode();
      }
    }
    renderSheet();
  } catch (err) {
    if (seq !== recordSeq) return;
    state.recordLoading = false;
    if (err?.code === "locked") {
      await loadOverview();
      return;
    }
    showToast(mapActionError(err), true);
    renderSheet();
  }
}

async function openInspector(id) {
  if (!id) return;
  if (state.inspectorId !== id) {
    state.revealedRecordId = "";
    state.revealedFields = null;
    state.pendingCopy = null;
    exitSelectMode();
  }
  state.inspectorId = id;
  if (state.recordCache.has(id)) {
    state.record = state.recordCache.get(id);
  } else if (state.record?.id !== id) {
    state.record = null;
  }
  renderSheet();
  await loadRecord(id);
}

function closeInspector() {
  state.inspectorId = "";
  state.record = null;
  state.recordLoading = false;
  state.revealedRecordId = "";
  state.revealedFields = null;
  exitSelectMode();
  renderSheet();
}

async function handleRowQuickCopy(rec) {
  const s = t();
  const feedbackKey = `row:${rec.id}`;
  const card = state.overview?.my_card || {};
  const label = rec.title || templateLabel(rec.template_id);

  // Fast path for default shipping address: use projected copy fields directly
  if (card.address_id && card.address_id === rec.id) {
    const addrCopyFields =
      Array.isArray(card.address_copy_fields) && card.address_copy_fields.length > 0
        ? card.address_copy_fields
        : null;
    const params = addrCopyFields
      ? { id: rec.id, fields: addrCopyFields }
      : { id: rec.id, recipe: "delivery_full" };
    if (card.address_sensitive) {
      await handleSensitiveCopy(params, feedbackKey, label);
    } else {
      await handleOrdinaryCopy("copy_bundle", params, feedbackKey, label);
    }
    return;
  }

  try {
    let detail = state.recordCache.get(rec.id);
    if (!detail) {
      detail = await queryRecord(rec.id);
      state.recordCache.set(rec.id, detail);
    }
    const savedPref = savedCopyPreference(detail.template_id);
    if (savedPref) {
      const existing = new Set((detail.fields || []).map((f) => f.key));
      const matched = savedPref.filter((k) => existing.has(k));
      if (matched.length > 0) {
        const hasSensitive = (detail.fields || []).some((f) => matched.includes(f.key) && f.sensitive);
        const params = { id: detail.id, fields: matched };
        if (hasSensitive) {
          await handleSensitiveCopy(params, feedbackKey, label);
        } else {
          await handleOrdinaryCopy("copy_bundle", params, feedbackKey, label);
        }
        return;
      }
    }
    const primary = (detail.presets || [])[0];
    if (primary) {
      const params = { id: detail.id, recipe: primary.id };
      if (primary.sensitive) {
        await handleSensitiveCopy(params, feedbackKey, primary.label || label);
      } else {
        await handleOrdinaryCopy("copy_bundle", params, feedbackKey, primary.label || label);
      }
      return;
    }
    const firstField = (detail.fields || [])[0];
    if (firstField) {
      const params = { id: detail.id, field: firstField.key };
      if (firstField.sensitive) {
        await handleSensitiveCopy(params, feedbackKey, firstField.label || label);
      } else {
        await handleOrdinaryCopy("copy_field", params, feedbackKey, firstField.label || label);
      }
      return;
    }
    showToast(s.errGeneric, true);
  } catch (err) {
    if (err?.code === "locked") {
      await loadOverview();
    }
    showToast(mapActionError(err), true);
  }
}

async function handleOrdinaryCopy(actionName, params, feedbackKey, label) {
  const s = t();
  try {
    const res = await invokeAction(actionName, params);
    const text = res?.data?.text;
    if (typeof text !== "string" || !text) {
      showToast(res?.toast || s.errGeneric, !res?.toast);
      return;
    }
    const copyRes = await copyText(text);
    if (copyRes.ok) {
      state.pendingCopy = null;
      flashCopiedKey(feedbackKey);
      showToast(res.toast || s.copyToastOk);
    } else if (copyRes.needsGesture) {
      setPendingCopy(text, label || s.btnCopy);
    } else {
      showToast(copyRes.error || s.errGeneric, true);
    }
  } catch (err) {
    if (err?.code === "sensitive") {
      await handleSensitiveCopy(params, feedbackKey, label);
      return;
    }
    if (err?.code === "locked") {
      await loadOverview();
    }
    showToast(mapActionError(err), true);
  }
}

async function handleSensitiveCopy(params, feedbackKey, label) {
  const s = t();
  try {
    const res = await invokeAction("copy_sensitive", params);
    flashCopiedKey(feedbackKey);
    startProtectedCountdown(res.label || label || s.appTitle, 60);
    showToast(res.toast || s.copySensitiveToastOk);
  } catch (err) {
    if (err?.code === "locked") {
      await loadOverview();
      showToast(s.errLocked, true);
      return;
    }
    if (err?.code === "too_large") {
      showToast(s.errTooLarge, true);
      return;
    }
    showToast(s.copySensitiveDeclined, true);
  }
}

async function handleRevealToggle(recordId) {
  const s = t();
  if (state.revealedRecordId === recordId && state.revealedFields) {
    state.revealedRecordId = "";
    state.revealedFields = null;
    renderSheet();
    return;
  }
  try {
    const res = await invokeAction("reveal_sensitive", { id: recordId });
    const fields = res?.data?.fields;
    if (fields && typeof fields === "object") {
      state.revealedRecordId = recordId;
      state.revealedFields = fields;
      renderSheet();
    }
  } catch (err) {
    if (err?.code === "locked") {
      await loadOverview();
      showToast(s.errLocked, true);
      return;
    }
    showToast(s.revealDeclined, true);
  }
}

async function handleTogglePin(rec) {
  const s = t();
  try {
    const res = await invokeAction("save_record", {
      version: state.overview.version,
      id: rec.id,
      pinned: !rec.pinned,
    });
    showToast(res.toast || (rec.pinned ? s.btnUnpin : s.btnPin));
    await loadOverview(state.inspectorId);
  } catch (err) {
    if (err?.code === "conflict" || err?.code === "locked") {
      await loadOverview(state.inspectorId);
    }
    showToast(mapActionError(err), true);
  }
}

async function handleDeleteRecord(rec) {
  const s = t();
  try {
    const res = await invokeAction("delete_record", {
      version: state.overview.version,
      id: rec.id,
    });
    clearEphemeralSecrets();
    exitSelectMode();
    if (state.inspectorId === rec.id) {
      state.inspectorId = "";
      state.record = null;
    }
    showToast(res.toast || s.btnDelete);
    await loadOverview();
  } catch (err) {
    if (err?.code === "conflict" || err?.code === "locked") {
      await loadOverview(state.inspectorId);
    }
    showToast(mapActionError(err), true);
  }
}

async function handleSaveCopyPreference(templateId, fields, recordId = "") {
  const s = t();
  if (!state.overview || templateId === "custom" || !Array.isArray(fields) || fields.length === 0) {
    return;
  }
  state.busyAction = "save_copy_preference";
  renderSheet();
  try {
    const res = await invokeAction("save_copy_preference", {
      version: state.overview.version,
      template_id: templateId,
      fields,
    });
    state.busyAction = "";
    showToast(res.toast || s.copyPrefSaved);
    await loadOverview(recordId || state.inspectorId);
  } catch (err) {
    state.busyAction = "";
    if (err?.code === "conflict" || err?.code === "locked") {
      await loadOverview(recordId || state.inspectorId);
    }
    showToast(mapActionError(err), true);
    renderSheet();
  }
}

async function handleResetCopyPreference(templateId, recordId = "") {
  const s = t();
  if (!state.overview || templateId === "custom") return;
  state.busyAction = "save_copy_preference";
  renderSheet();
  try {
    const res = await invokeAction("save_copy_preference", {
      version: state.overview.version,
      template_id: templateId,
      fields: [],
    });
    state.busyAction = "";
    showToast(res.toast || s.copyPrefReset);
    await loadOverview(recordId || state.inspectorId);
    if (state.selectMode && state.record && state.record.template_id === templateId) {
      state.selectedFields = defaultSelectionForRecord(state.record);
      renderSheet();
    }
  } catch (err) {
    state.busyAction = "";
    if (err?.code === "conflict" || err?.code === "locked") {
      await loadOverview(recordId || state.inspectorId);
    }
    showToast(mapActionError(err), true);
    renderSheet();
  }
}

async function handleLockVault() {
  const s = t();
  try {
    const res = await invokeAction("lock", {});
    clearEphemeralSecrets();
    clearProtectedCountdown();
    exitSelectMode();
    state.inspectorId = "";
    state.record = null;
    state.drawer = null;
    showToast(res.toast || s.btnLock);
    await loadOverview();
  } catch (err) {
    showToast(mapActionError(err), true);
  }
}

async function handleUnlockSubmit() {
  const s = t();
  const pass = state.unlockPass;
  if (!pass || !pass.trim()) {
    state.unlockError = s.lockedErrorEmpty;
    render();
    return;
  }
  state.busyAction = "unlock";
  state.unlockError = "";
  render();
  try {
    const res = await invokeAction("unlock", { passphrase: pass });
    state.unlockPass = "";
    state.busyAction = "";
    showToast(res.toast || s.appTitle);
    await loadOverview();
  } catch (err) {
    state.busyAction = "";
    state.unlockError = err?.code === "invalid_key" ? s.lockedErrorWrong : mapActionError(err);
    render();
  }
}

/* ============================================================
   Render: Skeleton & Gates (Locked / Needs Key / Error)
   ============================================================ */

function buildSkeleton() {
  const wrap = el("div", "skel-wrap");
  const top = el("div", "skel");
  top.style.height = "46px";
  const card = el("div", "skel");
  card.style.height = "152px";
  const main = el("div", "skel");
  main.style.height = "280px";
  wrap.append(top, card, main);
  return wrap;
}

function buildLockedGate() {
  const s = t();
  const wrap = el("div", "gate-wrap");
  const card = el("section", "gate-card");

  const emblem = el("div", "gate-emblem");
  emblem.appendChild(createIcon("lock", 22));

  const title = el("h1", "gate-title", s.lockedTitle);
  const sub = el("p", "gate-sub", s.lockedSub);

  const group = el("div", "form-field");
  const label = el("label", "form-label", s.lockedPassLabel);
  label.htmlFor = "pp-unlock-input";

  const secretWrap = el("div", "secret-wrap");
  const input = document.createElement("input");
  input.id = "pp-unlock-input";
  input.className = "form-input";
  input.type = state.unlockVisible ? "text" : "password";
  input.autocomplete = "off";
  input.spellcheck = false;
  input.placeholder = s.lockedPassPlaceholder;
  input.value = state.unlockPass;
  input.addEventListener("input", (e) => {
    state.unlockPass = e.target.value;
    if (state.unlockError) {
      state.unlockError = "";
    }
  });
  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      handleUnlockSubmit();
    }
  });

  const toggleBtn = el("button", "secret-toggle");
  toggleBtn.type = "button";
  toggleBtn.setAttribute("aria-label", state.unlockVisible ? s.btnHide : s.btnRevealPlain);
  toggleBtn.appendChild(createIcon(state.unlockVisible ? "eyeOff" : "eye", 15));
  toggleBtn.addEventListener("click", () => {
    state.unlockVisible = !state.unlockVisible;
    render();
  });

  secretWrap.append(input, toggleBtn);
  group.append(label, secretWrap);

  const unlockBtn = el("button", "btn btn-primary");
  unlockBtn.type = "button";
  unlockBtn.dataset.action = "unlock";
  unlockBtn.disabled = state.busyAction === "unlock";
  unlockBtn.style.height = "40px";
  unlockBtn.append(
    createIcon("unlock", 15),
    el("span", "", state.busyAction === "unlock" ? s.lockedUnlocking : s.lockedUnlockBtn)
  );
  unlockBtn.addEventListener("click", () => {
    handleUnlockSubmit();
  });

  card.append(emblem, title, sub);
  if (state.unlockError) {
    card.append(el("div", "form-error-box", state.unlockError));
  }
  card.append(group, unlockBtn, el("div", "gate-footer", s.lockedFooter));
  wrap.appendChild(card);
  return wrap;
}

function buildNeedsKeyGate() {
  const s = t();
  const wrap = el("div", "gate-wrap");
  const card = el("section", "gate-card");

  const emblem = el("div", "gate-emblem");
  emblem.appendChild(createIcon("key", 22));

  const title = el("h1", "gate-title", s.needsKeyTitle);
  const sub = el("p", "gate-sub", s.needsKeySub);

  const list = el("ol", "gate-steps");
  for (const step of [s.needsKeyStep1, s.needsKeyStep2, s.needsKeyStep3]) {
    list.appendChild(el("li", "", step));
  }

  const retryBtn = el("button", "btn btn-primary");
  retryBtn.type = "button";
  retryBtn.style.height = "40px";
  retryBtn.append(createIcon("refresh", 15), el("span", "", s.btnRetry));
  retryBtn.addEventListener("click", () => {
    state.loading = true;
    render();
    loadOverview();
  });

  card.append(emblem, title, sub, list, retryBtn);
  wrap.appendChild(card);
  return wrap;
}

function buildErrorGate() {
  const s = t();
  const wrap = el("div", "gate-wrap");
  const card = el("section", "gate-card");
  const emblem = el("div", "gate-emblem");
  emblem.appendChild(createIcon("alert", 22));
  const title = el("h1", "gate-title", s.appTitle);
  const sub = el("p", "gate-sub", state.loadError || s.errGeneric);
  const retryBtn = el("button", "btn btn-primary");
  retryBtn.type = "button";
  retryBtn.style.height = "40px";
  retryBtn.append(createIcon("refresh", 15), el("span", "", s.btnRetry));
  retryBtn.addEventListener("click", () => {
    state.loading = true;
    render();
    loadOverview();
  });
  card.append(emblem, title, sub, retryBtn);
  wrap.appendChild(card);
  return wrap;
}

/* ============================================================
   Render: Shared Protected Clipboard & Pending Copy Pills
   ============================================================ */

function buildProtectedBanner() {
  if (!state.protectedCopy) return null;
  const s = t();
  const left = Math.max(0, Math.ceil((state.protectedCopy.expiresAt - Date.now()) / 1000));
  const pct = Math.max(0, Math.min(100, (left / state.protectedCopy.totalSeconds) * 100));

  const box = el("div", "protected-pill");
  box.dataset.protectedCountdown = "1";
  box.dataset.testid = "protected-countdown";

  const lead = el("div", "protected-pill-left");
  lead.appendChild(createIcon("lock", 13));
  const title = el("span", "tabular", s.protectedCopyTitle(state.protectedCopy.label, left));
  title.dataset.pcTitle = "1";
  lead.appendChild(title);

  const right = el("div", "protected-pill-right");
  const track = el("div", "protected-bar-track");
  const fill = el("div", "protected-bar-fill");
  fill.dataset.pcFill = "1";
  fill.style.width = `${pct}%`;
  track.appendChild(fill);

  const clearBtn = el("button", "btn btn-xs", s.protectedCopyClear);
  clearBtn.type = "button";
  clearBtn.addEventListener("click", () => {
    clearProtectedCountdown();
    render();
  });

  right.append(track, clearBtn);
  box.append(lead, right);
  return box;
}

function buildPendingCopyBanner() {
  if (!state.pendingCopy) return null;
  const s = t();
  const box = el("div", "protected-pill");
  box.dataset.testid = "pending-copy-banner";

  const lead = el("div", "protected-pill-left");
  lead.append(createIcon("copy", 13), el("span", "", `${s.pendingCopyTitle} · ${state.pendingCopy.label}`));

  const btn = el("button", "btn btn-primary btn-xs");
  btn.type = "button";
  btn.append(createIcon("copy", 12), el("span", "", s.pendingCopyAction));
  btn.addEventListener("click", async () => {
    const payload = state.pendingCopy;
    if (!payload) return;
    const res = await copyText(payload.text);
    state.pendingCopy = null;
    if (res.ok) {
      showToast(s.copyToastOk);
    } else {
      showToast(s.errGeneric, true);
    }
    render();
  });

  box.append(lead, btn);
  return box;
}

/* ============================================================
   Render: Unified Continuous Titanium Canvas (0 -> 1 -> N)
   ============================================================ */

function buildCanvasHeader(overview) {
  const s = t();
  const header = el("header", "ti-header");
  header.dataset.testid = "canvas-header";

  const left = el("div", "ti-header-left");
  left.appendChild(el("h1", "ti-title", s.appTitle));

  const sub = el("div", "ti-sub");
  const isPass = overview.key_mode === "passphrase";
  const modeLabel = isPass
    ? s.modePassphrase
    : overview.key_mode === "host_secret"
      ? s.modeHostSecret
      : s.modeManualKey;

  const secBtn = el("button", "ti-sub-btn");
  secBtn.type = "button";
  secBtn.dataset.action = "open-security";
  if (isPass) {
    const lockMark = el("span", "secure-lock-icon");
    lockMark.appendChild(createIcon("lock", 12));
    secBtn.appendChild(lockMark);
  } else {
    secBtn.appendChild(el("span", "secure-dot"));
  }
  secBtn.appendChild(el("span", "", `${s.statusPrefix} · ${modeLabel}`));
  secBtn.addEventListener("click", () => openSecurityDrawer());
  sub.appendChild(secBtn);

  if (isPass) {
    sub.appendChild(el("span", "ti-sub-sep", "·"));
    const lockBtn = el("button", "ti-sub-link");
    lockBtn.type = "button";
    lockBtn.dataset.action = "lock-vault";
    lockBtn.append(createIcon("lock", 12), el("span", "", s.btnLock));
    lockBtn.addEventListener("click", () => handleLockVault());
    sub.appendChild(lockBtn);
  }

  const subjectsCount = (overview.subjects || []).length;
  sub.appendChild(el("span", "ti-sub-sep", "·"));
  const subjBtn = el("button", "ti-sub-link tabular", s.btnSubjectsCount(subjectsCount));
  subjBtn.type = "button";
  subjBtn.dataset.action = "open-subjects";
  subjBtn.addEventListener("click", () => openSubjectsDrawer());
  sub.appendChild(subjBtn);

  left.appendChild(sub);

  const controls = el("div", "ti-controls");
  const searchWrap = el("div", "pill-search");
  const searchIcon = el("span", "pill-search-icon");
  searchIcon.appendChild(createIcon("search", 14));

  const searchInput = document.createElement("input");
  searchInput.type = "search";
  searchInput.id = "pp-search-input";
  searchInput.placeholder = s.searchPlaceholder;
  searchInput.value = state.search;
  searchInput.setAttribute("aria-label", s.searchPlaceholder);

  const clearBtn = el("button", "pill-search-clear");
  clearBtn.type = "button";
  clearBtn.id = "pp-search-clear";
  clearBtn.hidden = !state.search;
  clearBtn.setAttribute("aria-label", s.searchClear);
  clearBtn.appendChild(createIcon("x", 13));
  clearBtn.addEventListener("click", () => {
    state.search = "";
    searchInput.value = "";
    clearBtn.hidden = true;
    renderVaultSectionOnly();
    searchInput.focus();
  });

  searchInput.addEventListener("input", (e) => {
    state.search = e.target.value;
    clearBtn.hidden = !state.search;
    renderVaultSectionOnly();
  });

  searchWrap.append(searchIcon, searchInput, clearBtn);

  const newBtn = el("button", "btn btn-primary btn-sm");
  newBtn.type = "button";
  newBtn.dataset.action = "new-record";
  newBtn.append(createIcon("plus", 14), el("span", "", s.btnNew));
  newBtn.addEventListener("click", () => openRecordDrawer(null));

  controls.append(searchWrap, newBtn);
  header.append(left, controls);
  return header;
}

function buildTitaniumMyCard(overview) {
  const s = t();
  const card = overview.my_card || {};
  const fields = Array.isArray(card.fields) ? card.fields : [];
  const fieldByKey = new Map(fields.map((f) => [f.key, f]));
  const hasCardData = Boolean(card.public_summary || fields.length > 0 || card.address_id);

  const displayNameField = fieldByKey.get("display_name");
  const nameField = fieldByKey.get("name");
  const phoneField = fieldByKey.get("phone");
  const emailField = fieldByKey.get("email");

  const headline =
    displayNameField?.display ||
    nameField?.display ||
    (card.public_summary ? card.public_summary.split("·")[0].trim() : s.myCardTitle);

  const section = el("section", "titanium-card");
  section.dataset.testid = "my-card";

  // Top row — STRICTLY NO AVATAR / MONOGRAM
  const top = el("div", "ti-card-top");
  const ident = el("div", "ti-card-ident");
  ident.append(
    el("h2", "ti-card-name", hasCardData ? headline : s.myCardEmptyTitle),
    el("div", "ti-card-caption", hasCardData ? s.myCardCaption : s.myCardEmptyDesc)
  );

  const editBtn = el("button", hasCardData ? "btn btn-ghost btn-sm" : "btn btn-primary btn-sm");
  editBtn.type = "button";
  editBtn.dataset.action = "edit-mycard";
  editBtn.append(createIcon("edit", 13), el("span", "", hasCardData ? s.myCardEditFull : s.myCardSetupBtn));
  editBtn.addEventListener("click", () => openMyCardDrawer());

  top.append(ident, editBtn);
  section.appendChild(top);

  if (!hasCardData) {
    return section;
  }

  // Borderless 3-column flush quick-copy grid (Phone, Email, Default Address)
  const grid = el("div", "ti-card-grid");

  const buildSlot = ({ pillId, label, value, sensitive, tooltip, emptyText, onCopy, onEmpty }) => {
    const isEmpty = !value;
    const isCopied = !isEmpty && state.copiedKey === pillId;
    const cell = el("button", isCopied ? "ti-cell is-copied" : "ti-cell");
    cell.type = "button";
    if (!isEmpty && pillId) cell.dataset.copyPill = pillId;
    if (tooltip) cell.title = tooltip;

    const kRow = el("span", "ti-cell-k");
    kRow.appendChild(el("span", "ti-cell-k-label", label));

    const hint = el("span", "ti-cell-hint");
    if (isEmpty) {
      hint.textContent = s.btnAddInline;
    } else if (isCopied) {
      hint.append(createIcon("check", 12), el("span", "", s.btnCopied));
    } else {
      hint.append(
        createIcon(sensitive ? "lock" : "copy", 12),
        el("span", "", sensitive ? s.btnCopySensitive : s.btnCopy)
      );
    }
    kRow.appendChild(hint);

    const vRow = el("span", isEmpty ? "ti-cell-v is-muted" : "ti-cell-v mono", isEmpty ? emptyText : value);
    cell.append(kRow, vRow);
    cell.addEventListener("click", isEmpty ? onEmpty : onCopy);
    return cell;
  };

  // Slot 1: Phone
  grid.appendChild(
    buildSlot({
      pillId: "card-phone",
      label: phoneField?.label || s.fieldPhone,
      value: card.contact_id && phoneField ? phoneField.display : "",
      sensitive: Boolean(phoneField?.sensitive),
      emptyText: s.myCardPhoneEmpty,
      onCopy: () =>
        phoneField.sensitive
          ? handleSensitiveCopy({ id: card.contact_id, field: "phone" }, "card-phone", phoneField.label || s.fieldPhone)
          : handleOrdinaryCopy("copy_field", { id: card.contact_id, field: "phone" }, "card-phone", phoneField.label || s.fieldPhone),
      onEmpty: () => openMyCardDrawer(),
    })
  );

  // Slot 2: Email
  grid.appendChild(
    buildSlot({
      pillId: "card-email",
      label: emailField?.label || s.fieldEmail,
      value: card.contact_id && emailField ? emailField.display : "",
      sensitive: Boolean(emailField?.sensitive),
      emptyText: s.myCardEmailEmpty,
      onCopy: () =>
        emailField.sensitive
          ? handleSensitiveCopy({ id: card.contact_id, field: "email" }, "card-email", emailField.label || s.fieldEmail)
          : handleOrdinaryCopy("copy_field", { id: card.contact_id, field: "email" }, "card-email", emailField.label || s.fieldEmail),
      onEmpty: () => openMyCardDrawer(),
    })
  );

  // Slot 3: Default Shipping Address
  const addrSummary = card.address_id ? (overview.records || []).find((r) => r.id === card.address_id) : null;
  const addrCopyFields =
    Array.isArray(card.address_copy_fields) && card.address_copy_fields.length > 0
      ? card.address_copy_fields
      : null;
  const addrParams = card.address_id
    ? addrCopyFields
      ? { id: card.address_id, fields: addrCopyFields }
      : { id: card.address_id, recipe: "delivery_full" }
    : null;
  const addrSensitive = Boolean(card.address_sensitive);
  const addrSpecsByKey = new Map(addressTemplateFields().map((f) => [f.key, f.label]));
  const effectiveKeys = addrCopyFields || ADDRESS_DEFAULT_COPY_FIELDS;
  const tooltipLabels = effectiveKeys.map((k) => addrSpecsByKey.get(k) || k);

  grid.appendChild(
    buildSlot({
      pillId: "card-address",
      label: card.address_id ? s.myCardAddressSlotLabel(effectiveKeys.length) : s.myCardAddressBtn,
      value: card.address_id ? addrSummary?.preview || addrSummary?.title || s.myCardAddressBtn : "",
      sensitive: addrSensitive,
      tooltip: card.address_id ? s.myCardAddressTooltip(tooltipLabels) : "",
      emptyText: s.myCardAddressEmpty,
      onCopy: () =>
        addrSensitive
          ? handleSensitiveCopy(addrParams, "card-address", s.myCardAddressBtn)
          : handleOrdinaryCopy("copy_bundle", addrParams, "card-address", s.myCardAddressBtn),
      onEmpty: () => openRecordDrawer(null, "address"),
    })
  );

  section.appendChild(grid);
  return section;
}

function buildVaultSection(overview) {
  const container = el("div", "ti-vault-section");
  container.id = "pp-vault-section";
  populateVaultSection(container, overview);
  return container;
}

function populateVaultSection(container, overview) {
  container.replaceChildren();
  const s = t();
  const nonCard = vaultRecords(overview);
  const allRecords = overview.records || [];
  const visible = filteredRecords();
  const q = state.search.trim();
  const alerts = overview.expiry_alerts || [];
  const alertByRecord = expiryAlertMap(overview);

  // Quiet segmented category filter strip + compact amber expiry pill on right
  const catRow = el("div", "ti-cat-row");
  const tabs = el("div", "ti-tabs");
  tabs.setAttribute("role", "tablist");

  const filterDefs = [{ id: "all", label: s.filterAll, count: nonCard.length }];
  const pinnedCount = allRecords.filter((r) => r.pinned).length;
  if (pinnedCount > 0) {
    filterDefs.push({ id: "pinned", label: s.filterPinned, count: pinnedCount });
  }
  for (const tpl of overview.templates || []) {
    const cnt = nonCard.filter((r) => r.template_id === tpl.id).length;
    if (cnt > 0) {
      filterDefs.push({ id: tpl.id, label: tpl.label, count: cnt });
    }
  }

  for (const f of filterDefs) {
    const active = state.filter === f.id;
    const tab = el("button", active ? "ti-tab is-active" : "ti-tab");
    tab.type = "button";
    tab.dataset.filter = f.id;
    tab.setAttribute("role", "tab");
    tab.setAttribute("aria-selected", active ? "true" : "false");
    tab.append(el("span", "", f.label), el("span", "ti-tab-num tabular", f.count));
    tab.addEventListener("click", () => {
      state.filter = f.id;
      populateVaultSection(container, overview);
    });
    tabs.appendChild(tab);
  }
  catRow.appendChild(tabs);

  if (alerts.length > 0) {
    const first = alerts[0];
    const isExpired = first.days_left < 0;
    const pill = el("button", isExpired ? "status-tag is-red ti-expiry-pill" : "status-tag is-amber ti-expiry-pill");
    pill.type = "button";
    pill.dataset.testid = "expiry-strip";
    const docName = first.doc_type || first.title;
    const extra = alerts.length > 1 ? ` +${alerts.length - 1}` : "";
    pill.append(
      createIcon("clock", 12),
      el("span", "tabular", `${docName} · ${formatExpiryDays(first)}${extra}`)
    );
    pill.addEventListener("click", () => openInspector(first.record_id));
    catRow.appendChild(pill);
  }

  container.appendChild(catRow);

  // Records list OR Search empty OR 6 light dashed quick-start template tiles
  if (visible.length > 0) {
    const list = el("div", "grouped-list");
    list.dataset.testid = "record-list";
    const showSubject = (overview.subjects || []).length > 1;

    for (const rec of visible) {
      const row = el("div", "grouped-row");
      row.dataset.recordId = rec.id;
      row.setAttribute("role", "button");
      row.tabIndex = 0;

      const left = el("div", "grouped-row-left");
      const iconChip = el("span", "icon-chip");
      iconChip.appendChild(createIcon(templateIconName(rec.template_id), 16));

      const textCol = el("div", "grouped-row-text");
      const titleRow = el("div", "grouped-row-title");
      titleRow.appendChild(el("span", "grouped-row-title-text", rec.title || templateLabel(rec.template_id)));

      if (rec.pinned) {
        const pinMark = el("span", "grouped-row-pin");
        pinMark.appendChild(createIcon("pin", 12));
        titleRow.appendChild(pinMark);
      }

      const recAlert = alertByRecord.get(rec.id);
      if (recAlert) {
        const tag = el("span", recAlert.days_left < 0 ? "status-tag is-red tabular" : "status-tag is-amber tabular");
        tag.append(createIcon("clock", 11), el("span", "", s.expiryShortDays(recAlert.days_left)));
        titleRow.appendChild(tag);
      }

      if (rec.max_level === 3) {
        const l3Tag = el("span", "status-tag");
        l3Tag.append(createIcon("lock", 11), el("span", "", s.rowNeedsVerify));
        titleRow.appendChild(l3Tag);
      }

      const subParts = [];
      if (rec.preview) subParts.push(rec.preview);
      else subParts.push(templateLabel(rec.template_id));
      if (showSubject) {
        const sTitle = subjectTitle(rec.subject_id);
        if (sTitle) subParts.push(sTitle);
      }
      const subRow = el("div", "grouped-row-sub mono", subParts.join(" · "));

      textCol.append(titleRow, subRow);
      left.append(iconChip, textCol);

      const right = el("div", "grouped-row-right");
      const copyKey = `row:${rec.id}`;
      const isCopied = state.copiedKey === copyKey;
      const quickLabel = s.rowQuickCopy[rec.template_id] || s.rowQuickCopy.default;
      const copyBtn = el("button", isCopied ? "btn btn-soft btn-xs row-copy-hover is-copied" : "btn btn-soft btn-xs row-copy-hover");
      copyBtn.type = "button";
      copyBtn.dataset.action = "row-quick-copy";
      copyBtn.append(
        createIcon(isCopied ? "check" : rec.max_level === 3 ? "lock" : "copy", 12),
        el("span", "", isCopied ? s.btnCopied : quickLabel)
      );
      copyBtn.addEventListener("click", (e) => {
        e.stopPropagation();
        handleRowQuickCopy(rec);
      });

      const chev = el("span", "row-chevron");
      chev.appendChild(createIcon("chevronRight", 14));

      right.append(copyBtn, chev);
      row.append(left, right);

      row.addEventListener("click", () => openInspector(rec.id));
      row.addEventListener("keydown", (e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          openInspector(rec.id);
        }
      });

      list.appendChild(row);
    }

    container.appendChild(list);
    return;
  }

  if (q) {
    const empty = el("div", "grouped-list");
    empty.appendChild(el("div", "grouped-empty", s.emptySearchText(q)));
    container.appendChild(empty);
    return;
  }

  if (nonCard.length === 0 && state.filter === "all") {
    const grid = el("div", "ti-add-grid");
    grid.dataset.testid = "quick-templates-grid";
    for (const tplId of QUICK_START_TEMPLATES) {
      const meta = s.quickTemplates?.[tplId] || { title: templateLabel(tplId), desc: "" };
      const tile = el("button", "ti-add-tile");
      tile.type = "button";
      tile.dataset.quickTemplate = tplId;

      const head = el("div", "ti-add-tile-head");
      const iconBox = el("span", "icon-chip sm");
      iconBox.appendChild(createIcon(templateIconName(tplId), 15));
      head.append(iconBox, createIcon("plus", 14));

      tile.append(
        head,
        el("div", "ti-add-tile-title", meta.title),
        el("div", "ti-add-tile-desc", meta.desc)
      );
      tile.addEventListener("click", () => openRecordDrawer(null, tplId));
      grid.appendChild(tile);
    }
    container.appendChild(grid);
    return;
  }

  const empty = el("div", "grouped-list");
  empty.appendChild(el("div", "grouped-empty", s.emptyFilterTitle));
  container.appendChild(empty);
}

function renderVaultSectionOnly() {
  const container = document.getElementById("pp-vault-section");
  if (container && state.overview) {
    populateVaultSection(container, state.overview);
  }
}

/* ============================================================
   Render: Slide-Over Inspector Drawer (460px / 100% Mobile)
   ============================================================ */

function renderInspectorDrawer() {
  if (!state.inspectorId) return null;
  const s = t();

  const backdrop = el("div", "drawer-backdrop");
  backdrop.dataset.testid = "inspector-backdrop";
  backdrop.addEventListener("click", (e) => {
    if (e.target === backdrop) closeInspector();
  });

  const panel = el("aside", "drawer-panel");
  panel.setAttribute("role", "dialog");
  panel.setAttribute("aria-modal", "true");
  panel.dataset.testid = "record-detail";

  const rec = state.record && state.record.id === state.inspectorId ? state.record : null;
  const summaryFallback = (state.overview?.records || []).find((r) => r.id === state.inspectorId);
  const tplId = rec?.template_id || summaryFallback?.template_id || "custom";
  const titleText = rec?.title || summaryFallback?.title || templateLabel(tplId);
  const subjText = rec?.subject?.title || subjectTitle(summaryFallback?.subject_id || "");

  // Drawer Header
  const head = el("div", "drawer-head");
  const headLeft = el("div", "drawer-head-left");
  const iconBox = el("span", "icon-chip");
  iconBox.appendChild(createIcon(templateIconName(tplId), 16));

  const titleCol = el("div", "drawer-title-col");
  titleCol.appendChild(el("h3", "drawer-title", titleText));
  const metaParts = [templateLabel(tplId)];
  if (subjText) metaParts.push(subjText);
  titleCol.appendChild(el("div", "drawer-meta", metaParts.join(" · ")));
  headLeft.append(iconBox, titleCol);

  const headActs = el("div", "drawer-head-actions");
  if (rec) {
    const pinBtn = el("button", rec.pinned ? "btn btn-ghost btn-icon is-pinned" : "btn btn-ghost btn-icon");
    pinBtn.type = "button";
    pinBtn.title = rec.pinned ? s.btnUnpin : s.btnPin;
    pinBtn.setAttribute("aria-label", rec.pinned ? s.btnUnpin : s.btnPin);
    pinBtn.dataset.action = "toggle-pin";
    pinBtn.appendChild(createIcon("pin", 14));
    pinBtn.addEventListener("click", () => handleTogglePin(rec));

    const editBtn = el("button", "btn btn-ghost btn-icon");
    editBtn.type = "button";
    editBtn.title = s.btnEdit;
    editBtn.setAttribute("aria-label", s.btnEdit);
    editBtn.dataset.action = "edit-record";
    editBtn.appendChild(createIcon("edit", 14));
    editBtn.addEventListener("click", () => openRecordDrawer(rec));

    const delBtn = el("button", "btn btn-danger btn-icon");
    delBtn.type = "button";
    delBtn.title = s.btnDelete;
    delBtn.setAttribute("aria-label", s.btnDelete);
    delBtn.dataset.action = "delete-record";
    delBtn.appendChild(createIcon("trash", 14));
    delBtn.addEventListener("click", () => handleDeleteRecord(rec));

    headActs.append(pinBtn, editBtn, delBtn);
  }

  const closeBtn = el("button", "btn btn-ghost btn-icon");
  closeBtn.type = "button";
  closeBtn.title = s.btnClose;
  closeBtn.setAttribute("aria-label", s.btnClose);
  closeBtn.dataset.action = "close-inspector";
  closeBtn.appendChild(createIcon("x", 15));
  closeBtn.addEventListener("click", closeInspector);
  headActs.appendChild(closeBtn);

  head.append(headLeft, headActs);
  panel.appendChild(head);

  // Drawer Body
  const body = el("div", "drawer-body");

  if (!rec) {
    const sk1 = el("div", "skel");
    sk1.style.height = "40px";
    const sk2 = el("div", "skel");
    sk2.style.height = "210px";
    body.append(sk1, sk2);
    panel.appendChild(body);
    backdrop.appendChild(panel);
    return backdrop;
  }

  const protectedBanner = buildProtectedBanner();
  if (protectedBanner) body.appendChild(protectedBanner);
  const pendingBanner = buildPendingCopyBanner();
  if (pendingBanner) body.appendChild(pendingBanner);

  const revealed = state.revealedRecordId === rec.id && state.revealedFields;
  const recFields = rec.fields || [];
  const hasMaskedFields = recFields.some((f) => f.level >= 2);

  // Single Consolidated Privacy & Reveal Bar (Eliminates duplicate L2 protection notices)
  const privBar = el("div", revealed ? "privacy-bar is-revealed" : "privacy-bar");
  privBar.dataset.testid = "privacy-bar";

  const privLeft = el("div", "privacy-bar-left");
  privLeft.appendChild(createIcon(revealed ? "eye" : "shield", 14));
  privLeft.appendChild(el("span", "", revealed ? s.revealNotice : s.privacyBarDesc(rec.max_level)));

  if (!revealed) {
    const adjustBtn = el("button", "privacy-adjust-link", s.btnAdjust);
    adjustBtn.type = "button";
    adjustBtn.dataset.action = "open-sensitivity";
    adjustBtn.addEventListener("click", () => openSensitivityDrawer(rec));
    privLeft.appendChild(adjustBtn);
  }
  privBar.appendChild(privLeft);

  if (hasMaskedFields) {
    const revBtn = el("button", "btn btn-xs");
    revBtn.type = "button";
    revBtn.dataset.action = "toggle-reveal";
    revBtn.append(
      createIcon(revealed ? "eyeOff" : "eye", 12),
      el("span", "", revealed ? s.btnHide : rec.max_level >= 3 ? s.btnReveal : s.btnRevealPlain)
    );
    revBtn.addEventListener("click", () => handleRevealToggle(rec.id));
    privBar.appendChild(revBtn);
  }
  body.appendChild(privBar);

  // Quick Copy Presets (only when > 1 field and presets exist)
  const presets = rec.presets || [];
  if (presets.length > 0 && recFields.length > 1) {
    const presetRow = el("div", "drawer-presets");
    for (const preset of presets) {
      const key = `preset:${rec.id}:${preset.id}`;
      const copied = state.copiedKey === key;
      const btn = el("button", copied ? "btn btn-soft btn-sm is-copied" : "btn btn-soft btn-sm");
      btn.type = "button";
      btn.dataset.presetId = preset.id;
      btn.append(
        createIcon(copied ? "check" : preset.sensitive ? "lock" : "copy", 12),
        el("span", "", copied ? s.btnCopied : preset.label)
      );
      btn.addEventListener("click", () => {
        if (preset.sensitive) {
          handleSensitiveCopy({ id: rec.id, recipe: preset.id }, key, preset.label);
        } else {
          handleOrdinaryCopy("copy_bundle", { id: rec.id, recipe: preset.id }, key, preset.label);
        }
      });
      presetRow.appendChild(btn);
    }
    body.appendChild(presetRow);
  }

  // Borderless Property Group Fields + Multi-Select Copy Toggle
  const inSelectMode = state.selectMode && state.selectRecordId === rec.id && recFields.length > 0;
  const savedPref = savedCopyPreference(rec.template_id);
  const canPersistPref = rec.template_id !== "custom";

  const fieldsWrap = el("div", "");
  const fieldsHead = el("div", "drawer-fields-head");
  const fieldsLabel = el("span", "drawer-fields-label");
  fieldsLabel.appendChild(el("span", "", s.fieldsTitle));
  if (canPersistPref && savedPref) {
    fieldsLabel.appendChild(el("span", "", `· ${s.copyPrefSavedTag}`));
  }
  fieldsHead.appendChild(fieldsLabel);

  if (recFields.length > 1) {
    const selToggle = el("button", inSelectMode ? "btn btn-xs btn-primary" : "btn btn-xs btn-ghost");
    selToggle.type = "button";
    selToggle.dataset.action = "toggle-select-mode";
    selToggle.setAttribute("aria-pressed", inSelectMode ? "true" : "false");
    selToggle.append(
      createIcon("listChecks", 12),
      el("span", "", inSelectMode ? s.btnSelectDone : s.btnSelectCopy)
    );
    selToggle.addEventListener("click", () => toggleSelectMode(rec));
    fieldsHead.appendChild(selToggle);
  }
  fieldsWrap.appendChild(fieldsHead);

  const selectedSet = inSelectMode ? new Set(state.selectedFields) : null;
  const allFieldKeys = recFields.map((f) => f.key);
  const orderedSelected = inSelectMode
    ? resolveOrderedSelection(allFieldKeys, selectedSet, savedPref)
    : [];

  const propGroup = el("div", "op-prop-group");
  for (const field of recFields) {
    const plainText = revealed && typeof revealed[field.key] === "string" ? revealed[field.key] : null;
    const displayVal = plainText !== null ? plainText : field.display;
    const isMono = MONO_FIELD_KEYS.has(field.key);

    const buildValueNode = () => {
      if (field.key === "entries") {
        const subList = el("div", "pp-entries-sublist");
        for (const pair of parseEntryLines(displayVal)) {
          const line = el("div", "pp-entry-line");
          line.append(
            el("span", "pp-entry-k", pair.k),
            el("span", plainText === null && field.level >= 2 ? "pp-entry-v mono" : "pp-entry-v", pair.v)
          );
          subList.appendChild(line);
        }
        return subList;
      }
      return el("div", isMono ? "op-prop-val mono" : "op-prop-val", displayVal);
    };

    if (inSelectMode) {
      const checked = selectedSet.has(field.key);
      const row = el("button", "op-prop-row");
      row.type = "button";
      row.dataset.fieldKey = field.key;
      row.setAttribute("role", "checkbox");
      row.setAttribute("aria-checked", checked ? "true" : "false");

      const left = el("div", "op-prop-select-left");
      const checkBox = el("span", checked ? "field-check is-on" : "field-check");
      if (checked) checkBox.appendChild(createIcon("check", 11));

      const main = el("div", "op-prop-main");
      const lbl = el("div", "op-prop-label");
      lbl.appendChild(el("span", "", field.label));
      if (field.level >= 3) {
        lbl.appendChild(el("span", "status-tag op-prop-l3-tag", s.level3Short));
      }
      main.append(lbl, buildValueNode());
      left.append(checkBox, main);
      row.appendChild(left);
      row.addEventListener("click", () => toggleSelectedField(field.key, rec));
      propGroup.appendChild(row);
    } else {
      const feedbackKey = `field:${rec.id}:${field.key}`;
      const copied = state.copiedKey === feedbackKey;
      const row = el("button", "op-prop-row");
      row.type = "button";
      row.dataset.fieldKey = field.key;
      row.dataset.copyField = field.key;

      const main = el("div", "op-prop-main");
      const lbl = el("div", "op-prop-label");
      lbl.appendChild(el("span", "", field.label));
      if (field.level >= 3) {
        lbl.appendChild(el("span", "status-tag op-prop-l3-tag", s.level3Short));
      }
      main.append(lbl, buildValueNode());

      const copyHint = el("span", copied ? "op-prop-copy is-copied" : "op-prop-copy");
      copyHint.append(
        createIcon(copied ? "check" : field.sensitive ? "lock" : "copy", 12),
        el("span", "", copied ? s.btnCopied : field.sensitive ? s.btnCopySensitive : s.btnCopy)
      );

      row.append(main, copyHint);
      row.addEventListener("click", () => {
        if (field.sensitive) {
          handleSensitiveCopy({ id: rec.id, field: field.key }, feedbackKey, field.label);
        } else {
          handleOrdinaryCopy("copy_field", { id: rec.id, field: field.key }, feedbackKey, field.label);
        }
      });
      propGroup.appendChild(row);
    }
  }

  fieldsWrap.appendChild(propGroup);
  body.appendChild(fieldsWrap);
  panel.appendChild(body);

  // Floating Dark Multi-Select Dock (sticky at bottom of Inspector drawer)
  if (inSelectMode) {
    const fieldByKey = new Map(recFields.map((f) => [f.key, f]));
    const hasSelectedL3 = orderedSelected.some((k) => {
      const f = fieldByKey.get(k);
      return Boolean(f && (f.sensitive || f.level === 3));
    });

    const dock = el("div", "multiselect-dock");
    dock.dataset.testid = "select-copy-bar";

    const info = el("div", "multiselect-dock-info");
    const countEl = el("span", "multiselect-dock-count tabular", s.selectCountOf(orderedSelected.length, recFields.length));
    countEl.dataset.testid = "select-count";
    info.appendChild(countEl);

    if (hasSelectedL3) {
      const l3Hint = el("span", "multiselect-dock-l3");
      l3Hint.dataset.testid = "select-l3-hint";
      l3Hint.append(createIcon("lock", 11), el("span", "", s.selectL3Hint));
      info.appendChild(l3Hint);
    }

    const acts = el("div", "multiselect-dock-actions");
    if (canPersistPref) {
      if (savedPref) {
        const resetBtn = el("button", "ms-btn", s.btnResetCopyPref);
        resetBtn.type = "button";
        resetBtn.dataset.action = "reset-copy-pref";
        resetBtn.disabled = state.busyAction === "save_copy_preference";
        resetBtn.addEventListener("click", () => handleResetCopyPreference(rec.template_id, rec.id));
        acts.appendChild(resetBtn);
      }

      const savePrefBtn = el("button", "ms-btn", s.btnSaveCopyPref);
      savePrefBtn.type = "button";
      savePrefBtn.dataset.action = "save-copy-pref";
      savePrefBtn.disabled = orderedSelected.length === 0 || state.busyAction === "save_copy_preference";
      savePrefBtn.addEventListener("click", () => handleSaveCopyPreference(rec.template_id, orderedSelected, rec.id));
      acts.appendChild(savePrefBtn);
    }

    const copySelKey = `custom-select:${rec.id}`;
    const copySelCopied = state.copiedKey === copySelKey;
    const copySelBtn = el("button", "ms-btn is-solid");
    copySelBtn.type = "button";
    copySelBtn.dataset.action = "copy-selected";
    copySelBtn.disabled = orderedSelected.length === 0;
    if (hasSelectedL3 && !copySelCopied) {
      copySelBtn.appendChild(createIcon("lock", 11));
    } else if (copySelCopied) {
      copySelBtn.appendChild(createIcon("check", 11));
    }
    copySelBtn.appendChild(el("span", "", copySelCopied ? s.btnCopied : s.btnCopySelected));
    copySelBtn.addEventListener("click", () => {
      if (orderedSelected.length === 0) return;
      const label = rec.title || templateLabel(rec.template_id);
      const params = { id: rec.id, fields: orderedSelected };
      if (hasSelectedL3) {
        handleSensitiveCopy(params, copySelKey, label);
      } else {
        handleOrdinaryCopy("copy_bundle", params, copySelKey, label);
      }
    });
    acts.appendChild(copySelBtn);

    dock.append(info, acts);
    panel.appendChild(dock);
  }

  backdrop.appendChild(panel);
  return backdrop;
}

/* ============================================================
   Modal Sheets: My Card, Record Create/Edit, Sensitivity, Subjects, Security
   ============================================================ */

function closeDrawer() {
  state.drawer = null;
  renderSheet();
}

function buildModalShell(titleText, bodyNode, footerButtons = []) {
  const s = t();
  const backdrop = el("div", "modal-backdrop");
  backdrop.addEventListener("click", (e) => {
    if (e.target === backdrop) closeDrawer();
  });

  const modal = el("div", "modal-box");
  modal.setAttribute("role", "dialog");
  modal.setAttribute("aria-modal", "true");

  const head = el("div", "modal-head");
  head.appendChild(el("h2", "modal-title", titleText));
  const closeBtn = el("button", "btn btn-ghost btn-icon");
  closeBtn.type = "button";
  closeBtn.setAttribute("aria-label", s.btnClose);
  closeBtn.appendChild(createIcon("x", 15));
  closeBtn.addEventListener("click", closeDrawer);
  head.appendChild(closeBtn);

  const body = el("div", "modal-body");
  body.appendChild(bodyNode);

  modal.append(head, body);
  if (footerButtons.length > 0) {
    const foot = el("div", "modal-foot");
    for (const btn of footerButtons) foot.appendChild(btn);
    modal.appendChild(foot);
  }
  backdrop.appendChild(modal);
  return backdrop;
}

/* --- 1. Edit My Card Modal --- */
function openMyCardDrawer() {
  const fields = state.overview?.my_card?.fields || [];
  const byKey = new Map(fields.map((f) => [f.key, f]));
  const initVal = (key) => {
    const f = byKey.get(key);
    return f && f.level === 1 ? f.display : "";
  };
  const initPlaceholder = (key) => {
    const f = byKey.get(key);
    return f ? f.display : "";
  };
  const savedAddrPref = savedCopyPreference("address");
  state.drawer = {
    kind: "mycard",
    saving: false,
    error: "",
    touched: {},
    values: {
      name: initVal("name"),
      gender: initVal("gender"),
      display_name: initVal("display_name"),
      phone: initVal("phone"),
      email: initVal("email"),
    },
    placeholders: {
      name: initPlaceholder("name"),
      display_name: initPlaceholder("display_name"),
      phone: initPlaceholder("phone"),
      email: initPlaceholder("email"),
    },
    addrPrefInitial: savedAddrPref ? savedAddrPref.slice() : null,
    addrPrefSelected: savedAddrPref ? savedAddrPref.slice() : ADDRESS_DEFAULT_COPY_FIELDS.slice(),
    addrPrefResetToDefault: false,
  };
  renderSheet();
}

function renderMyCardDrawer() {
  const s = t();
  const d = state.drawer;
  const body = document.createDocumentFragment();

  if (d.error) body.appendChild(el("div", "form-error-box", d.error));
  body.appendChild(el("div", "form-hint-box", s.drawerMyCardHint));

  const grid = el("div", "form-grid-2");
  const addTextField = (key, label, full = false) => {
    const grp = el("div", full ? "form-field is-full" : "form-field");
    grp.appendChild(el("label", "form-label", label));
    const inp = document.createElement("input");
    inp.className = key === "phone" || key === "email" ? "form-input mono" : "form-input";
    inp.dataset.mycardField = key;
    inp.value = d.values[key] || "";
    inp.placeholder = d.placeholders[key] || "";
    inp.addEventListener("input", (e) => {
      d.values[key] = e.target.value;
      d.touched[key] = true;
    });
    grp.appendChild(inp);
    grid.appendChild(grp);
  };

  addTextField("name", s.fieldName);

  const gGrp = el("div", "form-field");
  gGrp.appendChild(el("label", "form-label", s.fieldGender));
  const gSel = document.createElement("select");
  gSel.className = "form-select";
  gSel.dataset.mycardField = "gender";
  for (const [val, lbl] of [
    ["", s.genderUnset],
    ["male", s.genderMale],
    ["female", s.genderFemale],
  ]) {
    const opt = document.createElement("option");
    opt.value = val;
    opt.textContent = lbl;
    if (d.values.gender === val) opt.selected = true;
    gSel.appendChild(opt);
  }
  gSel.addEventListener("change", (e) => {
    d.values.gender = e.target.value;
    d.touched.gender = true;
  });
  gGrp.appendChild(gSel);
  grid.appendChild(gGrp);

  addTextField("display_name", s.fieldDisplayName, true);
  addTextField("phone", s.fieldPhone);
  addTextField("email", s.fieldEmail);

  body.appendChild(grid);

  // Default Shipping Address Quick-Copy Field Picker (8 fields)
  const addrSpecs = addressTemplateFields();
  const allAddrKeys = addrSpecs.map((f) => f.key);
  const selectedAddrSet = new Set(d.addrPrefSelected);
  const orderedAddrSelection = d.addrPrefResetToDefault
    ? ADDRESS_DEFAULT_COPY_FIELDS.slice()
    : resolveOrderedSelection(allAddrKeys, selectedAddrSet, d.addrPrefInitial);
  const isDefaultAddrSelection = arraysEqual(orderedAddrSelection, ADDRESS_DEFAULT_COPY_FIELDS);

  const prefSection = el("div", "pref-section");
  prefSection.dataset.testid = "mycard-addr-pref";

  const prefHead = el("div", "pref-head");
  prefHead.appendChild(el("span", "form-label", s.myCardAddrPrefTitle));

  if ((d.addrPrefInitial !== null && !d.addrPrefResetToDefault) || !isDefaultAddrSelection) {
    const resetLink = el("button", "form-link-btn", s.btnResetCopyPref);
    resetLink.type = "button";
    resetLink.dataset.action = "mycard-reset-addr-pref";
    resetLink.addEventListener("click", () => {
      d.addrPrefSelected = ADDRESS_DEFAULT_COPY_FIELDS.slice();
      d.addrPrefResetToDefault = true;
      d.error = "";
      renderSheet();
    });
    prefHead.appendChild(resetLink);
  }
  prefSection.appendChild(prefHead);
  prefSection.appendChild(el("p", "form-sub-desc tabular", s.myCardAddrPrefDesc(orderedAddrSelection.length)));

  const chipGroup = el("div", "chip-picker");
  chipGroup.setAttribute("role", "group");
  chipGroup.setAttribute("aria-label", s.myCardAddrPrefTitle);

  for (const spec of addrSpecs) {
    const active = selectedAddrSet.has(spec.key);
    const chip = el("button", active ? "pick-chip is-active" : "pick-chip");
    chip.type = "button";
    chip.dataset.addrChip = spec.key;
    chip.setAttribute("role", "checkbox");
    chip.setAttribute("aria-checked", active ? "true" : "false");
    if (active) chip.appendChild(createIcon("check", 11));
    chip.appendChild(el("span", "", spec.label));
    chip.addEventListener("click", () => {
      const next = new Set(d.addrPrefSelected);
      if (next.has(spec.key)) {
        next.delete(spec.key);
      } else {
        next.add(spec.key);
      }
      d.addrPrefSelected = resolveOrderedSelection(allAddrKeys, next, d.addrPrefInitial);
      d.addrPrefResetToDefault = false;
      d.error = "";
      renderSheet();
    });
    chipGroup.appendChild(chip);
  }
  prefSection.appendChild(chipGroup);
  body.appendChild(prefSection);

  const cancelBtn = el("button", "btn btn-sm", s.btnCancel);
  cancelBtn.type = "button";
  cancelBtn.addEventListener("click", closeDrawer);

  const saveBtn = el("button", "btn btn-primary btn-sm", d.saving ? s.btnSaving : s.btnSave);
  saveBtn.type = "button";
  saveBtn.dataset.action = "save-mycard";
  saveBtn.disabled = d.saving;
  saveBtn.addEventListener("click", async () => {
    const payload = {};
    let cardChanged = 0;
    for (const key of ["name", "gender", "display_name", "phone", "email"]) {
      if (d.touched[key]) {
        payload[key] = d.values[key];
        cardChanged += 1;
      }
    }

    const currentSelected = d.addrPrefResetToDefault
      ? ADDRESS_DEFAULT_COPY_FIELDS.slice()
      : resolveOrderedSelection(allAddrKeys, new Set(d.addrPrefSelected), d.addrPrefInitial);
    if (currentSelected.length === 0) {
      d.error = s.copyPrefEmptyError;
      renderSheet();
      return;
    }

    let prefChanged = false;
    let prefPayloadFields = null;
    if (d.addrPrefResetToDefault) {
      if (d.addrPrefInitial !== null) {
        prefChanged = true;
        prefPayloadFields = [];
      }
    } else if (d.addrPrefInitial === null) {
      if (!arraysEqual(currentSelected, ADDRESS_DEFAULT_COPY_FIELDS)) {
        prefChanged = true;
        prefPayloadFields = currentSelected;
      }
    } else if (!arraysEqual(currentSelected, d.addrPrefInitial)) {
      prefChanged = true;
      prefPayloadFields = currentSelected;
    }

    if (cardChanged === 0 && !prefChanged) {
      d.error = s.formNoChanges;
      renderSheet();
      return;
    }

    d.saving = true;
    d.error = "";
    renderSheet();
    try {
      let version = state.overview.version;
      let lastToast = "";
      if (cardChanged > 0) {
        const res = await invokeAction("save_mycard", { ...payload, version });
        if (typeof res?.data?.version === "number") {
          version = res.data.version;
        } else {
          const fresh = await queryOverview();
          if (typeof fresh?.version === "number") version = fresh.version;
        }
        lastToast = res?.toast || s.btnSave;
        d.touched = {};
      }
      if (prefChanged) {
        const res = await invokeAction("save_copy_preference", {
          version,
          template_id: "address",
          fields: prefPayloadFields,
        });
        lastToast = res?.toast || lastToast || (prefPayloadFields.length === 0 ? s.copyPrefReset : s.copyPrefSaved);
      }
      closeDrawer();
      showToast(lastToast || s.btnSave);
      await loadOverview(state.inspectorId);
    } catch (err) {
      d.saving = false;
      d.error = mapActionError(err);
      if (err?.code === "conflict" || err?.code === "locked") {
        await loadOverview(state.inspectorId);
      }
      renderSheet();
    }
  });

  return buildModalShell(s.drawerMyCardTitle, body, [cancelBtn, saveBtn]);
}

/* --- 2. Create / Edit Record Modal --- */
function openRecordDrawer(rec, initialTemplateId = "") {
  const templates = state.overview?.templates || [];
  const subjects = state.overview?.subjects || [];
  const isEdit = Boolean(rec);
  const templateId = isEdit
    ? rec.template_id
    : initialTemplateId && (templates.length === 0 || templates.some((item) => item.id === initialTemplateId))
      ? initialTemplateId
      : templates[0]?.id || "address";
  const revealed = isEdit && state.revealedRecordId === rec.id ? state.revealedFields : null;

  const values = {};
  const placeholders = {};
  const existingKeys = {};

  if (isEdit) {
    for (const f of rec.fields || []) {
      existingKeys[f.key] = true;
      if (revealed && typeof revealed[f.key] === "string") {
        values[f.key] = revealed[f.key];
      } else if (f.level === 1) {
        values[f.key] = f.display;
      } else {
        values[f.key] = "";
        placeholders[f.key] = f.display;
      }
    }
  }

  state.drawer = {
    kind: "record",
    isEdit,
    recordId: isEdit ? rec.id : "",
    templateId,
    subjectId: isEdit ? rec.subject_id : subjects[0]?.id || "",
    title: isEdit ? rec.title || "" : "",
    titleTouched: false,
    pinned: isEdit ? Boolean(rec.pinned) : false,
    pinnedInitial: isEdit ? Boolean(rec.pinned) : false,
    values,
    placeholders,
    existingKeys,
    touched: {},
    cleared: {},
    saving: false,
    error: "",
  };
  renderSheet();
}

function renderRecordDrawer() {
  const s = t();
  const d = state.drawer;
  const templates = state.overview?.templates || [];
  const subjects = state.overview?.subjects || [];
  const currentTpl = templates.find((item) => item.id === d.templateId) || templates[0];
  const body = document.createDocumentFragment();

  if (d.error) body.appendChild(el("div", "form-error-box", d.error));
  if (d.isEdit) body.appendChild(el("div", "form-hint-box", s.formEditMaskedHint));

  const metaGrid = el("div", "form-grid-2");

  const tplGrp = el("div", "form-field");
  tplGrp.appendChild(el("label", "form-label", s.formTemplate));
  const tplSel = document.createElement("select");
  tplSel.className = "form-select";
  tplSel.dataset.recordField = "template_id";
  tplSel.disabled = d.isEdit;
  for (const tpl of templates) {
    const opt = document.createElement("option");
    opt.value = tpl.id;
    opt.textContent = tpl.label;
    if (tpl.id === d.templateId) opt.selected = true;
    tplSel.appendChild(opt);
  }
  tplSel.addEventListener("change", (e) => {
    d.templateId = e.target.value;
    d.values = {};
    d.touched = {};
    d.cleared = {};
    renderSheet();
  });
  tplGrp.appendChild(tplSel);
  metaGrid.appendChild(tplGrp);

  const subjGrp = el("div", "form-field");
  subjGrp.appendChild(el("label", "form-label", s.formSubject));
  const subjSel = document.createElement("select");
  subjSel.className = "form-select";
  subjSel.dataset.recordField = "subject_id";
  for (const subj of subjects) {
    const opt = document.createElement("option");
    opt.value = subj.id;
    opt.textContent = subj.title;
    if (subj.id === d.subjectId) opt.selected = true;
    subjSel.appendChild(opt);
  }
  subjSel.addEventListener("change", (e) => {
    d.subjectId = e.target.value;
  });
  subjGrp.appendChild(subjSel);
  metaGrid.appendChild(subjGrp);

  const titleGrp = el("div", "form-field is-full");
  titleGrp.appendChild(el("label", "form-label", s.formTitle));
  const titleInp = document.createElement("input");
  titleInp.className = "form-input";
  titleInp.dataset.recordField = "title";
  titleInp.value = d.title;
  titleInp.placeholder = s.formTitlePlaceholder;
  titleInp.addEventListener("input", (e) => {
    d.title = e.target.value;
    d.titleTouched = true;
  });
  titleGrp.appendChild(titleInp);
  metaGrid.appendChild(titleGrp);
  body.appendChild(metaGrid);

  const pinRow = el("label", "form-check-row");
  const pinBox = document.createElement("input");
  pinBox.type = "checkbox";
  pinBox.checked = d.pinned;
  pinBox.addEventListener("change", (e) => {
    d.pinned = e.target.checked;
  });
  pinRow.append(pinBox, el("span", "", s.formPinned));
  body.appendChild(pinRow);

  const fieldGrid = el("div", "form-grid-2");
  const specs = (currentTpl?.fields || []).filter((spec) => {
    if (d.templateId === "custom" && /^(label|value)_[1-3]$/.test(spec.key)) {
      return Boolean(d.existingKeys[spec.key]);
    }
    return true;
  });

  for (const spec of specs) {
    const isFull = MULTILINE_FIELD_KEYS.has(spec.key) || spec.key === "title" || spec.key === "display_name";
    const grp = el("div", isFull ? "form-field is-full" : "form-field");
    const head = el("div", "form-field-head");

    const labelRow = el("div", "form-label-row");
    labelRow.appendChild(el("label", "form-label", spec.label));
    if (spec.default_level >= 3) {
      labelRow.appendChild(el("span", "status-tag op-prop-l3-tag", `L${spec.default_level}`));
    }
    head.appendChild(labelRow);

    if (d.isEdit && d.existingKeys[spec.key]) {
      const clearBtn = el("button", "form-link-btn", d.cleared[spec.key] ? s.formUndoClear : s.formClearField);
      clearBtn.type = "button";
      clearBtn.addEventListener("click", () => {
        d.cleared[spec.key] = !d.cleared[spec.key];
        if (d.cleared[spec.key]) {
          d.values[spec.key] = "";
          d.touched[spec.key] = true;
        }
        renderSheet();
      });
      head.appendChild(clearBtn);
    }
    grp.appendChild(head);

    if (spec.key === "gender") {
      const sel = document.createElement("select");
      sel.className = "form-select";
      sel.dataset.fieldInput = spec.key;
      for (const [val, lbl] of [
        ["", s.genderUnset],
        ["male", s.genderMale],
        ["female", s.genderFemale],
      ]) {
        const opt = document.createElement("option");
        opt.value = val;
        opt.textContent = lbl;
        if ((d.values[spec.key] || "") === val) opt.selected = true;
        sel.appendChild(opt);
      }
      sel.addEventListener("change", (e) => {
        d.values[spec.key] = e.target.value;
        d.touched[spec.key] = true;
        d.cleared[spec.key] = false;
      });
      grp.appendChild(sel);
    } else if (MULTILINE_FIELD_KEYS.has(spec.key)) {
      const ta = document.createElement("textarea");
      ta.className = spec.key === "entries" ? "form-textarea mono" : "form-textarea";
      ta.dataset.fieldInput = spec.key;
      ta.disabled = Boolean(d.cleared[spec.key]);
      ta.value = d.values[spec.key] || "";
      ta.placeholder = d.cleared[spec.key]
        ? s.formWillClear
        : spec.key === "entries"
          ? d.placeholders[spec.key] || s.formEntriesPlaceholder
          : d.placeholders[spec.key] || "";
      ta.addEventListener("input", (e) => {
        d.values[spec.key] = e.target.value;
        d.touched[spec.key] = true;
      });
      grp.appendChild(ta);
      if (spec.key === "entries") {
        grp.appendChild(el("p", "form-sub-desc", s.formEntriesHint));
      }
    } else {
      const inp = document.createElement("input");
      inp.className = MONO_FIELD_KEYS.has(spec.key) ? "form-input mono" : "form-input";
      inp.dataset.fieldInput = spec.key;
      inp.disabled = Boolean(d.cleared[spec.key]);
      inp.value = d.values[spec.key] || "";
      inp.placeholder = d.cleared[spec.key]
        ? s.formWillClear
        : d.placeholders[spec.key] || (DATE_FIELD_KEYS.has(spec.key) ? s.formDatePlaceholder : "");
      inp.addEventListener("input", (e) => {
        d.values[spec.key] = e.target.value;
        d.touched[spec.key] = true;
      });
      grp.appendChild(inp);
    }
    fieldGrid.appendChild(grp);
  }
  body.appendChild(fieldGrid);

  const cancelBtn = el("button", "btn btn-sm", s.btnCancel);
  cancelBtn.type = "button";
  cancelBtn.addEventListener("click", closeDrawer);

  const saveBtn = el("button", "btn btn-primary btn-sm", d.saving ? s.btnSaving : s.btnSave);
  saveBtn.type = "button";
  saveBtn.dataset.action = "save-record";
  saveBtn.disabled = d.saving;
  saveBtn.addEventListener("click", async () => {
    const fieldsPayload = {};
    for (const spec of specs) {
      if (d.cleared[spec.key]) {
        fieldsPayload[spec.key] = "";
      } else if (d.touched[spec.key]) {
        const val = String(d.values[spec.key] || "").trim();
        if (d.isEdit || val !== "") {
          fieldsPayload[spec.key] = val;
        }
      }
    }

    const payload = { version: state.overview.version };
    if (d.isEdit) {
      payload.id = d.recordId;
    } else {
      payload.template_id = d.templateId;
    }
    if (d.subjectId) payload.subject_id = d.subjectId;
    if (d.titleTouched || (!d.isEdit && d.title.trim())) {
      payload.title = d.title.trim();
    }
    if (d.pinned !== d.pinnedInitial || (!d.isEdit && d.pinned)) {
      payload.pinned = d.pinned;
    }
    if (Object.keys(fieldsPayload).length > 0) {
      payload.fields = fieldsPayload;
    }

    if (!d.isEdit && Object.keys(fieldsPayload).length === 0) {
      d.error = s.formNoChanges;
      renderSheet();
      return;
    }
    if (
      d.isEdit &&
      Object.keys(fieldsPayload).length === 0 &&
      !d.titleTouched &&
      d.pinned === d.pinnedInitial &&
      d.subjectId === state.record?.subject_id
    ) {
      d.error = s.formNoChanges;
      renderSheet();
      return;
    }

    d.saving = true;
    d.error = "";
    renderSheet();
    try {
      const res = await invokeAction("save_record", payload);
      const savedId = res?.data?.id || d.recordId;
      const keepInspector = d.isEdit && state.inspectorId === savedId ? savedId : "";
      closeDrawer();
      showToast(res.toast || s.btnSave);
      await loadOverview(keepInspector);
    } catch (err) {
      d.saving = false;
      d.error = mapActionError(err);
      if (err?.code === "conflict" || err?.code === "locked") {
        await loadOverview(state.inspectorId);
      }
      renderSheet();
    }
  });

  return buildModalShell(d.isEdit ? s.drawerEditRecord : s.drawerNewRecord, body, [cancelBtn, saveBtn]);
}

/* --- 3. Sensitivity Control Modal --- */
function openSensitivityDrawer(rec) {
  state.drawer = {
    kind: "sensitivity",
    recordId: rec.id,
    pendingConfirm: null,
    error: "",
    busy: false,
  };
  renderSheet();
}

async function applySensitivityChange(field, level, confirmed) {
  const s = t();
  const d = state.drawer;
  if (!d || d.kind !== "sensitivity") return;
  d.busy = true;
  d.error = "";
  renderSheet();
  try {
    const params = {
      version: state.overview.version,
      id: d.recordId,
      level,
    };
    if (field) params.field = field;
    if (confirmed) params.confirmed = true;
    const res = await invokeAction("update_sensitivity", params);
    d.busy = false;
    d.pendingConfirm = null;
    showToast(res.toast || s.btnSave);
    await loadOverview(d.recordId);
    renderSheet();
  } catch (err) {
    d.busy = false;
    if (err?.code === "confirmation_required") {
      d.pendingConfirm = { field, level };
      renderSheet();
      return;
    }
    d.error = mapActionError(err);
    if (err?.code === "conflict" || err?.code === "locked") {
      await loadOverview(d.recordId);
    }
    renderSheet();
  }
}

function renderSensitivityDrawer() {
  const s = t();
  const d = state.drawer;
  const rec = state.record;
  if (!rec) return null;

  const body = document.createDocumentFragment();
  body.appendChild(el("div", "form-hint-box", s.drawerSensitivitySub));
  if (d.error) body.appendChild(el("div", "form-error-box", d.error));

  if (d.pendingConfirm) {
    const panel = el("div", "confirm-panel");
    panel.append(
      el("div", "confirm-panel-title", s.sensConfirmTitle),
      el("div", "confirm-panel-body", s.sensConfirmBody)
    );
    const acts = el("div", "confirm-panel-actions");
    const cCancel = el("button", "btn btn-xs", s.btnCancel);
    cCancel.type = "button";
    cCancel.addEventListener("click", () => {
      d.pendingConfirm = null;
      renderSheet();
    });
    const cOk = el("button", "btn btn-primary btn-xs", s.sensConfirmBtn);
    cOk.type = "button";
    cOk.dataset.action = "confirm-l1";
    cOk.addEventListener("click", () => {
      applySensitivityChange(d.pendingConfirm.field, d.pendingConfirm.level, true);
    });
    acts.append(cCancel, cOk);
    panel.appendChild(acts);
    body.appendChild(panel);
  }

  const levelChoices = [
    { val: 0, label: s.levelInherit },
    { val: 1, label: s.level1Short },
    { val: 2, label: s.level2Short },
    { val: 3, label: s.level3Short, l3: true },
  ];

  const makeRow = (label, currentVal, fieldKey, currentEffective) => {
    const row = el("div", "drawer-list-row");
    row.appendChild(el("span", "form-label", label));
    const pills = el("div", "sens-pills");
    for (const ch of levelChoices) {
      const btn = el("button", ch.l3 ? "sens-pill is-l3" : "sens-pill", ch.label);
      btn.type = "button";
      btn.disabled = d.busy;
      btn.setAttribute("aria-pressed", currentVal === ch.val ? "true" : "false");
      btn.addEventListener("click", () => {
        if (ch.val === 1 && currentEffective > 1) {
          d.pendingConfirm = { field: fieldKey, level: 1 };
          renderSheet();
          return;
        }
        applySensitivityChange(fieldKey, ch.val, false);
      });
      pills.appendChild(btn);
    }
    row.appendChild(pills);
    return row;
  };

  const recGroup = el("div", "op-prop-group");
  recGroup.appendChild(makeRow(s.sensRecordRow, rec.level || 0, "", rec.max_level));
  body.appendChild(recGroup);

  body.appendChild(el("div", "form-section-eyebrow", s.sensFieldsHeading));
  const fieldGroup = el("div", "op-prop-group");
  for (const f of rec.fields || []) {
    fieldGroup.appendChild(makeRow(f.label, f.level, f.key, f.level));
  }
  body.appendChild(fieldGroup);

  const closeBtn = el("button", "btn btn-primary btn-sm", s.btnClose);
  closeBtn.type = "button";
  closeBtn.addEventListener("click", closeDrawer);

  return buildModalShell(s.drawerSensitivityTitle, body, [closeBtn]);
}

/* --- 4. Subjects Modal --- */
function openSubjectsDrawer() {
  state.drawer = {
    kind: "subjects",
    editId: "",
    kindVal: "person",
    title: "",
    saving: false,
    error: "",
  };
  renderSheet();
}

function renderSubjectsDrawer() {
  const s = t();
  const d = state.drawer;
  const subjects = state.overview?.subjects || [];
  const body = document.createDocumentFragment();

  body.appendChild(el("div", "form-hint-box", s.drawerSubjectsSub));
  if (d.error) body.appendChild(el("div", "form-error-box", d.error));

  const list = el("div", "op-prop-group");
  for (const subj of subjects) {
    const row = el("div", "drawer-list-row");
    const left = el("div", "drawer-list-row-left");
    left.append(
      createIcon(subj.kind === "organization" ? "building" : "user", 15),
      el("span", "", subj.title),
      el("span", "status-tag", subj.kind === "organization" ? s.subjectKindOrg : s.subjectKindPerson)
    );
    const right = el("div", "drawer-list-row-right");
    const editBtn = el("button", "btn btn-ghost btn-xs", s.btnEdit);
    editBtn.type = "button";
    editBtn.addEventListener("click", () => {
      d.editId = subj.id;
      d.kindVal = subj.kind || "person";
      d.title = subj.title;
      d.error = "";
      renderSheet();
    });
    const delBtn = el("button", "btn btn-danger btn-xs", s.btnDelete);
    delBtn.type = "button";
    delBtn.addEventListener("click", async () => {
      d.saving = true;
      d.error = "";
      renderSheet();
      try {
        const res = await invokeAction("delete_subject", {
          version: state.overview.version,
          id: subj.id,
        });
        d.saving = false;
        showToast(res.toast || s.btnDelete);
        await loadOverview(state.inspectorId);
        renderSheet();
      } catch (err) {
        d.saving = false;
        d.error = mapActionError(err);
        renderSheet();
      }
    });
    right.append(editBtn, delBtn);
    row.append(left, right);
    list.appendChild(row);
  }
  body.appendChild(list);

  body.appendChild(el("div", "form-section-eyebrow", d.editId ? s.subjectEditTitle : s.subjectAddTitle));
  const formGrid = el("div", "form-grid-2");

  const kindGrp = el("div", "form-field");
  kindGrp.appendChild(el("label", "form-label", s.formTemplate));
  const kindSel = document.createElement("select");
  kindSel.className = "form-select";
  for (const [val, lbl] of [
    ["person", s.subjectKindPerson],
    ["organization", s.subjectKindOrg],
  ]) {
    const opt = document.createElement("option");
    opt.value = val;
    opt.textContent = lbl;
    if (d.kindVal === val) opt.selected = true;
    kindSel.appendChild(opt);
  }
  kindSel.addEventListener("change", (e) => {
    d.kindVal = e.target.value;
  });
  kindGrp.appendChild(kindSel);

  const nameGrp = el("div", "form-field");
  nameGrp.appendChild(el("label", "form-label", s.subjectTitleLabel));
  const nameInp = document.createElement("input");
  nameInp.className = "form-input";
  nameInp.value = d.title;
  nameInp.placeholder = s.subjectTitlePlaceholder;
  nameInp.addEventListener("input", (e) => {
    d.title = e.target.value;
  });
  nameGrp.appendChild(nameInp);
  formGrid.append(kindGrp, nameGrp);
  body.appendChild(formGrid);

  const saveSubjBtn = el("button", "btn btn-primary btn-sm", d.saving ? s.btnSaving : d.editId ? s.btnSave : s.subjectAddBtn);
  saveSubjBtn.type = "button";
  saveSubjBtn.disabled = d.saving;
  saveSubjBtn.addEventListener("click", async () => {
    const cleanTitle = d.title.trim();
    if (!cleanTitle) {
      d.error = s.formNoChanges;
      renderSheet();
      return;
    }
    d.saving = true;
    d.error = "";
    renderSheet();
    try {
      const payload = {
        version: state.overview.version,
        kind: d.kindVal,
        title: cleanTitle,
      };
      if (d.editId) payload.id = d.editId;
      const res = await invokeAction("save_subject", payload);
      d.saving = false;
      d.editId = "";
      d.title = "";
      showToast(res.toast || s.btnSave);
      await loadOverview(state.inspectorId);
      renderSheet();
    } catch (err) {
      d.saving = false;
      d.error = mapActionError(err);
      renderSheet();
    }
  });

  const closeBtn = el("button", "btn btn-sm", s.btnClose);
  closeBtn.type = "button";
  closeBtn.addEventListener("click", closeDrawer);

  return buildModalShell(s.drawerSubjectsTitle, body, [closeBtn, saveSubjBtn]);
}

/* --- 5. Security & Passphrase Modal --- */
function openSecurityDrawer() {
  const isPass = state.overview?.key_mode === "passphrase";
  state.drawer = {
    kind: "security",
    op: isPass ? "change_passphrase" : "enable_passphrase",
    current: "",
    next: "",
    confirm: "",
    confirmed: false,
    saving: false,
    error: "",
  };
  renderSheet();
}

function renderSecurityDrawer() {
  const s = t();
  const d = state.drawer;
  const isPass = state.overview?.key_mode === "passphrase";
  const body = document.createDocumentFragment();

  const modeLabel = isPass
    ? s.modePassphrase
    : state.overview?.key_mode === "host_secret"
      ? s.modeHostSecret
      : s.modeManualKey;

  const statusGroup = el("div", "op-prop-group");
  const r = el("div", "drawer-list-row");
  r.append(el("span", "form-label", s.securityCurrentMode), el("span", "status-tag", modeLabel));
  statusGroup.appendChild(r);
  body.appendChild(statusGroup);

  if (isPass) {
    const lockNowBtn = el("button", "btn btn-sm");
    lockNowBtn.type = "button";
    lockNowBtn.append(createIcon("lock", 14), el("span", "", s.securityLockNowBtn));
    lockNowBtn.addEventListener("click", () => handleLockVault());
    body.appendChild(lockNowBtn);

    const tabs = el("div", "seg-tabs");
    for (const [op, label] of [
      ["change_passphrase", s.securityChangeTab],
      ["disable_passphrase", s.securityDisableTab],
    ]) {
      const btn = el("button", "seg-btn", label);
      btn.type = "button";
      btn.setAttribute("aria-pressed", d.op === op ? "true" : "false");
      btn.addEventListener("click", () => {
        d.op = op;
        d.error = "";
        renderSheet();
      });
      tabs.appendChild(btn);
    }
    body.appendChild(tabs);
  } else {
    body.appendChild(el("div", "form-section-eyebrow", s.securityEnableTab));
  }

  if (d.error) body.appendChild(el("div", "form-error-box", d.error));

  const addSecretInput = (labelText, key) => {
    const grp = el("div", "form-field");
    grp.appendChild(el("label", "form-label", labelText));
    const inp = document.createElement("input");
    inp.className = "form-input";
    inp.type = "password";
    inp.autocomplete = "off";
    inp.value = d[key] || "";
    inp.addEventListener("input", (e) => {
      d[key] = e.target.value;
    });
    grp.appendChild(inp);
    body.appendChild(grp);
  };

  if (d.op === "change_passphrase" || d.op === "disable_passphrase") {
    addSecretInput(s.securityCurrentPass, "current");
  }
  if (d.op === "enable_passphrase" || d.op === "change_passphrase") {
    addSecretInput(s.securityNewPass, "next");
    addSecretInput(s.securityConfirmPass, "confirm");
  }

  const checkRow = el("label", "form-check-row");
  const cb = document.createElement("input");
  cb.type = "checkbox";
  cb.checked = d.confirmed;
  cb.addEventListener("change", (e) => {
    d.confirmed = e.target.checked;
  });
  checkRow.append(cb, el("span", "", s.securityConfirmCheck));
  body.appendChild(checkRow);

  const cancelBtn = el("button", "btn btn-sm", s.btnCancel);
  cancelBtn.type = "button";
  cancelBtn.addEventListener("click", closeDrawer);

  const applyBtn = el("button", "btn btn-primary btn-sm", d.saving ? s.btnSaving : s.securitySubmitBtn);
  applyBtn.type = "button";
  applyBtn.disabled = d.saving;
  applyBtn.addEventListener("click", async () => {
    if (!d.confirmed) {
      d.error = s.securityNeedCheck;
      renderSheet();
      return;
    }
    if (d.op !== "disable_passphrase") {
      const trimmed = d.next.trim();
      if (Array.from(trimmed).length < 8 || d.next !== d.confirm) {
        d.error = s.securityPassMismatch;
        renderSheet();
        return;
      }
    }
    d.saving = true;
    d.error = "";
    renderSheet();
    try {
      const payload = {
        operation: d.op,
        confirmed: true,
      };
      if (d.op === "change_passphrase" || d.op === "disable_passphrase") {
        payload.current_passphrase = d.current;
      }
      if (d.op === "enable_passphrase" || d.op === "change_passphrase") {
        payload.new_passphrase = d.next;
        payload.confirm_passphrase = d.confirm;
      }
      const res = await invokeAction("security_action", payload);
      closeDrawer();
      showToast(res.toast || s.btnSave);
      await loadOverview(state.inspectorId);
    } catch (err) {
      d.saving = false;
      d.error = mapActionError(err);
      renderSheet();
    }
  });

  return buildModalShell(s.drawerSecurityTitle, body, [cancelBtn, applyBtn]);
}

function renderSheet() {
  const prevInspectorScroll = sheetRoot.querySelector(".drawer-body")?.scrollTop || 0;
  const prevModalScroll = sheetRoot.querySelector(".modal-body")?.scrollTop || 0;

  sheetRoot.replaceChildren();
  const nextInspectorId = state.overview?.status === "ready" ? state.inspectorId : "";
  if (nextInspectorId) {
    const inspector = renderInspectorDrawer();
    if (inspector) {
      if (nextInspectorId !== renderedInspectorId) {
        inspector.classList.add("is-entering");
      }
      sheetRoot.appendChild(inspector);
      const body = inspector.querySelector(".drawer-body");
      if (body && nextInspectorId === renderedInspectorId && prevInspectorScroll > 0) {
        body.scrollTop = prevInspectorScroll;
      }
    }
  }
  renderedInspectorId = nextInspectorId;

  const nextDrawerKind = state.drawer ? state.drawer.kind : "";
  if (!state.drawer) {
    renderedDrawerKind = "";
    return;
  }
  let modal = null;
  if (state.drawer.kind === "mycard") modal = renderMyCardDrawer();
  else if (state.drawer.kind === "record") modal = renderRecordDrawer();
  else if (state.drawer.kind === "sensitivity") modal = renderSensitivityDrawer();
  else if (state.drawer.kind === "subjects") modal = renderSubjectsDrawer();
  else if (state.drawer.kind === "security") modal = renderSecurityDrawer();
  if (modal) {
    if (nextDrawerKind !== renderedDrawerKind) {
      modal.classList.add("is-entering");
    }
    sheetRoot.appendChild(modal);
    const body = modal.querySelector(".modal-body");
    if (body && nextDrawerKind === renderedDrawerKind && prevModalScroll > 0) {
      body.scrollTop = prevModalScroll;
    }
  }
  renderedDrawerKind = nextDrawerKind;
}

/* ============================================================
   Root Render & Lifecycle
   ============================================================ */

function render() {
  const prevScroll = appRoot.querySelector(".ti-scroll");
  const scrollTop = prevScroll ? prevScroll.scrollTop : 0;

  appRoot.replaceChildren();
  if (state.loading) {
    appRoot.appendChild(buildSkeleton());
    renderSheet();
    return;
  }
  if (state.loadError && !state.overview) {
    appRoot.appendChild(buildErrorGate());
    renderSheet();
    return;
  }
  const overview = state.overview;
  if (!overview || overview.status === "needs_key") {
    appRoot.appendChild(buildNeedsKeyGate());
    renderSheet();
    return;
  }
  if (overview.status === "locked_passphrase") {
    appRoot.appendChild(buildLockedGate());
    renderSheet();
    return;
  }

  // Unified Continuous Centered Titanium Canvas (identical skeleton for 0, My Card only, and 1..N records)
  const scroll = el("div", "ti-scroll");
  scroll.dataset.testid = "titanium-canvas";
  const wrap = el("div", "ti-wrap");

  wrap.appendChild(buildCanvasHeader(overview));

  const protectedBanner = buildProtectedBanner();
  if (protectedBanner) wrap.appendChild(protectedBanner);
  const pendingBanner = buildPendingCopyBanner();
  if (pendingBanner) wrap.appendChild(pendingBanner);

  wrap.appendChild(buildTitaniumMyCard(overview));
  wrap.appendChild(buildVaultSection(overview));

  scroll.appendChild(wrap);
  appRoot.appendChild(scroll);
  if (scrollTop > 0) scroll.scrollTop = scrollTop;

  renderSheet();
}

function init() {
  subscribeTheme((theme) => {
    state.theme = theme;
  });
  subscribeInvalidate(() => {
    clearEphemeralSecrets();
    loadOverview(state.inspectorId);
  });
  window.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
      if (state.drawer) {
        closeDrawer();
      } else if (state.inspectorId) {
        closeInspector();
      }
    }
  });
  window.addEventListener("pagehide", () => {
    clearEphemeralSecrets();
    clearProtectedCountdown();
  });

  render();
  loadOverview();
}

init();
