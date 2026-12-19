import {clearActionNotice, copyDisplayed, editorStopped, setActionBlock, updateFeedback, watchDisclosure} from "./ui.js";
import {settingsContentVisible as visible} from "./inputs.js";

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
export function installServiceJournal(readLog, emptyMessage = "В журнале пока нет событий.") {
  const copyStatus = document.getElementById("diagnostics-copy-status");
  const issue = document.getElementById("diagnostics-issue");
  const path = document.getElementById("diagnostics-path");
  const pathRow = document.getElementById("diagnostics-path-row");
  const journal = document.getElementById("diagnostics");
  const technical = document.getElementById("diagnostics-technical");
  const preview = document.getElementById("diagnostics-preview");
  const feed = document.getElementById("diagnostics-recent");
  const file = document.getElementById("diagnostics-file");
  const events = document.getElementById("diagnostics-events");
  const recentState = document.getElementById("diagnostics-recent-state");
  const copy = document.getElementById("diagnostics-copy");
  const open = document.getElementById("diagnostics-open");
  let previewVersion = 0;
  let copyVersion = 0;
  let previewReadable = !open.hidden;

  function showPreview(text, opening = false) {
    if (opening || !visible(preview)) preview.textContent = text;
    else updateFeedback(technical, () => { preview.textContent = text; }, true);
  }

  async function loadLogPreview(opening = false) {
    if (editorStopped || !visible(preview)) return;
    const version = ++previewVersion;
    showPreview("Загружаем журнал…", opening);
    try {
      const text = await readLog();
      if (version !== previewVersion || !visible(preview)) return;
      const start = text.length > 16384 ? text.indexOf("\n", text.length - 16384) + 1 : 0;
      showPreview((start > 0 || text.length <= 16384 ? text.slice(start) : "") || "В журнале пока нет записей.");
    } catch {
      if (version === previewVersion && visible(preview)) showPreview("Не удалось прочитать журнал. Проверьте доступ и обновите журнал.");
    } finally {
      // A discarded reply must not leave the loading message blocking a read on reopen.
      if (version === previewVersion && !visible(preview)) preview.textContent = "";
    }
  }

  function show(element, message) {
    if (element.textContent !== message) element.textContent = message;
    element.hidden = !message;
  }

  function render(view, reload = false) {
    const pathChanged = path.textContent !== view.Path;
    const logChanged = pathChanged || previewReadable !== view.CanRead;
    if (pathChanged) {
      copyVersion++;
      clearActionNotice(copy);
      setActionBlock(copyStatus, false, "");
    }
    if (logChanged) updateFeedback(file, () => {
      if (pathChanged) path.textContent = view.Path;
      pathRow.hidden = copy.hidden = !view.Path;
      previewReadable = view.CanRead;
      open.hidden = !view.CanRead;
    }, Boolean(view.Path));
    if ((logChanged || reload) && (editorStopped || !visible(preview))) suspend("");
    else if (logChanged || reload || !preview.textContent) loadLogPreview();
    const recent = view.Recent || [];
    updateFeedback(feed, () => {
      show(issue, view.Issue);
      events.replaceChildren(...recent.map(event => {
        const row = document.createElement("li");
        const source = event.event === "source_apply" ? eventSources.get(event.transport) : "";
        const kind = source ? `Источник данных — ${source}` : kinds[event.event];
        const details = [kind, event.client, event.operation, outcomes[event.outcome]].filter(Boolean).join(", ");
        row.textContent = `${new Date(event.Time).toLocaleTimeString("ru-RU")} ${details}`;
        return row;
      }));
      events.hidden = !recent.length;
      show(recentState, recent.length ? "" : emptyMessage);
    }, reload);
  }

  function suspend(message) {
    const version = ++previewVersion;
    if (message !== undefined) showPreview(message);
    return () => { if (version === previewVersion) loadLogPreview(); };
  }

  function leave() {
    copyVersion++;
    clearActionNotice(copy);
    setActionBlock(copyStatus, false, "");
    suspend();
  }

  copy.addEventListener("click", () => {
    const copiedPath = path.textContent;
    const version = ++copyVersion;
    copyDisplayed({text: copiedPath, target: path, trigger: copy, status: copyStatus,
      isCurrent: () => version === copyVersion && path.textContent === copiedPath && visible(path),
      success: "Путь к журналу скопирован.", failure: "Выделите и скопируйте путь из поля «Файл журнала»."});
  });
  watchDisclosure(technical, () => { previewVersion++; }, () => loadLogPreview(true));
  // The linked journal already reloads on visibility changes in diagnostics.js.
  if (open.localName === "button") journal.addEventListener("toggle", () => {
    if (journal.open && technical.open && !preview.textContent) loadLogPreview(true);
  });
  return {render, suspend, leave, loadLogPreview};
}
