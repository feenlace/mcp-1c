import {setActionBlock, post, notifyAction, notifyFailure, clearActionNotice, copyDisplayed, editorStopped, lockEditorControls, fetchEditor} from "./ui.js";
import {cancelFolderChoice, setFolderBusy} from "./folder_picker.js";
import {showFieldError, focusFieldError, settingsContentVisible} from "./inputs.js";

const form = document.querySelector("#project-settings");
const inspect = document.querySelector("#project-inspection");
const saveButton = form.querySelector("button[type=submit]");
const pendingHint = document.querySelector("#project-pending");
const inspectButton = inspect.querySelector("button[type=submit]");
const inspection = document.querySelector("#project-inspection-result");
const digest = document.querySelector("#project-source-digest");
const copyDigest = document.querySelector("#project-copy-digest");
const pathInputs = ["project-root", "project-platform", "project-file-db", "project-output"];
const saveStatusVisible = () => settingsContentVisible(form);
let savedRoot = form.elements.root.value;
let inspecting = false;
let saving = false;
let confirmWrite = false;
let confirmBuild = false;
let editVersion = 0;
let copyRevision = 0;

function show(selector, text) {
  const element = document.querySelector(selector);
  if (element.parentElement.classList.contains("action-panel")) return setActionBlock(element, text, text);
  element.textContent = text;
  element.hidden = !text;
}

function clearInspection() {
  copyRevision++;
  clearActionNotice(copyDigest);
  setActionBlock(inspection, false);
  digest.textContent = "";
  document.querySelector("#project-source-files").replaceChildren();
  show("#project-copy-status", "");
}

function updateControls() {
  const sharedWrite = form.elements["shared-write"].checked;
  form.elements["shared-build"].disabled = editorStopped || !sharedWrite;
  if (!sharedWrite) form.elements["shared-build"].checked = false;
  const inspectionUnavailable = editorStopped || inspecting || saving || !savedRoot || form.elements.root.value !== savedRoot;
  inspectButton.disabled = inspectionUnavailable;
  setFolderBusy("project-manifest", inspectionUnavailable);
}

function showPendingRestart(pending) {
  setActionBlock(pendingHint, pending);
  if (pending && editorStopped) pendingHint.textContent = "Сохранённые разрешения вступят в силу при следующем запуске службы.";
}

function showProject(view, keepDraft = false) {
  const revised = form.elements.revision.value !== String(view.Saved.Revision);
  if (revised) {
    cancelFolderChoice("project-manifest");
    clearInspection();
  }
  const fields = form.elements;
  fields.revision.value = inspect.elements.revision.value = view.Saved.Revision;
  savedRoot = view.Saved.Root;
  if (!keepDraft) {
    fields.root.value = savedRoot;
    fields.platform.value = view.Saved.Platform;
    fields["file-db"].value = view.Saved.FileDB;
    fields.output.value = view.Saved.OutputRoot;
    fields["shared-write"].checked = view.Saved.SharedWrite;
    fields["shared-build"].checked = view.Saved.SharedBuild;
    confirmWrite = confirmBuild = false;
  }
  show("#project-active-root", view.Active.Root || "Запись выключена");
  show("#project-active-build", view.Active.Platform || "Сборка выключена");
  show("#project-active-file-db", view.Active.FileDB);
  show("#project-active-output", view.Active.OutputRoot);
  for (const field of document.querySelectorAll("[data-project-build]")) field.hidden = !view.Active.SharedBuild;
  show("#project-issue", view.Issue);
  showPendingRestart(view.Pending);
  updateControls();
  if (revised) dispatchEvent(new Event("stdio-options-changed"));
}

form.addEventListener("input", event => {
  editVersion++;
  show("#project-error", "");
  show("#project-status", "");
  showFieldError(event.target, "");
  if (["root", "platform", "file-db", "output"].includes(event.target.name)) show("#project-native-error", "");
  switch (event.target.name) {
    case "root":
      clearInspection();
      form.elements["shared-write"].checked = confirmWrite = false;
      form.elements["shared-build"].checked = confirmBuild = false;
      break;
    case "platform":
    case "file-db":
    case "output":
      form.elements["shared-build"].checked = confirmBuild = false;
      break;
    case "shared-write":
      confirmWrite = event.target.checked;
      if (!confirmWrite) confirmBuild = false;
      break;
    case "shared-build":
      confirmBuild = event.target.checked;
      break;
  }
  updateControls();
});

form.addEventListener("submit", async event => {
  event.preventDefault();
  const origin = document.activeElement;
  const submittedVersion = editVersion;
  let invalidField;
  if (editorStopped || saving) return;
  saving = saveButton.disabled = true;
  updateControls();
  for (const purpose of pathInputs) setFolderBusy(purpose, true);
  show("#project-status", "");
  show("#project-error", "");
  show("#project-native-error", "");
  showFieldError(form.elements.root, "");
  const fields = new FormData(form);
  try {
    if (confirmWrite && fields.has("shared-write")) fields.set("shared-write", "enable");
    if (confirmBuild && fields.has("shared-build")) fields.set("shared-build", "enable");
    const data = await post("project-options", fields);
    const confirmed = data.Project.Saved.Revision > Number(fields.get("revision"));
    const message = !confirmed ? "Сохранение параметров проекта не подтверждено."
      : data.Project.Pending ? "Параметры сохранены. Для применения перезапустите службу." : "Параметры проекта сохранены.";
    const attention = !confirmed || data.Project.Pending;
    notifyAction(attention ? "warning" : "success", message, {announced: attention && saveStatusVisible()});
    showProject(data.Project, submittedVersion !== editVersion);
    show("#project-status", attention ? message : "");
  } catch (failure) {
    if (editorStopped) return;
    if (failure.response?.Project) showProject(failure.response.Project, submittedVersion !== editVersion);
    if (!failure.response && !editorStopped) {
      try {
        const answer = await fetchEditor("project");
        if (answer.ok) {
          const {Project} = await answer.json();
          showProject(Project, submittedVersion !== editVersion);
        }
      } catch {
        // The operator can reopen the editor to see the last committed settings.
      }
    }
    const errors = failure.response?.FieldErrors || {};
    if (submittedVersion === editVersion && errors.root) {
      showFieldError(form.elements.root, errors.root);
      invalidField = form.elements.root;
    } else if (submittedVersion === editVersion && errors.native) {
      show("#project-native-error", errors.native);
      invalidField = document.querySelector("#project-native-error");
    } else if (!Object.keys(errors).length) {
      show("#project-error", failure instanceof TypeError ? "Связь прервалась. Проверьте сохранённые значения перед повтором." : failure.message);
    }
    notifyFailure(failure, "Не удалось сохранить параметры проекта.", {announced: !Object.keys(errors).length && saveStatusVisible()});
  } finally {
    saving = false;
    saveButton.disabled = editorStopped;
    updateControls();
    for (const purpose of pathInputs) setFolderBusy(purpose, false);
    if (invalidField) focusFieldError(invalidField, origin);
  }
});

inspect.addEventListener("input", event => {
  showFieldError(event.target, "");
  show("#project-inspection-error", "");
  clearInspection();
});

inspect.addEventListener("submit", async event => {
  event.preventDefault();
  if (inspectButton.disabled) return;
  const fields = new FormData(inspect);
  const root = savedRoot;
  const submittedVersion = editVersion;
  inspecting = true;
  updateControls();
  clearInspection();
  show("#project-inspection-error", "");
  showFieldError(inspect.elements.manifest, "");
  try {
    const {ProjectSource} = await post("project-inspect", fields);
    if (editorStopped || root !== form.elements.root.value || fields.get("revision") !== inspect.elements.revision.value ||
        fields.get("manifest") !== inspect.elements.manifest.value) return;
    notifyAction("success", "Исходники проверены.", {key: inspectButton});
    digest.textContent = ProjectSource.source_tree_sha256;
    const files = document.querySelector("#project-source-files");
    for (const file of ProjectSource.files) {
      const row = files.insertRow();
      for (const value of [file.path, file.size, file.sha256]) row.insertCell().textContent = value;
    }
    setActionBlock(inspection, true);
  } catch (failure) {
    if (failure.response?.Project) showProject(failure.response.Project, submittedVersion !== editVersion);
    const fieldError = failure.response?.FieldErrors?.manifest;
    if (fields.get("manifest") !== inspect.elements.manifest.value ||
        (!failure.response?.Project && fields.get("revision") !== inspect.elements.revision.value)) return;
    if (fieldError) showFieldError(inspect.elements.manifest, fieldError);
    else show("#project-inspection-error", failure instanceof TypeError ? "Связь прервалась. Повторите проверку в открытых настройках." : failure.message);
    notifyFailure(failure, "Не удалось проверить исходники.", {key: inspectButton, announced: !fieldError && settingsContentVisible(inspect)});
  } finally {
    inspecting = false;
    updateControls();
  }
});

copyDigest.addEventListener("click", () => {
  const text = digest.textContent;
  const revision = ++copyRevision;
  copyDisplayed({text, target: digest, trigger: copyDigest, status: document.querySelector("#project-copy-status"),
    isCurrent: () => revision === copyRevision && text === digest.textContent && settingsContentVisible(digest),
    success: "SHA-256 скопирован.", failure: "Скопируйте SHA-256 с клавиатуры."});
});
addEventListener("settings-section-change", () => { copyRevision++; });

addEventListener("editor-stopped", () => {
  lockEditorControls(form);
  showPendingRestart(!pendingHint.hidden);
  for (const control of [inspect.elements.manifest, inspectButton]) control.disabled = true;
});

updateControls();
