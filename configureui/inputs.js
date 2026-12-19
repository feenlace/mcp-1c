import {openDisclosure} from "./ui.js";
import {repositionSelectChoices, selectControl, syncSelectChoice} from "./select-choices.js";
export {installSelectChoices, setSelectValue} from "./select-choices.js";

export function showFieldError(input, message) {
  const note = input?.ownerDocument.getElementById(`${input.id}-error`);
  if (!note) return;
  const descriptions = (input.getAttribute("aria-describedby") || "").split(/\s+/)
    .filter(id => id && id !== note.id);
  note.textContent = message;
  note.hidden = !message;
  if (message) {
    input.setAttribute("aria-invalid", "true");
    descriptions.push(note.id);
  } else {
    input.removeAttribute("aria-invalid");
  }
  if (descriptions.length) input.setAttribute("aria-describedby", descriptions.join(" "));
  else input.removeAttribute("aria-describedby");
  syncSelectChoice(input);
}

export {openDisclosure};

export function focusFieldError(input, origin) {
  if (!input || input.closest("section[hidden]") || !document.hasFocus() ||
      (origin?.closest?.("details") && !origin.closest("details").open) ||
      (document.activeElement !== origin && document.activeElement !== document.body)) return;
  for (let details = input.closest("details"); details; details = details.parentElement.closest("details")) {
    if (details.open) continue;
    openDisclosure(details);
  }
  const control = selectControl(input);
  if (input.matches(":disabled") || !control.getClientRects().length) return;
  if (document.activeElement === control) {
    const message = input.ownerDocument.getElementById(`${input.id}-error`)?.textContent;
    const region = input.ownerDocument.querySelector?.("#field-announcement");
    if (message && region) region.replaceChildren(message);
  } else {
    control.focus({preventScroll: true});
  }
  if (control.closest(".workspace")) revealField(input);
}

// Reveal the smallest range inside the work area, even when the visual viewport is smaller.
export function revealRange(first, last = first) {
  const workspace = first.closest("dialog, .workspace");
  if (!workspace) return;
  const viewport = window.visualViewport;
  const bounds = workspace.getBoundingClientRect();
  const topPadding = Number.parseFloat(getComputedStyle(workspace).scrollPaddingTop) || 8;
  const top = Math.max(bounds.top, viewport?.offsetTop ?? 0) + topPadding;
  const bottom = Math.min(bounds.bottom, (viewport?.offsetTop ?? 0) + (viewport?.height ?? innerHeight)) - 8;
  const start = first.getBoundingClientRect().top;
  const tail = last.getBoundingClientRect();
  const end = tail.bottom - start <= bottom - top ? tail.bottom : Math.min(tail.bottom, tail.top + 52, start + bottom - top);
  if (start < top) workspace.scrollTop += start - top;
  else if (end > bottom) workspace.scrollTop += end - bottom;
}

export function updateWorkspaceLayout(workspace, previous, current, contentTop, desktop) {
  const shift = current.top - previous.top;
  const focused = workspace.ownerDocument.activeElement;
  const active = focused?.closest("select") ?? focused;
  const initialScroll = workspace.scrollTop;
  let focusedWasVisible = false;
  if (current.height < previous.height && active && workspace.contains(active) && active.getClientRects().length) {
    const box = active.getBoundingClientRect();
    const previousTop = previous.top + (Number.parseFloat(getComputedStyle(workspace).scrollPaddingTop) || 8);
    focusedWasVisible = box.bottom - shift > previousTop && box.top - shift < previous.bottom;
  }
  // Keep the beginning of a desktop page visible when focus is elsewhere.
  const keepStart = desktop && !initialScroll && !focusedWasVisible;
  if (!keepStart && shift && previous.width === current.width && previous.bottom === current.bottom) {
    // The browser may already have clamped scrollTop while the notice was closing.
    workspace.scrollTop = current.top - contentTop;
  }
  if (focusedWasVisible) revealRange(active);
  if (workspace.scrollTop !== initialScroll) {
    workspace.dispatchEvent(new CustomEvent("workspace-focus-scroll", {detail: initialScroll}));
  }
  repositionSelectChoices();
}

export function revealField(input) {
  const control = selectControl(input);
  const label = control.labels?.[0] ?? control;
  const described = (input.getAttribute("aria-describedby") ?? "").split(/\s+/)
    .map(id => input.ownerDocument.getElementById(id)).filter(node => node?.getClientRects().length);
  const last = described.reduce((end, node) => node.getBoundingClientRect().bottom > end.getBoundingClientRect().bottom ? node : end, control);
  revealRange(label, last);
}

export function settingsContentVisible(element) {
  return !element.closest("[hidden], details:not([open])");
}

export function followAction(origin, beginning, result) {
  const workspace = beginning.closest(".workspace");
  const visible = () => settingsContentVisible(beginning);
  if (!visible()) return () => {};
  revealRange(beginning, result);
  let scrollTop = workspace.scrollTop;
  const attention = new AbortController();
  const leave = event => {
    if (event.type !== "focusin" || event.target !== origin) attention.abort();
  };
  const options = {signal: attention.signal};
  document.addEventListener("focusin", leave, options);
  workspace.addEventListener("workspace-focus-scroll", event => {
    if (event.detail === scrollTop) scrollTop = workspace.scrollTop;
  }, options);
  workspace.addEventListener("wheel", leave, {...options, passive: true});
  workspace.addEventListener("touchmove", leave, {...options, passive: true});
  window.addEventListener("settings-section-change", leave, options);
  window.addEventListener("blur", leave, options);
  return (invalidField, fallback) => {
    const following = () => !attention.signal.aborted && visible() && document.hasFocus() && workspace.scrollTop === scrollTop;
    if (!following()) return attention.abort();
    if (invalidField) {
      attention.abort();
      focusFieldError(invalidField, origin);
      return;
    }
    if (document.activeElement === document.body && origin !== document.body) {
      const target = origin.getClientRects().length && !origin.matches(":disabled") ? origin : fallback;
      if (target?.getClientRects().length && !target.matches(":disabled")) target.focus({preventScroll: true});
    }
    const follow = () => {
      revealRange(beginning, result);
      if (fallback && document.activeElement === fallback) revealField(fallback);
      scrollTop = workspace.scrollTop;
      if (beginning.classList.contains("resizing")) requestAnimationFrame(() => {
        if (following()) follow();
        else attention.abort();
      });
      else attention.abort();
    };
    follow();
  };
}

const reduceMotion = matchMedia("(prefers-reduced-motion: reduce)");
let stepAnimation;

export function stopStepMotion() {
  stepAnimation?.cancel();
  stepAnimation = undefined;
}

export function installWorkspace(document, signal) {
  const workspace = document.querySelector(".workspace");
  const quickStart = workspace.querySelector(".b-layout");
  if (quickStart) {
    reduceMotion.addEventListener("change", stopStepMotion, {signal});
    window.addEventListener("settings-section-change", ({detail}) => {
      if (detail.section !== quickStart) stopStepMotion();
    }, {signal});
  }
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
  const layout = new ResizeObserver(() => {
    if (signal?.aborted) return;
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
  });
  layout.observe(workspace);
  const progress = quickStart?.querySelector(".b-progress");
  const offset = progress && new ResizeObserver(() => refreshStartOffset(progress));
  offset?.observe(progress);
  signal?.addEventListener("abort", () => {
    stopStepMotion();
    layout.disconnect();
    offset?.disconnect();
    const dialog = document.querySelector("#source-confirmation");
    pendingConfirmations.get(dialog)?.cancel();
  });
  return workspace;
}

function refreshStartOffset(progress) {
  const pinned = !progress.closest("[hidden]") && getComputedStyle(progress).position === "sticky";
  progress.closest(".workspace").style.setProperty("--start-progress-height", `${pinned ? progress.offsetHeight : 0}px`);
}

export function renderSetupSteps(startSheet, startStep, available) {
  startSheet.querySelectorAll(".visit-step").forEach((button, index) => {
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
  const active = !startSheet.closest("[hidden]");
  if (!active || Number(startSheet.dataset.step) !== startStep) {
    stopStepMotion();
    startSheet.dataset.step = startStep;
    if (active && !reduceMotion.matches) {
      stepAnimation = startSheet.querySelector(".b-task").animate([
        {opacity: 0.4, transform: "translateY(4px)"}, {opacity: 1, transform: "none"},
      ], {duration: 155, easing: "ease-out"});
    }
  }
  refreshStartOffset(startSheet.querySelector(".b-progress"));
}

export function manualClientJSON(name, server, section = "mcpServers") {
  const entries = {[name]: server};
  return JSON.stringify(section === "mcp.servers" ? {mcp: {servers: entries}} : {[section]: entries}, null, 2);
}

export function renderManualClientEntry(name, preset) {
  const entry = document.getElementById("mcp-entry");
  const copy = document.getElementById("mcp-copy");
  entry.hidden = !preset;
  entry.textContent = preset?.entry || "";
  copy.textContent = preset ? "Скопировать запись" : "Скопировать адрес";
  document.querySelector("#mcp-name").hidden = !preset;
  const merge = preset?.section && `В существующем файле добавьте только запись ${name} в раздел ${preset.section}. Сохраните другие записи и комментарии.`;
  for (const [id, text] of [["mcp-destination", preset?.destination], ["mcp-merge", merge], ["mcp-verify", preset?.verify]]) {
    const node = document.getElementById(id);
    node.hidden = !text;
    node.textContent = text || "";
  }
}

const pendingConfirmations = new WeakMap();
export async function confirmSource(title, note, {label = "Продолжить", danger = false} = {}) {
  const dialog = document.querySelector("#source-confirmation");
  // Escape clears open before the previous close event has reached its listener.
  const previous = pendingConfirmations.get(dialog);
  if (!dialog.open && previous) await previous.result;
  if (dialog.open || !dialog.isConnected || previous?.cancelled) return false;
  dialog.querySelector("h3").textContent = title;
  dialog.querySelector("p").textContent = note;
  const accept = dialog.querySelector('[value="confirm"]');
  accept.textContent = label;
  accept.classList.toggle("button-primary", !danger);
  accept.classList.toggle("button-danger", danger);
  dialog.returnValue = "cancel";
  dialog.showModal();
  const pending = {};
  pending.result = new Promise(resolve => {
    function close() {
      pendingConfirmations.delete(dialog);
      resolve(!pending.cancelled && dialog.returnValue === "confirm");
    }
    pending.cancel = () => {
      pending.cancelled = true;
      dialog.removeEventListener("close", close);
      if (dialog.open) dialog.close("cancel");
      close();
    };
    dialog.addEventListener("close", close, {once:true});
  });
  pendingConfirmations.set(dialog, pending);
  return pending.result;
}
