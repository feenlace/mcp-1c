export function normalizedValue(value, kind) {
  if (kind === "token" || kind === "edges") return value.trim();
  if (kind === "path") {
    const candidate = value.trimStart();
    const absolute = /^(?:\/|[a-zA-Z]:[\\/]|\\\\)/;
    if (absolute.test(candidate)) return candidate;
    const wrapped = /^(['"])([\s\S]*)\1$/.exec(candidate.trimEnd());
    if (wrapped && absolute.test(wrapped[2])) return wrapped[2];
  }
  return value;
}

function normalizeInput(input) {
  if (!input?.dataset?.normalize || input.matches(":disabled")) return;
  const before = input.value;
  const after = normalizedValue(before, input.dataset.normalize);
  if (before === after) return;
  let start, end;
  if (["text", "search", "tel"].includes(input.type)) {
    start = input.selectionStart;
    end = input.selectionEnd;
  }
  input.value = after;
  if (start !== null && start !== undefined) {
    const removed = before.indexOf(after);
    input.setSelectionRange(Math.max(0, start - removed), Math.max(0, end - removed));
  }
  input.dispatchEvent(new Event("input", {bubbles: true}));
}

export function normalizeFields(root) {
  for (const input of root.elements ?? root.querySelectorAll("[data-normalize]")) normalizeInput(input);
}

export function installInputNormalization(doc) {
  doc.addEventListener("paste", event => {
    const input = event.target;
    if (!["token", "edges"].includes(input?.dataset?.normalize) || input.maxLength < 0 || !event.clipboardData ||
        input.selectionStart === null || input.selectionEnd === null) return;
    const before = input.value.slice(0, input.selectionStart);
    const pasted = event.clipboardData.getData("text");
    const combined = before + pasted + input.value.slice(input.selectionEnd);
    const trimmed = normalizedValue(combined, input.dataset.normalize);
    if (combined.length <= input.maxLength || trimmed.length > input.maxLength || combined === trimmed) return;
    const caret = Math.min(trimmed.length, before.length + pasted.length - (combined.length - combined.trimStart().length));
    event.preventDefault();
    input.value = trimmed;
    input.setSelectionRange(Math.max(0, caret), Math.max(0, caret));
    input.dispatchEvent(new Event("input", {bubbles: true}));
  }, true);
  doc.addEventListener("focusout", event => normalizeInput(event.target), true);
  doc.addEventListener("pointerdown", event => {
    const control = event.target?.closest?.("button, input");
    if (control?.type === "submit" && control.form && !control.disabled) normalizeFields(control.form);
  }, true);
  doc.addEventListener("keydown", event => {
    if (event.key === "Enter" && !event.isComposing) normalizeInput(event.target);
  }, true);
  doc.addEventListener("submit", event => normalizeFields(event.target), true);
}

const selectChoices = new WeakMap();
let openChoice;

export function setSelectValue(select, value) {
  select.value = value;
  selectChoices.get(select)?.sync();
}

function selectControl(input) {
  const choice = selectChoices.get(input);
  return choice && !choice.trigger.hidden ? choice.trigger : input;
}

function createSelectChoice(select) {
  const doc = select.ownerDocument;
  const labels = [...select.labels];
  const trigger = doc.createElement("button");
  const value = doc.createElement("span");
  const panel = doc.createElement("div");
  trigger.type = "button";
  trigger.id = `${select.id}-trigger`;
  trigger.className = "form-input select-trigger";
  trigger.dataset.selectTrigger = select.id;
  trigger.hidden = true;
  trigger.setAttribute("role", "combobox");
  trigger.setAttribute("aria-haspopup", "listbox");
  trigger.setAttribute("aria-expanded", "false");
  trigger.setAttribute("aria-labelledby", labels.map((label, index) => {
    label.id ||= `${select.id}-label-${index}`;
    return label.id;
  }).join(" "));
  value.id = `${select.id}-value`;
  trigger.append(value);
  panel.id = `${select.id}-choices`;
  panel.className = "select-panel";
  panel.setAttribute("role", "listbox");
  panel.setAttribute("popover", "manual");
  panel.setAttribute("aria-labelledby", trigger.getAttribute("aria-labelledby"));
  trigger.setAttribute("aria-controls", panel.id);
  trigger.setAttribute("popovertarget", panel.id);
  const items = [...select.options].map((option, index) => {
    const item = doc.createElement("div");
    item.id = `${panel.id}-${index}`;
    item.dataset.index = String(index);
    item.setAttribute("role", "option");
    item.textContent = option.label;
    panel.append(item);
    return item;
  });
  select.after(trigger, panel);

  let openedAt;
  let selected = select.selectedIndex;
  let active = -1;
  let prefix = "";
  let lastTyped = 0;
  const usable = index => items[index] && !select.options[index].disabled && !select.options[index].hidden;
  const available = () => !trigger.hidden && !select.matches(":disabled") && settingsContentVisible(trigger);
  const choice = {select, trigger, panel, sync, close, closeIfMoved, reposition, showNative};

  function setActive(index) {
    items[active]?.removeAttribute("data-active");
    active = index;
    const item = items[index];
    if (!item) {
      trigger.removeAttribute("aria-activedescendant");
      return;
    }
    item.setAttribute("data-active", "");
    trigger.setAttribute("aria-activedescendant", item.id);
    revealActiveOption();
  }

  function revealActiveOption() {
    const item = items[active];
    if (!item) return;
    const optionBox = item.getBoundingClientRect();
    const clip = panel.getBoundingClientRect();
    if (optionBox.top < clip.top + 4) panel.scrollTop += optionBox.top - clip.top - 4;
    else if (optionBox.bottom > clip.bottom - 4) panel.scrollTop += optionBox.bottom - clip.bottom + 4;
  }

  function clearOpenState() {
    if (openChoice !== choice) return;
    openChoice = undefined;
    trigger.setAttribute("aria-expanded", "false");
    setActive(-1);
    prefix = "";
  }

  function close(restoreFocus = false) {
    clearOpenState();
    if (panel.matches(":popover-open")) {
      // Removing a popover from the top layer cuts the exit short in Firefox and WebKit.
      panel.inert = true;
      const fade = available() && panel.getAnimations()[0];
      if (fade) fade.finished.then(() => {
        if (panel.inert && panel.matches(":popover-open")) panel.hidePopover();
      }, () => {});
      else panel.hidePopover();
    }
    if (restoreFocus && available()) trigger.focus({preventScroll: true});
  }

  function closeIfMoved() {
    const box = trigger.getBoundingClientRect();
    if (box.left !== openedAt.left || box.top !== openedAt.top || box.width !== openedAt.width ||
        box.height !== openedAt.height) close();
  }

  function sync() {
    const index = select.selectedIndex;
    const text = select.options[index]?.label || "";
    if (value.textContent !== text) value.textContent = text;
    trigger.disabled = select.matches(":disabled");
    trigger.setAttribute("aria-describedby", [value.id, select.getAttribute("aria-describedby")].filter(Boolean).join(" "));
    if (select.hasAttribute("aria-invalid")) trigger.setAttribute("aria-invalid", select.getAttribute("aria-invalid"));
    else trigger.removeAttribute("aria-invalid");
    items.forEach((item, optionIndex) => {
      const option = select.options[optionIndex];
      item.setAttribute("aria-selected", String(optionIndex === index));
      item.setAttribute("aria-disabled", String(option.disabled));
      if (item.hidden !== option.hidden) item.hidden = option.hidden;
    });
    if (openChoice === choice) {
      if (!available()) close();
      else if (index !== selected || !usable(active)) setActive(usable(index) ? index : items.findIndex((_, i) => usable(i)));
    }
    selected = index;
  }

  function showNative(native) {
    const transferFocus = doc.activeElement === (native ? trigger : select);
    close();
    trigger.hidden = native;
    select.hidden = !native;
    for (const label of labels) label.htmlFor = native ? select.id : trigger.id;
    sync();
    if (transferFocus && !select.matches(":disabled")) (native ? select : trigger).focus({preventScroll: true});
  }

  function reposition() {
    if (!available()) {
      close();
      return false;
    }
    const anchor = trigger.getBoundingClientRect();
    const viewport = window.visualViewport;
    const clip = trigger.closest(".workspace")?.getBoundingClientRect();
    const viewportTop = viewport?.offsetTop ?? 0;
    const top = Math.max(viewportTop, clip?.top ?? viewportTop);
    const viewportBottom = viewportTop + (viewport?.height ?? innerHeight);
    const bottom = Math.min(viewportBottom, clip?.bottom ?? viewportBottom);
    if (anchor.top >= bottom || anchor.bottom <= top) {
      close();
      return false;
    }
    openedAt = anchor;
    const left = viewport?.offsetLeft ?? 0;
    const right = left + (viewport?.width ?? innerWidth);
    const width = Math.min(anchor.width, right - left);
    panel.style.width = `${width}px`;
    panel.style.left = `${Math.max(left, Math.min(anchor.left, right - width))}px`;
    panel.style.maxHeight = "240px";
    const desired = panel.getBoundingClientRect().height;
    const below = bottom - anchor.bottom - 4;
    const above = anchor.top - top - 4;
    const upwards = below < desired && above > below;
    panel.style.maxHeight = `${Math.max(0, Math.min(240, upwards ? above : below))}px`;
    panel.style.top = `${upwards ? anchor.top - 4 - panel.getBoundingClientRect().height : anchor.bottom + 4}px`;
    revealActiveOption();
    return true;
  }

  function open() {
    sync();
    if (!available()) return;
    openChoice?.close();
    trigger.focus({preventScroll: true});
    panel.inert = false;
    if (!panel.matches(":popover-open")) panel.showPopover();
    if (!reposition()) return;
    openChoice = choice;
    trigger.setAttribute("aria-expanded", "true");
    setActive(usable(selected) ? selected : items.findIndex((_, i) => usable(i)));
  }

  function confirm(index) {
    if (!available() || !usable(index)) return;
    const changed = index !== select.selectedIndex;
    close();
    if (changed) {
      select.selectedIndex = index;
      sync();
      select.dispatchEvent(new Event("input", {bubbles: true}));
      select.dispatchEvent(new Event("change", {bubbles: true}));
    }
    if (available()) trigger.focus({preventScroll: true});
  }

  trigger.addEventListener("click", event => {
    event.preventDefault();
    if (openChoice === choice) close(true);
    else open();
  });
  trigger.addEventListener("keydown", event => {
    if (event.isComposing || event.altKey || event.ctrlKey || event.metaKey) return;
    const {key} = event;
    const opened = openChoice === choice;
    if (["ArrowDown", "ArrowUp", "Enter", " "].includes(key)) {
      event.preventDefault();
      if (!opened) open();
      else if (key === "Enter" || key === " ") confirm(active);
      else {
        const step = key === "ArrowDown" ? 1 : -1;
        for (let index = active + step; index >= 0 && index < items.length; index += step) {
          if (!usable(index)) continue;
          setActive(index);
          break;
        }
      }
      return;
    }
    if (!opened) return;
    if (key === "Escape") {
      event.preventDefault();
      close(true);
    } else if (key === "Tab") close();
    else if (key === "Home" || key === "End") {
      event.preventDefault();
      const indexes = items.map((_, index) => index).filter(usable);
      setActive((key === "Home" ? indexes[0] : indexes.at(-1)) ?? -1);
    } else if (key.length === 1) {
      event.preventDefault();
      const letter = key.toLocaleLowerCase();
      const now = performance.now();
      prefix = now - lastTyped < 600 && prefix !== letter ? prefix + letter : letter;
      lastTyped = now;
      for (let offset = 1; offset <= items.length; offset++) {
        const index = (active + offset) % items.length;
        if (!usable(index) || !select.options[index].label.toLocaleLowerCase().startsWith(prefix)) continue;
        setActive(index);
        break;
      }
    }
  });
  panel.addEventListener("beforetoggle", event => {
    if (event.newState === "closed") clearOpenState();
  });
  panel.addEventListener("mousedown", event => {
    if (event.target.closest("[data-index]")) event.preventDefault();
  });
  panel.addEventListener("click", event => {
    const option = event.target.closest("[data-index]");
    if (option) confirm(Number(option.dataset.index));
  });
  select.addEventListener("input", sync);
  select.addEventListener("change", sync);
  select.addEventListener("invalid", event => {
    if (trigger.hidden) return;
    event.preventDefault();
    const origin = doc.activeElement;
    setTimeout(() => focusFieldError(select, origin), 0);
  });
  return choice;
}

export function installSelectChoices(doc) {
  if ((CSS.supports("appearance: base-select") && CSS.supports("selector(::picker(select))") && CSS.supports("overlay: auto")) ||
      !HTMLElement.prototype.showPopover || !HTMLElement.prototype.hidePopover) return;
  const choices = [...doc.querySelectorAll("select.form-input:not([multiple])")].filter(select => select.size <= 1 && select.labels.length)
    .map(select => {
      const choice = createSelectChoice(select);
      selectChoices.set(select, choice);
      return choice;
    });
  const colors = matchMedia("(forced-colors: active)");
  const useSystem = () => choices.forEach(choice => choice.showNative(colors.matches));
  colors.addEventListener("change", useSystem);
  useSystem();
  const observer = new MutationObserver(records => {
    for (const choice of choices) {
      if (records.some(({target}) => target !== choice.trigger &&
          (target.contains(choice.select) || choice.select.contains(target)))) choice.sync();
    }
  });
  observer.observe(doc.body, {subtree: true, attributeFilter: ["disabled", "hidden", "open", "inert"]});
  doc.addEventListener("reset", event => {
    setTimeout(() => choices.filter(choice => choice.select.form === event.target).forEach(choice => choice.sync()), 0);
  });
  for (const event of ["settings-section-change", "start-panel-change", "editor-stopped", "resize", "pagehide"]) {
    addEventListener(event, () => openChoice?.close());
  }
  for (const type of ["pointerdown", "focusin"]) doc.addEventListener(type, event => {
    if (openChoice && !openChoice.trigger.contains(event.target) && !openChoice.panel.contains(event.target)) openChoice.close();
  }, true);
  doc.addEventListener("scroll", () => openChoice?.closeIfMoved(), true);
}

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
  selectChoices.get(input)?.sync();
}

const gridDisclosureBodies = new WeakMap();

export function installDisclosureMotion(document) {
  if ((CSS.supports("interpolate-size: allow-keywords") && CSS.supports("transition-behavior: allow-discrete")) ||
      !CSS.supports("selector(details::details-content)") || !CSS.supports("content-visibility: visible") ||
      !CSS.supports("grid-template-rows: minmax(0, 0fr)") || !("inert" in HTMLElement.prototype)) return;

  // Grid keeps the closing body visible. Native inert controls interaction before the next key event.
  const observer = new MutationObserver(records => {
    for (const {target: details} of records) {
      const body = gridDisclosureBodies.get(details);
      if (!details.open && body.contains(document.activeElement)) details.firstElementChild.focus({preventScroll: true});
      body.inert = !details.open;
    }
  });
  for (const details of document.querySelectorAll("details.disclosure, details#connection-method")) {
    if (details.children.length !== 2 || details.firstElementChild.localName !== "summary") continue;
    const body = details.lastElementChild;
    gridDisclosureBodies.set(details, body);
    body.inert = !details.open;
    details.classList.add("grid-disclosure");
    observer.observe(details, {attributeFilter: ["open"]});
  }
}

export function openDisclosure(details) {
  details.open = true;
  const body = gridDisclosureBodies.get(details);
  if (body) body.inert = false;
}

export function focusFieldError(input, origin) {
  if (!input || input.closest("section[hidden]") || !document.hasFocus() ||
      (origin?.closest?.("details") && !origin.closest("details").open) ||
      (document.activeElement !== origin && document.activeElement !== document.body)) return;
  for (let details = input.closest("details"); details; details = details.parentElement.closest("details")) {
    if (details.open) continue;
    details.classList.add("instant-reveal");
    openDisclosure(details);
    details.getBoundingClientRect();
    details.classList.remove("instant-reveal");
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
  const workspace = first.closest(".workspace");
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
  openChoice?.reposition();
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
    const following = !attention.signal.aborted && visible() && document.hasFocus() && workspace.scrollTop === scrollTop;
    attention.abort();
    if (!following) return;
    if (invalidField) {
      focusFieldError(invalidField, origin);
      return;
    }
    if (document.activeElement === document.body && origin !== document.body) {
      const target = origin.getClientRects().length && !origin.matches(":disabled") ? origin : fallback;
      if (target?.getClientRects().length && !target.matches(":disabled")) target.focus({preventScroll: true});
    }
    revealRange(beginning, result);
    if (fallback && document.activeElement === fallback) revealField(fallback);
  };
}

export function installFieldHelp(document) {
  let active, closing;
  const reduced = matchMedia("(prefers-reduced-motion: reduce)");
  function finishExit() {
    if (!closing) return;
    closing.animation.cancel();
    closing.tip.hidePopover();
    closing = null;
  }
  const view = window.visualViewport;
  function hide() {
    if (!active) return;
    const panel = active;
    const {button, tip, input, animation} = panel;
    active = null;
    if (!input) return tip.hidePopover();
    if (animation && !reduced.matches && animation.currentTime > 0) {
      closing = panel;
      tip.inert = true;
      animation.reverse();
    } else {
      animation?.cancel();
      tip.hidePopover();
    }
    button.setAttribute("aria-expanded", "false");
    button.removeAttribute("aria-describedby");
  }
  function position() {
    if (!active) return;
    const {button, tip, input} = active;
    active.anchor = button.getBoundingClientRect();
    const {left, width} = active.anchor;
    // A wrapped code may be taller than its copy button. Leave all its lines visible.
    const group = button.closest(".epf-code-line")?.parentElement.getBoundingClientRect() || active.anchor;
    const top = group.top;
    const bottom = input ? selectControl(input).getBoundingClientRect().bottom : group.bottom;
    const x = view.offsetLeft, y = view.offsetTop;
    const above = top - y - 20, below = y + view.height - bottom - 20;
    if (input) tip.style.width = Math.min(332, view.width - 24) + "px";
    tip.style.maxHeight = Math.max(above, below) + "px";
    const box = tip.getBoundingClientRect();
    tip.style.left = Math.max(x + 12, Math.min(left + width / 2 - box.width / 2, x + view.width - box.width - 12)) + "px";
    tip.style.top = (above >= box.height || above >= below ? top - box.height - 8 : bottom + 8) + "px";
  }
  for (const button of document.querySelectorAll(".action-icon")) {
    const tip = document.createElement("span");
    tip.className = "hint field-help action-tip";
    tip.textContent = button.getAttribute("aria-label");
    tip.setAttribute("aria-hidden", "true");
    tip.popover = "manual";
    button.append(tip);
    const show = () => {
      if (button.disabled || active?.input || active?.button === button) return;
      hide();
      finishExit();
      active = {button, tip};
      tip.showPopover();
      position();
    };
    const close = () => { if (active?.button === button) hide(); };
    button.addEventListener("pointerenter", show);
    button.addEventListener("focus", show);
    button.addEventListener("pointerleave", () => { if (!button.matches(":focus-visible")) close(); });
    button.addEventListener("blur", close);
    button.addEventListener("click", close);
  }
  for (const input of document.querySelectorAll("[data-help]")) {
    const label = input.labels[0];
    const caption = document.createElement("div");
    const button = document.createElement("button");
    const tip = document.createElement("span");
    caption.className = "field-caption";
    label.before(caption);
    caption.append(label, button, tip);
    tip.className = "hint field-help";
    tip.id = input.id + "-help";
    tip.textContent = input.dataset.help;
    tip.popover = "manual";
    // Keep pointer focus inside the popover when selecting text in a modal dialog.
    tip.tabIndex = -1;
    tip.setAttribute("role", "tooltip");
    button.type = "button";
    button.className = "help-trigger";
    button.textContent = "?";
    button.setAttribute("aria-label", "Пояснение к полю «" + label.textContent + "»");
    button.setAttribute("aria-controls", tip.id);
    button.setAttribute("aria-expanded", "false");
    button.addEventListener("click", () => {
      const current = active?.button === button;
      hide();
      if (current) return;
      button.setAttribute("aria-expanded", "true");
      button.setAttribute("aria-describedby", tip.id);
      tip.inert = false;
      if (closing?.tip === tip && !reduced.matches) {
        active = closing;
        closing = null;
        active.animation.reverse();
      } else {
        finishExit();
        active = {button, tip, input};
        tip.showPopover();
        if (!reduced.matches) {
          const panel = active;
          panel.animation = tip.animate([
            {opacity: 0, transform: "translateY(3px)"},
            {opacity: 1, transform: "translateY(0)"}
          ], {duration: 160, easing: "ease-out", fill: "both"});
          panel.animation.onfinish = () => { if (closing === panel) finishExit(); };
        }
      }
      position();
    });
  }
  document.addEventListener("keydown", event => {
    if (!active || event.key !== "Escape") return;
    event.preventDefault();
    event.stopPropagation();
    const {button, input} = active;
    hide();
    if (input) button.focus({preventScroll: true});
  }, true);
  for (const type of ["click", "focusin"]) document.addEventListener(type, event => {
    if (active && event.target !== active.button && !active.tip.contains(event.target)) hide();
  }, true);
  document.addEventListener("scroll", event => {
    if (!active || event.target === active.tip) return;
    const {left, top} = active.button.getBoundingClientRect();
    if (left === active.anchor.left && top === active.anchor.top) return;
    if (!active.input && active.button.matches(":focus-visible")) position();
    else hide();
  }, true);
  view.addEventListener("resize", position);
  function dismiss() {
    hide();
    finishExit();
  }
  reduced.addEventListener("change", () => {
    if (!reduced.matches) return;
    active?.animation?.finish();
    finishExit();
  });
  window.addEventListener("settings-section-change", dismiss);
  window.addEventListener("start-panel-change", dismiss);
}

export function confirmSource(title, note, {label = "Продолжить", danger = false} = {}) {
  const dialog = document.querySelector("#source-confirmation");
  if (dialog.open) return Promise.resolve(false);
  dialog.querySelector("h3").textContent = title;
  dialog.querySelector("p").textContent = note;
  const accept = dialog.querySelector('[value="confirm"]');
  accept.textContent = label;
  accept.classList.toggle("button-primary", !danger);
  accept.classList.toggle("button-danger", danger);
  dialog.returnValue = "cancel";
  dialog.showModal();
  return new Promise(resolve => {
    dialog.addEventListener("close", () => resolve(dialog.returnValue === "confirm"), {once: true});
  });
}
