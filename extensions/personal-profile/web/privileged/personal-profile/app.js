// Personal Profile — Privileged Rich WebUI v2 Workbench
// Zero external dependencies, pure DOM construction, memory-only ephemeral state.

import {
  copyText,
  invokeAction,
  queryOverview,
  queryRecord,
  subscribeInvalidate,
  subscribeTheme,
} from "./bridge.js";
import { createI18n, isZhLocale } from "./i18n.js";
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
  "contact",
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
  selectedId: "",
  recordLoading: false,
  record: null,
  revealedRecordId: "",
  revealedFields: null, // Ephemeral in-memory map only; cleared on switch/lock/invalidate
  selectMode: false,
  selectRecordId: "",
  selectedFields: [],
  search: "",
  filter: "all", // "all" | "pinned" | template_id
  mobileView: "list", // "list" | "detail"
  busyAction: "",
  copiedKey: "",
  pendingCopy: null, // { text, label } fallback for strict single-gesture hosts
  protectedCopy: null, // { label, expiresAt, totalSeconds }
  drawer: null, // { kind, ... }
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
  render();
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
  render();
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
    const bar = document.getElementById("pp-protected-countdown");
    if (bar) {
      const titleEl = bar.querySelector("[data-pc-title]");
      const fillEl = bar.querySelector("[data-pc-fill]");
      if (titleEl) titleEl.textContent = t().protectedCopyTitle(left);
      if (fillEl) fillEl.style.width = `${Math.max(0, Math.min(100, (left / state.protectedCopy.totalSeconds) * 100))}%`;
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
  const item = el("div", isError ? "pp-toast is-error" : "pp-toast", message);
  toastRoot.appendChild(item);
  requestAnimationFrame(() => item.classList.add("is-visible"));
  if (toastTimer) clearTimeout(toastTimer);
  toastTimer = setTimeout(() => {
    item.classList.remove("is-visible");
  }, 2600);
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

function isNarrowViewport() {
  return typeof window !== "undefined" && window.innerWidth < 860;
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

function initialsOf(text) {
  const clean = String(text || "").trim();
  if (!clean) return "ID";
  const chars = Array.from(clean);
  if (/[\u4e00-\u9fff]/.test(chars[0])) {
    return chars[0];
  }
  const parts = clean.split(/\s+/).filter(Boolean);
  if (parts.length >= 2) {
    return (parts[0][0] + parts[1][0]).toUpperCase();
  }
  return clean.slice(0, 2).toUpperCase();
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

function filteredRecords() {
  const records = state.overview?.records || [];
  const q = state.search.trim().toLowerCase();
  return records.filter((rec) => {
    if (state.filter === "pinned" && !rec.pinned) return false;
    if (state.filter !== "all" && state.filter !== "pinned" && rec.template_id !== state.filter) {
      return false;
    }
    if (!q) return true;
    const hay = [
      rec.title,
      rec.preview,
      templateLabel(rec.template_id),
      subjectTitle(rec.subject_id),
    ]
      .join(" ")
      .toLowerCase();
    return hay.includes(q);
  });
}

async function loadOverview(preferredId = "") {
  const seq = ++loadSeq;
  try {
    const data = await queryOverview();
    if (seq !== loadSeq) return;
    state.overview = data;
    state.loading = false;
    state.loadError = "";
    document.title = createI18n(data?.locale || "zh-Hans").appTitle;
    document.documentElement.lang = isZhLocale(data?.locale) ? "zh-CN" : "en";

    if (data.status !== "ready") {
      clearEphemeralSecrets();
      clearProtectedCountdown();
      exitSelectMode();
      state.selectedId = "";
      state.record = null;
      state.drawer = null;
      render();
      return;
    }

    const records = data.records || [];
    const targetId =
      preferredId && records.some((r) => r.id === preferredId)
        ? preferredId
        : state.selectedId && records.some((r) => r.id === state.selectedId)
          ? state.selectedId
          : records.length > 0
            ? records[0].id
            : "";

    state.selectedId = targetId;
    if (state.selectMode && state.selectRecordId !== targetId) {
      exitSelectMode();
    }
    if (!targetId) {
      state.record = null;
      state.mobileView = "list";
      render();
      return;
    }
    render();
    await loadRecord(targetId, { keepReveal: false });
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
  render();
  try {
    const rec = await queryRecord(id);
    if (seq !== recordSeq) return;
    state.record = rec;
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
    render();
  } catch (err) {
    if (seq !== recordSeq) return;
    state.recordLoading = false;
    if (err?.code === "locked") {
      await loadOverview();
      return;
    }
    showToast(mapActionError(err), true);
    render();
  }
}

async function selectRecord(id, openMobileDetail = false) {
  if (state.selectedId !== id) {
    state.revealedRecordId = "";
    state.revealedFields = null;
    state.pendingCopy = null;
    exitSelectMode();
  }
  state.selectedId = id;
  if (openMobileDetail && isNarrowViewport()) {
    state.mobileView = "detail";
  }
  render();
  await loadRecord(id);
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
    render();
    return;
  }
  try {
    const res = await invokeAction("reveal_sensitive", { id: recordId });
    const fields = res?.data?.fields;
    if (fields && typeof fields === "object") {
      state.revealedRecordId = recordId;
      state.revealedFields = fields;
      render();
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
    await loadOverview(rec.id);
  } catch (err) {
    if (err?.code === "conflict" || err?.code === "locked") {
      await loadOverview(rec.id);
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
    state.selectedId = "";
    state.record = null;
    state.mobileView = "list";
    showToast(res.toast || s.btnDelete);
    await loadOverview();
  } catch (err) {
    if (err?.code === "conflict" || err?.code === "locked") {
      await loadOverview(rec.id);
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
  render();
  try {
    const res = await invokeAction("save_copy_preference", {
      version: state.overview.version,
      template_id: templateId,
      fields,
    });
    state.busyAction = "";
    showToast(res.toast || s.copyPrefSaved);
    await loadOverview(recordId || state.selectedId);
  } catch (err) {
    state.busyAction = "";
    if (err?.code === "conflict" || err?.code === "locked") {
      await loadOverview(recordId || state.selectedId);
    }
    showToast(mapActionError(err), true);
    render();
  }
}

async function handleResetCopyPreference(templateId, recordId = "") {
  const s = t();
  if (!state.overview || templateId === "custom") return;
  state.busyAction = "save_copy_preference";
  render();
  try {
    const res = await invokeAction("save_copy_preference", {
      version: state.overview.version,
      template_id: templateId,
      fields: [],
    });
    state.busyAction = "";
    showToast(res.toast || s.copyPrefReset);
    await loadOverview(recordId || state.selectedId);
    if (state.selectMode && state.record && state.record.template_id === templateId) {
      state.selectedFields = defaultSelectionForRecord(state.record);
      render();
    }
  } catch (err) {
    state.busyAction = "";
    if (err?.code === "conflict" || err?.code === "locked") {
      await loadOverview(recordId || state.selectedId);
    }
    showToast(mapActionError(err), true);
    render();
  }
}

async function handleLockVault() {
  const s = t();
  try {
    const res = await invokeAction("lock", {});
    clearEphemeralSecrets();
    clearProtectedCountdown();
    exitSelectMode();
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
   Render: Skeleton, Gates (Locked / Needs Key / Error)
   ============================================================ */

function buildSkeleton() {
  const shell = el("div", "pp-shell");
  const wrap = el("div", "pp-skel-wrap");
  const top = el("div", "pp-skel");
  top.style.height = "34px";
  const card = el("div", "pp-skel");
  card.style.height = "72px";
  const main = el("div", "pp-skel");
  main.style.height = "380px";
  wrap.append(top, card, main);
  shell.appendChild(wrap);
  return shell;
}

function buildLockedGate() {
  const s = t();
  const wrap = el("div", "pp-gate-wrap");
  const card = el("section", "pp-gate-card");

  const emblem = el("div", "pp-gate-emblem");
  emblem.appendChild(createIcon("lock", 24));

  const title = el("h1", "pp-gate-title", s.lockedTitle);
  const sub = el("p", "pp-gate-sub", s.lockedSub);

  const group = el("div", "pp-input-group");
  const label = el("label", "pp-label", s.lockedPassLabel);
  label.htmlFor = "pp-unlock-input";

  const secretWrap = el("div", "pp-secret-wrap");
  const input = document.createElement("input");
  input.id = "pp-unlock-input";
  input.className = "pp-input";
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
      unlockBtn.focus();
    }
  });

  const toggleBtn = el("button", "pp-secret-toggle");
  toggleBtn.type = "button";
  toggleBtn.setAttribute("aria-label", state.unlockVisible ? s.btnHide : s.btnReveal);
  toggleBtn.appendChild(createIcon(state.unlockVisible ? "eyeOff" : "eye", 16));
  toggleBtn.addEventListener("click", () => {
    state.unlockVisible = !state.unlockVisible;
    render();
  });

  secretWrap.append(input, toggleBtn);
  group.append(label, secretWrap);

  const unlockBtn = el("button", "pp-btn pp-btn-primary");
  unlockBtn.type = "button";
  unlockBtn.dataset.action = "unlock";
  unlockBtn.disabled = state.busyAction === "unlock";
  unlockBtn.style.height = "42px";
  unlockBtn.append(
    createIcon("unlock", 16),
    el("span", "", state.busyAction === "unlock" ? s.lockedUnlocking : s.lockedUnlockBtn)
  );
  unlockBtn.addEventListener("click", () => {
    handleUnlockSubmit();
  });

  card.append(emblem, title, sub);
  if (state.unlockError) {
    card.append(el("div", "pp-error-box", state.unlockError));
  }
  card.append(group, unlockBtn, el("div", "pp-gate-footer", s.lockedFooter));
  wrap.appendChild(card);
  return wrap;
}

function buildNeedsKeyGate() {
  const s = t();
  const wrap = el("div", "pp-gate-wrap");
  const card = el("section", "pp-gate-card");

  const emblem = el("div", "pp-gate-emblem");
  emblem.appendChild(createIcon("key", 24));

  const title = el("h1", "pp-gate-title", s.needsKeyTitle);
  const sub = el("p", "pp-gate-sub", s.needsKeySub);

  const list = el("ol", "pp-gate-steps");
  for (const step of [s.needsKeyStep1, s.needsKeyStep2, s.needsKeyStep3]) {
    list.appendChild(el("li", "", step));
  }

  const retryBtn = el("button", "pp-btn pp-btn-primary");
  retryBtn.type = "button";
  retryBtn.style.height = "42px";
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
  const wrap = el("div", "pp-gate-wrap");
  const card = el("section", "pp-gate-card");
  const emblem = el("div", "pp-gate-emblem");
  emblem.appendChild(createIcon("alert", 24));
  const title = el("h1", "pp-gate-title", s.appTitle);
  const sub = el("p", "pp-gate-sub", state.loadError || s.errGeneric);
  const retryBtn = el("button", "pp-btn pp-btn-primary");
  retryBtn.type = "button";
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
   Render: Ready Workspace
   ============================================================ */

function buildTopbar(overview) {
  const s = t();
  const bar = el("header", "pp-topbar");
  bar.dataset.testid = "utility-topbar";

  const status = el("div", "pp-topbar-status");
  const isPass = overview.key_mode === "passphrase";
  const modeLabel = isPass
    ? s.modePassphrase
    : overview.key_mode === "host_secret"
      ? s.modeHostSecret
      : s.modeManualKey;

  if (isPass) {
    const lockMark = el("span", "pp-status-lock");
    lockMark.appendChild(createIcon("lock", 13));
    status.appendChild(lockMark);
  } else {
    status.appendChild(el("span", "pp-status-dot"));
  }
  status.appendChild(el("span", "", `${s.statusPrefix} · ${modeLabel}`));

  const total = (overview.records || []).length;
  if (total > 0) {
    status.append(
      el("span", "pp-status-sep", "·"),
      el("span", "pp-status-count tabular", s.recordsCount(total))
    );
  }

  const actions = el("div", "pp-top-actions");

  const subjBtn = el("button", "pp-btn pp-btn-quiet pp-btn-sm");
  subjBtn.type = "button";
  subjBtn.dataset.action = "open-subjects";
  subjBtn.append(createIcon("users", 14), el("span", "", s.btnSubjects));
  subjBtn.addEventListener("click", () => openSubjectsDrawer());

  const secBtn = el("button", "pp-btn pp-btn-quiet pp-btn-sm");
  secBtn.type = "button";
  secBtn.dataset.action = "open-security";
  secBtn.append(createIcon("shield", 14), el("span", "", s.btnSecurity));
  secBtn.addEventListener("click", () => openSecurityDrawer());

  actions.append(subjBtn, secBtn);

  if (isPass) {
    const lockBtn = el("button", "pp-btn pp-btn-quiet pp-btn-sm");
    lockBtn.type = "button";
    lockBtn.dataset.action = "lock-vault";
    lockBtn.append(createIcon("lock", 14), el("span", "", s.btnLock));
    lockBtn.addEventListener("click", () => handleLockVault());
    actions.appendChild(lockBtn);
  }

  actions.appendChild(el("span", "pp-top-divider"));

  const newBtn = el("button", "pp-btn pp-btn-primary pp-btn-sm");
  newBtn.type = "button";
  newBtn.dataset.action = "new-record";
  newBtn.append(createIcon("plus", 14), el("span", "", s.btnNew));
  newBtn.addEventListener("click", () => openRecordDrawer(null));
  actions.appendChild(newBtn);

  bar.append(status, actions);
  return bar;
}

function collectMyCardData(overview) {
  const s = t();
  const card = overview.my_card || {};
  const fields = Array.isArray(card.fields) ? card.fields : [];
  const fieldByKey = new Map(fields.map((f) => [f.key, f]));
  const hasCardData = Boolean(card.public_summary || fields.length > 0 || card.address_id);

  const displayNameField = fieldByKey.get("display_name");
  const nameField = fieldByKey.get("name");
  const headline =
    displayNameField?.display ||
    nameField?.display ||
    (card.public_summary ? card.public_summary.split("·")[0].trim() : s.myCardTitle);

  let secondarySummary = String(card.public_summary || "").trim();
  if (secondarySummary && headline) {
    const parts = secondarySummary.split(/\s*·\s*/).filter(Boolean);
    if (parts.length > 0 && parts[0] === headline) {
      parts.shift();
      secondarySummary = parts.join(" · ");
    }
  }

  const quickItems = [];
  if (card.identity_id && nameField) {
    quickItems.push({
      id: "card-name",
      icon: "user",
      label: nameField.label || s.fieldName,
      preview: nameField.display,
      sensitive: Boolean(nameField.sensitive),
      action: () =>
        nameField.sensitive
          ? handleSensitiveCopy({ id: card.identity_id, field: "name" }, "card-name", nameField.label)
          : handleOrdinaryCopy("copy_field", { id: card.identity_id, field: "name" }, "card-name", nameField.label),
    });
  }
  const phoneField = fieldByKey.get("phone");
  if (card.contact_id && phoneField) {
    quickItems.push({
      id: "card-phone",
      icon: "phone",
      label: phoneField.label || s.fieldPhone,
      preview: phoneField.display,
      sensitive: Boolean(phoneField.sensitive),
      action: () =>
        phoneField.sensitive
          ? handleSensitiveCopy({ id: card.contact_id, field: "phone" }, "card-phone", phoneField.label)
          : handleOrdinaryCopy("copy_field", { id: card.contact_id, field: "phone" }, "card-phone", phoneField.label),
    });
  }
  const emailField = fieldByKey.get("email");
  if (card.contact_id && emailField) {
    quickItems.push({
      id: "card-email",
      icon: "mail",
      label: emailField.label || s.fieldEmail,
      preview: emailField.display,
      sensitive: Boolean(emailField.sensitive),
      action: () =>
        emailField.sensitive
          ? handleSensitiveCopy({ id: card.contact_id, field: "email" }, "card-email", emailField.label)
          : handleOrdinaryCopy("copy_field", { id: card.contact_id, field: "email" }, "card-email", emailField.label),
    });
  }
  if (card.address_id) {
    const addrSummary = (overview.records || []).find((r) => r.id === card.address_id);
    const addrSensitive = Boolean(card.address_sensitive);
    const addrCopyFields =
      Array.isArray(card.address_copy_fields) && card.address_copy_fields.length > 0
        ? card.address_copy_fields
        : null;
    const addrParams = addrCopyFields
      ? { id: card.address_id, fields: addrCopyFields }
      : { id: card.address_id, recipe: "delivery_full" };
    const hasCustomAddrPref = Boolean(savedCopyPreference("address"));
    const addrSpecsByKey = new Map(addressTemplateFields().map((f) => [f.key, f.label]));
    const tooltipKeys = addrCopyFields || ADDRESS_DEFAULT_COPY_FIELDS;
    const tooltipLabels = tooltipKeys.map((k) => addrSpecsByKey.get(k) || k);
    quickItems.push({
      id: "card-address",
      icon: "mapPin",
      label: s.myCardAddressBtn,
      preview: addrSummary?.preview || "",
      sensitive: addrSensitive,
      tooltip: s.myCardAddressTooltip(tooltipLabels),
      customTag: hasCustomAddrPref && addrCopyFields ? s.myCardAddressCustomTag(addrCopyFields.length) : "",
      action: () =>
        addrSensitive
          ? handleSensitiveCopy(addrParams, "card-address", s.myCardAddressBtn)
          : handleOrdinaryCopy("copy_bundle", addrParams, "card-address", s.myCardAddressBtn),
    });
  }

  return { card, hasCardData, headline, secondarySummary, quickItems };
}

function buildCopyPill(item, showPreview = true) {
  const s = t();
  const copied = state.copiedKey === item.id;
  const cls = [
    "pp-copy-pill",
    copied ? "is-copied" : "",
    !copied && item.sensitive ? "is-sensitive" : "",
  ]
    .filter(Boolean)
    .join(" ");
  const pill = el("button", cls);
  pill.type = "button";
  pill.dataset.copyPill = item.id;
  if (item.tooltip) pill.title = item.tooltip;
  pill.appendChild(createIcon(copied ? "check" : item.sensitive ? "shieldLock" : item.icon, 13));
  pill.appendChild(el("span", "pp-copy-pill-label", copied ? s.btnCopied : item.label));
  if (!copied && item.customTag) {
    pill.appendChild(el("span", "pp-copy-pill-tag tabular", item.customTag));
  }
  if (showPreview && !copied && item.preview) {
    pill.appendChild(el("span", "pp-copy-pill-val mono", item.preview));
  }
  pill.addEventListener("click", item.action);
  return pill;
}

function buildOnboardingCanvas(overview) {
  const s = t();
  const scroll = el("main", "pp-onboarding-scroll");
  scroll.dataset.testid = "onboarding-canvas";
  const wrap = el("div", "pp-onboarding");

  const protectedBanner = buildProtectedBanner();
  if (protectedBanner) wrap.appendChild(protectedBanner);
  const pendingBanner = buildPendingCopyBanner();
  if (pendingBanner) wrap.appendChild(pendingBanner);

  // Upper: Refined My Card Light Hairline Card
  const { hasCardData, headline, secondarySummary, quickItems } = collectMyCardData(overview);
  const myCard = el("section", "pp-onboard-card");
  myCard.dataset.testid = "my-card";

  if (!hasCardData) {
    const top = el("div", "pp-onboard-card-top");
    const ident = el("div", "pp-onboard-ident");
    const avatar = el("div", "pp-avatar");
    avatar.appendChild(createIcon("user", 18));
    const meta = el("div", "pp-onboard-meta");
    meta.append(
      el("span", "pp-onboard-eyebrow", s.myCardTitle),
      el("h2", "pp-onboard-title", s.myCardEmptyTitle),
      el("p", "pp-onboard-desc", s.myCardEmptyDesc)
    );
    ident.append(avatar, meta);

    const setupBtn = el("button", "pp-btn pp-btn-sm");
    setupBtn.type = "button";
    setupBtn.dataset.action = "edit-mycard";
    setupBtn.append(createIcon("edit", 13), el("span", "", s.myCardSetupBtn));
    setupBtn.addEventListener("click", () => openMyCardDrawer());

    top.append(ident, setupBtn);
    myCard.appendChild(top);
  } else {
    const top = el("div", "pp-onboard-card-top");
    const ident = el("div", "pp-onboard-ident");
    const avatar = el("div", "pp-avatar", initialsOf(headline));
    const meta = el("div", "pp-onboard-meta");
    meta.append(
      el("span", "pp-onboard-eyebrow", s.myCardTitle),
      el("h2", "pp-onboard-title", headline),
      el("p", "pp-onboard-desc mono", secondarySummary || s.myCardDefaultSubtitle)
    );
    ident.append(avatar, meta);

    const editBtn = el("button", "pp-btn pp-btn-sm");
    editBtn.type = "button";
    editBtn.dataset.action = "edit-mycard";
    editBtn.append(createIcon("edit", 13), el("span", "", s.myCardEditFull));
    editBtn.addEventListener("click", () => openMyCardDrawer());

    top.append(ident, editBtn);
    myCard.appendChild(top);

    if (quickItems.length > 0) {
      const pillsRow = el("div", "pp-onboard-pills");
      for (const item of quickItems) {
        pillsRow.appendChild(buildCopyPill(item, true));
      }
      myCard.appendChild(pillsRow);
    }
  }
  wrap.appendChild(myCard);

  // Middle: 2x3 Quick-Start Template Cards Grid
  const quickSec = el("section", "pp-quickstart");
  quickSec.dataset.testid = "onboarding-quickstart";
  quickSec.appendChild(el("h3", "pp-quickstart-heading", s.onboardingSectionTitle));

  const grid = el("div", "pp-template-grid");
  for (const tplId of QUICK_START_TEMPLATES) {
    const meta = s.quickTemplates?.[tplId] || { title: templateLabel(tplId), desc: "" };
    const cardBtn = el("button", "pp-template-card");
    cardBtn.type = "button";
    cardBtn.dataset.quickTemplate = tplId;

    const head = el("div", "pp-template-card-head");
    const iconBox = el("span", "pp-template-icon");
    iconBox.appendChild(createIcon(templateIconName(tplId), 16));
    const plusMark = el("span", "pp-template-plus");
    plusMark.appendChild(createIcon("plus", 14));
    head.append(iconBox, plusMark);

    const text = el("div", "pp-template-text");
    text.append(
      el("span", "pp-template-title", meta.title),
      el("span", "pp-template-desc", meta.desc)
    );

    cardBtn.append(head, text);
    cardBtn.addEventListener("click", () => openRecordDrawer(null, tplId));
    grid.appendChild(cardBtn);
  }
  quickSec.appendChild(grid);
  wrap.appendChild(quickSec);

  // Bottom: Quiet Local Privacy Promise
  const footer = el("footer", "pp-onboard-footer");
  footer.append(createIcon("shieldCheck", 13), el("span", "", s.onboardingFooter));
  wrap.appendChild(footer);

  scroll.appendChild(wrap);
  return scroll;
}

function buildMyCardStrip(overview) {
  const s = t();
  const { hasCardData, headline, secondarySummary, quickItems } = collectMyCardData(overview);
  const section = el("section", "pp-mycard-strip");
  section.dataset.testid = "my-card";

  if (!hasCardData) {
    const left = el("div", "pp-mycard-strip-left");
    const avatar = el("div", "pp-avatar pp-avatar-sm");
    avatar.appendChild(createIcon("user", 14));
    left.append(avatar, el("span", "pp-mycard-strip-summary", s.myCardEmptyCompact));

    const setupBtn = el("button", "pp-btn pp-btn-sm");
    setupBtn.type = "button";
    setupBtn.dataset.action = "edit-mycard";
    setupBtn.append(createIcon("edit", 13), el("span", "", s.myCardSetupCompactBtn));
    setupBtn.addEventListener("click", () => openMyCardDrawer());

    section.append(left, setupBtn);
    return section;
  }

  const left = el("div", "pp-mycard-strip-left");
  const avatar = el("div", "pp-avatar pp-avatar-sm", initialsOf(headline));
  const meta = el("div", "pp-mycard-strip-meta");
  meta.appendChild(el("span", "pp-mycard-strip-name", headline));
  if (secondarySummary) {
    meta.appendChild(el("span", "pp-mycard-strip-summary mono", secondarySummary));
  }
  left.append(avatar, meta);

  const right = el("div", "pp-mycard-strip-right");
  for (const item of quickItems) {
    right.appendChild(buildCopyPill(item, false));
  }

  const editBtn = el("button", "pp-btn pp-btn-quiet pp-btn-sm");
  editBtn.type = "button";
  editBtn.dataset.action = "edit-mycard";
  editBtn.append(createIcon("edit", 13), el("span", "", s.myCardEdit));
  editBtn.addEventListener("click", () => openMyCardDrawer());
  right.appendChild(editBtn);

  section.append(left, right);
  return section;
}

function buildExpiryStrip(overview) {
  const alerts = overview.expiry_alerts || [];
  if (alerts.length === 0) return null;
  const s = t();
  const hasExpired = alerts.some((a) => a.status === "expired" || a.days_left < 0);
  const strip = el("div", hasExpired ? "pp-expiry-strip has-expired" : "pp-expiry-strip");
  strip.dataset.testid = "expiry-strip";

  const lead = el("div", "pp-expiry-lead");
  lead.append(createIcon("clock", 15), el("span", "", `${s.expiryHeading} (${alerts.length})`));

  const chips = el("div", "pp-expiry-chips");
  for (const alert of alerts) {
    const chip = el("button", "pp-expiry-chip");
    chip.type = "button";
    const docName = alert.doc_type || alert.title;
    const daysText =
      alert.days_left < 0
        ? s.expiryExpired(alert.days_left)
        : alert.days_left === 0
          ? s.expiryToday
          : s.expiryDays(alert.days_left);
    chip.append(
      el("span", "", docName),
      el("span", alert.days_left < 0 ? "pp-expiry-tag is-expired tabular" : "pp-expiry-tag tabular", daysText)
    );
    chip.addEventListener("click", () => selectRecord(alert.record_id, true));
    chips.appendChild(chip);
  }

  strip.append(lead, chips);
  return strip;
}

function buildProtectedBanner() {
  if (!state.protectedCopy) return null;
  const s = t();
  const left = Math.max(0, Math.ceil((state.protectedCopy.expiresAt - Date.now()) / 1000));
  const pct = Math.max(0, Math.min(100, (left / state.protectedCopy.totalSeconds) * 100));

  const box = el("div", "pp-protected-banner");
  box.id = "pp-protected-countdown";
  box.dataset.testid = "protected-countdown";

  const lead = el("div", "pp-protected-lead");
  const iconWrap = el("div", "pp-protected-icon");
  iconWrap.appendChild(createIcon("shieldCheck", 16));
  const textCol = el("div", "");
  const title = el("div", "pp-protected-title tabular", s.protectedCopyTitle(left));
  title.dataset.pcTitle = "1";
  const sub = el("div", "pp-protected-sub", s.protectedCopySub);
  textCol.append(title, sub);
  lead.append(iconWrap, textCol);

  const closeBtn = el("button", "pp-btn pp-btn-quiet pp-btn-sm pp-btn-icon-only");
  closeBtn.type = "button";
  closeBtn.setAttribute("aria-label", s.btnClose);
  closeBtn.appendChild(createIcon("x", 15));
  closeBtn.addEventListener("click", () => {
    clearProtectedCountdown();
    render();
  });

  const track = el("div", "pp-protected-bar-track");
  const fill = el("div", "pp-protected-bar-fill");
  fill.dataset.pcFill = "1";
  fill.style.width = `${pct}%`;
  track.appendChild(fill);

  box.append(lead, closeBtn, track);
  return box;
}

function buildPendingCopyBanner() {
  if (!state.pendingCopy) return null;
  const s = t();
  const box = el("div", "pp-pending-banner");
  const lead = el("span", "", `${s.pendingCopyTitle} · ${state.pendingCopy.label}`);
  const btn = el("button", "pp-btn pp-btn-strong pp-btn-sm");
  btn.type = "button";
  btn.append(createIcon("copy", 13), el("span", "", s.pendingCopyAction));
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

function buildListPane(overview) {
  const s = t();
  const pane = el("aside", "pp-list-pane");

  // Search
  const searchBox = el("div", "pp-search-box");
  const searchWrap = el("div", "pp-search-wrap");
  const searchIcon = el("span", "pp-search-icon");
  searchIcon.appendChild(createIcon("search", 14));

  const searchInput = document.createElement("input");
  searchInput.type = "search";
  searchInput.id = "pp-search-input";
  searchInput.className = "pp-search-input";
  searchInput.placeholder = s.searchPlaceholder;
  searchInput.value = state.search;
  const clearBtn = el("button", "pp-search-clear");
  clearBtn.type = "button";
  clearBtn.id = "pp-search-clear";
  clearBtn.hidden = !state.search;
  clearBtn.setAttribute("aria-label", s.searchClear);
  clearBtn.appendChild(createIcon("x", 14));
  clearBtn.addEventListener("click", () => {
    state.search = "";
    searchInput.value = "";
    clearBtn.hidden = true;
    renderRecordListOnly();
    searchInput.focus();
  });

  searchInput.addEventListener("input", (e) => {
    state.search = e.target.value;
    clearBtn.hidden = !state.search;
    renderRecordListOnly();
  });
  searchWrap.append(searchIcon, searchInput, clearBtn);
  searchBox.appendChild(searchWrap);
  pane.appendChild(searchBox);

  // Category filter pills
  const records = overview.records || [];
  const pinnedCount = records.filter((r) => r.pinned).length;
  const counts = overview.counts || {};

  const filters = [
    { id: "all", label: s.filterAll, count: records.length },
  ];
  if (pinnedCount > 0) {
    filters.push({ id: "pinned", label: s.filterPinned, count: pinnedCount });
  }
  for (const tpl of overview.templates || []) {
    if ((counts[tpl.id] || 0) > 0) {
      filters.push({ id: tpl.id, label: tpl.label, count: counts[tpl.id] });
    }
  }

  const filterStrip = el("div", "pp-filter-strip");
  filterStrip.setAttribute("role", "group");
  for (const f of filters) {
    const pill = el("button", "pp-filter-pill");
    pill.type = "button";
    pill.dataset.filter = f.id;
    pill.setAttribute("aria-pressed", state.filter === f.id ? "true" : "false");
    pill.append(el("span", "", f.label), el("span", "pp-filter-count tabular", f.count));
    pill.addEventListener("click", () => {
      state.filter = f.id;
      render();
    });
    filterStrip.appendChild(pill);
  }
  pane.appendChild(filterStrip);

  const listWrap = el("div", "pp-record-list");
  listWrap.id = "pp-record-list";
  populateRecordList(listWrap);
  pane.appendChild(listWrap);
  return pane;
}

function populateRecordList(container) {
  container.replaceChildren();
  const s = t();
  const items = filteredRecords();

  if (items.length === 0) {
    const empty = el("div", "pp-empty-state");
    const icon = el("div", "pp-empty-icon");
    icon.appendChild(createIcon("search", 18));
    empty.append(icon, el("h3", "pp-empty-title", s.emptyListTitle), el("p", "pp-empty-desc", s.emptyListDesc));
    container.appendChild(empty);
    return;
  }

  const pinned = items.filter((r) => r.pinned);
  const rest = items.filter((r) => !r.pinned);

  const appendRow = (rec) => {
    const selected = rec.id === state.selectedId;
    const row = el("button", selected ? "pp-record-item is-selected" : "pp-record-item");
    row.type = "button";
    row.dataset.recordId = rec.id;

    const iconWrap = el("div", "pp-item-icon");
    iconWrap.appendChild(createIcon(templateIconName(rec.template_id), 16));

    const body = el("div", "pp-item-body");
    const top = el("div", "pp-item-top");
    top.appendChild(el("span", "pp-item-title", rec.title || templateLabel(rec.template_id)));

    const badges = el("span", "pp-item-badges");
    if (rec.pinned) badges.appendChild(createIcon("pin", 12));
    if (rec.max_level === 3) {
      const sh = el("span", "pp-shield-dot");
      sh.appendChild(createIcon("shieldLock", 13));
      badges.appendChild(sh);
    }
    top.appendChild(badges);

    const preview = el(
      "span",
      "pp-item-preview mono",
      rec.preview || templateLabel(rec.template_id)
    );
    body.append(top, preview);

    row.append(iconWrap, body);
    row.addEventListener("click", () => selectRecord(rec.id, true));
    container.appendChild(row);
  };

  if (pinned.length > 0 && state.filter === "all" && !state.search.trim()) {
    container.appendChild(el("div", "pp-list-group-label", `${s.sectionPinned} · ${pinned.length}`));
    for (const rec of pinned) appendRow(rec);
    if (rest.length > 0) {
      container.appendChild(el("div", "pp-list-group-label", `${s.sectionAll} · ${rest.length}`));
      for (const rec of rest) appendRow(rec);
    }
  } else {
    for (const rec of items) appendRow(rec);
  }
}

function renderRecordListOnly() {
  const listEl = document.getElementById("pp-record-list");
  if (listEl) populateRecordList(listEl);
}

function buildDetailPane() {
  const s = t();
  const pane = el("main", "pp-detail-pane");

  if (state.recordLoading && !state.record) {
    const inner = el("div", "pp-detail-inner");
    const b1 = el("div", "pp-skel");
    b1.style.height = "38px";
    const b2 = el("div", "pp-skel");
    b2.style.height = "220px";
    inner.append(b1, b2);
    pane.appendChild(inner);
    return pane;
  }

  const rec = state.record;
  if (!rec) {
    const inner = el("div", "pp-detail-inner");
    const protectedBanner = buildProtectedBanner();
    if (protectedBanner) inner.appendChild(protectedBanner);
    const pendingBanner = buildPendingCopyBanner();
    if (pendingBanner) inner.appendChild(pendingBanner);
    const emptyState = el("section", "pp-empty-state");
    const icon = el("div", "pp-empty-icon");
    icon.appendChild(createIcon("idCard", 20));
    emptyState.append(
      icon,
      el("h2", "pp-empty-title", s.selectPromptTitle),
      el("p", "pp-empty-desc", s.selectPromptDesc)
    );
    inner.appendChild(emptyState);
    pane.appendChild(inner);
    return pane;
  }

  const revealed = state.revealedRecordId === rec.id && state.revealedFields;
  const hasMaskedFields = (rec.fields || []).some((f) => f.level >= 2);

  // Mobile sticky back bar (always pinned to top on mobile detail view)
  const mobileBar = el("div", "pp-mobile-bar");
  const backBtn = el("button", "pp-btn pp-btn-quiet pp-btn-sm");
  backBtn.type = "button";
  backBtn.dataset.action = "mobile-back";
  backBtn.append(createIcon("chevronLeft", 17), el("span", "", s.btnBack));
  backBtn.addEventListener("click", () => {
    state.mobileView = "list";
    render();
  });
  const mEditBtn = el("button", "pp-btn pp-btn-quiet pp-btn-sm");
  mEditBtn.type = "button";
  mEditBtn.append(createIcon("edit", 14), el("span", "", s.btnEdit));
  mEditBtn.addEventListener("click", () => openRecordDrawer(rec));
  mobileBar.append(backBtn, el("span", "pp-mobile-bar-title", rec.title || templateLabel(rec.template_id)), mEditBtn);
  pane.appendChild(mobileBar);

  // Seamless Centered Reading Column (no outer floating box shadow)
  const inner = el("div", "pp-detail-inner");
  inner.dataset.testid = "record-detail";

  const protectedBanner = buildProtectedBanner();
  if (protectedBanner) inner.appendChild(protectedBanner);
  const pendingBanner = buildPendingCopyBanner();
  if (pendingBanner) inner.appendChild(pendingBanner);

  const head = el("div", "pp-detail-head");
  const titleWrap = el("div", "pp-detail-title-wrap");
  const iconBox = el("div", "pp-detail-icon");
  iconBox.appendChild(createIcon(templateIconName(rec.template_id), 18));
  const titleCol = el("div", "");
  titleCol.appendChild(el("h2", "pp-detail-title", rec.title || templateLabel(rec.template_id)));

  const subRow = el("div", "pp-detail-sub");
  subRow.appendChild(el("span", "", templateLabel(rec.template_id)));
  if (rec.subject?.title) {
    subRow.append(el("span", "", "·"), el("span", "", rec.subject.title));
  }
  const maxBadge = el(
    "span",
    rec.max_level === 3
      ? "pp-level-badge is-l3"
      : rec.max_level === 2
        ? "pp-level-badge is-l2"
        : "pp-level-badge is-l1",
    rec.max_level === 3 ? s.level3Desc : rec.max_level === 2 ? s.level2Desc : s.level1Desc
  );
  subRow.appendChild(maxBadge);
  titleCol.appendChild(subRow);
  titleWrap.append(iconBox, titleCol);

  const actions = el("div", "pp-detail-actions");
  const pinBtn = el("button", "pp-btn pp-btn-quiet pp-btn-sm");
  pinBtn.type = "button";
  pinBtn.dataset.action = "toggle-pin";
  pinBtn.append(createIcon("pin", 13), el("span", "", rec.pinned ? s.btnUnpin : s.btnPin));
  pinBtn.addEventListener("click", () => handleTogglePin(rec));

  const editBtn = el("button", "pp-btn pp-btn-quiet pp-btn-sm");
  editBtn.type = "button";
  editBtn.dataset.action = "edit-record";
  editBtn.append(createIcon("edit", 13), el("span", "", s.btnEdit));
  editBtn.addEventListener("click", () => openRecordDrawer(rec));

  const delBtn = el("button", "pp-btn pp-btn-danger pp-btn-sm");
  delBtn.type = "button";
  delBtn.dataset.action = "delete-record";
  delBtn.append(createIcon("trash", 13), el("span", "", s.btnDelete));
  delBtn.addEventListener("click", () => handleDeleteRecord(rec));

  actions.append(pinBtn, editBtn, delBtn);
  head.append(titleWrap, actions);
  inner.appendChild(head);

  // Quick Copy Presets (flat, no nested container box)
  const presets = rec.presets || [];
  if (presets.length > 0) {
    const pSec = el("div", "pp-presets-section");
    pSec.appendChild(el("div", "pp-section-eyebrow", s.presetsTitle));
    const pRow = el("div", "pp-preset-row");
    for (const preset of presets) {
      const key = `preset:${rec.id}:${preset.id}`;
      const copied = state.copiedKey === key;
      const cls = copied
        ? "pp-copy-pill is-copied"
        : preset.sensitive
          ? "pp-copy-pill is-sensitive"
          : "pp-copy-pill";
      const btn = el("button", cls);
      btn.type = "button";
      btn.dataset.presetId = preset.id;
      btn.append(
        createIcon(copied ? "check" : preset.sensitive ? "shieldLock" : "copy", 13),
        el("span", "", copied ? s.btnCopied : preset.label)
      );
      btn.addEventListener("click", () => {
        if (preset.sensitive) {
          handleSensitiveCopy({ id: rec.id, recipe: preset.id }, key, preset.label);
        } else {
          handleOrdinaryCopy("copy_bundle", { id: rec.id, recipe: preset.id }, key, preset.label);
        }
      });
      pRow.appendChild(btn);
    }
    pSec.appendChild(pRow);
    inner.appendChild(pSec);
  }

  // Reveal Control Strip
  if (hasMaskedFields) {
    const revBar = el("div", revealed ? "pp-reveal-bar is-active" : "pp-reveal-bar");
    const note = el("div", "pp-reveal-note");
    note.append(
      createIcon(revealed ? "eye" : "shield", 14),
      el("span", "", revealed ? s.revealNotice : s.privacyCardSub(rec.max_level))
    );
    const revBtn = el("button", revealed ? "pp-btn pp-btn-sm" : rec.max_level === 3 ? "pp-btn pp-btn-sensitive pp-btn-sm" : "pp-btn pp-btn-sm");
    revBtn.type = "button";
    revBtn.dataset.action = "toggle-reveal";
    revBtn.append(createIcon(revealed ? "eyeOff" : "eye", 13), el("span", "", revealed ? s.btnHide : s.btnReveal));
    revBtn.addEventListener("click", () => handleRevealToggle(rec.id));
    revBar.append(note, revBtn);
    inner.appendChild(revBar);
  }

  // Structured Fields Header + Multi-Select Copy Controls
  const recFields = rec.fields || [];
  const inSelectMode = state.selectMode && state.selectRecordId === rec.id && recFields.length > 0;
  const savedPref = savedCopyPreference(rec.template_id);
  const canPersistPref = rec.template_id !== "custom";

  const fieldsSection = el("div", "pp-fields-section");
  const fieldsHeader = el("div", "pp-fields-header");
  const fieldsHeaderLead = el("div", "pp-fields-header-lead");
  fieldsHeaderLead.appendChild(el("span", "pp-section-eyebrow", s.fieldsTitle));
  if (canPersistPref && savedPref) {
    fieldsHeaderLead.appendChild(el("span", "pp-pref-dot-tag", s.copyPrefSavedTag));
  }
  fieldsHeader.appendChild(fieldsHeaderLead);

  if (recFields.length > 0) {
    const selectToggleBtn = el(
      "button",
      inSelectMode ? "pp-btn pp-btn-sm is-select-active" : "pp-btn pp-btn-sm"
    );
    selectToggleBtn.type = "button";
    selectToggleBtn.dataset.action = "toggle-select-mode";
    selectToggleBtn.setAttribute("aria-pressed", inSelectMode ? "true" : "false");
    selectToggleBtn.append(
      createIcon(inSelectMode ? "check" : "listChecks", 13),
      el("span", "", inSelectMode ? s.btnSelectDone : s.btnSelectCopy)
    );
    selectToggleBtn.addEventListener("click", () => toggleSelectMode(rec));
    fieldsHeader.appendChild(selectToggleBtn);
  }
  fieldsSection.appendChild(fieldsHeader);

  const selectedSet = inSelectMode ? new Set(state.selectedFields) : null;
  const allFieldKeys = recFields.map((f) => f.key);
  const orderedSelected = inSelectMode
    ? resolveOrderedSelection(allFieldKeys, selectedSet, savedPref)
    : [];

  if (inSelectMode) {
    const fieldByKey = new Map(recFields.map((f) => [f.key, f]));
    const hasSelectedL3 = orderedSelected.some((k) => {
      const f = fieldByKey.get(k);
      return Boolean(f && (f.sensitive || f.level === 3));
    });

    const selectBar = el("div", hasSelectedL3 ? "pp-select-bar has-l3" : "pp-select-bar");
    selectBar.dataset.testid = "select-copy-bar";

    const infoRow = el("div", "pp-select-bar-info");
    const countEl = el("span", "pp-select-count tabular", s.selectCount(orderedSelected.length));
    countEl.dataset.testid = "select-count";
    infoRow.appendChild(countEl);

    if (hasSelectedL3) {
      const l3Hint = el("span", "pp-select-l3-hint");
      l3Hint.dataset.testid = "select-l3-hint";
      l3Hint.append(createIcon("shieldLock", 12), el("span", "", s.selectL3Hint));
      infoRow.appendChild(l3Hint);
    }

    const actionsRow = el("div", "pp-select-bar-actions");
    const copySelKey = `custom-select:${rec.id}`;
    const copySelCopied = state.copiedKey === copySelKey;
    const copySelCls = copySelCopied
      ? "pp-btn pp-btn-sm is-copied"
      : hasSelectedL3
        ? "pp-btn pp-btn-sensitive pp-btn-sm"
        : "pp-btn pp-btn-strong pp-btn-sm";
    const copySelBtn = el("button", copySelCls);
    copySelBtn.type = "button";
    copySelBtn.dataset.action = "copy-selected";
    copySelBtn.disabled = orderedSelected.length === 0;
    copySelBtn.append(
      createIcon(copySelCopied ? "check" : hasSelectedL3 ? "shieldLock" : "copy", 13),
      el("span", "", copySelCopied ? s.btnCopied : s.btnCopySelected)
    );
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
    actionsRow.appendChild(copySelBtn);

    if (canPersistPref) {
      const savePrefBtn = el("button", "pp-btn pp-btn-sm");
      savePrefBtn.type = "button";
      savePrefBtn.dataset.action = "save-copy-pref";
      savePrefBtn.disabled = orderedSelected.length === 0 || state.busyAction === "save_copy_preference";
      savePrefBtn.append(createIcon("bookmark", 13), el("span", "", s.btnSaveCopyPref));
      savePrefBtn.addEventListener("click", () => {
        handleSaveCopyPreference(rec.template_id, orderedSelected, rec.id);
      });
      actionsRow.appendChild(savePrefBtn);

      if (savedPref) {
        const resetPrefBtn = el("button", "pp-btn pp-btn-quiet pp-btn-sm");
        resetPrefBtn.type = "button";
        resetPrefBtn.dataset.action = "reset-copy-pref";
        resetPrefBtn.disabled = state.busyAction === "save_copy_preference";
        resetPrefBtn.append(createIcon("refresh", 12), el("span", "", s.btnResetCopyPref));
        resetPrefBtn.addEventListener("click", () => {
          handleResetCopyPreference(rec.template_id, rec.id);
        });
        actionsRow.appendChild(resetPrefBtn);
      }
    }

    selectBar.append(infoRow, actionsRow);
    fieldsSection.appendChild(selectBar);
  }

  // Structured Fields
  const fieldsList = el("div", inSelectMode ? "pp-fields-list is-select-mode" : "pp-fields-list");
  for (const field of recFields) {
    const checked = inSelectMode && selectedSet.has(field.key);
    const row = inSelectMode
      ? el("button", checked ? "pp-field-row is-selectable is-checked" : "pp-field-row is-selectable")
      : el("div", "pp-field-row");
    row.dataset.fieldKey = field.key;
    if (inSelectMode) {
      row.type = "button";
      row.setAttribute("role", "checkbox");
      row.setAttribute("aria-checked", checked ? "true" : "false");
      row.addEventListener("click", () => toggleSelectedField(field.key, rec));

      const box = el("span", checked ? "pp-checkbox-box is-checked" : "pp-checkbox-box");
      if (checked) box.appendChild(createIcon("check", 11));
      row.appendChild(box);
    }

    const main = el("div", "pp-field-main");
    const meta = el("div", "pp-field-meta");
    meta.appendChild(el("span", "pp-field-label", field.label));

    const lvCls =
      field.level === 3
        ? "pp-level-badge is-l3"
        : field.level === 2
          ? "pp-level-badge is-l2"
          : "pp-level-badge is-l1";
    const lvText =
      field.level === 3 ? s.level3Short : field.level === 2 ? s.level2Short : s.level1Short;
    const badge = el("span", lvCls);
    if (field.level === 3) badge.appendChild(createIcon("shieldLock", 10));
    badge.appendChild(el("span", "", lvText));
    meta.appendChild(badge);
    main.appendChild(meta);

    const plainText = revealed && typeof revealed[field.key] === "string" ? revealed[field.key] : null;
    const displayVal = plainText !== null ? plainText : field.display;
    const isMasked = plainText === null && field.level >= 2;
    const isMono = MONO_FIELD_KEYS.has(field.key);

    if (field.key === "entries") {
      const subList = el("div", "pp-entries-sublist");
      for (const pair of parseEntryLines(displayVal)) {
        const line = el("div", "pp-entry-line");
        line.append(el("span", "pp-entry-k", pair.k), el("span", isMasked ? "pp-entry-v mono" : "pp-entry-v", pair.v));
        subList.appendChild(line);
      }
      main.appendChild(subList);
    } else {
      const valCls = ["pp-field-value", isMono ? "mono" : "", isMasked ? "is-masked" : ""]
        .filter(Boolean)
        .join(" ");
      main.appendChild(el("div", valCls, displayVal));
    }

    if (inSelectMode) {
      row.appendChild(main);
    } else {
      const rowActions = el("div", "pp-field-actions");
      const feedbackKey = `field:${rec.id}:${field.key}`;
      const copied = state.copiedKey === feedbackKey;
      const copyBtn = el(
        "button",
        copied
          ? "pp-btn pp-btn-sm is-copied"
          : field.sensitive
            ? "pp-btn pp-btn-sensitive pp-btn-sm"
            : "pp-btn pp-btn-sm"
      );
      copyBtn.type = "button";
      copyBtn.dataset.copyField = field.key;
      copyBtn.append(
        createIcon(copied ? "check" : field.sensitive ? "shieldLock" : "copy", 13),
        el("span", "", copied ? s.btnCopied : field.sensitive ? s.btnCopySensitive : s.btnCopy)
      );
      copyBtn.addEventListener("click", () => {
        if (field.sensitive) {
          handleSensitiveCopy({ id: rec.id, field: field.key }, feedbackKey, field.label);
        } else {
          handleOrdinaryCopy("copy_field", { id: rec.id, field: field.key }, feedbackKey, field.label);
        }
      });
      rowActions.appendChild(copyBtn);
      row.append(main, rowActions);
    }

    fieldsList.appendChild(row);
  }
  fieldsSection.appendChild(fieldsList);
  inner.appendChild(fieldsSection);

  // Privacy & Sensitivity Entry Row (flat, no stacked card box)
  const privRow = el("section", "pp-privacy-row");
  const privLead = el("div", "pp-privacy-lead");
  const privIcon = el("div", "pp-privacy-icon");
  privIcon.appendChild(createIcon("sliders", 15));
  const privText = el("div", "");
  privText.append(
    el("div", "pp-privacy-title", s.privacyCardTitle),
    el("div", "pp-privacy-desc", s.privacyCardSub(rec.max_level))
  );
  privLead.append(privIcon, privText);

  const sensBtn = el("button", "pp-btn pp-btn-sm");
  sensBtn.type = "button";
  sensBtn.dataset.action = "open-sensitivity";
  sensBtn.append(createIcon("shield", 13), el("span", "", s.btnSensitivity));
  sensBtn.addEventListener("click", () => openSensitivityDrawer(rec));

  privRow.append(privLead, sensBtn);
  inner.appendChild(privRow);

  pane.appendChild(inner);
  return pane;
}

/* ============================================================
   Drawers: My Card, Record Create/Edit, Sensitivity, Subjects, Security
   ============================================================ */

function closeDrawer() {
  state.drawer = null;
  renderSheet();
}

function buildSheetShell(titleText, bodyNode, footerButtons = []) {
  const s = t();
  const backdrop = el("div", "pp-backdrop");
  backdrop.addEventListener("click", (e) => {
    if (e.target === backdrop) closeDrawer();
  });

  const sheet = el("div", "pp-sheet");
  sheet.setAttribute("role", "dialog");
  sheet.setAttribute("aria-modal", "true");

  const head = el("div", "pp-sheet-head");
  head.appendChild(el("h2", "pp-sheet-title", titleText));
  const closeBtn = el("button", "pp-btn pp-btn-quiet pp-btn-sm pp-btn-icon-only");
  closeBtn.type = "button";
  closeBtn.setAttribute("aria-label", s.btnClose);
  closeBtn.appendChild(createIcon("x", 16));
  closeBtn.addEventListener("click", closeDrawer);
  head.appendChild(closeBtn);

  const body = el("div", "pp-sheet-body");
  body.appendChild(bodyNode);

  sheet.append(head, body);

  if (footerButtons.length > 0) {
    const foot = el("div", "pp-sheet-foot");
    for (const btn of footerButtons) foot.appendChild(btn);
    sheet.appendChild(foot);
  }
  backdrop.appendChild(sheet);
  return backdrop;
}

/* --- 1. Edit My Card Drawer --- */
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
    cleared: {},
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

  if (d.error) body.appendChild(el("div", "pp-error-box", d.error));
  body.appendChild(el("div", "pp-hint-box", s.drawerMyCardHint));

  const grid = el("div", "pp-field-grid");
  const addTextField = (key, label, full = false) => {
    const grp = el("div", full ? "pp-input-group is-full" : "pp-input-group");
    grp.appendChild(el("label", "pp-label", label));
    const inp = document.createElement("input");
    inp.className = key === "phone" ? "pp-input mono" : "pp-input";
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

  // Gender select
  const gGrp = el("div", "pp-input-group");
  gGrp.appendChild(el("label", "pp-label", s.fieldGender));
  const gSel = document.createElement("select");
  gSel.className = "pp-select";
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

  // Default Shipping Address Quick-Copy Field Picker
  const addrSpecs = addressTemplateFields();
  const allAddrKeys = addrSpecs.map((f) => f.key);
  const selectedAddrSet = new Set(d.addrPrefSelected);
  const orderedAddrSelection = d.addrPrefResetToDefault
    ? ADDRESS_DEFAULT_COPY_FIELDS.slice()
    : resolveOrderedSelection(allAddrKeys, selectedAddrSet, d.addrPrefInitial);
  const isDefaultAddrSelection = arraysEqual(orderedAddrSelection, ADDRESS_DEFAULT_COPY_FIELDS);

  const prefSection = el("div", "pp-pref-section");
  prefSection.dataset.testid = "mycard-addr-pref";

  const prefHead = el("div", "pp-pref-head");
  prefHead.appendChild(el("span", "pp-label", s.myCardAddrPrefTitle));

  if ((d.addrPrefInitial !== null && !d.addrPrefResetToDefault) || !isDefaultAddrSelection) {
    const resetLink = el("button", "pp-link-btn", s.btnResetCopyPref);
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
  prefSection.appendChild(el("p", "pp-pref-desc tabular", s.myCardAddrPrefDesc(orderedAddrSelection.length)));

  const chipGroup = el("div", "pp-chip-group");
  chipGroup.setAttribute("role", "group");
  chipGroup.setAttribute("aria-label", s.myCardAddrPrefTitle);

  for (const spec of addrSpecs) {
    const active = selectedAddrSet.has(spec.key);
    const chip = el("button", active ? "pp-field-chip is-selected" : "pp-field-chip");
    chip.type = "button";
    chip.dataset.addrChip = spec.key;
    chip.setAttribute("role", "checkbox");
    chip.setAttribute("aria-checked", active ? "true" : "false");
    const mark = el("span", "pp-chip-mark");
    if (active) mark.appendChild(createIcon("check", 11));
    chip.append(mark, el("span", "", spec.label));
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

  const cancelBtn = el("button", "pp-btn", s.btnCancel);
  cancelBtn.type = "button";
  cancelBtn.addEventListener("click", closeDrawer);

  const saveBtn = el("button", "pp-btn pp-btn-primary", d.saving ? s.btnSaving : s.btnSave);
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
      await loadOverview(state.selectedId);
    } catch (err) {
      d.saving = false;
      d.error = mapActionError(err);
      if (err?.code === "conflict" || err?.code === "locked") {
        await loadOverview(state.selectedId);
      }
      renderSheet();
    }
  });

  return buildSheetShell(s.drawerMyCardTitle, body, [cancelBtn, saveBtn]);
}

/* --- 2. Create / Edit Record Drawer --- */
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

  if (d.error) body.appendChild(el("div", "pp-error-box", d.error));
  if (d.isEdit) body.appendChild(el("div", "pp-hint-box", s.formEditMaskedHint));

  const metaGrid = el("div", "pp-field-grid");

  // Template selector (only editable when creating)
  const tplGrp = el("div", "pp-input-group");
  tplGrp.appendChild(el("label", "pp-label", s.formTemplate));
  const tplSel = document.createElement("select");
  tplSel.className = "pp-select";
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

  // Subject selector
  const subjGrp = el("div", "pp-input-group");
  subjGrp.appendChild(el("label", "pp-label", s.formSubject));
  const subjSel = document.createElement("select");
  subjSel.className = "pp-select";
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

  // Optional title
  const titleGrp = el("div", "pp-input-group is-full");
  titleGrp.appendChild(el("label", "pp-label", s.formTitle));
  const titleInp = document.createElement("input");
  titleInp.className = "pp-input";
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

  // Pin toggle
  const pinRow = el("label", "pp-check-row");
  const pinBox = document.createElement("input");
  pinBox.type = "checkbox";
  pinBox.checked = d.pinned;
  pinBox.addEventListener("change", (e) => {
    d.pinned = e.target.checked;
  });
  pinRow.append(pinBox, el("span", "", s.formPinned));
  body.appendChild(pinRow);

  // Template Fields
  const fieldGrid = el("div", "pp-field-grid");
  const specs = (currentTpl?.fields || []).filter((spec) => {
    // Hide legacy label_1..3 / value_1..3 on new custom records; keep if editing existing ones
    if (d.templateId === "custom" && /^(label|value)_[1-3]$/.test(spec.key)) {
      return Boolean(d.existingKeys[spec.key]);
    }
    return true;
  });

  for (const spec of specs) {
    const isFull = MULTILINE_FIELD_KEYS.has(spec.key) || spec.key === "title" || spec.key === "display_name";
    const grp = el("div", isFull ? "pp-input-group is-full" : "pp-input-group");
    const head = el("div", "pp-input-head");

    const labelRow = el("div", "pp-field-meta");
    labelRow.appendChild(el("label", "pp-label", spec.label));
    const defCls =
      spec.default_level === 3
        ? "pp-level-badge is-l3"
        : spec.default_level === 2
          ? "pp-level-badge is-l2"
          : "pp-level-badge is-l1";
    labelRow.appendChild(el("span", defCls, `L${spec.default_level}`));
    head.appendChild(labelRow);

    if (d.isEdit && d.existingKeys[spec.key]) {
      const clearBtn = el("button", "pp-btn pp-btn-quiet pp-btn-sm", d.cleared[spec.key] ? s.formUndoClear : s.formClearField);
      clearBtn.type = "button";
      clearBtn.style.height = "24px";
      clearBtn.style.minHeight = "24px";
      clearBtn.style.padding = "0 6px";
      clearBtn.style.fontSize = "11.5px";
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
      sel.className = "pp-select";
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
      ta.className = spec.key === "entries" ? "pp-textarea mono" : "pp-textarea";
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
        grp.appendChild(el("div", "pp-privacy-desc", s.formEntriesHint));
      }
    } else {
      const inp = document.createElement("input");
      inp.className = MONO_FIELD_KEYS.has(spec.key) ? "pp-input mono" : "pp-input";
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

  const cancelBtn = el("button", "pp-btn", s.btnCancel);
  cancelBtn.type = "button";
  cancelBtn.addEventListener("click", closeDrawer);

  const saveBtn = el("button", "pp-btn pp-btn-primary", d.saving ? s.btnSaving : s.btnSave);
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
      closeDrawer();
      showToast(res.toast || s.btnSave);
      await loadOverview(savedId);
    } catch (err) {
      d.saving = false;
      d.error = mapActionError(err);
      if (err?.code === "conflict" || err?.code === "locked") {
        await loadOverview(d.recordId);
      }
      renderSheet();
    }
  });

  return buildSheetShell(d.isEdit ? s.drawerEditRecord : s.drawerNewRecord, body, [cancelBtn, saveBtn]);
}

/* --- 3. Sensitivity Control Drawer --- */
function openSensitivityDrawer(rec) {
  state.drawer = {
    kind: "sensitivity",
    recordId: rec.id,
    pendingConfirm: null, // { field, level, label }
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
  body.appendChild(el("div", "pp-hint-box", s.drawerSensitivitySub));
  if (d.error) body.appendChild(el("div", "pp-error-box", d.error));

  if (d.pendingConfirm) {
    const panel = el("div", "pp-confirm-panel");
    panel.append(
      el("div", "pp-confirm-panel-title", s.sensConfirmTitle),
      el("div", "pp-confirm-panel-body", s.sensConfirmBody)
    );
    const acts = el("div", "pp-confirm-panel-actions");
    const cCancel = el("button", "pp-btn pp-btn-sm", s.btnCancel);
    cCancel.type = "button";
    cCancel.addEventListener("click", () => {
      d.pendingConfirm = null;
      renderSheet();
    });
    const cOk = el("button", "pp-btn pp-btn-primary pp-btn-sm", s.sensConfirmBtn);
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
    const row = el("div", "pp-drawer-row");
    row.appendChild(el("span", "pp-label", label));
    const pills = el("div", "pp-sens-pills");
    for (const ch of levelChoices) {
      const btn = el("button", ch.l3 ? "pp-sens-pill is-l3" : "pp-sens-pill", ch.label);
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

  const recList = el("div", "pp-drawer-list");
  recList.appendChild(makeRow(s.sensRecordRow, rec.level || 0, "", rec.max_level));
  body.appendChild(recList);

  body.appendChild(el("div", "pp-section-eyebrow", s.sensFieldsHeading));
  const fieldList = el("div", "pp-drawer-list");
  for (const f of rec.fields || []) {
    fieldList.appendChild(makeRow(f.label, f.level, f.key, f.level));
  }
  body.appendChild(fieldList);

  const closeBtn = el("button", "pp-btn", s.btnClose);
  closeBtn.type = "button";
  closeBtn.addEventListener("click", closeDrawer);

  return buildSheetShell(s.drawerSensitivityTitle, body, [closeBtn]);
}

/* --- 4. Subjects Drawer --- */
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

  body.appendChild(el("div", "pp-hint-box", s.drawerSubjectsSub));
  if (d.error) body.appendChild(el("div", "pp-error-box", d.error));

  const list = el("div", "pp-drawer-list");
  for (const subj of subjects) {
    const row = el("div", "pp-drawer-row");
    const left = el("div", "pp-field-meta");
    left.append(
      createIcon(subj.kind === "organization" ? "building" : "user", 15),
      el("span", "", subj.title),
      el("span", "pp-level-badge is-l2", subj.kind === "organization" ? s.subjectKindOrg : s.subjectKindPerson)
    );
    const right = el("div", "pp-field-actions");
    const editBtn = el("button", "pp-btn pp-btn-sm", s.btnEdit);
    editBtn.type = "button";
    editBtn.addEventListener("click", () => {
      d.editId = subj.id;
      d.kindVal = subj.kind || "person";
      d.title = subj.title;
      d.error = "";
      renderSheet();
    });
    const delBtn = el("button", "pp-btn pp-btn-danger pp-btn-sm", s.btnDelete);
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
        await loadOverview(state.selectedId);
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

  // Add / Edit Subject Box
  body.appendChild(el("div", "pp-section-eyebrow", d.editId ? s.subjectEditTitle : s.subjectAddTitle));
  const formGrid = el("div", "pp-field-grid");

  const kindGrp = el("div", "pp-input-group");
  kindGrp.appendChild(el("label", "pp-label", s.formTemplate));
  const kindSel = document.createElement("select");
  kindSel.className = "pp-select";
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

  const nameGrp = el("div", "pp-input-group");
  nameGrp.appendChild(el("label", "pp-label", s.subjectTitleLabel));
  const nameInp = document.createElement("input");
  nameInp.className = "pp-input";
  nameInp.value = d.title;
  nameInp.placeholder = s.subjectTitlePlaceholder;
  nameInp.addEventListener("input", (e) => {
    d.title = e.target.value;
  });
  nameGrp.appendChild(nameInp);
  formGrid.append(kindGrp, nameGrp);
  body.appendChild(formGrid);

  const saveSubjBtn = el("button", "pp-btn pp-btn-primary", d.saving ? s.btnSaving : d.editId ? s.btnSave : s.subjectAddBtn);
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
      await loadOverview(state.selectedId);
      renderSheet();
    } catch (err) {
      d.saving = false;
      d.error = mapActionError(err);
      renderSheet();
    }
  });

  const closeBtn = el("button", "pp-btn", s.btnClose);
  closeBtn.type = "button";
  closeBtn.addEventListener("click", closeDrawer);

  return buildSheetShell(s.drawerSubjectsTitle, body, [closeBtn, saveSubjBtn]);
}

/* --- 5. Security & Passphrase Drawer --- */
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

  const statusRow = el("div", "pp-drawer-list");
  const r = el("div", "pp-drawer-row");
  r.append(el("span", "pp-label", s.securityCurrentMode), el("span", "pp-mode-pill", modeLabel));
  statusRow.appendChild(r);
  body.appendChild(statusRow);

  if (isPass) {
    const lockNowBtn = el("button", "pp-btn");
    lockNowBtn.type = "button";
    lockNowBtn.append(createIcon("lock", 15), el("span", "", s.securityLockNowBtn));
    lockNowBtn.addEventListener("click", () => handleLockVault());
    body.appendChild(lockNowBtn);

    const tabs = el("div", "pp-seg-tabs");
    for (const [op, label] of [
      ["change_passphrase", s.securityChangeTab],
      ["disable_passphrase", s.securityDisableTab],
    ]) {
      const btn = el("button", "pp-seg-btn", label);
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
    body.appendChild(el("div", "pp-section-eyebrow", s.securityEnableTab));
  }

  if (d.error) body.appendChild(el("div", "pp-error-box", d.error));

  const addSecretInput = (labelText, key) => {
    const grp = el("div", "pp-input-group");
    grp.appendChild(el("label", "pp-label", labelText));
    const inp = document.createElement("input");
    inp.className = "pp-input";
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

  const checkRow = el("label", "pp-check-row");
  const cb = document.createElement("input");
  cb.type = "checkbox";
  cb.checked = d.confirmed;
  cb.addEventListener("change", (e) => {
    d.confirmed = e.target.checked;
  });
  checkRow.append(cb, el("span", "", s.securityConfirmCheck));
  body.appendChild(checkRow);

  const cancelBtn = el("button", "pp-btn", s.btnCancel);
  cancelBtn.type = "button";
  cancelBtn.addEventListener("click", closeDrawer);

  const applyBtn = el("button", "pp-btn pp-btn-primary", d.saving ? s.btnSaving : s.securitySubmitBtn);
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
      await loadOverview(state.selectedId);
    } catch (err) {
      d.saving = false;
      d.error = mapActionError(err);
      renderSheet();
    }
  });

  return buildSheetShell(s.drawerSecurityTitle, body, [cancelBtn, applyBtn]);
}

function renderSheet() {
  sheetRoot.replaceChildren();
  if (!state.drawer) return;
  let node = null;
  if (state.drawer.kind === "mycard") node = renderMyCardDrawer();
  else if (state.drawer.kind === "record") node = renderRecordDrawer();
  else if (state.drawer.kind === "sensitivity") node = renderSensitivityDrawer();
  else if (state.drawer.kind === "subjects") node = renderSubjectsDrawer();
  else if (state.drawer.kind === "security") node = renderSecurityDrawer();
  if (node) sheetRoot.appendChild(node);
}

/* ============================================================
   Root Render & Lifecycle
   ============================================================ */

function render() {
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

  const isEmpty = (overview.records || []).length === 0;
  if (isEmpty) {
    const shell = el("div", "pp-shell is-empty-state");
    shell.appendChild(buildTopbar(overview));
    shell.appendChild(buildOnboardingCanvas(overview));
    appRoot.appendChild(shell);
    renderSheet();
    return;
  }

  const shellCls =
    state.mobileView === "detail" && state.selectedId
      ? "pp-shell is-mobile-detail"
      : "pp-shell is-mobile-list";
  const shell = el("div", shellCls);

  shell.appendChild(buildTopbar(overview));
  shell.appendChild(buildMyCardStrip(overview));

  const expiry = buildExpiryStrip(overview);
  if (expiry) shell.appendChild(expiry);

  const workbench = el("div", "pp-workbench");
  workbench.append(buildListPane(overview), buildDetailPane());
  shell.appendChild(workbench);

  appRoot.appendChild(shell);
  renderSheet();
}

function init() {
  subscribeTheme((theme) => {
    state.theme = theme;
  });
  subscribeInvalidate(() => {
    clearEphemeralSecrets();
    loadOverview(state.selectedId);
  });
  window.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && state.drawer) {
      closeDrawer();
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
