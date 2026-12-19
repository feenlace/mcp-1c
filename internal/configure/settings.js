import {post, notifyAction, notifyFailure, clearActionNotice, copyDisplayed, installServiceAddress, refreshToastLayout, installFieldHelp, installDisclosureMotion, updateFeedback, stopFeedbackMotion, setActionBlock,
  editorStopped, confirmEditorStop, lockEditorControls, fetchEditor, settingsHref, navigateSettings, plainSettingsClick, fragmentID} from "./ui.js";
import {cancelFolderChoice, setFolderBusy} from "./folder_picker.js";
import {firstChat} from "./first_chat.js";
import {dumpAccessReady, waitForDumpAfterEPF} from "./dump.js";
import {installInputNormalization, normalizeFields, showFieldError, focusFieldError, revealField, followAction,
  confirmSource, settingsContentVisible, openDisclosure, installSelectChoices, setSelectValue,
  updateWorkspaceLayout, selectControl} from "./inputs.js";

installInputNormalization(document);
installFieldHelp(document, selectControl);
installDisclosureMotion(document);
installSelectChoices(document);

new ResizeObserver(([{target}]) => {
  document.documentElement.style.setProperty("--topbar-height", `${target.offsetHeight}px`);
  refreshToastLayout();
}).observe(document.querySelector(".topbar"));

const disconnectedMessage = "Окно потеряло связь со службой. Откройте настройки заново.";
const form = document.querySelector("#settings");
const fields = document.querySelector("#fields");
const password = document.querySelector("#password");
const passwordEye = document.querySelector("#password-visibility");
const noPassword = document.querySelector("#no-password");
password.disabled = noPassword.checked;
const useInMarketplace = document.querySelector("#use-in-marketplace");
let savedMarketplaceChoice = useInMarketplace.checked;
const error = document.querySelector("#error");
const status = document.querySelector("#status");
const connectionFeedback = document.querySelector("#connection-feedback");
const response = document.querySelector("#connection-response");
const connectionActions = connectionFeedback.querySelector(".actions");
const connectionButtons = [...connectionActions.querySelectorAll("button")];
const saveOnly = connectionButtons.find(button => button.value === "save");
const probeOnly = connectionButtons.find(button => button.value === "probe");
const saveAndProbe = connectionButtons.find(button => button.value === "save-probe");
const savedPasswordHint = document.querySelector("#password-hint");
const method = document.querySelector("#connection-method");
const modeNote = document.querySelector("#connection-mode-note");
const sourceLink = document.querySelector("#connection-source-link");
let connectionWorking = false;
let reconcilingStop = false;
let repeatCheck = false;
let blockedRevision;
let shownProbe;
const inputs = [...fields.querySelectorAll("input:not([type=checkbox])")];
const formVisible = () => !form.closest("[hidden]");
const nonSecretInputs = inputs.filter(input => input !== password);
let savedValues = nonSecretInputs.map(input => input.value);
const fieldHints = {
  name: "Введите название подключения",
  base: "Укажите полный адрес сервиса 1С, включая http:// или https://",
  timeout: "Укажите целое число секунд, минимум 1",
  "max-response": "Укажите целое число мегабайт, минимум 1",
};

function hasDraft() {
  return Boolean(password.value || noPassword.checked || useInMarketplace.checked !== savedMarketplaceChoice ||
    nonSecretInputs.some((input, index) => input.value !== savedValues[index]));
}
function showDraft() {
  document.querySelector("#draft-state").hidden = !hasDraft();
  const passwordError = password.hasAttribute("aria-invalid");
  savedPasswordHint.hidden = passwordError || form.dataset.savedPassword !== "true" || noPassword.checked ||
    [form.elements.base, form.elements.user].some(input => input.value !== savedValues[nonSecretInputs.indexOf(input)]);
  if (passwordError) password.setAttribute("aria-describedby", "password-error");
  else if (!savedPasswordHint.hidden) password.setAttribute("aria-describedby", savedPasswordHint.id);
  else password.removeAttribute("aria-describedby");
  renderConnectionButtons();
  renderFirstChat();
  renderAfterCheck();
  renderGlobalSourceStatus(latestOverview);
}
function setPasswordVisible(visible) {
  const type = visible ? "text" : "password";
  if (password.type === type) return;
  const {selectionStart, selectionEnd, selectionDirection} = password;
  password.type = type;
  password.setSelectionRange(selectionStart, selectionEnd, selectionDirection);
  passwordEye.setAttribute("aria-label", visible ? "Скрыть пароль" : "Показать пароль");
}

passwordEye.addEventListener("pointerdown", event => {
  if (document.activeElement === password) event.preventDefault();
});
passwordEye.addEventListener("click", () => setPasswordVisible(password.type === "password"));
for (const control of [password, passwordEye]) control.addEventListener("focusout", event => {
  if (event.relatedTarget !== password && event.relatedTarget !== passwordEye) setPasswordVisible(false);
});
addEventListener("settings-section-change", () => setPasswordVisible(false));
addEventListener("pagehide", () => setPasswordVisible(false));
document.addEventListener("visibilitychange", () => {
  if (document.hidden) setPasswordVisible(false);
});

function canKeepRejectedAddress(value) {
  // Keep only an editable address with no ambiguous authority, credentials, query, or fragment.
  if (!/^https?:\/\/[^\s/@?#\\]+(?:\/|$)/i.test(value) || /[?#\\]/.test(value)) return false;
  try {
    const url = new URL(value);
    return Boolean(url.hostname && !url.username && !url.password);
  } catch {
    return false;
  }
}

const reduceMotion = matchMedia("(prefers-reduced-motion: reduce)");
const resultMotion = new Map();
reduceMotion.addEventListener("change", () => {
  for (const effect of resultMotion.values()) effect.cancel();
});

function accentResult(element, duration) {
  if (reduceMotion.matches || !formVisible() || document.visibilityState !== "visible") return;
  resultMotion.get(element)?.cancel();
  resultMotion.set(element, element.animate([
    {boxShadow: "0 0 0 2px var(--focus)"},
    {boxShadow: "0 0 0 2px transparent"},
  ], {duration, easing: "ease-out"}));
}

function showStatus({Summary = "", Version = "", Timing = "", Tone = "", Error: problem}) {
  const summary = document.querySelector("#summary");
  const fresh = Summary && summary.textContent !== Summary || problem && error.textContent !== problem;
  updateFeedback(response, () => {
    if (problem !== undefined) {
      error.textContent = problem;
      error.hidden = !problem;
    }
    summary.textContent = Summary;
    summary.hidden = !Summary;
    document.querySelector("#version").textContent = Version;
    document.querySelector("#timing").textContent = Timing;
    status.dataset.tone = Tone;
  }, fresh);
  updateHistoryVisibility(latestOverview);
}

function renderConnectionButtons() {
  const offline = form.dataset.source === "offline";
  saveAndProbe.hidden = offline || repeatCheck;
  probeOnly.hidden = offline;
  saveOnly.classList.toggle("button-primary", offline);
  saveOnly.classList.toggle("button-text", !offline);
  const next = document.querySelector("#clients-after-check:not([hidden])");
  saveAndProbe.classList.toggle("button-primary", !repeatCheck && !next);
  saveAndProbe.classList.toggle("button-secondary", repeatCheck || Boolean(next));
  probeOnly.classList.toggle("button-primary", repeatCheck);
  probeOnly.classList.toggle("button-secondary", !repeatCheck);
  probeOnly.textContent = repeatCheck ? "Повторить проверку" : "Проверить без сохранения";
  fields.disabled = editorStopped || connectionWorking;
  passwordEye.hidden = noPassword.checked;
  passwordEye.disabled = fields.disabled || !password.value;
  if (passwordEye.disabled) setPasswordVisible(false);
  for (const button of connectionButtons) {
    button.disabled = editorStopped || connectionWorking || (offline && button !== saveOnly);
  }
}

fields.addEventListener("input", (event) => {
  if (event.target === noPassword) {
    setPasswordVisible(false);
    password.disabled = noPassword.checked;
    if (noPassword.checked) password.value = "";
  }
  const fixedError = event.target.hasAttribute("aria-invalid");
  showFieldError(event.target, "");
  if (fixedError && !fields.querySelector('[aria-invalid="true"]')) clearActionNotice("connection-fields");
  if ([form.elements.base, form.elements.user, password, noPassword].includes(event.target)) {
    showFieldError(form.elements.user, "");
    showFieldError(password, "");
  }
  repeatCheck = false;
  shownProbe = undefined;
  showDraft();
  const saveBeforeClients = document.querySelector("#save-before-clients");
  if (saveBeforeClients) setActionBlock(saveBeforeClients, false);
  showStatus({Error: ""});
});
let invalidAttempt = false;
form.addEventListener("invalid", event => {
  const message = fieldHints[event.target.id];
  if (!message) return;
  event.preventDefault();
  showFieldError(event.target, message);
  if (!invalidAttempt) {
    invalidAttempt = true;
    const origin = document.activeElement;
    setTimeout(() => {
      invalidAttempt = false;
      const invalid = fields.querySelector('[aria-invalid="true"]');
      if (formVisible()) focusFieldError(invalid, origin);
      else notifyAction("error", "Проверьте поля подключения.", {key: "connection-fields"});
    }, 0);
  }
}, true);

// The visible order keeps the combined action first while native Enter still submits a probe.
let explicitConnectionAction;
for (const button of [saveAndProbe, saveOnly]) button.addEventListener("click", () => {
  explicitConnectionAction = button.value;
  form.requestSubmit();
  explicitConnectionAction = undefined;
});

function acceptConnectionOverview(view) {
  if (!view || editorStopped || reconcilingStop || (latestOverview && (view.SourceRevision < latestOverview.SourceRevision ||
      (view.Saved?.Revision ?? 0) < (latestOverview.Saved?.Revision ?? 0)))) return false;
  overviewEpoch++;
  showOverview(view);
  return true;
}

function applySavedConnection(saved) {
  form.elements.revision.value = saved.Revision;
  form.elements.base.value = saved.Base;
  form.elements.name.value = saved.Name;
  form.dataset.savedPassword = String(saved.HasPassword === true);
  password.value = "";
  noPassword.checked = false;
  password.disabled = false;
  savedValues = nonSecretInputs.map(input => input.value);
  savedMarketplaceChoice = useInMarketplace.checked;
  if (method) {
    document.querySelector("#settings-title").textContent = "Подключение к 1С";
  }
  document.querySelector("#connection-help-start").hidden = true;
  if (document.querySelector("#chat-saved")) setText("#chat-saved", `Сохранено подключение «${saved.Name}».`);
}

function connectionNotice(tone, message) {
  if (!formVisible()) notifyAction(tone, message, {key: `connection:${message}`});
}

form.addEventListener("submit", async event => {
  event.preventDefault();
  const action = explicitConnectionAction ?? "probe";
  if (connectionWorking || editorStopped || (action !== "save" && form.dataset.source === "offline")) return;
  const origin = document.activeElement;
  const values = new FormData(form);
  const submittedPassword = values.get("password");
  const revision = Number(values.get("revision"));
  const sourceRevision = form.dataset.sourceRevision;
  const activeSource = form.dataset.source;
  const checkingSaved = revision > 0 && !hasDraft() &&
    (!latestOverview || latestOverview.Saved?.Revision === revision);
  const saveBeforeClients = document.querySelector("#save-before-clients");
  if (saveBeforeClients) setActionBlock(saveBeforeClients, false);
  if (action !== "save") blockedRevision = revision;
  if (action !== "probe") repeatCheck = false;
  connectionWorking = true;
  shownProbe = undefined;
  renderConnectionButtons();
  renderAfterCheck();
  renderFirstChat();
  for (const input of inputs) showFieldError(input, "");
  showStatus({Error: "", Summary: action === "probe" ? "Проверяем подключение…" : "Сохраняем настройки…"});
  const finishFeedback = followAction(origin, response, connectionFeedback);
  let rejectedField;
  let confirmedSave = false;
  let accent = false;
  try {
    if (action !== "probe") {
      const saved = await post("save", values);
      if (!Number.isInteger(saved.Connection?.Revision) || saved.Connection.Revision <= revision) {
        showStatus({Summary: "Сохранение подключения не подтверждено. Сверьте сохранённое подключение.", Tone: "warning"});
        connectionNotice("warning", "Сохранение подключения не подтверждено.");
        return;
      }
      confirmedSave = true;
      if (action === "save-probe") blockedRevision = saved.Connection.Revision;
      applySavedConnection(saved.Connection);
      const accepted = acceptConnectionOverview(saved.Overview);
      const canProbe = accepted && saved.Overview.Ready && saved.Overview.Source === activeSource &&
        String(saved.Overview.SourceRevision) === sourceRevision && saved.Overview.Source !== "offline" &&
        saved.Overview.Saved?.Revision === saved.Connection.Revision;
      if (action === "save" || !canProbe) {
        const detail = action === "save" ? "Связь с 1С не проверена."
          : "Связь с 1С не проверена. Источник изменился или служба недоступна.";
        showStatus({Summary: `Настройки подключения сохранены. ${detail}`});
        connectionNotice(action === "save" ? "success" : "warning", `Настройки подключения сохранены. ${detail}`);
        return;
      }
      values.set("source-revision", sourceRevision);
      values.set("revision", saved.Connection.Revision);
      values.set("name", saved.Connection.Name);
      values.set("base", saved.Connection.Base);
      values.delete("password");
      values.delete("no-password");
      showStatus({Summary: "Настройки подключения сохранены. Проверяем подключение…"});
    }

    const data = await post("probe", values);
    if (editorStopped || form.dataset.sourceRevision !== sourceRevision || form.dataset.source !== activeSource ||
        (data.Overview && String(data.Overview.SourceRevision) !== sourceRevision)) {
      acceptConnectionOverview(data.Overview);
      const message = "Источник изменился. Для текущего подключения проверка не подтверждена.";
      showStatus({Summary: confirmedSave ? `Настройки подключения сохранены. ${message}` : message, Tone: "warning"});
      connectionNotice("warning", message);
      return;
    }
    const applied = acceptConnectionOverview(data.Overview);
    if (data.Overview && !applied) {
      showStatus({});
      return;
    }
    const {Status: result} = data;
    if (result.Tone === "error" && password.value === submittedPassword) password.value = "";
    const savedProbe = checkingSaved || confirmedSave;
    const scope = confirmedSave ? "Настройки подключения сохранены."
      : savedProbe ? "Проверка сохранённого подключения." : "Проверка введённых настроек.";
    const inactive = activeSource === "epf" ? " Проверяется отдельный профиль HTTP." : "";
    shownProbe = {
      sourceRevision, savedRevision: latestOverview?.Saved?.Revision ?? 0,
      check: applied ? data.Overview.Check : undefined,
    };
    repeatCheck = (confirmedSave || repeatCheck) && result.Tone !== "success";
    showStatus({...result, Summary: `${scope}${inactive} ${result.Summary}`});
    connectionNotice(result.Tone || "warning", `${scope}${inactive} ${result.Summary}`);
    if (data.SavedCheck && applied && result.Tone === "success") {
      blockedRevision = undefined;
      accent = true;
    } else if (result.Tone === "success" && !savedProbe && hasDraft() && saveBeforeClients) {
      setActionBlock(saveBeforeClients, true);
    }
  } catch (failure) {
    if (password.value === submittedPassword) password.value = "";
    if (failure.response?.InvalidBase && !canKeepRejectedAddress(form.elements.base.value)) form.elements.base.value = "";
    for (const input of inputs) {
      const message = failure.response?.FieldErrors?.[input.name];
      if (message) {
        showFieldError(input, message);
        rejectedField ??= input;
      }
    }
    const unknown = action !== "probe" && !confirmedSave ? "Сохранение не подтверждено. Сверьте сохранённое подключение перед повтором."
      : "Проверка 1С не завершилась. Запустите её после восстановления связи.";
    const message = failure.response ? failure.message : unknown;
    showStatus({Error: rejectedField ? "" : confirmedSave ? `Настройки подключения сохранены. ${message}` : message});
    if (confirmedSave) repeatCheck = true;
    if (!formVisible()) {
      const details = rejectedField ? Object.values(failure.response.FieldErrors).join(". ") : error.textContent;
      notifyAction(failure.response ? "error" : "warning", details,
        {key: rejectedField ? "connection-fields" : `connection:${details}`});
    }
  } finally {
    connectionWorking = false;
    setPasswordVisible(false);
    showDraft();
    if (accent) renderAfterCheck(true);
    const fallback = probeOnly.hidden ? saveOnly : probeOnly;
    finishFeedback(rejectedField, fallback);
  }
});

const retry = document.querySelector("#retry");
const stop = document.querySelector("#stop");
const stopResult = document.querySelector("#stop-result");
const serviceIssue = document.querySelector("#mcp-issue");
const retryError = document.querySelector("#retry-error");
const clients = document.querySelector("#client-list");
const showServiceAddress = installServiceAddress();
const showManualClients = installManualClients();
const initialAddress = clients.dataset.ready === "true" ? clients.dataset.endpoint : "";
showServiceAddress(initialAddress);
showManualClients(initialAddress, serviceIssue.textContent);
const clientRows = clients.querySelectorAll(".client");
const clientForms = clients.querySelectorAll(".registration");
const clientGuides = new Map([...clientForms].map(form => [form, form.querySelector("[data-first-guide]")]));
const clientByKey = new Map([...clientRows].filter(row => row.dataset.client).map(row => [row.dataset.client, row]));
const afterCheck = document.querySelector("#clients-after-check");
let latestOverview;
let promptedRevision = Number(afterCheck?.dataset.checkedRevision ?? 0);
const quickStart = document.querySelector("#start");
const startSheet = quickStart?.querySelector(".b-sheet");
const startTask = quickStart?.querySelector(".b-task");
const startProgress = quickStart?.querySelector(".b-progress");
const startTitle = quickStart?.querySelector("#start-title");
const startLead = quickStart?.querySelector("#start-lead");
const startSource = quickStart?.querySelector("#start-source");
const startChoices = quickStart?.querySelector("#start-choices");
const startWork = quickStart?.querySelector("#start-work");
const startPassport = quickStart?.querySelector("#start-passport");
const startReturn = quickStart?.querySelector("#start-return");
const startStepButtons = quickStart ? [...quickStart.querySelectorAll(".visit-step")] : [];
const startInstall = quickStart?.querySelector("#start-install");
const startInstallWork = quickStart?.querySelector("#start-install-work");
const connectionCard = document.querySelector("#connection-main");
const draftState = document.querySelector("#draft-state");
const draftHome = draftState.parentElement;
const sourceConfirmation = document.querySelector("#source-confirmation");
const startTitles = {http: "Подключение по адресу", epf: "Подключение через обработку", dump: "Выгрузка конфигурации"};
const clientPanels = [...clientByKey].map(([name, row]) => [`ask-${name}`, clientGuides.get(row.querySelector("form"))]);
const startPanels = new Map([["http", connectionCard], ["epf", document.querySelector(".epf-card")],
  ["dump", document.querySelector("#dump-content")], ["clients", clients.parentElement], ...clientPanels].filter(([, element]) => element)
  .map(([name, element]) => [name, {element, home: element.parentElement, following: element.nextSibling}]));
let startPanel;
let stepAnimation, hintAnimation;
let editorContext = 0;
const marketplace = document.querySelector("#connection-marketplace");
const connectionAdvanced = document.querySelector("#connection-advanced");
const workspace = document.querySelector(".workspace");
const mobileNotices = matchMedia("(max-width: 760px)");
const desktopNoticeBand = matchMedia("(760px < width < 1920px)");
const noticesInFlow = () => mobileNotices.matches || (quickStart && desktopNoticeBand.matches);
let workspaceBounds = workspace.getBoundingClientRect();
let lastScroll = workspace.scrollTop;
let contentTop = workspaceBounds.top - lastScroll;
workspace.addEventListener("scroll", () => {
  // Only a new scroll changes the anchor. Keep fractional pixels across animation frames.
  if (!noticesInFlow() || workspace.scrollTop === lastScroll ||
      workspace.getBoundingClientRect().top !== workspaceBounds.top) return;
  lastScroll = workspace.scrollTop;
  contentTop = workspaceBounds.top - lastScroll;
}, {passive: true});
new ResizeObserver(() => {
  const previous = workspaceBounds;
  workspaceBounds = workspace.getBoundingClientRect();
  const inFlow = noticesInFlow();
  const desktop = inFlow && desktopNoticeBand.matches;
  if (inFlow && workspaceBounds.top > previous.top && workspace.scrollTop !== lastScroll) {
    // A new scroll position can precede its scroll event.
    contentTop = previous.top - workspace.scrollTop;
  }
  if (inFlow && !workspace.scrollTop && document.activeElement.closest(".b-progress, #action-toasts")) {
    // Shift+Tab reaches the step bar before the notices. Keep the top through both focus changes.
    contentTop = workspaceBounds.top;
  }
  if (inFlow && workspaceBounds.top < previous.top && workspace.contains(document.activeElement)) {
    // Keep the keyboard focus return. Only the new scroll limit can move the page without it.
    const clamped = Math.min(lastScroll, workspace.scrollHeight - workspace.clientHeight);
    if (Math.abs(workspace.scrollTop - clamped) > 1) contentTop = workspaceBounds.top - workspace.scrollTop;
  }
  if (inFlow) updateWorkspaceLayout(workspace, previous, workspaceBounds, contentTop, desktop);
  lastScroll = workspace.scrollTop;
  if (!inFlow || (desktop && !lastScroll) || previous.width !== workspaceBounds.width || previous.bottom !== workspaceBounds.bottom) {
    contentTop = workspaceBounds.top - lastScroll;
  }
}).observe(workspace);
let startMethod = quickStart?.dataset.source;
let startClient = "codex";
let startStep = startMethod && fragmentID(location.hash) !== "source-choices-title" ? 2 : 1;

function refreshStartOffset() {
  const pinned = !quickStart.hidden && getComputedStyle(startProgress).position === "sticky";
  workspace.style.setProperty("--start-progress-height", `${pinned ? startProgress.offsetHeight : 0}px`);
}

function mountStartPanel(panel) {
  if (panel === startPanel) return false;
  stopFeedbackMotion(startWork);
  editorContext++;
  cancelFolderChoice();
  if (panel === "epf" || startPanel === "epf") clearCode();
  if (startPanel) {
    const {element, home, following} = startPanels.get(startPanel);
    home.insertBefore(element, following);
  }
  if (startPanel === "http") {
    setPasswordVisible(false);
    connectionAdvanced.before(marketplace);
    draftHome.append(draftState);
    if (startInstall.open) startInstall.open = false;
    extensionHome.insertBefore(extensionCard, extensionFollowing);
    resetExtensionCredentials();
  }
  startPanel = panel;
  if (panel) startWork.append(startPanels.get(panel).element);
  if (panel === "http") {
    resetExtensionCredentials();
    connectionAdvanced.lastElementChild.append(marketplace);
    startTitle.after(draftState);
    startInstallWork.append(extensionCard);
  }
  startInstall.hidden = panel !== "http";
  return true;
}

function stopStepMotion() {
  stepAnimation?.cancel();
  hintAnimation?.cancel();
}

function renderStart() {
  if (!quickStart) return;
  const active = !quickStart.hidden;
  startSheet.dataset.source = startMethod || "";
  const verified = startMethod === "http" ? !afterCheck.hidden : startMethod === "epf" ? epfAccessReady() : dumpAccessReady();
  const clientForm = clientByKey.get(startClient).querySelector("form");
  const canAsk = form => verified && Boolean(guidanceForClient(form, startMethod === "dump").prompt);
  const available = editorStopped || !startMethod ? 1 : !verified ? 2 : canAsk(clientForm) ? 4 : 3;
  startStep = Math.min(startStep, available);
  const mounted = mountStartPanel(active ? [undefined, startMethod, "clients", `ask-${startClient}`][startStep - 1] : undefined);
  for (const [source, next] of [["http", afterCheck], ["epf", document.querySelector("#epf-first-query")],
    ["dump", document.querySelector("#dump-first-query")]]) {
    const inStart = startPanel === source;
    next.querySelector("a").hidden = inStart;
    next.querySelector("[data-start-app]").hidden = !inStart || !verified;
  }
  startLead.hidden = startStep !== 1;
  startChoices.hidden = startStep !== 1;
  for (const form of clientForms) {
    setActionBlock(form.querySelector("[data-start-client-next]"), active && startStep === 3 && canAsk(form));
  }
  startWork.hidden = startStep === 1;
  startReturn.hidden = startStep === 1;
  const view = latestOverview;
  const source = view?.Ready && (view.Applied || view.DumpSelected || view.Source === "epf");
  const httpName = view?.Source === "http" ? view.Applied?.Name : "";
  const sourceName = !source ? "" : httpName ? (view.DumpActive ? `Выгрузка и «${httpName}»` : httpName) : view.SourceLabel;
  const sourceState = source ? view.SourceStatus?.Label || "" : "";
  const repeatedInClients = startStep === 3 && view?.Source === "offline" && sourceName === sourceState;
  startSource.hidden = !source || startStep === 2 || repeatedInClients;
  setText("#start-source-label", sourceName);
  setText("#start-source-state", sourceState);
  startSource.lastElementChild.hidden = !sourceState || sourceState === sourceName;
  const clientName = startClient === "codex" ? "Codex" : "Claude Code";
  setText("#start-title", ["Как подключиться к 1С?", startTitles[startMethod], "Где будете задавать вопросы?", `Первый вопрос в ${clientName}`][startStep - 1]);
  startReturn.firstElementChild.textContent = ["", "К выбору источника", "К проверке доступа", "К выбору приложения"][startStep - 1];
  startPassport.hidden = startStep !== 4;
  if (!active || startStep !== 4) setText("#start-announcement", "");
  const reading = latestOverview?.Clients?.find(client => client.Key === startClient)?.Passport;
  setText("#start-passport", startStep !== 4 ? "" : startMethod === "dump" ? "Ответ по файлам проверяйте в чате приложения."
    : reading ? `Последняя успешная проверка конфигурации из ${clientName} — ${reading}.`
      : `Успешных проверок конфигурации из ${clientName} пока нет.`);
  startStepButtons.forEach((button, index) => {
    const step = index + 1;
    const row = button.parentElement;
    const done = step < available;
    if (step === startStep) row.setAttribute("aria-current", "step");
    else row.removeAttribute("aria-current");
    row.classList.toggle("b-done", done);
    button.disabled = step > available || step === startStep;
    button.firstElementChild.textContent = done ? "✓" : String(step);
    if (done) button.setAttribute("aria-label", `${button.querySelector(".b-label").textContent}, пройдено`);
    else button.removeAttribute("aria-label");
  });
  if (!active || Number(startSheet.dataset.step) !== startStep) {
    stopStepMotion();
    startSheet.dataset.step = startStep;
    if (active && !reduceMotion.matches) stepAnimation = startTask.animate([
      {opacity: 0.4, transform: "translateY(4px)"}, {opacity: 1, transform: "none"},
    ], {duration: 155, easing: "ease-out"});
  }
  refreshStartOffset();
  if (mounted) {
    renderFirstChat();
    dispatchEvent(new Event("start-panel-change"));
  }
}

function visitStartStep(step, announce = false) {
  setPasswordVisible(false);
  startStep = step;
  renderStart();
  workspace.scrollTop = 0;
  startTitle.focus({preventScroll: true});
  const hint = announce && startStep === 4 ? startWork.querySelector("[data-first-chat]") : null;
  if (hint) setText("#start-announcement", hint.textContent);
  if (hint && !reduceMotion.matches) hintAnimation = hint.animate([
    {backgroundColor: getComputedStyle(document.documentElement).getPropertyValue("--brand-soft")},
    {backgroundColor: "transparent"},
  ], {duration: 750, easing: "ease-out"});
}

function chooseStartStep(step) {
  if (step === 4) {
    visitStartStep(3);
    if (startStep !== 3) return;
    const row = clientByKey.get(startClient);
    openDisclosure(row);
    changeClient(row.querySelector("form"), "status", true);
    return;
  }
  visitStartStep(step);
  if (startStep === 3) refreshStartClients();
}

const clientRechecks = new WeakSet();
function refreshStartClients() {
  for (const form of clientForms) {
    if (form.dataset.working === "true") clientRechecks.add(form);
    else changeClient(form, "status");
  }
}

addEventListener("settings-section-change", () => {
  editorContext++;
  if (sourceConfirmation.open) sourceConfirmation.close("cancel");
  if (document.querySelector(".epf-card").closest("[hidden]")) clearCode();
});
addEventListener("editor-stopped", () => { if (sourceConfirmation.open) sourceConfirmation.close("cancel"); });

if (quickStart) {
  reduceMotion.addEventListener("change", stopStepMotion);
  new ResizeObserver(refreshStartOffset).observe(startProgress);
  addEventListener("settings-section-change", ({detail: {section, fragment}}) => {
    if (fragment === "source-choices-title") startStep = 1;
    const returningToClient = section === quickStart && !startPanel && startStep >= 3;
    if (returningToClient) startStep = 3;
    renderStart();
    if (section === quickStart) workspace.scrollTop = 0;
    if (returningToClient && startStep === 3) refreshStartClients();
  });
  addEventListener("dump-readiness", renderStart);
  for (const button of startStepButtons) button.addEventListener("click", () => chooseStartStep(Number(button.dataset.startStep)));
  for (const choice of startChoices.querySelectorAll("button")) choice.addEventListener("click", () => {
    startMethod = choice.dataset.startSource;
    visitStartStep(2);
  });
  for (const button of document.querySelectorAll("[data-start-app]")) button.addEventListener("click", () => chooseStartStep(3));
  for (const [key, row] of clientByKey) {
    row.addEventListener("focusin", () => {
      if (startPanel !== "clients" || startClient === key) return;
      startClient = key;
      renderStart();
    });
    row.querySelector("[data-start-client-next] button").addEventListener("click", () => {
      startClient = key;
      chooseStartStep(4);
    });
  }
  for (const link of document.querySelectorAll("[data-start-route]")) link.addEventListener("click", event => {
    if (!quickStart.contains(link) || !plainSettingsClick(event)) return;
    event.preventDefault();
    if (link.hash === "#source-choices-title") {
      visitStartStep(1);
      return;
    }
    const section = link.pathname.split("/").at(-1);
    startMethod = section === "connection" ? "http" : section;
    if (startStep === 2 && startPanel !== startMethod) {
      stopStepMotion();
      updateFeedback(startWork, () => visitStartStep(2));
      if (!reduceMotion.matches && !startWork.classList.contains("resizing")) {
        stepAnimation = startWork.animate([{transform: "translateY(4px)"}, {transform: "none"}], {duration: 155, easing: "ease-out"});
      }
    } else visitStartStep(2);
    const field = document.getElementById(link.hash.slice(1));
    if (field?.matches("[data-section-target]:is(input, select)") && startWork.contains(field)) {
      field.focus({preventScroll: true});
      revealField(field);
    }
  });
  startReturn.firstElementChild.addEventListener("click", () => chooseStartStep(startStep - 1));
  startInstall.addEventListener("toggle", () => { if (startPanel === "http" && !startInstall.open) resetExtensionCredentials(); });
}


function renderAfterCheck(accent = false) {
  if (!afterCheck) return;
  const revision = Number(form.elements.revision.value);
  const hidden = connectionWorking || blockedRevision === revision || hasDraft() || !latestOverview?.Ready ||
    latestOverview.Source !== "http" || !latestOverview.SettingsMatch || latestOverview.CheckRevision !== revision ||
    latestOverview.Saved?.Revision !== revision || latestOverview.Check?.Tone !== "success";
  setActionBlock(afterCheck, !hidden);
  renderConnectionButtons();
  renderStart();
  if (accent && !afterCheck.hidden && promptedRevision !== revision) {
    promptedRevision = revision;
    accentResult(afterCheck.querySelector(":scope > :not([hidden])"), 150);
  }
}

function guidanceForClient(clientForm, filesOnly = false) {
  const client = clientForm.closest("[data-client]").dataset.client === "codex" ? "Codex" : "Claude Code";
  const pending = latestOverview?.Source === "http" && (connectionWorking || blockedRevision === latestOverview.CheckRevision);
  const view = pending ? {...latestOverview, CheckRevision: 0} : latestOverview;
  return firstChat(view, clientForm.dataset.suitable === "true", clientForm.elements.name.value, client,
    hasDraft(), clientForm.dataset.profileKind, filesOnly);
}

function renderFirstChat() {
  for (const [clientForm, guide] of clientGuides) {
    if (!guide) continue;
    const inStart = startWork?.contains(guide);
    const guidance = guidanceForClient(clientForm, inStart && startMethod === "dump");
    const render = () => {
      const title = guide.querySelector("h3");
      title.hidden = inStart;
      guide.setAttribute("aria-labelledby", inStart ? "start-title" : title.id);
      const text = guide.querySelector("[data-first-chat]");
      if (text.textContent !== (guidance.text || "")) text.textContent = guidance.text || "";
      text.hidden = !guidance.text;
      const action = guide.querySelector("[data-first-action]");
      action.hidden = !guidance.action;
      action.firstElementChild.textContent = guidance.action || "";
      if (guidance.href) {
        const destination = new URL(guidance.href, location.origin);
        action.firstElementChild.href = settingsHref(destination.pathname.slice(1), destination.hash);
      }
      const quote = guide.querySelector("[data-first-prompt]");
      if (quote.textContent !== (guidance.prompt || "")) {
        clearActionNotice(guide.querySelector("[data-copy-prompt]"));
        quote.textContent = guidance.prompt || "";
        guide.querySelector("[data-copy-prompt-status]").hidden = true;
      }
      quote.hidden = guide.querySelector("[data-copy-prompt]").hidden = !guidance.prompt;
      guide.hidden = !guidance.text || startPanel === "clients";
    };
    if (inStart) render();
    else updateFeedback(guide.parentElement, render);
  }
}
const clientChange = {
  add: ["Запись клиента добавлена.", "Не удалось добавить запись клиента."],
  status: ["Запись клиента проверена.", "Не удалось проверить запись клиента."],
  remove: ["Запись клиента удалена.", "Не удалось удалить запись клиента."],
  switch: ["Подключение Codex переключено.", "Не удалось переключить подключение Codex."],
};

function registrationToast(action, outcome, announced) {
  const [success, failure] = clientChange[action];
  let result;
  switch (outcome) {
    case "applied": result = ["success", success]; break;
    case "checked": result = ["info", action === "status" ? success : "Запись клиента уже соответствует выбранному действию."]; break;
    case "failed": result = ["error", failure]; break;
    default: result = ["warning", "Проверьте состояние записи клиента перед повтором."];
  }
  notifyAction(...result, {announced});
}

function enableClientControls(clientForm) {
  const working = clientForm.dataset.working === "true";
  for (const button of clientForm.querySelectorAll("button:not([data-copy-prompt])")) {
    button.disabled = editorStopped || working || (button.value === "add" && clients.dataset.ready !== "true");
  }
  const copy = clientGuides.get(clientForm)?.querySelector("[data-copy-prompt]");
  if (copy) copy.disabled = editorStopped || working;
  const add = clientForm.querySelector('[value="add"]');
  if (add) {
    add.hidden = clientForm.dataset.matched === "true";
    const primary = clientForm.dataset.absent === "true";
    add.classList.toggle("button-primary", primary);
    add.classList.toggle("button-secondary", !primary);
  }
}

function showManagement(management, visible) {
  if (management.hidden === !visible) return;
  updateFeedback(management.closest(".action-panel"), () => { management.hidden = !visible; });
}

function clearClientResult(clientForm) {
  delete clientForm.dataset.matched;
  delete clientForm.dataset.absent;
  delete clientForm.dataset.suitable;
  delete clientForm.dataset.profileKind;
  const manual = clientForm.querySelector("[data-manual]");
  clearActionNotice(manual.querySelector("[data-copy-manual]"));
  setActionBlock(manual, false);
  manual.open = false;
  for (const node of manual.querySelectorAll("[data-manual-details], [data-manual-instructions], pre, [data-copy-manual-status]")) {
    node.textContent = "";
    node.hidden = true;
  }
  manual.querySelector("[data-manual-config]").hidden = true;
  setText("[data-manual-config-path]", "", manual);
  manual.querySelector("[data-copy-manual]").hidden = true;
  showClientNotice(clientForm.closest("[data-client]"), "");
  const management = clientForm.querySelector("[data-management]");
  showManagement(management, false);
  enableClientControls(clientForm);
}

function showClientNotice(row, text, tone = "warning") {
  const note = row.querySelector("[data-client-notice]");
  setActionBlock(note, text, text);
  if (text) note.dataset.tone = tone;
  else delete note.dataset.tone;
}

function registrationHeading(view, action) {
  if (view.NameError) return "Проверьте имя";
  if (view.Outcome === "failed") return {
    status: "Проверка не удалась", add: "Не удалось настроить", remove: "Не удалось удалить",
  }[action];
  if (view.Outcome === "checked" && action === "status" && view.Absent) {
    return "Записи нет";
  }
  if (view.Outcome !== "attention") return view.Message;
  if (view.Matched) return "Запись найдена";
  if (view.Absent) return "Записи нет";
  return "Требуется проверка";
}

function showRegistration(clientForm, message, text, nameError = false) {
  resultMotion.get(message)?.cancel();
  message.hidden = nameError && clientForm.closest("[data-client]").open;
  if (nameError) message.setAttribute("aria-live", "off");
  else message.removeAttribute("aria-live");
  message.textContent = text;
}

async function changeClient(clientForm, action, explicit = false) {
  if (editorStopped || clientForm.dataset.working === "true") return;
  const origin = document.activeElement;
  const context = editorContext;
  const source = latestOverview?.SourceRevision;
  const row = clientForm.closest("[data-client]");
  const client = row.dataset.client;
  if (explicit && startPanel === "clients") startClient = client;
  const name = clientForm.elements.name.value;
  const endpoint = clients.dataset.endpoint;
  const message = row.querySelector("[data-registration]");
  const manual = clientForm.querySelector("[data-manual]");
  const management = clientForm.querySelector("[data-management]");
  const check = clientForm.querySelector('[value="status"]');
  const key = JSON.stringify(["client", client, name]);
  const here = () => settingsContentVisible(clientForm);
  const keepManual = action === "status" && manual.open && !manual.hidden;
  let invalidName = false;
  showFieldError(clientForm.elements.name, "");
  clientForm.dataset.suitable = "false";
  renderFirstChat();
  renderStart();
  clientForm.dataset.working = "true";
  clientForm.elements.name.disabled = true;
  enableClientControls(clientForm);
  showRegistration(clientForm, message, {
    add: "Добавляем запись клиента…",
    status: "Проверяем запись клиента…",
    remove: "Удаляем запись клиента…",
  }[action]);
  delete message.dataset.tone;
  showClientNotice(row, "");
  updateFeedback(manual.parentElement, () => {
    manual.querySelector("pre").hidden = true;
    manual.querySelector("[data-manual-config]").hidden = true;
    clearActionNotice(manual.querySelector("[data-copy-manual]"));
    manual.querySelector("[data-copy-manual]").hidden = true;
    manual.querySelector("[data-copy-manual-status]").hidden = true;
    if (keepManual) {
      manual.querySelector("[data-manual-details]").textContent = "Проверяем параметры ручной настройки…";
      manual.querySelector("[data-manual-details]").hidden = false;
      manual.querySelector("[data-manual-instructions]").hidden = true;
    } else {
      manual.hidden = true;
      manual.open = false;
    }
  });
  const finishFeedback = explicit ? followAction(origin, row.querySelector(".client-line"), clientForm.querySelector(".client-control")) : () => {};
  try {
    const {Registration} = await post("client", {client, name, action, endpoint});
    if (clientRechecks.has(clientForm)) return;
    const confirmed = Registration.Outcome === "applied" || Registration.Outcome === "checked";
    const reason = Registration.Outcome === "attention" && Registration.Details ? Registration.Details : "";
    const text = reason ? `${reason} ${Registration.Message}` : Registration.Message;
    const noticeKey = `${key}:${confirmed ? "result" : Registration.NameError ? "name" : reason || text}`;
    const tone = Registration.Outcome === "failed" ? "error" : Registration.Outcome === "attention" ? "warning"
      : Registration.Matched || Registration.Outcome === "applied" ? "success" : "info";
    if (explicit && here()) clearActionNotice(noticeKey);
    else if (explicit) notifyAction(tone, [text, Registration.Notice].filter(Boolean).join(" "), {key: noticeKey});
    if (editorStopped) {
      if (explicit && here()) notifyAction(tone, text, {key: noticeKey});
      return;
    }
    if (clients.dataset.endpoint !== endpoint) {
      clearClientResult(clientForm);
      message.dataset.tone = "warning";
      showRegistration(clientForm, message, "Адрес службы изменился");
      showClientNotice(row, "Проверьте запись клиента после смены адреса службы.");
      renderStart();
      return;
    }
    message.dataset.tone = tone;
    showRegistration(clientForm, message, registrationHeading(Registration, action), Registration.NameError);
    const issue = !confirmed && !Registration.NameError ? text : "";
    showClientNotice(row, [issue, Registration.Notice].filter(Boolean).join(" "), issue ? tone : "warning");
    if (Registration.NameError) {
      clientForm.dataset.rejectedName = name;
      showFieldError(clientForm.elements.name, Registration.Message);
      invalidName = explicit;
    }
    const currentCommand = clients.dataset.ready === "true" ? Registration.Command : "";
    const details = manual.querySelector("[data-manual-details]");
    const command = manual.querySelector("pre");
    const instructions = manual.querySelector("[data-manual-instructions]");
    updateFeedback(manual.parentElement, () => {
      details.textContent = [
        reason ? "" : Registration.Details,
        Registration.ProfileKind === "separate" ? "Выбран отдельный профиль Codex." : "",
      ].filter(Boolean).join("\n");
      setText("[data-manual-config-path]", Registration.ConfigPath || "", manual);
      const configLocation = manual.querySelector("[data-manual-config]");
      configLocation.hidden = !Registration.ConfigPath;
      command.textContent = currentCommand || "";
      instructions.textContent = currentCommand ? Registration.Instructions || "" : "";
      details.hidden = !details.textContent;
      instructions.hidden = !instructions.textContent;
      command.hidden = !command.textContent;
      manual.querySelector("[data-copy-manual]").hidden = command.hidden;
      manual.hidden = details.hidden && command.hidden && configLocation.hidden;
    }, explicit);
    showManagement(management, Registration.Removable);
    clientForm.dataset.matched = String(Registration.Matched === true);
    clientForm.dataset.absent = String(Registration.Absent === true);
    clientForm.dataset.profileKind = Registration.ProfileKind || "";
    clientForm.dataset.suitable = String(Registration.Suitable === true && clients.dataset.ready === "true");
    renderFirstChat();
    renderStart();
    if (explicit && context === editorContext && source === latestOverview?.SourceRevision &&
        startPanel === "clients" && client === startClient &&
        action !== "remove" && guidanceForClient(clientForm, startMethod === "dump").prompt) {
      visitStartStep(4, true);
    } else if (explicit && action === "status" && !Registration.NameError && here() && !reduceMotion.matches) {
      resultMotion.set(message, message.animate([
        {backgroundColor: "var(--brand-soft)"}, {backgroundColor: "transparent"},
      ], {duration: 500, easing: "ease-out"}));
    }
  } catch (failure) {
    if (clientRechecks.has(clientForm)) return;
    const nameError = failure.response?.FieldErrors?.name;
    const text = nameError || (failure instanceof TypeError
      ? "Состояние записи неизвестно. Откройте настройки заново и нажмите «Проверить запись»." : failure.message);
    const tone = failure.response ? "error" : "warning";
    if (editorStopped) {
      if (explicit) notifyAction(tone, text, {key: `${key}:${nameError ? "name" : text}`});
      return;
    }
    if (nameError) {
      clientForm.dataset.rejectedName = name;
      showFieldError(clientForm.elements.name, nameError);
      invalidName = explicit;
    }
    clearClientResult(clientForm);
    showRegistration(clientForm, message, nameError ? "Проверьте имя" : registrationHeading({Outcome: "failed"}, action), Boolean(nameError));
    if (!nameError) showClientNotice(row, text, tone);
    renderFirstChat();
    renderStart();
    message.dataset.tone = "error";
    if (explicit && !here()) {
      notifyAction(tone, text, {key: `${key}:${nameError ? "name" : text}`});
    }
  } finally {
    clientForm.dataset.working = "false";
    clientForm.elements.name.disabled = editorStopped;
    enableClientControls(clientForm);
    finishFeedback(invalidName && clientForm.elements.name, check);
    if (clientRechecks.delete(clientForm)) changeClient(clientForm, "status");
  }
}

for (const clientForm of clientForms) {
  const row = clientForm.closest("[data-client]");
  const client = row.dataset.client;
  const message = row.querySelector("[data-registration]");
  const toggle = row.querySelector(".client-toggle");
  row.addEventListener("toggle", () => {
    toggle.setAttribute("aria-expanded", String(row.open));
    if (message.getAttribute("aria-live") === "off") message.hidden = row.open;
  });
  clientForm.addEventListener("invalid", event => {
    if (event.target === clientForm.elements.name) {
      event.preventDefault();
      const text = "Укажите имя из строчных латинских букв, цифр, дефиса или подчёркивания";
      showFieldError(event.target, text);
      showRegistration(clientForm, message, "Проверьте имя", true);
      message.dataset.tone = "error";
      focusFieldError(event.target, document.activeElement);
    }
  }, true);
  clientForm.addEventListener("submit", event => {
    event.preventDefault();
    changeClient(clientForm, "status", true);
  });
  clientForm.querySelector('[value="add"]')?.addEventListener("click", () => {
    if (clientForm.reportValidity()) changeClient(clientForm, "add", true);
  });
  const management = clientForm.querySelector("[data-management]");
  const dialog = clientForm.querySelector("dialog");
  const remove = clientForm.querySelector('[value="remove"]');
  remove.addEventListener("click", () => {
    dialog.querySelector("[data-remove-name]").textContent = clientForm.elements.name.value;
    dialog.showModal();
  });
  dialog.querySelector('[value="cancel"]').addEventListener("click", () => dialog.close());
  dialog.querySelector('[value="confirm"]').addEventListener("click", () => {
    dialog.close();
    if (!management.hidden && dialog.querySelector("[data-remove-name]").textContent === clientForm.elements.name.value) {
      changeClient(clientForm, "remove", true);
    }
  });
  const guide = clientGuides.get(clientForm);
  const copyPrompt = guide?.querySelector("[data-copy-prompt]");
  copyPrompt?.addEventListener("click", () => {
    const quote = guide.querySelector("[data-first-prompt]");
    const status = guide.querySelector("[data-copy-prompt-status]");
    const text = quote.textContent;
    const context = editorContext;
    const source = latestOverview?.SourceRevision;
    copyDisplayed({text, target: quote, trigger: copyPrompt, status,
      isCurrent: () => !editorStopped && context === editorContext && source === latestOverview?.SourceRevision &&
        quote.textContent === text && settingsContentVisible(quote),
      success: "Вопрос скопирован.", failure: "Скопируйте вопрос с клавиатуры."});
  });
  const manual = clientForm.querySelector("[data-manual]");
  const copyManual = manual.querySelector("[data-copy-manual]");
  copyManual.addEventListener("click", () => {
    const command = manual.querySelector("pre");
    const status = manual.querySelector("[data-copy-manual-status]");
    const text = command.textContent;
    const context = editorContext;
    copyDisplayed({text, target: command, trigger: copyManual, status,
      isCurrent: () => !editorStopped && context === editorContext && command.textContent === text && settingsContentVisible(command),
      success: "Запись скопирована.", failure: "Скопируйте запись с клавиатуры."});
  });
  clientForm.elements.name.addEventListener("input", () => {
    if (clientForm.elements.name.hasAttribute("aria-invalid") && clientForm.dataset.rejectedName) {
      clearActionNotice(`${JSON.stringify(["client", client, clientForm.dataset.rejectedName])}:name`);
      delete clientForm.dataset.rejectedName;
    }
    showFieldError(clientForm.elements.name, "");
    clearClientResult(clientForm);
    renderFirstChat();
    renderStart();
    delete message.dataset.tone;
    showRegistration(clientForm, message, "Запись для этого имени не проверялась");
  });
}

function manualClientEntry(format, url) {
  const json = (server, section = "mcpServers") => {
    const entries = {"mcp-1c": server};
    return JSON.stringify(section === "mcp.servers" ? {mcp: {servers: entries}} : {mcpServers: entries}, null, 2);
  };
  switch (format) {
    case "zcode":
      return {
        destination: "Откройте Settings → MCP Servers → New → JSON. Выберите область действия и вставьте одну запись. Для Workspace проверьте, что доверяете проекту. В файле настроек ZCode формат другой.",
        entry: json({type: "http", url}),
        verify: "Сохраните запись и проверьте состояние сервера. В открытой задаче выполните /reload.",
      };
    case "hermes":
      return {
        destination: "Откройте $HERMES_HOME/config.yaml в активном профиле. Обычно это ~/.hermes/config.yaml.",
        section: "mcp_servers",
        entry: `mcp_servers:\n  mcp-1c:\n    url: '${url}'`,
        verify: "В том же профиле выполните hermes mcp test mcp-1c. Начните новый сеанс или выполните /reload mcp.",
      };
    case "deepseek":
      return {
        destination: "Создайте отдельный файл mcp-1c.yml. Убедитесь, что id и serverName свободны, в том числе среди отключённых записей. Не заменяйте servers и не добавляйте копию в cordis.patch.yml.",
        entry: `- insert:
    - id: mcp-server-mcp-1c
      name: '@deepseek-ai/dsh-mcp-manager/server'
      config:
        serverName: mcp-1c
        transport: streamable-http
        url: '${url}'`,
        verify: "Из папки с файлом запустите dsh --profile web --patch ./mcp-1c.yml. Проверьте список инструментов в локальном веб-интерфейсе.",
      };
    case "copilot":
      return {
        destination: "Откройте личный файл $COPILOT_HOME/mcp-config.json, обычно ~/.copilot/mcp-config.json. Для .vscode/mcp.json нужен другой формат. В Copilot можно будет выбрать любой инструмент службы. Подтверждения действий сохранятся.",
        section: "mcpServers",
        entry: json({type: "http", url, tools: ["*"]}),
        verify: "Проверьте инструменты сервера в локальном сеансе Copilot.",
      };
    case "grok":
      return {
        destination: "Откройте .cursor/mcp.json в папке проекта.",
        section: "mcpServers",
        entry: json({url}),
        verify: "Проверьте сервер в разделе Customize локального приложения.",
      };
    case "gemini":
      return {
        destination: "Откройте ~/.gemini/settings.json. Сохраните имя поля httpUrl. Поле url предназначено для SSE.",
        section: "mcpServers",
        entry: json({httpUrl: url}),
        verify: "Проверьте подключение командой gemini mcp list.",
      };
    case "opencode":
      return {
        destination: "Откройте opencode.jsonc в папке проекта. В OpenCode 1 формат другой.",
        section: "mcp.servers",
        entry: json({type: "remote", url}, "mcp.servers"),
        verify: "В папке проекта выполните opencode mcp list.",
      };
    case "cline":
      return {
        destination: "Откройте MCP Servers → Configure → Configure MCP Servers. Сохраните поле type.",
        section: "mcpServers",
        entry: json({type: "streamableHttp", url}),
        verify: "Проверьте список инструментов на панели MCP Servers.",
      };
    case "devin":
      return {
        destination: "Откройте .devin/mcp_config.local.json в папке проекта. Для прежнего Windsurf Cascade путь другой.",
        section: "mcpServers",
        entry: json({url, transport: "http"}),
        verify: "Проверьте сервер в локальных настройках Devin Local.",
      };
    case "openclaw":
      return {
        destination: "На компьютере со службой откройте активный файл Gateway, обычно ~/.openclaw/openclaw.json.",
        section: "mcp.servers",
        entry: json({url, transport: "streamable-http", enabled: true}, "mcp.servers"),
        verify: "Проверьте подключение командой openclaw mcp probe mcp-1c.",
      };
  }
}

function installManualClients() {
  const manual = document.querySelector("#mcp-manual");
  const unavailable = document.querySelector("#mcp-support-unavailable");
  const serviceLink = unavailable.querySelector("a");
  const select = document.querySelector("#mcp-format");
  const address = document.querySelector("#mcp-endpoint");
  const entry = document.querySelector("#mcp-entry");
  const copy = document.querySelector("#mcp-copy");
  const status = document.querySelector("#mcp-copy-status");
  let current;
  function show(url, issue) {
    const format = select.value;
    if (current?.url === url && current.format === format && current.issue === issue && current.stopped === editorStopped) return;
    current = {url, format, issue, stopped: editorStopped};
    clearActionNotice(copy, true);
    setActionBlock(status, false, "");
    const canRetry = !url && issue != null;
    if ((!url && manual.contains(document.activeElement)) || (!canRetry && document.activeElement === serviceLink)) {
      manual.parentElement.querySelector("summary").focus();
    }
    manual.hidden = !url;
    unavailable.hidden = !!url;
    serviceLink.hidden = !canRetry;
    setText("#mcp-support-issue", url ? "" : canRetry ? issue || "Служба MCP недоступна."
      : editorStopped ? "Служба остановлена. Запустите mcp-1c заново." : disconnectedMessage);
    const preset = url ? manualClientEntry(format, url) : undefined;
    address.textContent = url;
    address.parentElement.hidden = !url || !!preset;
    entry.hidden = !preset;
    entry.textContent = preset?.entry || "";
    copy.disabled = !url;
    copy.textContent = preset ? "Скопировать запись" : "Скопировать адрес";
    document.querySelector("#mcp-name").hidden = !preset;
    const merge = preset?.section && `В существующем файле добавьте только запись mcp-1c в раздел ${preset.section}. Сохраните другие записи и комментарии.`;
    for (const [id, text] of [["mcp-destination", preset?.destination], ["mcp-merge", merge], ["mcp-verify", preset?.verify]]) {
      const node = document.getElementById(id);
      node.hidden = !text;
      node.textContent = text || "";
    }
  }
  select.addEventListener("change", () => show(current.url, current.issue));
  copy.addEventListener("click", () => {
    const shown = current;
    const context = editorContext;
    const target = entry.hidden ? address : entry;
    const text = target.textContent;
    copyDisplayed({text, target, trigger: copy, status,
      isCurrent: () => !!text && shown === current && context === editorContext && !editorStopped && settingsContentVisible(target),
      success: target === address ? "Адрес скопирован." : "Запись скопирована.",
      failure: target === address ? "Скопируйте адрес вручную." : "Скопируйте запись вручную."});
  });
  return show;
}

function showClientEndpoint(endpoint, ready) {
  if (editorStopped) endpoint = "";
  const changed = clients.dataset.endpoint !== endpoint;
  const lost = clients.dataset.ready === "true" && !ready;
  const recovered = clients.dataset.ready === "false" && ready;
  clients.dataset.endpoint = endpoint;
  clients.dataset.ready = String(ready);
  for (const clientForm of clientForms) {
    if (changed || lost || recovered) {
      clearClientResult(clientForm);
      const row = clientForm.closest("[data-client]");
      const message = row.querySelector("[data-registration]");
      const heading = editorStopped ? "Служба завершена" : !ready ? "Служба недоступна"
        : changed ? "Адрес службы изменился" : "Запись не проверялась";
      if (!ready || changed) message.dataset.tone = "warning";
      else delete message.dataset.tone;
      showRegistration(clientForm, message, heading);
      if (!ready) showClientNotice(row, "Проверьте запись после запуска службы.");
      else if (changed) showClientNotice(row, "Проверьте запись клиента после смены адреса службы.");
    }
    if (editorStopped) {
      clientForm.elements.name.disabled = true;
      const dialog = clientForm.querySelector("dialog");
      if (dialog.open) dialog.close();
    }
    enableClientControls(clientForm);
  }
}

function showClientSource(view, statusLabel) {
  const source = document.querySelector("#client-source-current");
  source.dataset.tone = view?.SourceStatus?.Tone || "";
  setText("#client-source-current", statusLabel);
  document.querySelector("#client-source-files").hidden = !view?.DumpActive || view.Source === "offline";
  const profile = document.querySelector("#client-source-profile");
  const applied = view?.Ready && view.Source === "http" ? view.Applied : undefined;
  profile.hidden = !applied;
  showProfileIdentity(profile, applied);
  const check = document.querySelector("#client-source-check");
  const checked = Boolean(applied && view.CheckCurrent && view.Check?.Tone);
  check.hidden = !checked;
  source.hidden = checked && view.Check.Tone === "success" && view.SourceStatus?.Tone === "success";
  if (checked) {
    const result = view.Check.Tone === "success" ? "Проверка базы прошла" : view.Check.Summary;
    setText("[data-check-result]", result, check);
    setText("[data-check-timing]", view.Check.Timing, check);
  }
}
function showProfileIdentity(node, settings) {
  setText("[data-profile-name]", settings?.Name ?? "", node);
  setText("[data-profile-base]", settings?.Base ?? "", node);
}

function showProfile(node, settings, fallback = "Подключение не настроено") {
  node.querySelector(".profile-summary").hidden = !settings;
  setText("[data-profile-note]", settings ? "" : fallback, node);
  showProfileIdentity(node, settings);
  setText("[data-profile-timeout]", settings ? `${settings.TimeoutSeconds} с` : "", node);
  setText("[data-profile-size]", settings ? `${settings.MaxResponseMiB} МБ` : "", node);
  setText("[data-profile-revision]", settings ? String(settings.Revision) : "", node);
}
function showClientActivity(row, client) {
  const details = row.querySelector(".client-activity");
  const active = Boolean(client && (client.Sessions || client.Active));
  const hasActivity = active || Boolean(client?.Last);
  const reading = client?.Passport ? `Сведения о конфигурации получены ${client.Passport}.` : "Успешных проверок конфигурации пока нет.";
  const activity = client?.Sessions ? `Подключений: ${client.Sessions}. ${reading}` : "Подключений нет.";
  const note = row.querySelector("[data-activity-note]");
  if (client) delete note.dataset.tone;
  else note.dataset.tone = "warning";
  setText("[data-activity-note]", client ? activity : "Активность недоступна.", row);
  details.hidden = !hasActivity;
  if (!hasActivity) return;
  setText("[data-session]", String(client.Sessions), details);
  setText("[data-active]", String(client.Active), details);
  setText("[data-seen]", client.Last || "—", details);
  setText("[data-passport]", client.Passport || "Пока не было", details);
}
const epfCard = document.querySelector(".epf-card");
const epfToggle = document.querySelector("#epf-toggle");
const epfAvailability = document.querySelector("#epf-availability");
const epfManagement = document.querySelector("#epf-management");
const epfStartControls = document.querySelector("#epf-start-controls");
const epfStopControls = document.querySelector("#epf-stop-controls");
const epfCodeButton = document.querySelector("#epf-code-button");
const epfCodeRow = document.querySelector("#epf-code-row");
const epfCodeValue = document.querySelector("#epf-code");
const epfCopyCode = document.querySelector("#epf-copy-code");
const epfCopyCodeStatus = document.querySelector("#epf-copy-code-status");
const epfRetry = document.querySelector("#epf-retry");
const epfError = document.querySelector("#epf-error");
const epfSteps = epfCard.querySelector(".action-panel");
const epfOptions = document.querySelector("#epf-options");
const epfOptionsApply = document.querySelector("#epf-options-apply");
const epfOptionsError = document.querySelector("#epf-options-error");
let epfSource = epfCard.dataset.source;
let epfDumpSelected = epfCard.dataset.dumpSelected === "true";
let epfState = {
  Ready: epfCard.dataset.ready === "true",
  Paired: epfCard.dataset.paired === "true",
  Blocked: epfCard.dataset.blocked === "true",
  FileCode: epfCard.dataset.fileCode === "true",
  Port: Number(document.querySelector("#epf-port").textContent),
  Issue: document.querySelector("#epf-issue").textContent,
};
let epfWorking = false;
let epfOptionsEdit = 0;
let serviceReady = clients.dataset.ready === "true";
let pairingCode;
let codeTimer;

function setText(selector, value, root = document) {
  const node = root.querySelector(selector);
  if (node.textContent !== value) node.textContent = value;
}
function clearCode(restoreFocus = false) {
  const copyFocused = restoreFocus && document.hasFocus() && document.activeElement === epfCopyCode;
  clearActionNotice(epfCopyCode);
  clearActionNotice(epfCodeButton);
  pairingCode = undefined;
  clearTimeout(codeTimer);
  setActionBlock(epfCodeRow, false);
  epfCodeButton.classList.replace("button-secondary", "button-primary");
  epfCopyCode.disabled = true;
  const selection = getSelection();
  if (epfCodeValue.contains(selection.anchorNode)) selection.removeAllRanges();
  setActionBlock(epfCopyCodeStatus, false, "");
  epfCodeValue.textContent = "";
  setText("#epf-deadline", "");
  document.querySelector("#epf-deadline").removeAttribute("datetime");
  if (copyFocused && !editorStopped && !epfCard.closest("[hidden]")) {
    if (!epfCodeButton.disabled && epfCodeButton.getClientRects().length) epfCodeButton.focus({preventScroll: true});
    else focusEPFStep();
  }
}
function focusEPFStep() {
  const next = epfAvailability.hidden ? epfToggle : epfAvailability;
  if (!next.disabled && next.getClientRects().length) next.focus({preventScroll: true});
}

function epfAccessReady() {
  return !editorStopped && serviceReady && epfSource === "epf" && epfState.Ready && epfState.Paired;
}

function renderEPF() {
  updateFeedback(epfSteps, renderEPFSteps);
}

function renderEPFSteps() {
  const enabled = epfSource === "epf";
  const ready = epfState.Ready === true;
  const fileCode = epfState.FileCode === true;
  const fileLocked = fileCode && !epfOptions;
  const controls = enabled ? epfStopControls : epfStartControls;
  const restoreFocus = controls !== epfToggle.parentElement && document.activeElement === epfToggle;
  if (controls !== epfToggle.parentElement) controls.append(epfToggle);
  epfToggle.dataset.enabled = String(enabled);
  epfToggle.hidden = epfDumpSelected || editorStopped;
  epfStartControls.closest("li").hidden = enabled || epfToggle.hidden;
  epfToggle.disabled = editorStopped || epfWorking || epfDumpSelected || !epfSource || (!enabled && (epfState.Blocked || fileLocked || !serviceReady));
  setText("#epf-toggle", editorStopped ? "Включить EPF" : !epfSource ? "Состояние EPF неизвестно" : enabled ? "Выключить EPF" : "Включить EPF");
  epfToggle.classList.toggle("button-primary", !enabled);
  epfToggle.classList.toggle("button-secondary", enabled);
  const availability = ready ? epfState.Paired ? "Обработка сопряжена" : "Ожидает подключения из 1С"
    : enabled ? "EPF недоступен" : "";
  setText("#epf-availability", availability);
  epfAvailability.hidden = !availability;
  epfManagement.hidden = !enabled || editorStopped;
  setText("#epf-issue", epfState.Issue ?? "");
  document.querySelector("#epf-issue").hidden = !epfState.Issue;
  epfRetry.hidden = !enabled || epfState.Blocked || fileLocked || ready;
  epfRetry.disabled = editorStopped || epfWorking;
  document.querySelector("#epf-file-owner").hidden = !fileLocked || ready;
  document.querySelector("#epf-port-row").hidden = !ready;
  document.querySelector("#epf-scope").hidden = enabled || epfDumpSelected || editorStopped;
  document.querySelector("#epf-dump-route").hidden = !epfDumpSelected || enabled || editorStopped;
  document.querySelector("#epf-change-source").hidden = !epfDumpSelected || !enabled || editorStopped;
  if (editorStopped || epfDumpSelected || enabled) epfToggle.removeAttribute("aria-describedby");
  else epfToggle.setAttribute("aria-describedby", "epf-scope");
  for (const step of epfCard.querySelectorAll("[data-epf-ready]")) step.hidden = !ready;
  const portStep = document.querySelector("#epf-port-step");
  portStep.classList.toggle("epf-state", epfState.Paired);
  if (epfState.Paired) portStep.setAttribute("role", "presentation");
  else portStep.removeAttribute("role");
  document.querySelector("#epf-port-instruction").hidden = epfState.Paired;
  setText("#epf-port", ready ? String(epfState.Port) : "");
  epfCodeButton.hidden = fileCode;
  epfCodeButton.disabled = editorStopped || epfWorking || !ready || epfState.Paired;
  document.querySelector("#epf-first-query").hidden = !epfAccessReady();
  document.querySelector("[data-epf-window-code]").hidden = !ready || fileCode || epfState.Paired;
  document.querySelector("#epf-file-step").hidden = !ready || !fileCode || epfState.Paired;
  document.querySelector("#epf-recovery").hidden = !epfState.Paired || fileCode;
  document.querySelector("#epf-file-recovery").hidden = !ready || !fileCode;
  if (pairingCode && !(remainingCodeTime(pairingCode) > 0)) clearCode(true);
  if (epfOptionsApply) {
    epfOptionsApply.value = String(enabled);
    epfOptionsApply.disabled = editorStopped || epfWorking || epfState.Blocked || !epfSource || (enabled && !serviceReady);
    epfOptionsApply.textContent = enabled ? "Перезапустить EPF" : "Сохранить параметры EPF";
    document.querySelector("#epf-restart-hint").hidden = !enabled;
    if (enabled) epfOptionsApply.setAttribute("aria-describedby", "epf-restart-hint");
    else epfOptionsApply.removeAttribute("aria-describedby");
  }
  if (restoreFocus && !epfWorking && !editorStopped) focusEPFStep();
}

function toggleEPFFileFields() {
  const fields = document.querySelector("#epf-file-fields");
  setActionBlock(fields, epfOptions.elements.mode.value === "file");
  fields.disabled = editorStopped || fields.hidden;
  if (fields.disabled) cancelFolderChoice("epf-code-file");
}

function showEPFOptions(options, keepDraft = false) {
  if (!epfOptions || !options) return;
  const fields = epfOptions.elements;
  fields.revision.value = options.Revision;
  if (keepDraft) return;
  setSelectValue(fields.mode, options.Mode);
  fields.port.value = options.Port || "";
  fields.name.value = options.Name;
  fields["code-file"].value = options.CodeFile;
  fields["web-origin"].value = options.WebOrigin;
  fields.timeout.value = options.TimeoutSeconds || "";
  fields["max-response"].value = options.MaxResponseMiB || "";
  toggleEPFFileFields();
}

function remainingCodeTime(code) {
  if (!code || editorStopped || !epfState.Ready || epfState.Paired || epfState.FileCode ||
      epfState.ExpiresAt !== code.ExpiresAt || epfCard.closest("[hidden]")) return 0;
  return Date.parse(code.ExpiresAt) - Date.now();
}
function showCode(code) {
  const remaining = remainingCodeTime(code);
  if (!(remaining > 0)) return false;
  clearActionNotice(epfCopyCode);
  clearActionNotice(epfCodeButton);
  pairingCode = code;
  const time = document.querySelector("#epf-deadline");
  time.dateTime = code.ExpiresAt;
  time.textContent = new Date(code.ExpiresAt).toLocaleTimeString("ru-RU");
  epfCodeValue.textContent = code.Value;
  setActionBlock(epfCopyCodeStatus, false, "");
  epfCopyCode.disabled = false;
  epfCodeButton.classList.replace("button-primary", "button-secondary");
  setActionBlock(epfCodeRow, true);
  clearTimeout(codeTimer);
  codeTimer = setTimeout(() => clearCode(true), remaining);
  return true;
}
epfCopyCode.addEventListener("click", async () => {
  const code = pairingCode;
  if (!(remainingCodeTime(code) > 0)) {
    clearCode(true);
    return;
  }
  await copyDisplayed({text: code.Value, target: epfCodeValue, trigger: epfCopyCode, status: epfCopyCodeStatus,
    isCurrent: () => pairingCode === code && remainingCodeTime(code) > 0,
    success: "Код скопирован", failure: "Скопируйте код вручную."});
});
addEventListener("pagehide", () => clearCode());

async function changeEPF(action, values) {
  if (editorStopped) return;
  const previousSource = epfSource;
  cancelFolderChoice("epf-code-file");
  const restoreFocus = action === "epf" && document.activeElement === epfToggle;
  const context = editorContext;
  const origin = document.activeElement;
  epfWorking = true;
  const started = ++overviewEpoch;
  const expert = action === "epf-options";
  const submittedEdit = epfOptionsEdit;
  if (expert) {
    setActionBlock(epfOptionsError, false);
    for (const input of epfOptions.querySelectorAll("input, select")) showFieldError(input, "");
  } else setActionBlock(epfError, false);
  let invalidField;
  renderEPF();
  try {
    const data = await post(action, values);
    const current = started === overviewEpoch;
    const epfReady = data.Overview?.Source === "epf" && data.Overview?.EPF.Ready;
    const epfAnnounced = epfReady && !epfState.Ready && !epfCard.closest("[hidden]");
    if (current && action === "epf") {
      const confirmed = values.enabled === "true" ? epfReady : data.Overview && data.Overview.Source !== "epf";
      if (confirmed && data.Overview.Source !== previousSource) {
        waitForDumpAfterEPF(data.Overview.Source);
        clearActionNotice(epfToggle);
      }
      if (!confirmed) notifyAction("warning", "Смена состояния EPF не подтверждена.");
      else if (!epfAnnounced) {
        const disabled = !data.Overview.Saved && !data.Overview.Applied && !data.Overview.SavedUnavailable
          ? "Подключение EPF выключено. Настройте HTTP-подключение к базе." : "Подключение EPF выключено.";
        notifyAction("success", values.enabled === "true" ? "EPF готов к подключению." : disabled, {key: epfToggle});
      }
    }
    if (current && action === "retry" && !epfAnnounced) {
      notifyAction(epfReady ? "success" : "error", epfReady ? "EPF готов к подключению." : "Не удалось запустить EPF.");
    }
    if (current && data.Overview) {
      overviewEpoch++;
      showOverview(data.Overview);
    }
    if (current && expert && data.EPFOptions) {
      const restarting = values.get("restart") === "true";
      const saved = data.EPFOptions.Revision > Number(values.get("revision"));
      if (!saved) notifyAction("warning", "Сохранение параметров EPF не подтверждено.");
      else if (!restarting) notifyAction("success", "Параметры EPF сохранены.");
      else if (epfReady) notifyAction("success", "EPF перезапущен. Подключите обработку с новым кодом.");
      else notifyAction("warning", "Параметры EPF сохранены. Пока неизвестно, принимает ли служба подключения.");
      showEPFOptions(data.EPFOptions, submittedEdit !== epfOptionsEdit);
    }
    const refreshed = await refreshOverview();
    if (current && data.PairingCode && context === editorContext) {
      if (refreshed && showCode(data.PairingCode)) notifyAction("success", "Код сопряжения EPF готов.", {key: epfCodeButton});
      else notifyAction("warning", "Код сопряжения EPF не показан. Запросите его снова.");
    }
  } catch (failure) {
    clearCode();
    if (started === overviewEpoch) {
      const fieldErrors = expert ? failure.response?.FieldErrors || {} : {};
      for (const [name, message] of Object.entries(fieldErrors)) {
        const input = epfOptions.elements[name];
        if (input && values.get(name) === input.value) {
          showFieldError(input, message);
          invalidField ??= input;
        }
      }
      const target = expert ? epfOptionsError : epfError;
      if (!Object.keys(fieldErrors).length) {
        const message = failure instanceof TypeError
          ? "Действие с EPF не подтверждено. Сверьте состояние EPF перед повтором." : failure.message;
        // Collapse the previous message where it was shown. Move only the new error to its action.
        if (!expert) {
          if (action === "epf" && values.enabled === "false") epfManagement.append(epfError.parentElement);
          else epfAvailability.before(epfError.parentElement);
        }
        setActionBlock(target, true, message);
      }
      if (expert) showEPFOptions(failure.response?.EPFOptions, submittedEdit !== epfOptionsEdit);
      if ((invalidField ?? target).closest("[hidden], details:not([open])")) {
        notifyFailure(failure, expert ? "Не удалось применить параметры EPF." : action === "epf-code"
          ? "Не удалось получить код сопряжения EPF." : "Не удалось изменить состояние EPF.");
      }
    }
    await refreshOverview(expert && !failure.response ? submittedEdit : undefined);
  } finally {
    epfWorking = false;
    renderEPF();
    if (invalidField && context === editorContext) focusFieldError(invalidField, origin);
    if (restoreFocus && context === editorContext && !editorStopped && document.hasFocus() &&
        (document.activeElement === document.body || document.activeElement === epfToggle)) {
      if (!epfError.hidden && !epfToggle.disabled && epfToggle.getClientRects().length) epfToggle.focus({preventScroll: true});
      else focusEPFStep();
    }
  }
}
epfToggle.addEventListener("click", async () => {
  const source = epfSource;
  const revision = form.dataset.sourceRevision;
  const enabled = source === "epf";
  if (enabled || latestOverview?.Applied || (!latestOverview && source === "http" && Number(form.elements.revision.value) > 0)) {
    const accepted = await confirmSource(enabled ? "Выключить EPF?" : "Переключиться на обработку 1С?", enabled
      ? "Сопряжение завершится. Служба вернётся к подключению по HTTP."
      : "Запросы к 1С будут недоступны до сопряжения обработки.");
    if (!accepted || editorStopped) return;
    if (epfToggle.disabled || epfSource !== source || form.dataset.sourceRevision !== revision) {
      notifyAction("warning", "Источник изменился. Сверьте его состояние перед повтором.");
      return;
    }
  }
  clearCode();
  changeEPF("epf", {enabled: String(!enabled)});
});
epfCodeButton.addEventListener("click", () => changeEPF("epf-code", {}));
epfRetry.addEventListener("click", () => changeEPF("retry", {}));
if (epfOptions) {
  const epfInvalid = {
    "epf-listen-port": "Укажите порт EPF от 1 до 65535",
    "epf-code-file": "Укажите полный путь к выделенному файлу кода",
    "epf-name": "Имя начинается со строчной латинской буквы и содержит только буквы, цифры, дефис или подчёркивание",
    "epf-timeout": "Укажите положительное целое число секунд",
    "epf-max-response": "Укажите положительный целый размер ответа",
  };
  epfOptions.addEventListener("input", event => {
    epfOptionsEdit++;
    showFieldError(event.target, "");
    setActionBlock(epfOptionsError, false);
  });
  epfOptions.addEventListener("invalid", event => {
    if (epfInvalid[event.target.id]) showFieldError(event.target, epfInvalid[event.target.id]);
    const details = event.target.closest("details");
    if (details) openDisclosure(details);
  }, true);
  epfOptions.elements.mode.addEventListener("change", toggleEPFFileFields);
  epfOptions.addEventListener("submit", async event => {
    event.preventDefault();
    if (epfOptionsApply.disabled) return;
    const revision = form.dataset.sourceRevision;
    const values = new FormData(epfOptions);
    const restart = epfOptionsApply.value;
    values.set("restart", restart);
    if (restart === "true") {
      const accepted = await confirmSource("Перезапустить EPF?", "Существующее сопряжение завершится. Подключите обработку заново.");
      if (!accepted || editorStopped) return;
      if (epfOptionsApply.disabled || epfOptionsApply.value !== restart || form.dataset.sourceRevision !== revision) {
        notifyAction("warning", "Состояние EPF изменилось. Сверьте его перед повтором.");
        return;
      }
    }
    clearCode();
    changeEPF("epf-options", values);
  });
}
renderEPF();

function updateCheckFacts(node, view) {
  setText("[data-check-result]", view?.Check.Summary ?? "", node);
  node.querySelector("[data-check-result]").dataset.tone = view?.CheckCurrent ? view.Check.Tone : "";
  setText("[data-check-name]", view?.CheckConfiguration ?? "", node);
  node.querySelector("[data-check-name]").parentElement.hidden = !view?.CheckConfiguration;
  setText("[data-check-version]", view?.Check.Version ?? "", node);
  setText("[data-check-timing]", view?.Check.Timing ?? "", node);
}

function updateHistoryVisibility(view) {
  const shown = shownProbe?.check && !hasDraft() && view?.CheckRevision === Number(form.elements.revision.value);
  document.querySelector("#connection-history").hidden = !view?.Saved || view.SavedUnavailable || Boolean(shown);
}

function showConnectionOverview(view) {
  const staleProbe = shownProbe && view && (shownProbe.sourceRevision !== String(view.SourceRevision) ||
    shownProbe.savedRevision !== (view.Saved?.Revision ?? 0) ||
    (shownProbe.check && Object.entries(shownProbe.check).some(([key, value]) => view.Check[key] !== value)));
  if (!view || staleProbe) {
    shownProbe = undefined;
    if (!connectionWorking) showStatus({});
  }
  if (view) {
    form.dataset.source = view.Source;
    form.dataset.sourceRevision = view.SourceRevision;
  }
  const saved = view?.SavedUnavailable ? undefined : view?.Saved;
  const applied = view?.Ready ? view.Applied : undefined;
  const visibleHTTP = view?.Source === "http";
  const note = view?.Source === "offline"
    ? (view?.DumpActive ? "Запросы к базе выключены." : "Выгрузка не подключена. Запросы к базе выключены.")
    : view?.Source === "epf" ? `${view.SourceStatus.Label}. Здесь можно настроить отдельный HTTP-профиль.`
      : view?.SavedUnavailable ? "Сохранённые настройки HTTP недоступны."
        : view?.DumpSelected ? (view.DumpActive ? "Структура и код читаются из выгрузки." : "Выгрузка не подключена.") : "";
  const section = view?.Ready && (view.DumpSelected || view.Source === "offline" ? "dump" : view.Source === "epf" ? "epf" : "");
  setText("#connection-mode-state", note);
  sourceLink.hidden = !section;
  if (section) {
    sourceLink.href = settingsHref(section);
    sourceLink.textContent = section === "dump" ? "Перейти к выгрузке" : "Перейти к обработке 1С";
  }
  modeNote.hidden = !note && !section;
  const appliedFacts = document.querySelector("#connection-applied");
  const savedFacts = document.querySelector("#connection-saved");
  appliedFacts.hidden = !applied;
  savedFacts.hidden = !saved || view.SettingsMatch;
  showProfileIdentity(appliedFacts, applied);
  showProfileIdentity(savedFacts, saved);
  setText("[data-profile-note]", !view?.Ready ? "Служба недоступна." : visibleHTTP
    ? "Служба ещё не применила эти настройки." : "Служба использует другой источник.", savedFacts);
  setText("#connection-history-title", view?.CheckRevision && !view.CheckCurrent
    ? "Предыдущая проверка HTTP" : "Последняя проверка сохранённых настроек");
  updateCheckFacts(document.querySelector("#connection-history"), view);
  updateHistoryVisibility(view);
  renderConnectionButtons();
}

function renderGlobalSourceStatus(view) {
  const status = document.querySelector("#source-status");
  const source = view?.SourceStatus;
  const http = view?.Ready && view.Source === "http" && !view.LocalProject;
  const editingHTTP = http && view.Applied && hasDraft();
  const waitingForProfile = http && !view.Applied && !view.Saved && !view.SavedUnavailable && !view.DumpActive;
  status.hidden = Boolean(waitingForProfile);
  status.dataset.tone = http ? "" : source?.Tone ?? "";
  setText("#source-status-label", editingHTTP ? "Сейчас используется сохранённый HTTP-профиль"
    : http ? `Источник — ${view.SourceLabel}`
      : source?.Label ?? (editorStopped ? "Служба MCP завершена" : "Источник 1С недоступен"));
}

function showOverview(view) {
  latestOverview = view;
  showConnectionOverview(view);
  const ready = view?.Ready === true;
  serviceReady = ready;
  epfSource = view?.Source ?? "";
  epfDumpSelected = Boolean(view?.DumpSelected);
  epfState = view?.EPF ?? {};
  renderEPF();
  const connectionError = document.querySelector("#connection-error");
  const disconnected = !view && !editorStopped;
  if (connectionError.hidden === disconnected) {
    connectionError.hidden = !disconnected;
    connectionError.textContent = disconnected ? disconnectedMessage : "";
  }
  const match = view?.SettingsMatch === true && view.Saved && view.Applied;
  const unknown = "Состояние недоступно";
  const sourceStatus = view?.SourceStatus;
  const sourceLabel = sourceStatus?.Label ?? (editorStopped ? "Служба MCP завершена" : "Источник 1С недоступен");
  renderGlobalSourceStatus(view);
  const dumpSource = document.querySelector("#dump-source");
  if (view && view.Source !== dumpSource.dataset.source) {
    setText("#dump-source-status", "Уточняем состояние…");
  } else {
    const connected = view?.Source === "epf" ? view.EPF?.Paired : sourceStatus?.Tone === "success";
    const mixed = ready && ["epf", "http"].includes(view.Source) && dumpSource.dataset.dumpActive === "true";
    setText("#dump-source-status", mixed && !connected
      ? `${sourceLabel}. Выгрузка доступна.` : sourceLabel);
  }
  showClientEndpoint(view?.Endpoint ?? clients.dataset.endpoint, ready);
  showServiceAddress(ready ? view.Endpoint : "");
  const readyState = document.querySelector("#mcp-ready");
  readyState.dataset.ready = String(ready);
  readyState.textContent = !view ? unknown : ready ? "Готова принимать подключения" : "Недоступна";
  showManualClients(ready ? view.Endpoint : "", view?.Issue);
  setActionBlock(serviceIssue, view?.Issue, view?.Issue ?? "");
  setActionBlock(retry, Boolean(view) && !ready);
  const focusedParameters = document.activeElement?.closest(".profile-parameters");
  setText("#saved-label", match ? "Сохранённое подключение применено" : "Сохранённое подключение через расширение");
  const saved = document.querySelector("#saved-settings");
  if (!view || view.SavedUnavailable) showProfile(saved, null, unknown);
  else showProfile(saved, view.Saved);
  document.querySelector("#applied-group").hidden = !view || view.Source !== "http" || Boolean(match) || !(view.Saved || view.Applied);
  showProfile(document.querySelector("#applied-settings"), view?.Applied, view ? undefined : unknown);
  document.querySelector("#check-group").hidden = !view?.Saved || view.SavedUnavailable;
  setText("#last-probe-label", view?.CheckRevision && !view.CheckCurrent
    ? "Предыдущая проверка HTTP" : "Проверка сохранённого подключения");
  updateCheckFacts(document.querySelector("#last-probe"), view);
  const emptyHTTP = ready && view.Source === "http" && !view.Saved && !view.Applied && !view.SavedUnavailable;
  const serviceSource = emptyHTTP ? sourceLabel : view?.SourceLabel || sourceLabel;
  setText("#service-source-title", emptyHTTP ? "Источник данных" : "Действующий источник");
  setText("#service-source-label", serviceSource);
  document.querySelector("#service-saved-group").hidden = emptyHTTP;
  const serviceState = document.querySelector("#service-source-state");
  serviceState.dataset.tone = sourceStatus?.Tone || "";
  serviceState.hidden = sourceLabel === serviceSource;
  setText("#service-source-state", sourceLabel);
  if (focusedParameters && !focusedParameters.getClientRects().length && document.hasFocus()) {
    document.getElementById("service-title").focus();
  }
  const revision = document.querySelector("#form-revision");
  if (view && !view.SavedUnavailable) {
    const savedRevision = String(view.Saved?.Revision ?? 0);
    revision.hidden = savedRevision === form.elements.revision.value;
    revision.textContent = revision.hidden ? "" : "Сохранённые настройки изменились. Обновите страницу, чтобы их загрузить.";
  }
  showClientSource(view, sourceLabel);
  clientRows.forEach((row, index) => showClientActivity(row, view?.Clients[index]));
  renderFirstChat();
  renderAfterCheck();
  dispatchEvent(new CustomEvent("connection-overview", {detail: view}));
}
const extensionCard = document.querySelector("#extension-install");
const extensionHome = extensionCard.parentElement;
const extensionFollowing = extensionCard.nextSibling;
const extensionBaseType = document.querySelector("#extension-base-type");
const extensionFileFields = document.querySelector("#extension-file-fields");
const extensionServerFields = document.querySelector("#extension-server-fields");
const extensionFolder = document.querySelector("#extension-folder");
const extensionServer = document.querySelector("#extension-server");
const extensionRef = document.querySelector("#extension-ref");
const extensionUser = document.querySelector("#extension-user");
const extensionPassword = document.querySelector("#extension-password");
const extensionDefaultRole = document.querySelector("#extension-default-role");
const extensionInputs = {
  "base-type": extensionBaseType, folder: extensionFolder, server: extensionServer, ref: extensionRef,
  "db-user": extensionUser, "db-password": extensionPassword,
  platform: document.querySelector("#extension-platform-choice"), "platform-version": document.querySelector("#extension-format-version"),
};
const extensionCheck = document.querySelector("#extension-check");
const detectedPlatform = document.querySelector("#extension-detected-platform");
const extensionPreview = document.querySelector("#extension-preview");
const extensionTarget = document.querySelector("#extension-target");
const extensionSummary = document.querySelector("#extension-summary");
const extensionRoleImpact = document.querySelector("#extension-role-impact");
const extensionConfirmation = document.querySelector("#extension-confirmation");
const extensionConfirm = document.querySelector("#extension-confirm");
const extensionNextAction = document.querySelector("#extension-next-action");
const extensionNextCheck = document.querySelector("#extension-next-check");
const extensionReceipt = document.querySelector("#extension-receipt");
const extensionAnnouncement = document.querySelector("#extension-announcement");
let extensionCheckSequence = 0;
let extensionToken = "";
let extensionSelection;
let extensionOwn;
let latestExtensionOperation;
const extensionActionCopy = {
  first: ["Началась установка расширения.", "Расширение установлено."],
  update: ["Началось обновление расширения.", "Расширение обновлено."],
  role: ["Началась настройка основной роли.", "Настройка основной роли применена."],
};

function extensionFields({intent, stripRole}) {
  const fields = {tab: extensionCard.dataset.tab, intent, "strip-default-roles": stripRole ? "on" : ""};
  for (const [name, input] of Object.entries(extensionInputs)) {
    if (!input.matches(":disabled")) fields[name] = input.value;
  }
  return fields;
}

function setExtensionBaseType() {
  const server = extensionBaseType.value === "server";
  updateFeedback(extensionFileFields.closest(".action-panel"), () => {
    extensionFileFields.hidden = server;
    extensionFolder.disabled = editorStopped || server;
    setFolderBusy("extension-folder", extensionFolder.disabled);
    extensionServerFields.hidden = !server;
    extensionServerFields.disabled = editorStopped || !server;
  }, extensionServerFields.hidden === server);
}

function clearExtensionCredentials() {
  extensionUser.value = "";
  extensionPassword.value = "";
}

function invalidateExtensionToken(invalidate) {
  if (!editorStopped && invalidate) post("extension-check", {tab: extensionCard.dataset.tab, invalidate}).catch(() => {});
}

function showExtensionPreview(data, selection) {
  let invalidField;
  for (const [name, input] of Object.entries(extensionInputs)) {
    const message = data.FieldErrors?.[name] ?? "";
    showFieldError(input, message);
    if (message && !invalidField) invalidField = input;
  }
  updateFeedback(extensionPreview.closest(".action-panel"), () => {
    extensionPreview.hidden = Boolean(invalidField);
    extensionTarget.hidden = !data.Address;
    document.querySelector("#extension-target-address").textContent = data.Address ?? "";
    document.querySelector("#extension-platform").textContent = [data.PlatformVersion, data.PlatformPath].filter(Boolean).join(", ");
    document.querySelector("#extension-version").textContent = data.BundledVersion ?? "";
    for (const [group, value, content] of [
      ["extension-installed", "extension-installed-version", data.InstalledVersion],
      ["extension-installed-role", "extension-installed-role-value", data.InstalledRole],
      ["extension-target-role", "extension-target-role-value", data.TargetRole],
    ]) {
      document.getElementById(group).hidden = !content;
      document.getElementById(value).textContent = content ?? "";
    }
    extensionSummary.textContent = invalidField ? "" : data.Summary;
    extensionRoleImpact.hidden = !data.RoleImpact;
    extensionRoleImpact.textContent = data.RoleImpact ?? "";
    extensionToken = data.Confirmation ?? "";
    extensionSelection = extensionToken ? selection : undefined;
    extensionConfirm.textContent = data.ConfirmLabel ?? "";
    extensionConfirmation.hidden = !extensionToken;
    extensionCheck.classList.toggle("button-primary", !extensionToken);
    extensionCheck.classList.toggle("button-secondary", Boolean(extensionToken));
    extensionNextCheck.dataset.intent = data.NextIntent ?? "";
    extensionNextCheck.dataset.stripRole = String(Boolean(data.NextStripRole));
    extensionNextCheck.textContent = data.NextLabel ?? "";
    extensionNextAction.hidden = !data.NextIntent;
  }, !invalidField);
  if (invalidField?.closest("details")) openDisclosure(invalidField.closest("details"));
  return invalidField;
}

function showExtensionError(failure) {
  return showExtensionPreview({FieldErrors: failure.response?.FieldErrors,
    Summary: failure instanceof TypeError ? "Не удалось получить результат. Перед повтором проверьте состояние расширения в базе." : failure.message});
}

function extensionToast(kind, message, key) {
  if (settingsContentVisible(extensionCard)) {
    extensionAnnouncement.replaceChildren(document.createTextNode(message));
    clearActionNotice(key);
    return;
  }
  notifyAction(kind, message, {key});
}

function extensionCheckNotice(kind, fieldErrors, fallback) {
  if (settingsContentVisible(extensionCard)) return;
  const message = Object.values(fieldErrors || {})[0] || fallback;
  notifyAction(kind, message, {key: `extension-check:${message}`});
}

function extensionUnconfirmed() {
  if (!extensionOwn || extensionOwn.warned) return;
  extensionOwn.warned = true;
  extensionToast("warning", "Результат неизвестен. Проверьте состояние расширения в базе.", extensionOwn.key);
}

function observeExtensionOperation(operation) {
  if (!extensionOwn || !operation || operation.Revision < extensionOwn.revision) return;
  if (operation.StartRevision !== extensionOwn.revision) {
    extensionUnconfirmed();
    extensionOwn = undefined;
    return;
  }
  if (operation.Running) return;
  const {key, copy} = extensionOwn;
  if (operation.Applied) extensionToast("success", copy[1], key);
  else if (operation.Unchanged) extensionToast("info", "Изменения расширения не потребовались.", key);
  else extensionToast("error", "Ошибка при работе с расширением. Подробности — в разделе «Установка расширения 1С».", key);
  extensionOwn = undefined;
}

function showExtensionOperation(operation) {
  if (!operation || operation.Revision <= Number(extensionReceipt.dataset.revision ?? 0)) return;
  latestExtensionOperation = operation;
  observeExtensionOperation(operation);
  updateFeedback(extensionReceipt.parentElement, () => {
    extensionReceipt.hidden = false;
    extensionReceipt.dataset.revision = operation.Revision;
    extensionReceipt.dataset.tone = operation.Running ? "" : operation.Applied || operation.Unchanged ? "success" : "error";
    document.querySelector("#extension-receipt-summary").textContent = operation.Summary;
    document.querySelector("#extension-receipt-action").textContent = operation.Action;
    document.querySelector("#extension-receipt-address").textContent = operation.Address;
    document.querySelector("#extension-receipt-next").hidden = !operation.Applied;
  }, true);
}

for (const link of document.querySelectorAll("[data-service-address]")) {
  link.addEventListener("click", event => {
    if (!plainSettingsClick(event)) return;
    event.preventDefault();
    const name = form.elements.name;
    const target = link.dataset.serviceAddress === "choose" && !name.value.trim() ? name : form.elements.base;
    if (!quickStart?.contains(link)) navigateSettings(settingsHref("connection", "#" + target.id), false);
    target.focus({preventScroll: true});
    revealField(target);
  });
}

function invalidateExtensionPreview() {
  const invalidate = extensionToken;
  extensionCheckSequence++;
  extensionToken = "";
  extensionSelection = undefined;
  updateFeedback(extensionPreview.closest(".action-panel"), () => {
    extensionPreview.hidden = true;
    extensionConfirmation.hidden = true;
    extensionNextAction.hidden = true;
  });
  extensionCheck.classList.add("button-primary");
  extensionCheck.classList.remove("button-secondary");
  for (const input of Object.values(extensionInputs)) showFieldError(input, "");
  extensionCheck.disabled = editorStopped;
  invalidateExtensionToken(invalidate);
}
for (const input of [...Object.values(extensionInputs), extensionDefaultRole]) {
  if (input === extensionBaseType) continue;
  input.addEventListener("input", invalidateExtensionPreview);
}
detectedPlatform?.addEventListener("click", () => {
  cancelFolderChoice("extension-platform-choice");
  const input = extensionInputs.platform;
  if (input.value === detectedPlatform.dataset.path) return;
  input.value = detectedPlatform.dataset.path;
  input.dispatchEvent(new Event("input", {bubbles: true}));
});
extensionBaseType.addEventListener("change", () => {
  setExtensionBaseType();
  clearExtensionCredentials();
  invalidateExtensionPreview();
});
setExtensionBaseType();
addEventListener("pagehide", () => { clearExtensionCredentials(); invalidateExtensionPreview(); });
function resetExtensionCredentials() {
  if (!extensionUser.value && !extensionPassword.value) return;
  clearExtensionCredentials();
  invalidateExtensionPreview();
}
addEventListener("settings-section-change", () => {
  if (!settingsContentVisible(extensionCard)) resetExtensionCredentials();
});

async function checkExtension(button, selection) {
  if (editorStopped) return;
  cancelFolderChoice();
  normalizeFields(extensionCard);
  const sequence = ++extensionCheckSequence;
  const context = editorContext;
  const fromCheck = document.activeElement === button;
  let invalidField;
  extensionCheck.disabled = true;
  showExtensionPreview({Summary: "Проверяем выбранную базу…"});
  try {
    const data = await post("extension-check", extensionFields(selection));
    if (sequence === extensionCheckSequence) {
      invalidField = showExtensionPreview(data.ExtensionPreview, selection);
      if (button === extensionCheck && !invalidField && !data.ExtensionPreview.CheckFailed && !extensionTarget.hidden) accentResult(extensionTarget, 160);
      extensionCheckNotice(data.ExtensionPreview.CheckFailed ? "error" : "info", data.ExtensionPreview.FieldErrors,
        data.ExtensionPreview.CheckFailed ? "Не удалось проверить расширение." : "Проверка расширения завершена.");
    } else {
      invalidateExtensionToken(data.ExtensionPreview.Confirmation);
    }
  } catch (failure) {
    if (sequence === extensionCheckSequence) {
      invalidField = showExtensionError(failure);
      extensionCheckNotice(failure.response ? "error" : "warning", failure.response?.FieldErrors, "Не удалось проверить расширение.");
    }
  } finally {
    if (sequence === extensionCheckSequence) {
      extensionCheck.disabled = editorStopped;
      if (!editorStopped && fromCheck && context === editorContext && settingsContentVisible(extensionCard) &&
          (document.activeElement === document.body || document.activeElement === button)) {
        (invalidField ?? (button === extensionNextCheck && extensionToken ? extensionConfirm : extensionCheck)).focus();
      }
    }
  }
}
extensionCheck.addEventListener("click", () => checkExtension(extensionCheck, {intent: "first", stripRole: !extensionDefaultRole.checked}));
extensionNextCheck.addEventListener("click", () => checkExtension(extensionNextCheck, {
  intent: extensionNextCheck.dataset.intent, stripRole: extensionNextCheck.dataset.stripRole === "true",
}));

// Chrome can compute its focus scroll against the short pending preview, before the panel releases its clip.
extensionConfirm.addEventListener("focus", () => revealField(extensionConfirm));
extensionConfirm.addEventListener("click", async () => {
  if (!extensionToken || editorStopped) return;
  cancelFolderChoice();
  const copy = extensionActionCopy[extensionSelection.intent];
  const fields = {...extensionFields(extensionSelection), confirmation: extensionToken};
  const sequence = ++extensionCheckSequence;
  const context = editorContext;
  extensionToken = "";
  extensionSelection = undefined;
  clearExtensionCredentials();
  updateFeedback(extensionPreview.closest(".action-panel"), () => {
    extensionConfirmation.hidden = true;
    extensionPreview.hidden = true;
  });
  try {
    const data = await post("extension-install", fields);
    const operation = data.ExtensionOperation;
    if (data.Started && operation?.StartRevision > 0) {
      const revision = operation.StartRevision;
      extensionOwn = {key: `extension-${revision}`, revision, copy};
      const latest = latestExtensionOperation?.Revision > operation.Revision ? latestExtensionOperation : operation;
      if (latest.Running && latest.StartRevision === revision) extensionToast("info", copy[0], extensionOwn.key);
      showExtensionOperation(operation);
      observeExtensionOperation(latest);
    } else {
      showExtensionOperation(operation);
      notifyAction("warning", data.Started ? "Начало действия с расширением не подтверждено." : "Работа с расширением уже выполняется.");
    }
  } catch (failure) {
    if (sequence === extensionCheckSequence) {
      const error = showExtensionError(failure);
      if (context === editorContext && settingsContentVisible(extensionCard)) error?.focus();
      else notifyFailure(failure, "Не удалось начать действие с расширением.");
    }
  }
});

let overviewEpoch = 0;
async function refreshOverview(epfEditAtResync) {
  if (editorStopped) return false;
  const started = overviewEpoch;
  let view;
  try {
    const response = await fetchEditor("overview", {signal: AbortSignal.timeout(7000)});
    if (response.ok) {
      const data = await response.json();
      if (editorStopped) return false;
      view = data.Overview;
      showExtensionOperation(data.ExtensionOperation);
      if (epfEditAtResync !== undefined) {
        showEPFOptions(data.EPFOptions, epfEditAtResync !== epfOptionsEdit);
      }
      if (shortcutUpdate && data.ShortcutUpdateText) {
        showShortcutUpdate(data.ShortcutUpdateText);
        if (shortcutUpdatePending && data.ShortcutUpdateText !== shortcutUpdatePending) shortcutUpdate.disabled = editorStopped;
      }
    }
  } catch {
    view = null;
  }
  if (started !== overviewEpoch) return false;
  if (!view) extensionUnconfirmed();
  overviewEpoch++;
  showOverview(view);
  return Boolean(view);
}
const overviewLoading = document.querySelector("#overview-loading");
let overviewTimer;
async function pollOverview(initial = false) {
  if (editorStopped) return;
  if (!epfWorking) {
    if (initial) overviewLoading.hidden = false;
    try {
      await refreshOverview();
    } finally {
      if (initial) overviewLoading.hidden = true;
    }
  }
  if (!editorStopped) overviewTimer = setTimeout(pollOverview, 2000);
}
addEventListener("dump-source-changed", () => {
  if (epfWorking) return;
  const source = document.querySelector("#dump-source").dataset.source;
  if (form.dataset.source !== source) {
    form.dataset.source = source;
    latestOverview = undefined;
    showConnectionOverview(undefined);
    renderAfterCheck();
  }
  overviewEpoch++;
  refreshOverview();
});

function showRetryError(message) {
  setActionBlock(retryError, message, message);
}

retry.addEventListener("click", async () => {
  const started = overviewEpoch;
  retry.disabled = true;
  retry.textContent = "Запускаем службу…";
  showRetryError("");
  try {
    const {Overview} = await post("retry", {});
    if (editorStopped) return;
    notifyAction(Overview.Ready ? "success" : "error", Overview.Ready ? "Служба MCP запущена." : "Не удалось запустить службу MCP.", {key: retry});
    if (started === overviewEpoch) {
      overviewEpoch++;
      showOverview(Overview);
    }
  } catch (failure) {
    if (editorStopped) return;
    showRetryError(failure instanceof TypeError ? "Запуск службы не подтверждён. Проверьте её состояние перед повтором." : failure.message);
    notifyFailure(failure, "Не удалось запустить службу MCP.", {key: retry, announced: settingsContentVisible(retryError)});
  } finally {
    retry.textContent = "Повторить запуск";
    retry.disabled = editorStopped;
  }
});

const shortcut = document.querySelector("#create-shortcut");
const shortcutResult = document.querySelector("#shortcut-result");
const shortcutResultText = document.querySelector("#shortcut-result-text");
const shortcutResultPath = document.querySelector("#shortcut-result-path");
const shortcutUpdate = document.querySelector("#shortcut-update");
const shortcutUpdateResult = document.querySelector("#shortcut-update-result");
function showShortcutUpdate(message, allow = false) {
  const panel = allow ? shortcutUpdate.closest(".action-panel") : shortcutUpdateResult.parentElement;
  updateFeedback(panel, () => {
    if (allow) {
      shortcutUpdate.hidden = false;
      shortcutUpdate.disabled = false;
    }
    shortcutUpdateResult.textContent = message;
    shortcutUpdateResult.hidden = !message;
  });
}
let shortcutUpdatePending = "";
shortcutUpdate?.addEventListener("click", async () => {
  shortcutUpdate.disabled = true;
  try {
    const data = await post("shortcut-update", {});
    notifyAction("info", "Проверка обновления ярлыка началась.", {announced: settingsContentVisible(shortcutUpdate)});
    showShortcutUpdate(data.ShortcutUpdateText);
    shortcutUpdatePending = data.ShortcutUpdateText;
  } catch (failure) {
    showShortcutUpdate(failure instanceof TypeError ? "Проверка обновления ярлыка не подтверждена. Сверьте состояние ярлыка перед повтором." : failure.message);
    shortcutUpdate.disabled = editorStopped;
    notifyFailure(failure, "Не удалось начать проверку обновления ярлыка.", {announced: settingsContentVisible(shortcutUpdate)});
  }
});
if (shortcutUpdate?.hasAttribute("data-confirm-opening")) {
  post("shortcut-opened", {}, AbortSignal.timeout(7000)).then(data => {
    if (editorStopped || data.ShortcutUpdateAllowed !== true) return;
    showShortcutUpdate(data.ShortcutUpdateText ?? "", true);
  }).catch(() => {
    // The update remains unavailable when the shortcut opening is unconfirmed.
  });
}
function showShortcutResult(message, path = "") {
  updateFeedback(shortcutResult.parentElement, () => {
    shortcutResult.hidden = false;
    shortcutResultText.textContent = message;
    shortcutResultPath.textContent = path;
  });
}
shortcut?.addEventListener("click", async () => {
  shortcut.disabled = true;
  showShortcutResult("Создаём ярлык…");
  try {
    const data = await post("shortcut", {});
    notifyAction(data.ShortcutLocation ? "success" : "warning", data.ShortcutLocation ? "Ярлык настроек создан." : "Создание ярлыка не подтверждено.",
      {key: shortcut, announced: settingsContentVisible(shortcut)});
    showShortcutResult(data.ShortcutLocation ? "Ярлык для открытия настроек" : "Создание ярлыка не подтверждено.", data.ShortcutLocation ?? "");
  } catch (failure) {
    showShortcutResult(failure instanceof TypeError ? "Создание ярлыка не подтверждено. Проверьте его наличие перед повтором." : failure.message);
    notifyFailure(failure, "Не удалось создать ярлык настроек.", {key: shortcut, announced: settingsContentVisible(shortcut)});
  } finally {
    shortcut.disabled = editorStopped;
  }
});

const codexSwitch = document.querySelector("#codex-switch");
const claudeCutover = document.querySelector("#claude-cutover");
if (claudeCutover) {
  const buttons = [...claudeCutover.querySelectorAll("[data-claude-action]")];
  const result = claudeCutover.querySelector("[data-claude-result]");
  const messages = {
    pending: "Переход не завершён. Прежнее подключение доступно. Перезапустите Claude Code в обычном профиле и запросите в чате сведения о базе через feenlace-1c.",
    "ready-to-retire": "Сведения о базе получены через feenlace-1c. Можно отключить прежнее подключение Marketplace.",
    "verify-new-chat": "Запрос на отключение прежнего подключения принят. Перезапустите Claude Code в обычном профиле и снова запросите в чате сведения о базе через feenlace-1c.",
    complete: "Переход завершён. Для настроек используйте созданный ярлык.",
    cancelled: "",
    existing: "HTTP-подключение уже отвечает. Существующая запись и прежнее подключение Marketplace сохранены.",
  };
  const outcomes = {
    pending: ["info", "Переход Claude Code подготовлен. Проверьте новое подключение."],
    "ready-to-retire": ["info", "Новое подключение Claude Code проверено."],
    "verify-new-chat": ["warning", "Проверьте подключение в новом чате Claude Code."],
    complete: ["success", "Переход Claude Code завершён."],
    cancelled: ["info", "Переход Claude Code отменён."],
    existing: ["info", "Существующее HTTP-подключение Claude Code отвечает."],
  };
  function showClaudeResult(message, state) {
    updateFeedback(claudeCutover.parentElement, () => {
      if (state) showClaudeActions(state);
      result.textContent = message;
      result.hidden = !message;
    });
  }
  function showClaudeActions(state) {
    for (const control of buttons) {
      const action = control.dataset.claudeAction;
      if (action === "prepare") control.hidden = state !== "available" && state !== "cancelled";
      if (action === "complete") control.hidden = state !== "ready-to-retire";
      if (action === "cancel") control.hidden = !["pending", "ready-to-retire", "verify-new-chat", "complete"].includes(state);
    }
  }
  for (const button of buttons) {
    button.addEventListener("click", async () => {
      buttons.forEach(control => { control.disabled = true; });
      showClaudeResult("Проверяем подключение Claude Code…");
      try {
        let {ClaudeCutover: state} = await post("claude-cutover", {action: button.dataset.claudeAction});
        if (state === "ready-to-finish" && !editorStopped) ({ClaudeCutover: state} = await post("claude-cutover", {action: "complete"}));
        notifyAction(...(outcomes[state] ?? ["info", "Переход Claude Code ещё не начат."]),
          {announced: state !== "cancelled" && settingsContentVisible(claudeCutover)});
        showClaudeResult(messages[state] ?? "Переход ещё не начат.", state);
      } catch (failure) {
        const state = failure.response?.ClaudeCutover;
        showClaudeResult(state === "verify-new-chat" ? messages[state]
          : failure instanceof TypeError ? "Действие не подтверждено. Сверьте подключение Claude Code перед повтором." : failure.message, state);
        if (failure.response?.ClaudeCutover === "verify-new-chat") {
          notifyAction(...outcomes["verify-new-chat"], {announced: settingsContentVisible(claudeCutover)});
        } else {
          notifyFailure(failure, "Не удалось выполнить действие Claude Code.", {announced: settingsContentVisible(claudeCutover)});
        }
      } finally {
        buttons.forEach(control => { control.disabled = editorStopped; });
      }
    });
  }
}
const codexSwitchResult = document.querySelector("#codex-switch-result");
codexSwitch?.addEventListener("click", async () => {
  codexSwitch.disabled = true;
  setActionBlock(codexSwitchResult, true, "Проверяем профиль Codex и подключение к базе…");
  try {
    const {Registration} = await post("codex-switch", {endpoint: clients.dataset.endpoint});
    registrationToast("switch", Registration.Outcome, settingsContentVisible(codexSwitch));
    setActionBlock(codexSwitchResult, true, Registration.Message);
  } catch (failure) {
    setActionBlock(codexSwitchResult, true, failure instanceof TypeError ? "Переключение не подтверждено. Сверьте подключение Codex перед повтором." : failure.message);
    notifyFailure(failure, "Не удалось переключить подключение Codex.", {announced: settingsContentVisible(codexSwitch)});
  } finally {
    codexSwitch.disabled = editorStopped;
  }
});

function showStopResult(message, warning) {
  setActionBlock(stopResult, true, message);
  if (!editorStopped) return;
  setActionBlock(document.querySelector("#stop-hint"), false);
  setActionBlock(document.querySelector("#stop-warning"), warning, warning || "");
}

stop.addEventListener("click", async () => {
  if (editorStopped || reconcilingStop) return;
  const confirmed = await confirmSource("Завершить службу MCP?",
    "Клиенты отключатся. Чтобы восстановить связь, снова запустите mcp-1c.",
    {label: "Завершить", danger: true});
  if (!confirmed || editorStopped || reconcilingStop) return;
  reconcilingStop = true;
  overviewEpoch++;
  clearCode();
  cancelFolderChoice();
  // Keep the keyboard in this action when its button becomes disabled, even while the status opens.
  if (settingsContentVisible(stop) && document.hasFocus() &&
      (document.activeElement === stop || document.activeElement === document.body)) {
    stop.closest(".stop-action").focus({preventScroll: true});
  }
  stop.disabled = true;
  showStopResult("Завершаем службу…");
  try {
    const received = await post("stop", {});
    if (received?.Stopped !== true) throw new Error("Не удалось подтвердить остановку. Откройте настройки заново.");
    const warning = received.DiagnosticsWarning;
    confirmEditorStop();
    overviewEpoch++;
    clearTimeout(overviewTimer);
    clearCode();
    clearExtensionCredentials();
    invalidateExtensionPreview();
    lockEditorControls(extensionCard);
    if (epfOptions) lockEditorControls(epfOptions);
    if (startChoices) lockEditorControls(startChoices);
    for (const control of [shortcut, shortcutUpdate, codexSwitch, ...document.querySelectorAll("[data-claude-action]")]) {
      if (control) control.disabled = true;
    }
    showOverview(null);
    document.querySelector("#mcp-ready").textContent = "Служба завершена";
    showStopResult("Служба остановлена. Закройте вкладку и снова запустите mcp-1c, чтобы продолжить.", warning);
    if (!settingsContentVisible(stop)) notifyAction(warning ? "warning" : "success", warning
      ? "Служба завершена. Последнюю запись журнала не удалось подтвердить." : "Служба MCP завершена.");
  } catch (failure) {
    overviewEpoch++;
    if (!failure.response) showOverview(null);
    showStopResult(failure instanceof TypeError ? "Не удалось подтвердить остановку. Откройте настройки заново." : failure.message);
    notifyFailure(failure, "Не удалось завершить службу MCP.", {announced: settingsContentVisible(stop)});
    await refreshOverview();
    stop.disabled = editorStopped;
  } finally {
    reconcilingStop = false;
  }
});

renderStart();
for (const clientForm of clientForms) changeClient(clientForm, "status");
pollOverview(true);
