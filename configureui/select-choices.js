const selectChoices = new WeakMap();
let openChoice;

export function setSelectValue(select, value) {
  if (select.multiple && Array.isArray(value)) {
    for (const option of select.options) option.selected = value.includes(option.value);
  } else select.value = value;
  syncSelectChoice(select);
}

export function closeSelectChoices() {
  openChoice?.close();
}

export function repositionSelectChoices() {
  openChoice?.reposition();
}

export function syncSelectChoice(select) {
  selectChoices.get(select)?.sync();
}

export function selectControl(input) {
  const choice = selectChoices.get(input);
  return choice && !choice.trigger.hidden ? choice.trigger : input;
}

function createSelectChoice(select, onInvalid) {
  const doc = select.ownerDocument;
  const multiple = select.multiple;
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
  if (multiple) panel.setAttribute("aria-multiselectable", "true");
  panel.setAttribute("popover", "manual");
  panel.setAttribute("aria-labelledby", trigger.getAttribute("aria-labelledby"));
  trigger.setAttribute("aria-controls", panel.id);
  trigger.setAttribute("popovertarget", panel.id);
  let items = [];
  let optionSignature;
  select.after(trigger, panel);

  let openedAt;
  let selected = select.selectedIndex;
  let active = -1;
  let prefix = "";
  let lastTyped = 0;
  const usable = index => items[index] && !select.options[index].disabled && !select.options[index].hidden;
  const available = () => !trigger.hidden && !select.matches(":disabled") && !trigger.closest("[hidden], [inert], details:not([open]), dialog:not([open])");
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

  function synchronizeOptions() {
    const options = [...select.options];
    const signature = JSON.stringify(options.map(({value, label, disabled, hidden}) => [value, label, disabled, hidden]));
    if (signature === optionSignature) return;

    close();
    optionSignature = signature;
    items = options.map((option, index) => {
      const item = doc.createElement("div");
      item.id = `${panel.id}-${index}`;
      item.dataset.index = String(index);
      item.setAttribute("role", "option");
      item.textContent = option.label;
      return item;
    });
    panel.replaceChildren(...items);
  }

  function sync() {
    synchronizeOptions();
    const index = select.selectedIndex;
    let text = select.options[index]?.label || "";
    if (multiple) {
      const codes = Array.from(select.selectedOptions, option => option.value);
      text = codes.slice(0, 2).join(", ") || select.dataset.multiselect;
      if (codes.length > 2) text += " +" + (codes.length - 2);
    }
    if (value.textContent !== text) value.textContent = text;
    trigger.disabled = select.matches(":disabled");
    trigger.setAttribute("aria-describedby", [value.id, select.getAttribute("aria-describedby")].filter(Boolean).join(" "));
    if (select.hasAttribute("aria-invalid")) trigger.setAttribute("aria-invalid", select.getAttribute("aria-invalid"));
    else trigger.removeAttribute("aria-invalid");
    items.forEach((item, optionIndex) => {
      const option = select.options[optionIndex];
      item.setAttribute("aria-selected", String(option.selected));
      item.setAttribute("aria-disabled", String(option.disabled));
      if (item.hidden !== option.hidden) item.hidden = option.hidden;
    });
    if (openChoice === choice) {
      if (!available()) close();
      else if ((!multiple && index !== selected) || !usable(active)) setActive(usable(index) ? index : items.findIndex((_, i) => usable(i)));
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
    const clip = trigger.closest("dialog, .workspace")?.getBoundingClientRect();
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
    const changed = multiple || index !== select.selectedIndex;
    if (multiple) {
      const option = select.options[index];
      option.selected = !option.selected;
      setActive(index);
    } else {
      close();
      if (changed) select.selectedIndex = index;
    }
    if (changed) {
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
    setTimeout(() => {
      if (onInvalid) onInvalid(select, origin);
      else if (available()) trigger.focus();
    }, 0);
  });
  return choice;
}

export function installSelectChoices(doc, {onInvalid, signal} = {}) {
  if (!HTMLElement.prototype.showPopover || !HTMLElement.prototype.hidePopover) return;
  const nativePicker = CSS.supports("appearance: base-select") && CSS.supports("selector(::picker(select))") && CSS.supports("overlay: auto");
  const choices = [...doc.querySelectorAll("select.form-input")].filter(select =>
    select.labels.length && (select.multiple ? select.hasAttribute("data-multiselect") : !nativePicker && select.size <= 1))
    .map(select => {
      const choice = createSelectChoice(select, onInvalid);
      selectChoices.set(select, choice);
      return choice;
    });
  if (!choices.length) return;
  const colors = matchMedia("(forced-colors: active)");
  const useSystem = () => choices.forEach(choice => choice.showNative(colors.matches));
  colors.addEventListener("change", useSystem, {signal});
  useSystem();
  const observer = new MutationObserver(records => {
    for (const choice of choices) {
      // Moving a form into another panel invalidates the previous anchor.
      if (records.some(({removedNodes}) => [...removedNodes].some(node => node.contains(choice.select)))) {
        choice.close();
      }
      if (records.some(({target, type}) => choice.select.contains(target) ||
          (type === "attributes" && target.contains(choice.select)))) choice.sync();
    }
  });
  signal?.addEventListener("abort", () => {
    closeSelectChoices();
    observer.disconnect();
  });
  observer.observe(doc.body, {
    subtree: true, childList: true, characterData: true,
    attributeFilter: ["disabled", "hidden", "open", "inert", "value", "label", "selected", "aria-describedby", "aria-invalid"],
  });
  doc.addEventListener("reset", event => {
    setTimeout(() => choices.filter(choice => choice.select.form === event.target).forEach(choice => choice.sync()), 0);
  });
  for (const event of ["settings-section-change", "start-panel-change", "editor-stopped", "resize", "pagehide"]) {
    addEventListener(event, closeSelectChoices);
  }
  for (const type of ["pointerdown", "focusin"]) doc.addEventListener(type, event => {
    if (openChoice && !openChoice.trigger.contains(event.target) && !openChoice.panel.contains(event.target)) openChoice.close();
  }, true);
  doc.addEventListener("scroll", () => openChoice?.closeIfMoved(), true);
}
