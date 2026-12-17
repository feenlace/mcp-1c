import {setActionBlock, updateFeedback, post, notifyAction, notifyFailure, clearActionNotice, copyDisplayed, editorStopped, fetchEditor, lockEditorControls} from "./ui.js";
import {setFolderBusy} from "./folder_picker.js";
import {followAction, showFieldError, focusFieldError, setSelectValue, settingsContentVisible as visible} from "./inputs.js";

const journal = document.getElementById("diagnostics");
const options = document.getElementById("diagnostics-options");
const dumpPanel = document.getElementById("dump-content");
const cacheForms = [...document.querySelectorAll("[data-cache-form]")];
const serviceCacheStatus = document.getElementById("diagnostics-status");
const cacheViews = new Map([
  [document.getElementById("diagnostics-cache"), {
    status: serviceCacheStatus, error: document.getElementById("diagnostics-error"),
  }],
  [document.getElementById("diagnostics-cache-dump"), {
    status: document.getElementById("diagnostics-cache-dump-status"), error: document.getElementById("diagnostics-cache-dump-error"),
  }],
]);
const optionsError = document.getElementById("diagnostics-options-error");
const optionsStatus = document.getElementById("diagnostics-options-status");
const copyStatus = document.getElementById("diagnostics-copy-status");
const refreshStatus = document.getElementById("diagnostics-refresh-status");
const optionsNoticeKey = "diagnostics-options";
const cacheNoticeKey = "diagnostics-cache";
const refreshNoticeKey = "diagnostics-refresh";
const refreshWarningKey = "diagnostics-refresh-warning";
const issue = document.getElementById("diagnostics-issue");
const path = document.getElementById("diagnostics-path");
const pathRow = document.getElementById("diagnostics-path-row");
const technical = document.getElementById("diagnostics-technical");
const preview = document.getElementById("diagnostics-preview");
const previewRefresh = document.getElementById("diagnostics-refresh");
const events = document.getElementById("diagnostics-events");
const recentState = document.getElementById("diagnostics-recent-state");
const copy = document.getElementById("diagnostics-copy");
const open = document.getElementById("diagnostics-open");
const kinds = {
  service_started: "Запуск службы", service_stopped: "Остановка службы",
  client_initialized: "Подключение клиента", source_apply: "Источник данных",
  index_prepare: "Индекс", request: "Запрос MCP", sdk: "Сбой протокола", http: "Сбой HTTP",
};
const eventSources = new Map([["http", "1С по HTTP"], ["epf", "EPF"], ["dump", "Только выгрузка"]]);
const outcomes = {
  ok: "выполнено", failed: "ошибка", unavailable: "недоступно",
  protocol_error: "ошибка протокола", tool_error: "ошибка инструмента", cancelled: "отменено",
};
let optionsDirty = false;
let optionsEditVersion = 0;
let cacheDirty = false;
let cacheEditVersion = 0;
let submitting;
let dumpBusy = false;
let dumpSending = false;
let applying;
let lastCacheNoticeKey;
let timer;
let refreshVersion = 0;
let previewVersion = 0;
let copyVersion = 0;
let previewReadable = !open.hidden;

async function loadLogPreview() {
  if (editorStopped || !visible(preview)) return;
  const version = ++previewVersion;
  preview.textContent = "Загружаем журнал…";
  try {
    const response = await fetchEditor("service-log");
    if (!response.ok) throw new Error("unavailable");
    const text = await response.text();
    if (version !== previewVersion || !visible(preview)) return;
    const start = text.length > 16384 ? text.indexOf("\n", text.length - 16384) + 1 : 0;
    preview.textContent = (start > 0 || text.length <= 16384 ? text.slice(start) : "") || "В журнале пока нет записей.";
  } catch {
    if (version === previewVersion && visible(preview)) preview.textContent = "Не удалось прочитать журнал. Проверьте доступ и обновите журнал.";
  }
}

function show(element, message) {
  setActionBlock(element, message, message);
}

function applyCacheReceipt(previousRevision, view) {
  const revision = String(view.CacheRevision);
  if (revision !== previousRevision && BigInt(revision) !== BigInt(previousRevision) + 1n) return false;
  dispatchEvent(new CustomEvent("diagnostics-cache-applied", {
    detail: {previousRevision, revision, command: view.CacheCommand},
  }));
  return true;
}

function notifyCachePending(pending) {
  dispatchEvent(new CustomEvent("diagnostics-cache-pending", {detail: pending}));
}

function showCacheStatus(message, exceptForm) {
  for (const [form, {status}] of cacheViews) show(status, form === exceptForm ? "" : message);
}

function replaceCacheNotice(key = cacheNoticeKey) {
  if (lastCacheNoticeKey && lastCacheNoticeKey !== key) clearActionNotice(lastCacheNoticeKey);
  lastCacheNoticeKey = key;
  return key;
}

function cacheToast(view, failed, operation) {
  const key = replaceCacheNotice(operation?.id);
  const options = {key, announced: failed ? visible(operation.form) : cacheDirty && cacheForms.some(visible)};
  if (failed) notifyAction("error", "Не удалось применить папку кеша.", options);
  else if (view.Issue && !view.CanRead) notifyAction("warning", "Папка кеша сохранена. Журнал службы недоступен.", options);
  else notifyAction("success", "Папка кеша применена.", options);
}

function cacheUnconfirmed() {
  if (!applying || applying.warned) return;
  applying.warned = true;
  notifyAction("warning", "Не удалось подтвердить смену папки кеша. Проверьте путь в настройках.", {key: applying.id});
}

function updateCacheButtons() {
  const blocked = Boolean(editorStopped || submitting || applying || dumpBusy || dumpSending);
  for (const form of cacheForms) {
    form.querySelector('button[type="submit"]').disabled = blocked;
    setFolderBusy(form.elements.cache.id, blocked);
  }
  previewRefresh.disabled = Boolean(editorStopped || cacheViews.has(submitting) || applying || dumpBusy);
}

function showCacheValue(view, adoptRevision = false) {
  for (const {elements} of cacheForms) {
    if (!cacheDirty && elements.cache.value !== view.CacheRoot) elements.cache.value = view.CacheRoot;
    if (!cacheDirty || adoptRevision) elements.revision.value = view.CacheRevision;
  }
}

function cacheSuccessStatus() {
  return cacheDirty ? "Применён предыдущий путь. Для нового нажмите «Применить папку кеша»." : "";
}

function confirmCache(operation, view) {
  if (!applyCacheReceipt(operation.previousRevision, view)) return false;
  if (operation.editVersion === cacheEditVersion) cacheDirty = false;
  showCacheValue(view, true);
  return true;
}

function render(view, adoptOptionsRevision = false) {
  const pathChanged = path.textContent !== view.Path;
  const logChanged = pathChanged || previewReadable !== view.CanRead;
  const applyingBefore = Boolean(applying);
  if (!optionsDirty || adoptOptionsRevision) options.elements.revision.value = view.Settings.Revision;
  if (!optionsDirty) {
    options.elements.debug.checked = view.Settings.Debug;
    setSelectValue(options.elements.verbosity, view.Settings.Verbosity);
  }
  showCacheValue(view);
  show(issue, view.Issue);
  if (logChanged) {
    previewVersion++;
  }
  if (pathChanged) {
    copyVersion++;
    pathRow.hidden = !view.Path;
    clearActionNotice(copy);
    show(copyStatus, "");
    path.textContent = view.Path;
  }
  previewReadable = view.CanRead;
  open.hidden = !view.CanRead;
  copy.hidden = !view.Path;
  dumpBusy = view.DumpBusy || Boolean(view.Applying?.Running);
  if (applying && view.Applying?.ID !== applying.id) {
    cacheUnconfirmed();
    applying = undefined;
    notifyCachePending(false);
    showCacheStatus("Не удалось подтвердить смену папки кеша.");
  } else if (applying && !view.Applying.Running) {
    const operation = applying;
    const failed = view.Applying.Error;
    const confirmed = !failed && confirmCache(operation, view);
    if (confirmed || failed) cacheToast(view, failed, operation);
    else cacheUnconfirmed();
    applying = undefined;
    notifyCachePending(false);
    if (failed) {
      showCacheStatus("Не удалось применить папку кеша.", operation.form);
      show(cacheViews.get(operation.form).error, failed);
    } else {
      showCacheStatus(confirmed ? cacheSuccessStatus() : "Не удалось подтвердить смену папки кеша.");
    }
  }
  updateCacheButtons();
  if (logChanged || (applyingBefore && !applying)) loadLogPreview();
  const recent = view.Recent || [];
  const entries = recent.map(event => {
    const row = document.createElement("li");
    const source = event.event === "source_apply" ? eventSources.get(event.transport) : "";
    const kind = source ? `Источник данных — ${source}` : kinds[event.event];
    const details = [kind, event.client, event.operation, outcomes[event.outcome]].filter(Boolean).join(", ");
    row.textContent = `${new Date(event.Time).toLocaleTimeString("ru-RU")} ${details}`;
    return row;
  });
  updateFeedback(events.parentElement, () => {
    events.replaceChildren(...entries);
    events.hidden = !recent.length;
  });
  show(recentState, recent.length ? "" : "В журнале пока нет событий.");
}

async function refresh(explicit = false) {
  clearTimeout(timer);
  if (editorStopped || submitting || (!visible(events.parentElement) && !visible(dumpPanel) && !applying)) return;
  const version = ++refreshVersion;
  let received = false;
  const finish = explicit && document.activeElement === previewRefresh
    ? followAction(previewRefresh, refreshStatus.parentElement, previewRefresh) : null;
  if (explicit) {
    clearActionNotice(refreshNoticeKey);
    clearActionNotice(refreshWarningKey);
    show(refreshStatus, "Обновляем журнал…");
    previewRefresh.setAttribute("aria-disabled", "true");
  } else {
    show(refreshStatus, "");
  }
  try {
    const response = await fetchEditor("diagnostics");
    if (response.ok) {
      const {Diagnostics: view} = await response.json();
      received = true;
      if (version === refreshVersion) {
        clearActionNotice(refreshWarningKey);
        render(view);
      }
    }
  } catch {
    // The existing receipt still reconciles the draft when the owner returns.
  } finally {
    if (version === refreshVersion && !received) {
      cacheUnconfirmed();
      show(recentState, "Не удалось прочитать последние события. Обновите журнал.");
    }
    if (explicit && version === refreshVersion && !editorStopped) {
      const message = received ? "События журнала обновлены." : "Не удалось обновить журнал.";
      show(refreshStatus, "");
      const notify = () => notifyAction(received ? "success" : "warning", message,
        {key: received ? refreshNoticeKey : refreshWarningKey, announced: !received && visible(recentState)});
      // Grow the in-flow stack with the focused action. A one-frame reservation can push it past the top inset.
      const stack = document.getElementById("action-toasts");
      if (document.activeElement === previewRefresh && stack?.querySelector(".action-toast") &&
          getComputedStyle(stack).position === "relative" && stack.querySelector("#toast-queue-count")?.hidden) {
        updateFeedback(stack, notify);
      } else notify();
    }
    if (explicit) {
      finish?.();
      previewRefresh.removeAttribute("aria-disabled");
      updateCacheButtons();
    }
    if (!editorStopped && version === refreshVersion && (visible(events.parentElement) || visible(dumpPanel) || applying)) {
      timer = setTimeout(() => refresh().catch(() => {}), 800);
    }
  }
}

for (const form of cacheForms) {
  const input = form.elements.cache;
  const {error} = cacheViews.get(form);
  input.addEventListener("input", () => {
    cacheDirty = true;
    cacheEditVersion++;
    for (const other of cacheForms) {
      if (other !== form) other.elements.cache.value = input.value;
      showFieldError(other.elements.cache, "");
      show(cacheViews.get(other).error, "");
    }
    if (!applying && !cacheViews.has(submitting)) showCacheStatus("");
  });
  form.addEventListener("submit", async event => {
    event.preventDefault();
    if (editorStopped || submitting || applying || dumpBusy || dumpSending) return;
    const origin = document.activeElement;
    submitting = form;
    const previewAtSubmit = ++previewVersion;
    preview.textContent = "Применяем папку кеша…";
    showCacheStatus("");
    show(error, "");
    showFieldError(input, "");
    notifyCachePending(true);
    updateCacheButtons();
    refreshVersion++;
    show(refreshStatus, "");
    const request = new FormData(form);
    const operation = {form, previousRevision: request.get("revision"), editVersion: cacheEditVersion};
    let invalidField;
    try {
      const {Diagnostics: view} = await post("diagnostics-cache", request);
      if (editorStopped) return;
      if (view.Applying?.Running) {
        applying = {...operation, id: view.Applying.ID};
        showCacheStatus("Индекс проверяется в выбранной папке");
        notifyAction("info", "Проверяем индекс в выбранной папке.", {key: applying.id, announced: cacheForms.some(visible)});
      } else if (confirmCache(operation, view)) {
        showCacheStatus(cacheSuccessStatus());
        cacheToast(view, false);
      } else {
        showCacheStatus("Не удалось подтвердить смену папки кеша.");
        notifyAction("warning", "Не удалось подтвердить смену папки кеша. Проверьте путь в настройках.", {announced: cacheForms.some(visible)});
      }
      render(view);
    } catch (failure) {
      if (editorStopped) return;
      const view = failure.response?.Diagnostics;
      if (view) {
        if (String(view.CacheRevision) !== operation.previousRevision) showCacheValue(view, true);
        render(view);
      }
      const fieldError = failure.response?.FieldErrors?.cache;
      if (fieldError && operation.editVersion === cacheEditVersion) {
        showFieldError(input, fieldError);
        invalidField = input;
      } else if (!fieldError) {
        show(error, failure instanceof TypeError ? "Не удалось подтвердить смену папки кеша. Проверьте сохранённый путь перед повтором." : failure.message);
      }
      notifyFailure(failure, "Не удалось применить папку кеша.", {
        key: failure.response ? replaceCacheNotice() : undefined, announced: !fieldError && visible(form),
      });
    } finally {
      submitting = undefined;
      updateCacheButtons();
      if (!applying) notifyCachePending(false);
      if (!applying && previewAtSubmit === previewVersion) loadLogPreview();
      refresh();
      if (invalidField) focusFieldError(invalidField, origin);
    }
  });
}

options.addEventListener("input", () => {
  optionsDirty = true;
  optionsEditVersion++;
});
options.addEventListener("submit", async event => {
  event.preventDefault();
  if (editorStopped || submitting) return;
  submitting = options;
  refreshVersion++;
  show(refreshStatus, "");
  updateCacheButtons();
  const button = options.querySelector('button[type="submit"]');
  button.disabled = true;
  show(optionsError, "");
  show(optionsStatus, "Применяем настройки журнала…");
  clearActionNotice(optionsNoticeKey);
  const request = new FormData(options);
  const submittedEdit = optionsEditVersion;
  try {
    const {Diagnostics: view} = await post("diagnostics-options", request);
    if (editorStopped) return;
    optionsDirty = submittedEdit !== optionsEditVersion;
    const saved = view.Settings.Revision > Number(request.get("revision"));
    let message = "Не удалось подтвердить настройки журнала.";
    if (saved) message = optionsDirty
      ? "Применены предыдущие настройки. Для новых нажмите «Применить настройки журнала»."
      : "Настройки журнала применены.";
    show(optionsStatus, saved ? "" : message);
    notifyAction(saved ? "success" : "warning", message, {key: optionsNoticeKey, announced: !saved && visible(optionsStatus)});
    render(view, true);
  } catch (failure) {
    if (editorStopped) return;
    show(optionsStatus, "");
    if (failure.response?.Diagnostics) {
      optionsDirty = submittedEdit !== optionsEditVersion;
      render(failure.response.Diagnostics, true);
    }
    show(optionsError, failure instanceof TypeError ? "Не удалось подтвердить изменения. Проверьте настройки журнала." : failure.message);
    notifyFailure(failure, "Не удалось применить настройки журнала.",
      {key: optionsNoticeKey, announced: visible(optionsError)});
  } finally {
    submitting = undefined;
    button.disabled = editorStopped;
    updateCacheButtons();
    refresh();
  }
});

copy.addEventListener("click", () => {
  const copiedPath = path.textContent;
  const version = ++copyVersion;
  copyDisplayed({text: copiedPath, target: path, trigger: copy, status: copyStatus,
    isCurrent: () => version === copyVersion && path.textContent === copiedPath && visible(path),
    success: "Путь к журналу скопирован.", failure: "Выделите и скопируйте путь из поля «Файл журнала»."});
});
technical.addEventListener("toggle", () => {
  if (technical.open) loadLogPreview();
  else previewVersion++;
});
previewRefresh.addEventListener("click", () => {
  if (previewRefresh.disabled || previewRefresh.getAttribute("aria-disabled") === "true") return;
  refresh(true).catch(() => {});
  loadLogPreview();
});
addEventListener("dump-request-pending", ({detail}) => {
  dumpSending = detail;
  updateCacheButtons();
  if (!detail) refresh();
});
addEventListener("editor-stopped", () => {
  refreshVersion++;
  previewVersion++;
  clearTimeout(timer);
  if (submitting === options) show(optionsStatus, "");
  show(refreshStatus, "");
  lockEditorControls(options);
  for (const form of cacheForms) lockEditorControls(form);
  previewRefresh.disabled = true;
  open.setAttribute("role", "link");
  open.setAttribute("aria-disabled", "true");
  open.removeAttribute("href");
  if (recentState.textContent === "Уточняем последние события…") show(recentState, "Последние события можно обновить после запуска службы.");
  if (preview.textContent === "Загружаем журнал…") preview.textContent = "Журнал можно обновить после запуска службы.";
});
function journalVisibilityChanged() {
  copyVersion++;
  if (visible(options)) {
    if (!submitting) refresh().catch(() => {});
    loadLogPreview();
  } else {
    clearActionNotice(copy);
    show(copyStatus, "");
    show(refreshStatus, "");
    previewVersion++;
    if (!visible(dumpPanel) && !applying) clearTimeout(timer);
    else refresh().catch(() => {});
  }
}
journal.addEventListener("toggle", journalVisibilityChanged);
addEventListener("settings-section-change", journalVisibilityChanged);
addEventListener("start-panel-change", journalVisibilityChanged);
loadLogPreview();
refresh().catch(() => {});
