import {notifyAction, editorStopped} from "./ui.js";
import {showFieldError} from "./inputs.js";

const controls = new Map();
let pending;

function available(input, button) {
  return !editorStopped && !input.matches(":disabled") && !button.matches(":disabled") && !button.closest("[hidden], details:not([open])");
}

export function cancelFolderChoice(purpose) {
  if (!pending || (purpose && pending.input.id !== purpose)) return;
  pending.request.abort();
  pending.button.removeAttribute("aria-busy");
  pending = undefined;
}

export function setFolderBusy(purpose, busy) {
  const button = controls.get(purpose);
  if (!button) return;
  button.disabled = editorStopped || busy;
  if (busy) cancelFolderChoice(purpose);
}

const manual = "Не удалось выбрать путь. Укажите его вручную.";
const busy = "Окно выбора пути уже открыто.";
const pathErrors = {
  "not-executable": "Выберите исполняемый файл Конфигуратора.",
  "outside-project": "Выберите XML-файл внутри сохранённой папки проекта.",
  "stale-project": "Папка проекта изменилась. Уточните сохранённый путь и выберите XML-файл заново.",
};
export function installFolderPicker(choose, signal) {
  cancelFolderChoice();
  controls.clear();
  for (const button of document.querySelectorAll("[data-choose-folder]")) controls.set(button.dataset.chooseFolder, button);
  signal?.addEventListener("abort", () => cancelFolderChoice());
  for (const [id, button] of controls) {
    const input = document.getElementById(id);
    const purpose = button.dataset.pickerPurpose || id;
    button.addEventListener("click", async () => {
      if (!available(input, button)) return;
      if (pending) {
        notifyAction("warning", busy);
        return;
      }
      const request = new AbortController();
      const initial = input.value;
      const picked = {input, button, request};
      pending = picked;
      button.setAttribute("aria-busy", "true");
      let result;
      try {
        result = await choose(purpose, request.signal);
      } catch (failure) {
        if (request.signal.aborted) return;
      } finally {
        if (pending === picked) {
          pending = undefined;
          button.removeAttribute("aria-busy");
        }
      }
      if (request.signal.aborted || input.value !== initial || !available(input, button)) return;
      if (result?.Outcome === "selected") {
        if (input.value !== result.Path) {
          input.value = result.Path;
          input.dispatchEvent(new Event("input", {bubbles: true}));
        }
      } else if (pathErrors[result?.Outcome]) {
        showFieldError(input, pathErrors[result.Outcome]);
        if (document.activeElement === button) input.focus({preventScroll: true});
        return;
      } else if (result?.Outcome !== "cancelled") {
        notifyAction("warning", result?.Outcome === "busy" ? busy
          : result?.Outcome === "expired" ? "Время выбора пути истекло. Укажите его вручную." : manual);
      }
      if (document.activeElement === input || document.activeElement === button) button.focus({preventScroll: true});
    });
  }

  document.addEventListener("input", event => {
    if (!pending) return;
    const {input} = pending;
    const sameTarget = input.form ? event.target.form === input.form : input.closest("#extension-install")?.contains(event.target);
    if (sameTarget) cancelFolderChoice();
  }, true);
  document.addEventListener("submit", event => {
    if (event.target === pending?.input.form) cancelFolderChoice();
  }, true);
  document.addEventListener("toggle", () => {
    if (pending && !available(pending.input, pending.button)) cancelFolderChoice();
  }, true);
  addEventListener("editor-stopped", () => {
    cancelFolderChoice();
    for (const button of controls.values()) button.disabled = true;
  });
  addEventListener("settings-section-change", () => cancelFolderChoice());
  addEventListener("pagehide", () => cancelFolderChoice());
}
