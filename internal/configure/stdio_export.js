import {setActionBlock, post, notifyAction, notifyFailure, notifyInvalidForm, clearActionNotice, copyDisplayed, editorStopped, fetchEditor} from "./ui.js";
import {cancelFolderChoice} from "./folder_picker.js";
import {showFieldError, focusFieldError, openDisclosure, setSelectValue, settingsContentVisible} from "./inputs.js";

const disclosure = document.querySelector("#stdio-export");
const form = document.querySelector("#stdio-form");
const fields = form.elements;
const formFields = document.querySelector("#stdio-fields");
const epfFields = document.querySelector("#stdio-epf-fields");
const profileHelp = document.querySelector("#stdio-profile-help");
const profileName = profileHelp.querySelector("[data-stdio-profile-name]");
const profileBase = profileHelp.querySelector("[data-stdio-profile-base]");
const destination = document.querySelector("#stdio-destination");
const result = document.querySelector("#stdio-result");
const output = document.querySelector("#stdio-config");
const submit = form.querySelector("button[type=submit]");
const error = document.querySelector("#stdio-error");
const copyStatus = document.querySelector("#stdio-copy-status");
const copy = document.querySelector("#stdio-copy");
const dumpLabel = document.querySelector("#stdio-dump-label");
let options;
let revision = 0;
let savedHTTPRevision;

function showError(message) {
  setActionBlock(error, message, message);
}

function showPath(id, value, empty = "") {
  const node = document.getElementById(id);
  const text = value || empty;
  if (node.textContent !== text) node.textContent = text;
  node.classList.toggle("displayed-value", Boolean(value));
}

function clearResult() {
  clearActionNotice(copy);
  setActionBlock(result, false);
  output.value = "";
  copyStatus.hidden = true;
}

function updateFields() {
  epfFields.disabled = fields.source.value !== "epf";
  setActionBlock(epfFields, !epfFields.disabled);
  setActionBlock(profileHelp, fields.source.value === "http");
  dumpLabel.textContent = {
    http: "Добавить сохранённую выгрузку к HTTP-подключению",
    offline: "Подключить сохранённую выгрузку",
    epf: "Добавить сохранённую выгрузку к отдельному EPF",
  }[fields.source.value];
  destination.textContent = fields.client.value === "codex" ? "Личный файл config.toml Codex." : "Проектный файл .mcp.json Claude Code.";
  const canWrite = fields.project.value === "write";
  setActionBlock(document.querySelector("#stdio-write-help"), canWrite);
  const native = canWrite && options?.NativeConfigured;
  fields.native.disabled = !native;
  if (!native) fields.native.checked = false;
  setActionBlock(document.querySelector("#stdio-native-option"), native);
}

function showHTTPConnection(connection) {
  profileName.textContent = connection
    ? `Сохранённое подключение «${connection.Name}»`
    : "Сначала сохраните HTTP-подключение в разделе «Подключение к 1С».";
  profileBase.textContent = connection?.Base || "";
  profileBase.hidden = !connection;
}

function showOptions(data) {
  if (options && options.DumpPath !== data.DumpPath) fields["use-dump"].checked = false;
  const resetProject = !data.ProjectRoot || (options && options.ProjectRoot !== data.ProjectRoot);
  if (options && options.ProjectRevision !== data.ProjectRevision) fields.native.checked = false;
  options = data;
  showHTTPConnection(data.HTTP);
  fields["dump-revision"].value = data.DumpRevision;
  fields["project-revision"].value = data.ProjectRevision;
  fields["use-dump"].disabled = !data.DumpPath || data.DumpUnavailable;
  if (fields["use-dump"].disabled) fields["use-dump"].checked = false;
  for (const option of fields.project.options) option.disabled = option.value !== "none" && !data.ProjectRoot;
  if (resetProject) setSelectValue(fields.project, "none");
  showPath("stdio-dump-path", data.DumpPath, "Выгрузка не выбрана");
  document.querySelector("#stdio-dump-unavailable").hidden = !data.DumpUnavailable;
  showPath("stdio-project-path", data.ProjectRoot, "Рабочий проект не задан");
  document.querySelector("#stdio-native-platform").textContent = data.ProjectPlatform;
  document.querySelector("#stdio-native-file-db").textContent = data.ProjectFileDB;
  document.querySelector("#stdio-native-output").textContent = data.ProjectOutput;
  showPath("stdio-cache-path", data.CacheRoot, "системная папка по умолчанию");
  updateFields();
  formFields.disabled = false;
}

async function loadOptions() {
  if (editorStopped) return;
  const started = ++revision;
  formFields.disabled = true;
  cancelFolderChoice("stdio-epf-file");
  clearResult();
  try {
    const reply = await fetchEditor("stdio-export");
    if (!reply.ok) throw new Error("saved choices unavailable");
    const data = (await reply.json()).StdioOptions;
    if (started !== revision) return;
    showOptions(data);
  } catch {
    if (started === revision) showError("Не удалось прочитать сохранённые параметры. Откройте блок снова.");
  }
}

// A panel move can deliver start-panel-change inside settings-section-change.
let visibleSection;
function syncVisibility() {
  const section = settingsContentVisible(disclosure) ? disclosure.closest("main > section") : null;
  if (editorStopped || visibleSection === section) return;
  visibleSection = section;
  if (!section) {
    revision++;
    copyStatus.hidden = true;
    return;
  }
  showError("");
  loadOptions();
}

// The browser may coalesce toggle events when the user closes and reopens quickly.
new MutationObserver(syncVisibility).observe(disclosure, {attributeFilter: ["open"]});
addEventListener("settings-section-change", syncVisibility);
addEventListener("start-panel-change", syncVisibility);

function savedOptionsChanged() {
  if (editorStopped) return;
  revision++;
  clearResult();
  if (settingsContentVisible(form)) loadOptions();
}

addEventListener("stdio-options-changed", savedOptionsChanged);
addEventListener("connection-overview", ({detail}) => {
  const current = detail?.Saved?.Revision ?? 0;
  if (savedHTTPRevision !== undefined && savedHTTPRevision !== current && fields.source.value === "http") savedOptionsChanged();
  savedHTTPRevision = current;
});

form.addEventListener("input", event => {
  revision++;
  clearResult();
  showError("");
  showFieldError(event.target, "");
  updateFields();
});

notifyInvalidForm(form, "Проверьте поля записи stdio.");
const nativeFeedback = {
  "stdio-name": "Укажите имя из строчных латинских букв, цифр, дефиса или подчёркивания",
  "stdio-epf-port": "Укажите порт EPF от 1 до 65535",
  "stdio-epf-file": "Укажите полный путь к выделенному файлу кода",
  "stdio-epf-name": "Имя до 64 знаков начинается со строчной латинской буквы и содержит только буквы, цифры, дефис или подчёркивание",
  "stdio-epf-timeout": "Укажите положительное целое число секунд",
  "stdio-epf-response": "Укажите положительный целый размер ответа",
};
form.addEventListener("invalid", event => {
  if (nativeFeedback[event.target.id]) showFieldError(event.target, nativeFeedback[event.target.id]);
  for (let details = event.target.closest("details"); details; details = details.parentElement.closest("details")) openDisclosure(details);
}, true);
form.addEventListener("submit", async event => {
  event.preventDefault();
  if (editorStopped) return;
  const origin = document.activeElement;
  const started = ++revision;
  submit.disabled = true;
  showError("");
  for (const input of form.querySelectorAll("input, select")) showFieldError(input, "");
  clearResult();
  let invalidField;
  try {
    const {StdioExport} = await post("stdio-export", new FormData(form));
    if (started !== revision) return;
    if (StdioExport.HTTP) showHTTPConnection(StdioExport.HTTP);
    notifyAction("success", "Запись stdio подготовлена.");
    document.querySelector("#stdio-instructions").textContent = StdioExport.Instructions;
    output.value = StdioExport.Config;
    setActionBlock(result, true);
  } catch (failure) {
    if (started !== revision) return;
    if (failure.response?.StdioOptions) showOptions(failure.response.StdioOptions);
    const errors = failure.response?.FieldErrors || {};
    for (const [name, message] of Object.entries(errors)) {
      const input = fields[name];
      if (input) {
        showFieldError(input, message);
        invalidField ??= input;
      }
    }
    if (!Object.keys(errors).length) showError(failure instanceof TypeError ? "Связь прервалась. Снова откройте настройки и подготовьте запись." : failure.message);
    notifyFailure(failure, "Не удалось подготовить запись stdio.", {announced: !invalidField && settingsContentVisible(form)});
  } finally {
    submit.disabled = editorStopped;
    if (invalidField) focusFieldError(invalidField, origin);
  }
});

addEventListener("editor-stopped", () => {
  revision++;
  formFields.disabled = true;
  submit.disabled = true;
});

copy.addEventListener("click", () => {
  const started = revision;
  const text = output.value;
  copyDisplayed({text, target: output, trigger: copy, status: copyStatus,
    isCurrent: () => started === revision && output.value === text && settingsContentVisible(output),
    success: "Запись stdio скопирована.", failure: "Скопируйте запись stdio с клавиатуры."});
});
