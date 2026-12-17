import {setActionBlock, updateFeedback, post, notifyAction, notifyFailure, editorStopped, lockEditorControls, fetchEditor} from "./ui.js";
import {setFolderBusy} from "./folder_picker.js";
import {showFieldError, focusFieldError, openDisclosure, setSelectValue, followAction, confirmSource, settingsContentVisible} from "./inputs.js";

const page = document.querySelector("#dump-content");
const pageHidden = () => Boolean(page.closest("[hidden]"));
const start = document.querySelector("#start");
const startSheet = start?.querySelector(".b-sheet");
const workspace = page.closest(".workspace");
const form = document.querySelector("#dump-form");
const fields = form.elements;
const buttons = [...fields].filter(element => element.type === "submit");
const route = document.getElementById("dump-source");
const error = document.querySelector("#dump-error");
const progress = document.querySelector("#dump-progress");
const progressBox = document.querySelector("#dump-progress-box");
const feedback = document.querySelector("#dump-feedback");
const sourceReadError = "Не удалось уточнить настройки выгрузки. Повторяем чтение.";
const mainActions = form.querySelector(".dump-actions");
const advanced = document.querySelector("#dump-advanced");
const advancedActions = advanced.querySelector(".dump-actions");
const sourceActions = document.getElementById("dump-source-actions");
const sourcePanel = sourceActions.closest(".action-panel");
const removeNote = document.getElementById("dump-remove-note");
const removeDump = document.getElementById("dump-remove");
const useOnlyEPF = document.getElementById("dump-live-epf");
const sourceResult = sourceActions.querySelector("[data-return-result]");
const returnHint = document.getElementById("dump-needs-http-profile");
const unavailableHint = document.getElementById("dump-http-unavailable");
const needsEPFHint = document.getElementById("dump-needs-epf");
const relative = new Intl.RelativeTimeFormat("ru", {numeric: "always"});
const modulePlural = new Intl.PluralRules("ru");
const moduleForms = {one: "модуль", few: "модуля", many: "модулей", other: "модуля"};
const sourceLabels = {
  offline: "Только выгрузка",
  http: "HTTP",
  epf: "EPF",
};
const notices = {
  opened: "Индекс готов.",
  unchanged: "Выгрузка проверена. Индекс уже актуален.",
  reloaded: "Индекс обновлён.",
  built: "Кеш подготовлен. Индекс проверен.",
  reused: "Открыт и проверен готовый кеш.",
  kept: "Индекс не перестроен. Прежний кеш доступен для чтения. Если его использует другая копия MCP, закройте её и повторите попытку или выберите другую папку кеша.",
  disabled: "Выгрузка отключена.",
};

let edited = false;
let editVersion = 0;
let applying;
let submitted;
let sending = false;
let cachePending = false;
let latest;
let timer;
let readVersion = 0;
let waitingForSourceRead = false;
let ownOperation;
let feedbackCommand;
let pendingReveal;
let returning = false;
let connectionOverview;
let sourceCommand;
let sourceReceipt;

workspace.addEventListener("workspace-focus-scroll", event => {
  if (pendingReveal?.scrollTop === event.detail) pendingReveal.scrollTop = workspace.scrollTop;
});

function modeExplanation() {
  const active = !editorStopped && latest?.Active.Root && latest.Active.Root === fields.path.value && latest.Source === fields.mode.value;
  switch (fields.mode.value) {
    case "http":
      if (!active) return "После подключения данные базы будут читаться по HTTP, структура и код — из файлов.";
      return connectionOverview?.Applied
        ? "Для данных базы используется сохранённый HTTP-профиль. Структура и код читаются из файлов."
        : "Структура и код читаются из файлов. Настройте HTTP-подключение, чтобы читать данные базы.";
    case "epf":
      return active ? "Структура и код читаются из файлов. Для запросов к базе подключите обработку 1С."
        : "После подключения выгрузки структура и код будут читаться из файлов. Для запросов к базе подключите обработку.";
    default:
      return "Запросы к базе будут отключены, даже если папка не подойдёт.";
  }
}

const dumpStarted = {
  apply: "Началась индексация выгрузки.", reload: "Началась проверка выгрузки.",
  prepare: "Началась подготовка кеша.", force: "Началась перестройка индекса.",
};
const dumpOutcome = {
  opened: ["success", "Индекс выгрузки готов."],
  unchanged: ["info", "Индекс уже актуален."],
  reloaded: ["success", "Индекс обновлён."],
  built: ["success", "Кеш подготовлен."],
  reused: ["info", "Открыт готовый кеш."],
  kept: ["warning", "Индекс не перестроен. Прежний кеш доступен."],
  disabled: ["success", "Выгрузка отключена."],
};

function dumpUnconfirmed() {
  if (!ownOperation) return;
  notifyAction("warning", "Результат неизвестен. Проверьте состояние индекса в разделе «Выгрузка».", {key: ownOperation.id});
  ownOperation = undefined;
}

function observeDump(view) {
  if (!ownOperation) return;
  const op = view.Operation;
  if (op?.ID !== ownOperation.id || op.Action !== ownOperation.action) {
    dumpUnconfirmed();
    return;
  }
  if (op.Running) return;
  let outcome = op.Error ? ["error", "Действие с выгрузкой не выполнено."] : dumpOutcome[op.Result];
  if (!op.Error && op.Action === "force" && op.Result === "built") outcome = ["success", "Индекс перестроен."];
  if (!outcome) {
    dumpUnconfirmed();
    return;
  }
  if (!feedbackVisible()) notifyAction(...outcome, {key: ownOperation.id});
  ownOperation = undefined;
}

function text(id, value, hidden = false) {
  const element = document.getElementById(id);
  if (element.textContent !== value) element.textContent = value;
  element.hidden = hidden;
}

function showDumpResult(message, attemptedPath = "", activeNotice = "", running = false) {
  text("dump-result-text", message, !message);
  text("dump-result-path", attemptedPath);
  text("dump-result-active", activeNotice, !activeNotice);
  document.getElementById("dump-result-attempt").hidden = !attemptedPath;
  document.getElementById("dump-result").hidden = running || !(message || activeNotice);
}

function feedbackVisible() {
  return settingsContentVisible(feedback);
}

function placeFeedback(action) {
  const group = advanced.open && (action === "prepare" || action === "force") ? advancedActions : mainActions;
  if (feedback.nextElementSibling !== group) group.before(feedback);
  return group;
}

function revealFeedback(group) {
  if (!feedbackVisible() || feedback.nextElementSibling !== group) return;
  const viewport = window.visualViewport;
  const workspaceBounds = workspace.getBoundingClientRect();
  const top = Math.max(workspaceBounds.top, viewport?.offsetTop ?? 0);
  const bottom = Math.min(workspaceBounds.bottom, (viewport?.offsetTop ?? 0) + (viewport?.height ?? innerHeight));
  const start = feedback.getBoundingClientRect().top;
  const end = group.getBoundingClientRect().bottom;
  if (end - start > bottom - top || start < top) {
    feedback.scrollIntoView({block: "nearest"});
  } else if (end > bottom) {
    group.scrollIntoView({block: "nearest"});
  }
}

function takeFeedbackReveal() {
  const pending = pendingReveal;
  pendingReveal = undefined;
  if (pending && workspace.scrollTop === pending.scrollTop &&
      (document.activeElement === pending.origin || document.activeElement === document.body)) return pending.group;
}

function showProgress(label, step) {
  if (step?.Phase === "building" && step.Total > 0) {
    progress.max = step.Total;
    progress.value = step.Processed;
  } else {
    progress.removeAttribute("value");
    progress.removeAttribute("max");
  }
  text("dump-progress-label", label);
  progressBox.hidden = false;
}

advanced.addEventListener("toggle", () => {
  if (!advanced.open && feedback.nextElementSibling === advancedActions) mainActions.before(feedback);
});

function timeKnown(value) {
  return value && !value.startsWith("0001-");
}

function moduleCount(count) {
  return `${count} ${moduleForms[modulePlural.select(count)]}`;
}

function markerText(source) {
  if (source?.Marker && timeKnown(source.Modified)) {
    const date = new Date(source.Modified);
    const minutes = Math.round((date - Date.now()) / 60000);
    const unit = Math.abs(minutes) >= 1440 ? "day" : Math.abs(minutes) >= 60 ? "hour" : "minute";
    const scale = {day: 1440, hour: 60, minute: 1}[unit];
    const age = minutes === 0 ? "меньше минуты назад" : relative.format(Math.round(minutes / scale), unit);
    return `Изменён ${source.Marker}, ${date.toLocaleString("ru-RU")} (${age})`;
  }
  switch (source?.MarkerIssue) {
    case "ambiguous": return "Есть несколько источников. Единой даты файла нет.";
    case "unusable": return "Не удалось прочитать дату из файла с описанием выгрузки 1С.";
    case "missing": return "В распознанном источнике нет ConfigDumpInfo.xml или Configuration.xml.";
    default: return "Дата пока неизвестна";
  }
}

function wizardDumpStep() {
  return !start?.hidden && startSheet?.dataset.source === "dump" ? Number(startSheet.dataset.step) : 0;
}

export function dumpAccessReady() {
  const active = latest?.Active.Root;
  return Boolean(!editorStopped && connectionOverview?.Ready && connectionOverview.DumpActive && active &&
    latest.Source === connectionOverview.Source && latest.FirstQuery && !latest.Operation?.Running &&
    latest.Choice.Path === active && fields.path.value === active && fields.mode.value === latest.Choice.Mode && fields.mode.value === latest.Source);
}

function updateButtons() {
  const fieldsLocked = editorStopped || waitingForSourceRead;
  for (const input of [fields.path, fields.mode, fields["deep-scan"]]) {
    if (input.disabled !== fieldsLocked) input.disabled = fieldsLocked;
  }
  const busy = fieldsLocked || sending || returning || cachePending || Boolean(latest?.Busy);
  setFolderBusy("dump-path", busy);
  const next = document.getElementById("dump-first-query");
  next.querySelector("a").classList.toggle("button-primary", !edited);
  next.querySelector("a").classList.toggle("button-secondary", edited);
  for (const button of buttons) {
    if (button.value === "apply") {
      const emphasize = edited || next.hidden;
      button.classList.toggle("button-primary", emphasize);
      button.classList.toggle("button-secondary", !emphasize);
    }
    switch (button.value) {
      case "reload":
        button.disabled = busy || !latest?.Active.Root;
        break;
      default:
        button.disabled = busy;
    }
  }
  renderSourceActions();
  dispatchEvent(new Event("dump-readiness"));
}

function directSourceAction(view, onlyEPF) {
  const overview = connectionOverview;
  if (editorStopped || !overview?.Ready || !view?.Source || view.Source !== overview.Source) return;
  const {Source: source, Active, Choice, Busy} = view;
  const hasDump = Boolean(Active.Root || Choice.Path || Busy);
  const effects = [Busy && "Текущая операция остановится.", Active.Root && "Чтение файлов выгрузки прекратится.",
    Choice.Path && "Выбор папки снимется.", (Active.Root || Choice.Path) && "Файлы останутся на месте."].filter(Boolean).join(" ");
  if (onlyEPF) {
    if (!hasDump || fields.mode.value !== "epf" || source === "epf") return;
    return {action: "use-live", mode: "epf", label: "Подключиться через EPF без выгрузки",
      note: `Чтобы читать данные базы, подключите обработку 1С. ${effects}`,
      success: "Выбрано подключение через EPF."};
  }
  const saved = overview.SavedUnavailable ? undefined : overview.Saved;
  const applied = overview.SavedUnavailable ? undefined : overview.Applied;
  if (source === "offline" && saved) {
    return {action: "use-live", mode: "http", savedRevision: saved.Revision, label: "Использовать только базу",
      note: `Запросы к базе будут использовать сохранённое подключение «${saved.Name}». ${effects}`.trim(),
      success: `Выбрано сохранённое подключение «${saved.Name}».`};
  }
  if (!hasDump) return;
  const removed = Active.Root ? "Выгрузка отключена." : Choice.Path ? "Выбор папки снят." : "Операция с выгрузкой остановлена.";
  if (source === "epf") {
    const pairing = overview.EPF.Paired ? "Сопряжение с обработкой 1С сохранится."
      : "Для запросов к базе по-прежнему нужен EPF. Подключите обработку в 1С.";
    return {action: "disable", mode: source, label: "Отключить выгрузку и оставить EPF",
      note: `${pairing} ${effects}`, success: removed};
  }
  if (source === "http" && applied) {
    return {action: "disable", mode: source, label: "Отключить выгрузку и оставить HTTP",
      note: `Продолжит действовать HTTP-подключение «${applied.Name}». ${effects}`, success: removed};
  }
  return {action: "disable", mode: source, label: "Отключить выгрузку",
    note: source === "offline" ? `${effects} Запросы к базе останутся выключены.` : effects, success: removed};
}

function clearSourceReceipt() {
  sourceReceipt = undefined;
  sourceResult.hidden = true;
  sourceResult.textContent = "";
  delete sourceResult.dataset.tone;
}

function renderSourceActions(change) {
  updateFeedback(sourcePanel, () => {
    change?.();
    syncSourceActions();
  });
}

function syncSourceActions() {
  const overview = connectionOverview;
  const needsHTTP = !editorStopped && overview?.Ready && ["offline", "http"].includes(overview.Source) &&
    !(overview.LocalProject && !overview.DumpSelected);
  returnHint.hidden = !needsHTTP || Boolean(overview.Saved || overview.Applied || overview.SavedUnavailable);
  unavailableHint.hidden = !needsHTTP || !overview.SavedUnavailable;
  needsEPFHint.hidden = editorStopped || !overview?.Ready || overview.Source !== "epf" ||
    !latest?.Active.Root || overview.EPF.Paired;
  if (editorStopped || (!returning && sourceReceipt && (!overview?.Ready || latest?.Operation?.ID !== sourceReceipt.id ||
      latest.Source !== sourceReceipt.mode || (sourceReceipt.savedRevision &&
        (overview.SavedUnavailable || overview.Saved?.Revision !== sourceReceipt.savedRevision))))) {
    clearSourceReceipt();
  }
  for (const [button, onlyEPF] of [[removeDump, false], [useOnlyEPF, true]]) {
    const action = directSourceAction(latest, onlyEPF);
    if (onlyEPF) {
      button.parentElement.hidden = !action;
      if (action) text("dump-live-epf-note", action.note);
    } else {
      const note = action?.action === "use-live" ? action.note : "";
      setActionBlock(removeNote, note, note);
      if (note) button.setAttribute("aria-describedby", "dump-remove-note");
      else button.removeAttribute("aria-describedby");
    }
    button.disabled = !action || waitingForSourceRead || sending || returning;
    const renderButton = () => {
      if (!onlyEPF) button.hidden = !action;
      if (!action) return;
      const danger = action.action === "disable";
      button.classList.toggle("button-danger", danger);
      button.classList.toggle("button-secondary", !danger);
      button.textContent = action.label;
    };
    if (onlyEPF) renderButton();
    else updateFeedback(mainActions, renderButton);
  }
  sourceActions.hidden = useOnlyEPF.parentElement.hidden && sourceResult.hidden && returnHint.hidden && needsEPFHint.hidden;
}

function renderSource(view) {
  const localProject = connectionOverview?.LocalProject && !view.Active.Root && !view.Choice.Path;
  const transport = sourceLabels[view.Source] ?? "Служба недоступна";
  const label = localProject ? connectionOverview.SourceLabel
    : view.Active.Root && view.Source !== "offline" ? `Выгрузка и ${transport}` : transport;
  const syncing = connectionOverview?.Ready && connectionOverview.Source !== view.Source;
  text("dump-source", syncing ? "Уточняем состояние…" : label);
  const hideStatus = view.Source === "offline" || Boolean(localProject);
  document.getElementById("dump-source-status-label").hidden = hideStatus;
  document.getElementById("dump-source-status").hidden = hideStatus;
}

function render(view, updateFields = false) {
  if (editorStopped) return;
  const op = view.Operation;
  const reveal = op && op.ID === feedbackCommand && !op.Running ? takeFeedbackReveal() : undefined;
  const active = view.Active;
  const revised = latest && latest.Choice.Revision !== view.Choice.Revision;
  const ownChoice = op && [submitted, applying?.id, sourceCommand].includes(op.ID);
  const keepWizardChoice = revised && wizardDumpStep() >= 2 && !edited && !ownChoice &&
    (latest.Choice.Path !== view.Choice.Path || latest.Choice.Mode !== view.Choice.Mode);
  const hasDump = String(Boolean(active.Root));
  const sourceChanged = route.dataset.source !== view.Source || route.dataset.dumpActive !== hasDump;
  if (sourceChanged) {
    route.dataset.source = view.Source;
    route.dataset.dumpActive = hasDump;
    text("dump-source-status", "Уточняем состояние…");
  }
  if (submitted && op?.ID === submitted) {
    fields.command.value = view.Token;
    fields.revision.value = view.Choice.Revision;
    if (!op.Running) submitted = undefined;
  }
  if (applying && op?.ID === applying.id && !op.Running) {
    if (applying.editVersion === editVersion && ["opened", "unchanged"].includes(op.Result) && !op.Error) edited = false;
    applying = undefined;
  }
  if (keepWizardChoice) {
    // Keep the earlier wizard choice as a draft, with the current command for an explicit reapply.
    edited = true;
    fields.command.value = view.Token;
    fields.revision.value = view.Choice.Revision;
  }
  if (String(view.Choice.Revision) === fields.revision.value) fields.command.value = view.Token;
  if (updateFields || !edited) {
    fields.command.value = view.Token;
    fields.revision.value = view.Choice.Revision;
    fields.path.value = view.Choice.Path;
    fields["deep-scan"].value = view.Choice.DeepScan;
    setSelectValue(fields.mode, view.Choice.Mode || "offline");
  }
  latest = view;
  text("dump-mode-help", modeExplanation());
  const candidate = op?.Source;
  document.getElementById("dump-active").classList.toggle("displayed-value", Boolean(active.Root));
  text("dump-active", active.Root || (view.Source === "offline"
    ? "Выгрузка не подключена. Запросы к базе выключены."
    : "Выгрузка не подключена"));
  renderSource(view);
  text("dump-marker", markerText(active.Root ? active : candidate));
  text("dump-checked", timeKnown(view.Checked)
    ? `${new Date(view.Checked).toLocaleString("ru-RU")} (${moduleCount(view.Modules)})`
    : "Ещё не выполнялись");
  const cachePath = view.CachePath;
  document.querySelector(".dump-index-path").hidden = !cachePath;
  text("dump-cache-path", cachePath || "");
  const prompt = view.FirstQuery === "code"
    ? "В чате попросите найти модуль по имени или фразу в коде."
    : view.FirstQuery === "configuration"
      ? "В чате попросите назвать конфигурацию по XML-выгрузке." : "";
  updateFeedback(feedback, () => {
    text("dump-first-prompt", prompt);
    document.getElementById("dump-first-query").hidden = !active.Root || !prompt || Boolean(op?.Running);
    progressBox.hidden = !op?.Running;
    if (op?.Running) {
      const step = op.Progress;
      const determinate = step?.Phase === "building" && step.Total > 0;
      const label = determinate ? `Индексация (${step.Processed} из ${step.Total})`
        : step?.Phase === "opening" ? "Открываем индекс" : "Проверяем папку";
      showProgress(`${label}. Папка: ${op.Path}`, step);
    }
    const ambiguity = (active.Root ? active : candidate)?.MetadataAmbiguous
      ? " Для сводки по XML выберите папку одной конфигурации." : "";
    let result = op?.Error || notices[op?.Result] || "";
    if (op?.Error && !error.hidden && error.textContent === op.Error) result = "";
    if (op?.Error && !sourceResult.hidden && sourceResult.dataset.tone === "error" && sourceResult.textContent === op.Error &&
        (returning || sourceReceipt?.id === op.ID && sourceReceipt?.mode === view.Source)) result = "";
    if (!op?.Error && active.Root && op?.Path === active.Root && op.ID !== feedbackCommand && ["opened", "reloaded", "unchanged"].includes(op.Result)) result = "";
    if (op?.Action === "force" && op.Result === "reused") result = "Открыт готовый кеш. Новый индекс не создан.";
    if (op?.Result === "built" && op.Action === "force") result = "Индекс перестроен и проверен.";
    const countAlreadyShown = (candidate?.Root || op?.Path) === active.Root &&
      op?.CachePath === cachePath && op?.Modules === view.Modules && timeKnown(view.Checked);
    if (!countAlreadyShown && !op?.Error && result && !["disabled", "kept"].includes(op.Result) && Number.isInteger(op.Modules)) result += ` ${moduleCount(op.Modules)}.`;
    const otherPath = op?.Path && op.Path !== active.Root;
    const reportedElsewhere = sourceCommand && op?.ID === sourceCommand;
    if (reportedElsewhere) result = "";
    const attemptedPath = result && otherPath ? op.Path : "";
    const activeNotice = !reportedElsewhere && op?.Error && active.Root && otherPath ? "Действующая выгрузка доступна." : "";
    showDumpResult((result + ambiguity).trim(), attemptedPath, activeNotice, Boolean(op?.Running));
    document.getElementById("dump-result").classList.toggle("error", Boolean(op?.Error && (result || activeNotice)));
    const otherCache = op?.CachePath && op.CachePath !== cachePath;
    text("dump-operation-cache", otherCache ? `Кеш последней операции: ${op.CachePath}` : "", !otherCache);
  });
  updateButtons();
  if (reveal) revealFeedback(reveal);
  if (sourceChanged) dispatchEvent(new Event("dump-source-changed"));
  if (revised) dispatchEvent(new Event("stdio-options-changed"));
}

async function readDumpState() {
  const response = await fetchEditor("dump-state", {signal: AbortSignal.timeout(7000)});
  if (!response.ok) throw new Error("Не удалось прочитать состояние выгрузки.");
  return (await response.json()).Dump;
}

function shouldReadDump() {
  return !pageHidden() || Boolean(ownOperation) || wizardDumpStep() >= 3;
}

export function waitForDumpAfterEPF(source) {
  if (editorStopped) return;
  if (sourceReceipt && sourceReceipt.mode !== source && sourceResult.dataset.tone === "success") renderSourceActions(clearSourceReceipt);
  if (edited || !Number(fields.revision.value)) return;
  waitingForSourceRead = true;
  readVersion++;
  updateFeedback(feedback, () => showProgress("Уточняем настройки выгрузки…"));
  updateButtons();
  if (!pageHidden()) refresh().catch(() => {});
}

function finishSourceRead() {
  if (!waitingForSourceRead) return;
  waitingForSourceRead = false;
  if (error.textContent === sourceReadError) text("dump-error", "", true);
}

async function refresh() {
  clearTimeout(timer);
  if (editorStopped || !shouldReadDump() || sending || returning) return;
  const version = ++readVersion;
  try {
    const view = await readDumpState();
    if (version !== readVersion) return;
    finishSourceRead();
    observeDump(view);
    render(view);
  } catch {
    if (version === readVersion) {
      if (waitingForSourceRead) text("dump-error", sourceReadError);
      dumpUnconfirmed();
    }
  } finally {
    if (!editorStopped && version === readVersion && shouldReadDump()) {
      timer = setTimeout(refresh, latest?.Busy ? 95 : 800);
    }
  }
}

page.addEventListener("input", event => {
  if (event.target.form !== form) return;
  edited = true;
  editVersion++;
  if (!error.hidden) updateFeedback(feedback, () => { error.hidden = true; });
  showFieldError(event.target, "");
  if (event.target === fields.mode || event.target === fields.path) text("dump-mode-help", modeExplanation());
  updateButtons();
});

page.addEventListener("invalid", event => {
  if (event.target.form !== form) return;
  const details = event.target.closest("details");
  if (details) openDisclosure(details);
  if (event.target.name === "deep-scan") showFieldError(event.target, "Укажите положительный целый лимит обхода расширений");
}, true);

form.addEventListener("submit", async event => {
  event.preventDefault();
  const action = event.submitter?.value ?? "apply";
  if (editorStopped || waitingForSourceRead || sending || returning || cachePending) return;
  const overview = connectionOverview;
  const originalRevision = fields.revision.value;
  const originalMode = fields.mode.value;
  const activeLive = overview?.Source === "http" ? overview.Applied : overview?.Source === "epf" && overview.EPF.Ready;
  if (action === "apply" && activeLive && originalMode !== overview.Source) {
    const note = {
      offline: "Запросы к 1С будут выключены, даже если индекс не откроется.",
      http: "Служба переключится на HTTP. Сопряжение EPF завершится.",
      epf: "Служба переключится на обработку. Запросы к 1С будут недоступны до сопряжения.",
    };
    const accepted = await confirmSource("Изменить источник данных?", note[originalMode]);
    if (!accepted || editorStopped || pageHidden()) return;
    if (sending || returning || cachePending || fields.revision.value !== originalRevision || fields.mode.value !== originalMode ||
        connectionOverview?.SourceRevision !== overview.SourceRevision) {
      notifyAction("warning", "Настройки изменились. Проверьте выбранный источник перед повтором.");
      return;
    }
  }
  const origin = document.activeElement;
  const request = new FormData(form);
  const submittedEdit = editVersion;
  renderSourceActions(clearSourceReceipt);
  request.set("action", action);
  submitted = request.get("command");
  feedbackCommand = submitted;
  sending = true;
  dispatchEvent(new CustomEvent("dump-request-pending", {detail: true}));
  readVersion++;
  showFieldError(fields.path, "");
  showFieldError(fields["deep-scan"], "");
  const group = placeFeedback(action);
  updateFeedback(feedback, () => {
    error.hidden = true;
    showDumpResult("");
    text("dump-operation-cache", "", true);
    showProgress(dumpStarted[action] ?? "Применяем изменение источника…");
  }, true);
  revealFeedback(group);
  pendingReveal = {group, origin, scrollTop: workspace.scrollTop};
  let invalidField;
  updateButtons();
  try {
    const response = await post("dump-action", request);
    observeDump(response.Dump);
    const op = response.Dump.Operation;
    if (response.Started && op?.ID === request.get("command") && op.Action === action) {
      ownOperation = {id: op.ID, action};
      if (op.Running && !feedbackVisible()) notifyAction("info", dumpStarted[action], {key: op.ID});
      observeDump(response.Dump);
    } else if (response.Started) {
      notifyAction("warning", "Результат неизвестен. Проверьте состояние индекса в разделе «Выгрузка».");
    } else if (!feedbackVisible()) {
      notifyAction("info", op?.Running ? "Работа с выгрузкой уже выполняется." : "Результат действия с выгрузкой уже доступен.");
    }
    if (action === "apply" && op?.ID === request.get("command")) applying = {id: op.ID, editVersion: submittedEdit};
    render(response.Dump);
    // Keep an unapplied candidate draft but advance the command and revision
    // issued by the server, including immediate confirmation of offline mode.
    fields.command.value = response.Dump.Token;
    fields.revision.value = response.Dump.Choice.Revision;
    error.hidden = true;
  } catch (failure) {
    const reveal = takeFeedbackReveal();
    const failedView = failure.response?.Dump;
    if (failedView) {
      // A refused request can share the previous operation's token with another tab.
      submitted = undefined;
      feedbackCommand = undefined;
      observeDump(failedView);
    }
    const errors = failure.response?.FieldErrors || {};
    for (const name of ["path", "deep-scan"]) {
      const input = fields[name];
      if (errors[name] && request.get(name) === input.value) {
        showFieldError(input, errors[name]);
        invalidField ??= input;
      }
    }
    updateFeedback(feedback, () => {
      progressBox.hidden = true;
      if (Object.keys(errors).length) return;
      error.textContent = failure instanceof TypeError ? "Связь с настройками прервалась. Проверьте последнее действие на странице." : failure.message;
      error.hidden = false;
    }, !Object.keys(errors).length);
    if (failedView) render(failedView);
    if (!feedbackVisible()) notifyFailure(failure, "Действие с выгрузкой не выполнено.");
    if (reveal && !invalidField) revealFeedback(reveal);
  } finally {
    sending = false;
    dispatchEvent(new CustomEvent("dump-request-pending", {detail: false}));
    updateButtons();
    if (invalidField) focusFieldError(invalidField, origin);
    refresh().catch(() => {});
  }
});

function sourceChangeConfirmed(view, command, target) {
  const receipt = view?.Operation;
  return Boolean(command && receipt?.ID === command && receipt.Action === target.action && receipt.Result === "disabled" &&
    view.Source === target.mode && !view.Active.Root && !view.Choice.Path);
}

async function changeSource(button) {
  if (waitingForSourceRead || returning || sending) return;
  const before = latest;
  const target = directSourceAction(before, button === useOnlyEPF);
  if (!target) return;
  const confirmation = target.action === "disable" ? {label: target.label, danger: true} : undefined;
  if (!await confirmSource(`${target.label}?`, target.note, confirmation) || editorStopped || returning || sending || pageHidden()) return;
  const origin = document.activeElement;
  returning = true;
  renderSourceActions(() => {
    sourceResult.textContent = "Применяем изменение источника…";
    sourceResult.hidden = false;
    delete sourceResult.dataset.tone;
  });
  readVersion++;
  dispatchEvent(new CustomEvent("dump-request-pending", {detail: true}));
  updateButtons();
  const finish = followAction(origin, button === removeDump ? mainActions : sourceActions, sourceResult);
  let command;
  let receipt;
  let tone = "warning";
  let message = "Изменение не подтверждено. Сверьте действующий источник перед повтором.";
  try {
    const view = await readDumpState();
    const current = directSourceAction(view, button === useOnlyEPF);
    if (view.Source !== before.Source || view.Choice.Revision !== before.Choice.Revision || !current ||
        current.action !== target.action || current.mode !== target.mode || current.savedRevision !== target.savedRevision) {
      receipt = view;
      message = "Настройки изменились. Проверьте выбранный источник перед повтором.";
    } else {
      command = view.Token;
      sourceCommand = command;
      const request = {action: target.action, mode: target.mode, command,
        revision: view.Choice.Revision, "deep-scan": view.Choice.DeepScan};
      if (target.savedRevision) request["saved-revision"] = target.savedRevision;
      const {Dump} = await post("dump-action", request);
      receipt = Dump;
    }
  } catch (failure) {
    if (failure.response) {
      receipt = failure.response.Dump;
      tone = "error";
      message = failure.message;
    } else if (command && !editorStopped) {
      receipt = await readDumpState().catch(() => undefined);
    }
  } finally {
    if (editorStopped) {
      returning = false;
      return;
    }
    const confirmed = tone !== "error" && sourceChangeConfirmed(receipt, command, target);
    if (confirmed) {
      tone = "success";
      message = target.success;
    }
    renderSourceActions(() => {
      sourceResult.dataset.tone = tone;
      sourceResult.textContent = message;
    });
    if (receipt) render(receipt);
    if (confirmed) {
      fields.command.value = receipt.Token;
      fields.revision.value = receipt.Choice.Revision;
    }
    sourceReceipt = {id: latest?.Operation?.ID, mode: latest?.Source, savedRevision: confirmed ? target.savedRevision : undefined};
    returning = false;
    if (pageHidden()) notifyAction(tone, message, {key: "dump-return"});
    dispatchEvent(new CustomEvent("dump-request-pending", {detail: false}));
    updateButtons();
    dispatchEvent(new Event("dump-source-changed"));
    const next = form.querySelector('button[value="apply"]');
    finish(null, next.disabled ? fields.path : next);
    refresh().catch(() => {});
  }
}
removeDump.addEventListener("click", () => changeSource(removeDump));
useOnlyEPF.addEventListener("click", () => changeSource(useOnlyEPF));

addEventListener("connection-overview", ({detail}) => {
  connectionOverview = detail;
  if (!editorStopped) {
    text("dump-mode-help", modeExplanation());
    if (latest) renderSource(latest);
  }
  renderSourceActions();
  dispatchEvent(new Event("dump-readiness"));
});

// This tab saved only the common cache; keep its still-unsubmitted dump fields.
addEventListener("diagnostics-cache-applied", ({detail}) => {
  if (fields.revision.value !== detail.previousRevision) return;
  fields.revision.value = detail.revision;
  fields.command.value = detail.command;
});
addEventListener("diagnostics-cache-pending", ({detail}) => {
  cachePending = detail;
  updateButtons();
});
addEventListener("editor-stopped", () => {
  readVersion++;
  clearTimeout(timer);
  finishSourceRead();
  lockEditorControls(form);
  lockEditorControls(advanced);
  progressBox.hidden = true;
  pendingReveal = undefined;
  connectionOverview = undefined;
  renderSourceActions();
  route.dataset.source = "";
  route.dataset.dumpActive = "false";
  text("dump-source", "Служба остановлена");
  document.getElementById("dump-active").classList.remove("displayed-value");
  text("dump-active", "Состояние недоступно");
  text("dump-mode-help", modeExplanation());
  document.getElementById("dump-source-status-label").hidden = true;
  document.getElementById("dump-source-status").hidden = true;
  document.getElementById("dump-first-query").hidden = true;
});

for (const event of ["settings-section-change", "start-panel-change"]) addEventListener(event, () => {
  pendingReveal = undefined;
  refresh().catch(() => {});
});
refresh().catch(() => {});
