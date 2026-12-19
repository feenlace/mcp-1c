const disconnectedMessage = "Окно потеряло связь со службой. Откройте настройки заново.";
export let editorStopped = false;
let currentUI;
export let refreshToastLayout, notifyAction, clearActionNotice, copyDisplayed, installServiceAddress,
  notifyFailure, notifyInvalidForm, fragmentID, settingsHref, plainSettingsClick, openDisclosure,
  navigateSettings, confirmEditorStop, lockEditorControls, createSwitch;

export function installUI() {
  const root = document.documentElement;
  if (currentUI?.root === root) return currentUI;
  if (currentUI) {
    throw new TypeError("Запрос к настройкам недоступен.");
  }
  const controller = new AbortController();
  const ui = bindUI(root, controller.signal);
  ({refreshToastLayout, notifyAction, clearActionNotice, copyDisplayed, installServiceAddress,
    notifyFailure, notifyInvalidForm, fragmentID, settingsHref, plainSettingsClick, openDisclosure,
    navigateSettings, confirmEditorStop, lockEditorControls, createSwitch} = ui);
  return currentUI = {root, fetchEditor:ui.fetchEditor, post:ui.post, signal:controller.signal, finish:() => controller.abort()};
}

function bindUI(root, signal) {
const active = () => !signal.aborted && root === document.documentElement;
const theme = document.querySelector("#theme");
const csrf = document.querySelector('meta[name="csrf-token"]').content;
const systemTheme = matchMedia("(prefers-color-scheme: dark)");
let chosenTheme = document.documentElement.dataset.theme;

function createSwitch() {
  const input = document.createElement("input");
  input.type = "checkbox";
  input.setAttribute("role", "switch");
  return input;
}

const toastHost = document.getElementById("action-toasts");
const toastCounter = toastHost?.querySelector("#toast-queue-count");
const toastList = toastHost?.querySelector("#toast-list") ?? toastHost;
const counterReserve = toastCounter ? parseFloat(getComputedStyle(toastCounter).height) + parseFloat(getComputedStyle(toastHost).rowGap) : 0;
const minimumToastHeight = 40;
const shownToasts = [];
const toastQueue = [];
const motion = matchMedia("(prefers-reduced-motion: no-preference)");
const narrow = matchMedia("(max-width: 760px)");
let nextToastOrder = 0;
let toastBudget = 0;
let toastAnimation;

const urgent = kind => kind === "error" || kind === "warning";
const toastExpanded = () => toastCounter?.getAttribute("aria-expanded") === "true";
const compactToastLimit = () => narrow.matches ? 2 : 3;

function renderToastControl(overflow) {
  if (!toastCounter) return;
  const expanded = toastExpanded();
  toastCounter.hidden = !expanded && !overflow;
  if (toastCounter.hidden) return;
  const count = `${shownToasts.length} из ${shownToasts.length + toastQueue.length}`;
  toastCounter.textContent = expanded ? "Свернуть" : count;
  toastCounter.setAttribute("aria-label", expanded ? "Свернуть уведомления" : `${count} уведомлений. Показать очередь`);
}

function pauseToast(item) {
  clearTimeout(item.timer);
  item.timer = undefined;
  if (item.deadline) item.remaining = Math.max(0, item.deadline - performance.now());
  item.deadline = 0;
}

function updateToastTimer(item) {
  pauseToast(item);
  if (toastExpanded() || !item.node.isConnected || item.closing || item.node.matches(":hover") || item.node.contains(document.activeElement)) return;
  item.deadline = performance.now() + item.remaining;
  const timer = setTimeout(() => {
    if (item.timer === timer) closeToast(item);
  }, item.remaining);
  item.timer = timer;
}

function focusAfterToast(index, trigger, scrollToTrigger = false) {
  const neighbor = shownToasts.slice(index).find(item => !item.closing) ?? shownToasts.slice(0, index).reverse().find(item => !item.closing);
  if (neighbor) neighbor.button.focus({preventScroll: !toastExpanded()});
  else if (trigger !== document.body && trigger?.getClientRects().length && !trigger.matches(":disabled")) {
    trigger.focus({preventScroll: !scrollToTrigger});
  } else {
    document.querySelector("main > section:not([hidden]) h1")?.focus({preventScroll: !scrollToTrigger});
  }
}

function detachToast(item) {
  pauseToast(item);
  clearTimeout(item.exitTimer);
  item.move?.cancel();
  const index = shownToasts.indexOf(item);
  shownToasts.splice(index, 1);
  item.node.remove();
  delete item.node.dataset.shown;
  item.announcement?.remove();
  return index;
}

function closeToast(item, scrollToTrigger = false) {
  if (!shownToasts.includes(item) || item.closing) return;
  pauseToast(item);
  item.closing = true;
  const finish = () => changeToasts(() => {
    const focused = item.node.contains(document.activeElement);
    const index = detachToast(item);
    fillToasts();
    if (focused) focusAfterToast(index, item.trigger, scrollToTrigger);
  });
  if (motion.matches) {
    if (item.node.contains(document.activeElement)) focusAfterToast(shownToasts.indexOf(item), item.trigger, scrollToTrigger);
    item.node.inert = true;
    item.node.dataset.closing = "true";
    item.exitTimer = setTimeout(finish, 150);
  } else {
    finish();
  }
}

function addCloseIcon(button) {
  const ns = "http://www.w3.org/2000/svg";
  const icon = document.createElementNS(ns, "svg");
  icon.setAttribute("width", "16");
  icon.setAttribute("height", "16");
  icon.setAttribute("aria-hidden", "true");
  const cross = document.createElementNS(ns, "path");
  cross.setAttribute("d", "M4 4L12 12M12 4L4 12");
  cross.setAttribute("stroke", "currentColor");
  cross.setAttribute("stroke-width", "2.25");
  cross.setAttribute("stroke-linecap", "round");
  icon.append(cross);
  button.append(icon);
}

document.querySelectorAll("button[data-close-icon]").forEach(addCloseIcon);

function makeToast(item) {
  const node = document.createElement("div");
  node.className = "action-toast";
  node.dataset.kind = item.kind;
  const text = document.createElement("span");
  text.textContent = item.text;
  const button = document.createElement("button");
  button.type = "button";
  button.className = "toast-dismiss";
  button.dataset.closeIcon = "";
  button.setAttribute("aria-label", "Закрыть уведомление");
  addCloseIcon(button);
  node.append(text, button);
  item.node = node;
  item.button = button;
  const updateTimer = () => updateToastTimer(item);
  button.addEventListener("click", event => closeToast(item, event.isTrusted && event.detail === 0));
  for (const event of ["pointerenter", "pointerleave", "focusin"]) node.addEventListener(event, updateTimer);
  node.addEventListener("focusout", () => queueMicrotask(updateTimer));
}

function showToast(item) {
  if (!item.node) makeToast(item);
  let index = 0;
  while (index < shownToasts.length && shownToasts[index].order > item.order) index++;
  toastList.insertBefore(item.node, shownToasts[index]?.node ?? null);
  shownToasts.splice(index, 0, item);
  if (motion.matches) item.node.dataset.shown = "true";
}

// Measure only cards that survive an action. The list still owns sorting, focus and reading time.
function changeToasts(render) {
  if (!motion.matches) return render();
  const before = new Map(shownToasts.map(item => [item, item.node.getBoundingClientRect().top]));
  for (const item of shownToasts) item.move?.cancel();
  const inFlow = toastList !== toastHost && getComputedStyle(toastHost).position !== "fixed";
  if (inFlow && !toastExpanded()) updateFeedback(toastHost, render);
  else render();
  const shifts = shownToasts.map(item => before.has(item) ? before.get(item) - item.node.getBoundingClientRect().top : 0);
  const timing = {duration: inFlow ? 220 : 180, easing: inFlow ? "ease" : "ease-out"};
  shownToasts.forEach((item, index) => {
    const delta = shifts[index];
    // Consecutive arrivals can move a card while its neighbors are still making room.
    // Clip only their relative travel, on the same timeline as the card itself.
    const top = Math.max(0, (shifts[index - 1] ?? 0) - Math.max(delta, 0));
    const bottom = Math.max(0, Math.min(delta, 0) - (shifts[index + 1] ?? 0));
    const frames = {};
    if (Math.abs(delta) > .5) frames.translate = [`0 ${delta}px`, "none"];
    if (top || bottom) frames.clipPath = [`inset(${top}px 0 ${bottom}px)`, "inset(0)"];
    if (frames.translate || frames.clipPath) item.move = item.node.animate(frames, timing);
  });
}

function fitShownToasts(height) {
  toastHost.style.setProperty("--toast-budget", `${height}px`);
  if (toastExpanded()) return;
  let focus;
  const active = document.activeElement;
  while (shownToasts.length && (shownToasts.length > compactToastLimit() || toastList.getBoundingClientRect().height > height)) {
    const oldest = shownToasts.at(-1);
    // Keep the focused close button when there is room for it below the newest toast.
    const item = shownToasts.length > 2 && oldest.node.contains(active) ? shownToasts.at(-2) : oldest;
    const focused = item.node.contains(active);
    const index = detachToast(item);
    if (!item.closing) toastQueue.unshift(item);
    if (focused) focus = {item, index};
  }
  return focus;
}

function announceVisibleToasts() {
  // Measuring an empty list between two notices can clamp the workspace before the next frame.
  if (!shownToasts.length) return;
  const expanded = toastExpanded();
  const top = toastList.scrollTop;
  const bottom = top + toastList.clientHeight;
  for (const item of shownToasts) {
    if (item.announced || item.closing) continue;
    if (expanded) {
      const rowTop = item.node.offsetTop;
      const visible = Math.min(bottom, rowTop + item.node.offsetHeight) - Math.max(top, rowTop);
      if (visible < Math.min(item.node.offsetHeight, toastList.clientHeight)) continue;
    }
    const region = toastHost.querySelector(urgent(item.kind) ? '[data-announcement="assertive"]' : '[data-announcement="polite"]');
    item.announcement = document.createTextNode(item.text);
    region.replaceChildren(item.announcement);
    item.announced = true;
  }
}

function fillToasts({deferAnnouncements = false} = {}) {
  toastAnimation?.cancel();
  toastAnimation = undefined;
  const controlFocused = toastCounter && document.activeElement === toastCounter;
  const canShowControl = toastBudget >= minimumToastHeight + counterReserve;
  if (toastExpanded() && (!canShowControl || (!shownToasts.length && !toastQueue.length))) {
    toastCounter.setAttribute("aria-expanded", "false");
  }
  const expanded = toastExpanded();
  let focus = fitShownToasts(expanded ? toastBudget - counterReserve : toastBudget);
  toastQueue.sort((a, b) => b.order - a.order);
  while (toastQueue.length && toastBudget >= minimumToastHeight && (expanded || shownToasts.length < compactToastLimit())) {
    const item = toastQueue[0];
    showToast(item);
    if (!expanded && toastList.getBoundingClientRect().height > toastBudget) {
      detachToast(item);
      break;
    }
    toastQueue.shift();
  }
  // Give cards the full space until there is overflow. Keep a card on screen when the row cannot fit with it.
  const overflow = Boolean(toastCounter && toastQueue.length && canShowControl);
  if (!expanded && overflow) {
    focus = fitShownToasts(toastBudget - counterReserve) ?? focus;
  }
  if (expanded) {
    // Limit the viewport to five rows even when messages wrap to different heights.
    let height = toastBudget - counterReserve;
    for (let i = 4; i < shownToasts.length; i++) {
      const last = shownToasts[i].node;
      height = Math.min(height, last.offsetTop + last.offsetHeight - shownToasts[i - 4].node.offsetTop);
    }
    toastList.style.setProperty("--toast-page-height", height + "px");
  }
  renderToastControl(overflow);
  // Only cards that survive layout start or resume their visible lifetime.
  for (const item of shownToasts) {
    if (expanded) pauseToast(item);
    else if (item.timer === undefined) updateToastTimer(item);
  }
  if (!deferAnnouncements) announceVisibleToasts();
  if (focus) focusAfterToast(focus.index, focus.item.trigger);
  else if (controlFocused && toastCounter.hidden) focusAfterToast(0, shownToasts[0]?.trigger);
}

if (toastCounter) {
  toastList.addEventListener("scroll", announceVisibleToasts);
  toastCounter.addEventListener("click", () => {
    stopMotion(toastHost);
    const from = toastList.getBoundingClientRect().height;
    const expand = !toastExpanded();
    const animate = motion.matches;
    const deferAnnouncements = expand && animate;
    toastCounter.setAttribute("aria-expanded", String(expand));
    toastList.scrollTop = 0;
    fillToasts({deferAnnouncements});
    const to = toastList.getBoundingClientRect().height;
    if (animate && from !== to) {
      const animation = toastList.animate([{height: `${from}px`}, {height: `${to}px`}], {duration: 180, easing: "ease-out"});
      toastAnimation = animation;
      if (deferAnnouncements) {
        animation.addEventListener("finish", () => {
          if (toastAnimation === animation && toastExpanded()) announceVisibleToasts();
        }, {once: true});
      }
    } else if (deferAnnouncements) {
      announceVisibleToasts();
    }
  });
}

function refreshToastLayout() {
  if (!active() || !toastHost) return;
  const viewport = window.visualViewport;
  const height = viewport?.height ?? innerHeight;
  const space = height + (viewport?.offsetTop ?? 0) - toastHost.getBoundingClientRect().top - 12;
  toastBudget = Math.max(0, Math.min(height / 3, space));
  fillToasts();
}

const topbarObserver = new ResizeObserver(([{target}]) => {
  document.documentElement.style.setProperty("--topbar-height", `${target.offsetHeight}px`);
  refreshToastLayout();
});
topbarObserver.observe(document.querySelector(".topbar"));

if (toastHost) {
  motion.addEventListener("change", () => {
    if (motion.matches) return;
    for (const item of [...shownToasts]) {
      item.move?.cancel();
      delete item.node.dataset.shown;
      if (item.closing) detachToast(item);
    }
    // This also cancels the list animation and announces newly visible rows exactly once.
    fillToasts();
  }, {signal});
  addEventListener("resize", refreshToastLayout);
  window.visualViewport?.addEventListener("resize", refreshToastLayout, {signal});
  refreshToastLayout();
}

// Actions pass fixed copy and indicate when an existing live region or focused field speaks for it.
function notifyAction(kind, text, {key, announced = false} = {}) {
  if (!active() || !toastHost) return;
  const item = {kind, text, key, announced, order: nextToastOrder++, remaining: urgent(kind) ? 10000 : 4500, trigger: document.activeElement};
  changeToasts(() => insertToast(item));
}

function insertToast(item) {
  const {key} = item;
  let replaceFocus = false;
  if (key !== undefined) {
    const queued = toastQueue.findIndex(row => row.key === key);
    if (queued >= 0) toastQueue.splice(queued, 1);
    const previous = shownToasts.find(row => row.key === key);
    if (previous) {
      replaceFocus = previous.node.contains(document.activeElement);
      item.trigger = previous.trigger;
      detachToast(previous);
    }
  }
  showToast(item);
  if (replaceFocus) item.button.focus({preventScroll: !toastExpanded()});
  fillToasts();
}

function clearActionNotice(key, immediate = false) {
  const queued = toastQueue.findIndex(row => row.key === key);
  if (queued >= 0) toastQueue.splice(queued, 1);
  const shown = shownToasts.find(row => row.key === key);
  if (shown && immediate) {
    changeToasts(() => {
      const focused = shown.node.contains(document.activeElement);
      const index = detachToast(shown);
      fillToasts();
      if (focused) focusAfterToast(index, shown.trigger);
    });
    return;
  }
  if (shown) closeToast(shown);
  else if (queued >= 0) fillToasts();
}

const copyAttempts = new WeakMap();

async function copyDisplayed({text, target, trigger, status, isCurrent, success, failure}) {
  if (!isCurrent()) return;
  const attempt = {};
  copyAttempts.set(trigger, attempt);
  const current = () => active() && copyAttempts.get(trigger) === attempt && isCurrent();
  clearActionNotice(trigger, true);
  const showStatus = message => {
    if (status.parentElement?.classList.contains("action-panel") || status.id === "service-copy-status") {
      return setActionBlock(status, message, message);
    }
    status.textContent = message;
    status.hidden = !message;
  };
  showStatus("");
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    if (!current()) return;
    if (document.activeElement === trigger) {
      if (typeof target.select === "function") {
        target.focus({preventScroll: true});
        target.select();
      } else {
        const range = document.createRange();
        range.selectNodeContents(target);
        const selection = getSelection();
        selection.removeAllRanges();
        selection.addRange(range);
      }
    }
    showStatus(failure);
    // Keep the manual-copy instruction visible while the user is still on this value.
    if (document.activeElement === trigger || document.activeElement === target) {
      status.scrollIntoView({block: "nearest"});
    }
    return;
  }
  if (current()) notifyAction("success", success, {key: trigger});
}

function installServiceAddress() {
  const row = document.getElementById("service-address");
  const target = document.getElementById("service-url");
  const trigger = document.getElementById("service-copy");
  const status = document.getElementById("service-copy-status");
  trigger.addEventListener("click", () => {
    const text = target.textContent;
    copyDisplayed({text, target, trigger, status, isCurrent: () => !!text && text === target.textContent,
      success: "Адрес скопирован.", failure: "Не удалось скопировать адрес. Скопируйте его вручную или повторите попытку."});
  });
  return (url = "") => {
    if (url === target.textContent) return;
    copyAttempts.delete(trigger);
    clearActionNotice(trigger, true);
    status.hidden = true;
    status.textContent = "";
    if (!url && document.activeElement === trigger) document.getElementById("service-title").focus();
    target.textContent = url;
    row.hidden = !url;
  };
}

function notifyFailure(failure, text, options) {
  notifyAction(failure.response ? "error" : "warning",
    failure.response ? text : "Исход действия не подтверждён. Проверьте состояние в настройках.", options);
}

function notifyInvalidForm(form, message) {
  let pending = false;
  form.addEventListener("invalid", () => {
    if (pending) return;
    pending = true;
    setTimeout(() => {
      pending = false;
      // The browser keeps its own validation message and focuses the field.
      notifyAction("error", message, {announced: true});
    }, 0);
  }, true);
}

const menu = document.querySelector("#menu");
const sidebar = document.querySelector(".sidebar");
const sections = [...document.querySelectorAll("main > section")];
const navLinks = [...document.querySelectorAll("#sections a")];

const menuDuration = 160;
const compactMenu = () => menu.getClientRects().length > 0;
let compact = compactMenu();
let menuAnimation;

function clearMenuExit() {
  if (!sidebar.hasAttribute("data-menu-exit")) return;
  sidebar.removeAttribute("data-menu-exit");
  sidebar.inert = false;
  sidebar.style.removeProperty("mask-image");
}

function settleMenu() {
  menuAnimation?.cancel();
  menuAnimation = undefined;
  clearMenuExit();
}

function exposeMenuFocus() {
  if (!menuAnimation) return;
  const target = document.activeElement;
  const box = target.getBoundingClientRect();
  const panel = sidebar.getBoundingClientRect();
  if (sidebar.contains(target)) {
    // Tab can reach a link before the opening edge reaches its outline.
    const needed = Math.min(1, (box.bottom + 6 - panel.top) / panel.height);
    if (menuAnimation.currentTime < needed * menuDuration) menuAnimation.currentTime = needed * menuDuration;
  } else if (sidebar.hasAttribute("data-menu-exit")) {
    // Keep the new focus visible while the rest of the overlay retracts.
    const top = box.top - panel.top - 6, bottom = box.bottom - panel.top + 6;
    sidebar.style.maskImage = target !== document.body && top < panel.height && bottom > 0 &&
      box.left < panel.right && box.right > panel.left
      ? `linear-gradient(black ${top}px, transparent ${top}px ${bottom}px, black ${bottom}px)` : "";
  }
}

function showMenu(open) {
  if (!active()) return;
  const changed = menu.getAttribute("aria-expanded") !== String(open);
  menu.setAttribute("aria-expanded", String(open));
  sidebar.dataset.open = String(open);
  if (!changed) return;
  if (open) clearMenuExit();
  if (!motion.matches || !sidebar.animate || sidebar.inert || !compactMenu() ||
      !CSS.supports("mask-image", "linear-gradient(black, transparent)")) return;
  if (!open) {
    sidebar.setAttribute("data-menu-exit", "");
    sidebar.inert = true;
  }
  // The standalone shell keeps its in-flow menu and has no overlay rules.
  if (getComputedStyle(sidebar).position !== "fixed") return settleMenu();
  if (menuAnimation) {
    // At the requested edge reverse() would seek to the opposite end.
    if (menuAnimation.currentTime === (open ? menuDuration : 0)) return settleMenu();
    menuAnimation.reverse();
  } else {
    const animation = sidebar.animate([{clipPath: "inset(0 0 100%)"}, {clipPath: "inset(0 0 0%)"}],
      {duration: menuDuration, fill: "both"});
    menuAnimation = animation;
    if (!open) animation.reverse();
    animation.onfinish = () => {
      if (animation === menuAnimation && animation.playState === "finished") settleMenu();
    };
  }
  exposeMenuFocus();
}

motion.addEventListener("change", settleMenu, {signal});
addEventListener("pagehide", settleMenu, {signal});
function syncMenuMode(focused) {
  if (!active()) return;
  const next = compactMenu();
  if (compact === next) return exposeMenuFocus();
  compact = next;
  settleMenu();
  menu.setAttribute("aria-expanded", "false");
  sidebar.dataset.open = "false";
  if (compact && sidebar.contains(focused)) menu.focus();
  if (!compact && focused === menu) {
    const visible = navLinks.filter(link => link.getClientRects().length);
    (visible.find(link => link.hasAttribute("aria-current")) || visible[0])?.focus();
  }
}
// Chrome can blur the now-hidden control before dispatching resize.
addEventListener("focusout", ({target, relatedTarget}) => {
  if (!relatedTarget && (target === menu || sidebar.contains(target))) syncMenuMode(target);
}, {signal});
addEventListener("resize", () => syncMenuMode(document.activeElement), {signal});
addEventListener("scroll", exposeMenuFocus, {capture:true, signal});
function fragmentID(hash) {
  try {
    return decodeURIComponent(hash.slice(1));
  } catch {
    return "";
  }
}
const settingsRoot = document.querySelector('meta[name="mcp-settings-routes"]')?.content;
let displayedAddress;
let displayedSection;
let sectionAnimation;

function stopSectionAnimation() {
  sectionAnimation?.cancel();
  sectionAnimation = undefined;
}

motion.addEventListener("change", stopSectionAnimation, {signal});
addEventListener("pagehide", stopSectionAnimation, {signal});

function settingsHref(section, fragment = "") {
  return settingsRoot ? settingsRoot + section + fragment : fragment || "#" + section;
}

function plainSettingsClick(event) {
  return !event.defaultPrevented && event.button === 0 && !event.ctrlKey && !event.metaKey && !event.altKey && !event.shiftKey;
}

function sectionAtPath(path) {
  return sections.find(section => settingsHref(section.id) === path);
}

function openDisclosure(details) {
  details.classList.add("instant-reveal");
  details.open = true;
  if (details.matches(".grid-disclosure, [data-dynamic-disclosure]")) details.lastElementChild.inert = false;
  details.getBoundingClientRect();
  details.classList.remove("instant-reveal");
}

function showSection(focus) {
  if (!active()) return;
  const id = fragmentID(location.hash);
  const anchor = document.getElementById(id);
  const sourceChoice = settingsRoot && id === "source-choices-title" && !anchor
    ? document.querySelector(".b-layout h1") : null;
  let sectionTarget = anchor?.matches("[data-section-target]") ? anchor : sourceChoice;
  const home = sectionTarget?.closest("[data-section-home]")?.dataset.sectionHome;
  const pathSection = settingsRoot ? sectionAtPath(location.pathname) : null;
  const hashSection = sections.find(section => section.id === id);
  let activeSection = sections.find(section => section.id === home) ?? sectionTarget?.closest("main > section") ??
    hashSection ?? pathSection ?? sections[0];
  const redirect = activeSection.dataset.settingsFallback;
  if (settingsRoot && redirect) {
    activeSection = document.getElementById(redirect);
    sectionTarget = null;
    history.replaceState(history.state, "", settingsHref(redirect));
  } else if (settingsRoot && (hashSection || sectionTarget && activeSection !== pathSection || !pathSection && location.pathname !== "/")) {
    const canonical = hashSection ? settingsHref(activeSection.id)
      : sectionTarget ? settingsHref(activeSection.id, location.hash) : "/";
    history.replaceState(history.state, "", canonical);
  }

  showMenu(false);
  const changed = displayedSection && displayedSection !== activeSection;
  if (changed) {
    stopSectionAnimation();
    document.getElementById("sections").classList.add("navigated");
  }
  displayedSection = activeSection;
  if (!settingsRoot || displayedAddress !== location.href) {
    displayedAddress = location.href;
    for (const section of sections) section.hidden = section !== activeSection;
    for (const link of navLinks) {
      const current = settingsRoot ? link.pathname === settingsHref(activeSection.id) : fragmentID(link.hash) === activeSection.id;
      if (current) link.setAttribute("aria-current", "page");
      else link.removeAttribute("aria-current");
    }
    dispatchEvent(new CustomEvent("settings-section-change", {detail: {section: activeSection, target: sectionTarget, fragment: id}}));
  }
  if (!active() || displayedSection !== activeSection) return;
  for (let details = sectionTarget?.closest("details"); details; details = details.parentElement.closest("details")) {
    if (!details.open) openDisclosure(details);
  }
  if (focus) (sectionTarget ?? document.getElementById(activeSection.getAttribute("aria-labelledby"))).focus();
  if (changed && active() && displayedSection === activeSection && !sectionAnimation && motion.matches && activeSection.getClientRects().length &&
      CSS.registerProperty && activeSection.animate) {
    sectionAnimation = activeSection.animate([{"--section-opacity": .94}, {"--section-opacity": 1}],
      {duration: 160, easing: "ease-out"});
  }
}

function navigateSettings(href, focus = true) {
  if (!active()) return;
  const target = new URL(href, location.href);
  if (target.href !== location.href) history.pushState(history.state, "", target);
  showSection(focus);
}

menu.addEventListener("click", () => showMenu(menu.getAttribute("aria-expanded") !== "true"));
addEventListener("focusin", event => {
  if (menu.getAttribute("aria-expanded") === "true" && event.target.closest("main, .workspace > footer, #action-toasts")) {
    showMenu(false);
  }
  exposeMenuFocus();
}, {signal});
addEventListener("keydown", event => {
  if (menu.getAttribute("aria-expanded") !== "true") return;
  if (event.key === "Escape") {
    showMenu(false);
    menu.focus();
    return;
  }
  if (event.key !== "Tab" || !toastList?.firstElementChild) return;
  const first = document.querySelector("#sections a:not([hidden])");
  const previous = theme.disabled ? menu : theme;
  const next = event.target === previous && !event.shiftKey ? first
    : event.target === first && event.shiftKey ? previous : null;
  if (next) {
    event.preventDefault();
    next.focus();
  }
}, {signal});
if (settingsRoot) {
  document.addEventListener("click", event => {
    if (!plainSettingsClick(event)) return;
    const link = event.target.closest("a[href]:not([target]):not([download])");
    if (!link || link.origin !== location.origin || link.search || !sectionAtPath(link.pathname)) return;
    event.preventDefault();
    navigateSettings(link.href);
  });
  addEventListener("popstate", () => showSection(true));
} else {
  for (const link of navLinks) {
    link.addEventListener("click", event => {
      if (fragmentID(location.hash) === fragmentID(link.hash)) {
        event.preventDefault();
        showSection(true);
      }
    });
  }
}
addEventListener("hashchange", () => showSection(true));
showSection(false);

function setTheme() {
  const selected = chosenTheme || (systemTheme.matches ? "dark" : "light");
  if (document.documentElement.dataset.theme) theme.classList.add("theme-transition");
  document.documentElement.dataset.theme = selected;
  theme.setAttribute("aria-pressed", String(selected === "dark"));
}

function confirmEditorStop() {
  editorStopped = true;
  document.documentElement.dataset.editorStopped = "true";
  window.dispatchEvent(new Event("editor-stopped"));
}

function lockEditorControls(root) {
  for (const control of root.querySelectorAll("button, input, select, textarea")) control.disabled = true;
}

const {fetchEditor, post} = bindTransport(root, signal, settingsRoot, csrf);

const themeError = document.querySelector("#theme-error");
setTheme();
systemTheme.addEventListener("change", setTheme, {signal});
addEventListener("editor-stopped", () => { theme.disabled = true; });
theme.addEventListener("click", async () => {
  if (editorStopped) return;
  theme.disabled = true;
  themeError.hidden = true;
  try {
    const next = theme.getAttribute("aria-pressed") === "true" ? "light" : "dark";
    const data = await post("theme", {theme: next});
    if (!active()) return;
    chosenTheme = data.Theme;
    setTheme();
    if (chosenTheme !== next) notifyAction("warning", "Сохранение темы не подтверждено.");
  } catch (failure) {
    if (!active()) return;
    themeError.textContent = failure instanceof TypeError ? disconnectedMessage : failure.message;
    themeError.hidden = false;
    notifyFailure(failure, "Не удалось сохранить тему.", {announced: true});
  } finally {
    if (active()) theme.disabled = editorStopped;
  }
});

motionPreference.addEventListener("change", stopReducedMotion, {signal});
signal.addEventListener("abort", () => {
  settleMenu();
  stopSectionAnimation();
  topbarObserver.disconnect();
  toastAnimation?.cancel();
  for (const item of [...shownToasts]) detachToast(item);
  for (const shell of moving.keys()) stopMotion(shell);
});
return {fetchEditor, post, refreshToastLayout, notifyAction, clearActionNotice, copyDisplayed, installServiceAddress,
  notifyFailure, notifyInvalidForm, fragmentID, settingsHref, plainSettingsClick, openDisclosure,
  navigateSettings, confirmEditorStop, lockEditorControls, createSwitch};
}

// A retained initial import must neither follow a later login nor keep its old DOM alive.
function bindTransport(root, lifetime, settingsRoot, csrf) {
  lifetime.addEventListener("abort", () => { root = null; });
  const active = () => root === document.documentElement && !lifetime.aborted;

function fetchEditor(action, options) {
  if (!active()) throw new TypeError("Запрос к настройкам недоступен.");
  if (editorStopped) throw new TypeError("Служба остановлена.");
  if (settingsRoot !== "/chat/") return fetch(action, options);
  const tab = history.state?.settingsTab;
  const address = new URL(action, location.href);
  if (!/^[A-Z2-7]{26}$/.test(tab ?? "") || address.origin !== location.origin || !address.pathname.startsWith(settingsRoot)) {
    throw new TypeError("Откройте настройки заново из чата или ярлыка.");
  }
  const headers = new Headers(options?.headers);
  headers.set("X-MCP-Settings-Tab", tab);
  return fetch(action, {...options, headers, redirect: "error"});
}

// Post to a relative action and preserve the JSON error details for its caller.
async function post(action, fields, signal) {
  const result = await fetchEditor(action, {
    method: "POST",
    headers: {"X-CSRF-Token": csrf},
    body: new URLSearchParams(fields),
    signal,
  });
  let resultData;
  try { resultData = await result.json(); }
  catch { throw new Error("Не удалось прочитать ответ. Откройте настройки заново."); }
  if (!active()) throw new TypeError("Запрос к настройкам недоступен.");
  if (!result.ok) {
    const failure = new Error(resultData.Error);
    failure.response = resultData;
    throw failure;
  }
  return resultData;
}

return {fetchEditor, post};
}

const motionPreference = matchMedia("(prefers-reduced-motion: reduce)");
const moving = new Map();

function stopMotion(shell, keepFade = false) {
  const active = moving.get(shell);
  if (!active) return;
  shell.removeEventListener("focus", revealFocusedControl, true);
  active.size?.cancel();
  shell.classList.remove("resizing");
  if (keepFade && active.fade?.playState === "running") {
    active.fade.onfinish = active.size.onfinish;
    active.size.onfinish = null;
    return;
  }
  moving.delete(shell);
  active.resize.disconnect();
  active.fade?.cancel();
}

// A moved panel must not carry a previous container's fade or resize into its new home.
export {stopMotion as stopFeedbackMotion};

// A resize can clip a control on focus or when a later response changes its height.
function revealFocusedControl({currentTarget: shell, target}) {
  const panel = shell.getBoundingClientRect();
  const field = target.getBoundingClientRect();
  if (field.top < panel.top || field.bottom > panel.bottom) stopMotion(shell, true);
}

function stopReducedMotion() {
  if (motionPreference.matches) for (const shell of moving.keys()) stopMotion(shell);
}

// The content changes immediately. Only its container keeps the previous frame's height.
export function updateFeedback(shell, render, fresh = false, from = shell.getBoundingClientRect().height) {
  render();
  if (motionPreference.matches || !shell.isConnected || shell.closest(".instant-reveal, [hidden], details:not([open]) > :not(summary)")) {
    stopMotion(shell);
    return;
  }
  const body = shell.lastElementChild;
  const previous = moving.get(shell);
  if (previous && !fresh && previous.body === body && previous.height === body.offsetHeight) return;
  stopMotion(shell);
  // A nested result that pushes an already visible sibling needs its own height transition.
  if (!shell.getClientRects().length || (!shell.hasAttribute("data-nested-feedback") && shell.parentElement.closest(".resizing"))) return;
  const to = shell.getBoundingClientRect().height;
  const resize = Math.abs(to - from) > .5;
  if (!resize && !fresh) return;
  const active = {body, height: body.offsetHeight};
  moving.set(shell, active);
  const finish = () => {
    if (moving.get(shell) === active) stopMotion(shell);
  };
  active.resize = new ResizeObserver(() => {
    if (moving.get(shell) !== active) return;
    if (!shell.isConnected) return finish();
    if (body.offsetHeight !== active.height) updateFeedback(shell, () => {});
  });
  active.resize.observe(body);
  if (fresh) active.fade = body.animate([{opacity: .25}, {opacity: 1}], {duration: 160, easing: "ease-out"});
  if (resize) {
    shell.classList.add("resizing");
    shell.addEventListener("focus", revealFocusedControl, true);
    active.size = shell.animate([{height: from + "px"}, {height: to + "px"}], {duration: 220, easing: "ease"});
  }
  (active.size || active.fade).onfinish = finish;
  if (resize && shell.contains(document.activeElement)) {
    revealFocusedControl({currentTarget: shell, target: document.activeElement});
  }
}

// Only the surrounding panel keeps space during removal. Hidden controls leave the tab order immediately.
export function setActionBlock(element, visible, text) {
  if (element.hidden === !visible && (text === undefined || element.textContent === text)) return;
  updateFeedback(element.parentElement, () => {
    if (text !== undefined) element.textContent = text;
    element.hidden = !visible;
  }, Boolean(visible));
}

// Native toggle can coalesce a close and reopen. A read belongs to one opening only.
export function watchDisclosure(details, clear, load) {
  const summary = details.firstElementChild;
  const body = details.lastElementChild;
  let from;
  summary.addEventListener("click", event => {
    if (event.defaultPrevented) return;
    from = details.getBoundingClientRect().height;
    requestAnimationFrame(() => { from = undefined; });
  });
  new MutationObserver(records => {
    if (records.some(record => record.oldValue !== null)) clear();
    body.inert = !details.open;
    if (details.open) load();
    if (from !== undefined) updateFeedback(details, () => {}, false, from);
    else stopMotion(details);
    from = undefined;
  }).observe(details, {attributeFilter: ["open"], attributeOldValue: true});
  body.inert = !details.open;
}

export function installDisclosureMotion(root) {
  if (!CSS.supports("selector(details::details-content)")) return;
  const native = CSS.supports("interpolate-size: allow-keywords") && CSS.supports("transition-behavior: allow-discrete") &&
    CSS.supports("interactivity: inert");
  if (!native && (!CSS.supports("content-visibility: visible") ||
      !CSS.supports("grid-template-rows: minmax(0, 0fr)") || !("inert" in HTMLElement.prototype))) return;
  const selector = "details.disclosure, details#connection-method, details[data-animate-disclosure]";
  for (const details of root.matches?.(selector) ? [root] : root.querySelectorAll(selector)) {
    if (details.matches(".grid-disclosure, .native-disclosure, [data-dynamic-disclosure]") ||
        details.firstElementChild?.localName !== "summary") continue;
    if (native) {
      details.classList.add("native-disclosure");
      continue;
    }
    if (details.children.length !== 2) continue;
    const body = details.lastElementChild;
    const sync = () => {
      if (!details.open && body.contains(document.activeElement)) details.firstElementChild.focus({preventScroll: true});
      body.inert = !details.open;
    };
    sync();
    details.classList.add("grid-disclosure");
    new MutationObserver(sync).observe(details, {attributeFilter: ["open"]});
  }
}

export function installFieldHelp(document, selectControl, signal) {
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
    if (animation && !reduced.matches && animation.currentTime > 0) {
      closing = panel;
      tip.inert = true;
      animation.reverse();
    } else {
      animation?.cancel();
      tip.hidePopover();
    }
    if (input) {
      button.setAttribute("aria-expanded", "false");
      button.removeAttribute("aria-describedby");
    }
  }
  function position() {
    if (!active) return;
    const {button, tip, input} = active;
    active.anchor = button.getBoundingClientRect();
    const {left, width} = active.anchor;
    // A wrapped code may be taller than its copy button. Leave all its lines visible.
    const group = input?.matches("summary") ? input.getBoundingClientRect() : button.closest(".epf-code-line")?.parentElement.getBoundingClientRect() || active.anchor;
    const top = group.top;
    const bottom = input && !input.matches("summary") ? selectControl(input).getBoundingClientRect().bottom : group.bottom;
    const x = view.offsetLeft, y = view.offsetTop;
    const above = top - y - 20, below = y + view.height - bottom - 20;
    if (input) tip.style.width = Math.min(332, view.width - 24) + "px";
    tip.style.maxHeight = Math.max(above, below) + "px";
    const box = tip.getBoundingClientRect();
    tip.style.left = Math.max(x + 12, Math.min(left + width / 2 - box.width / 2, x + view.width - box.width - 12)) + "px";
    tip.style.top = (above >= box.height || above >= below ? top - box.height - 8 : bottom + 8) + "px";
  }
  function showTip(button, tip, input) {
    tip.inert = false;
    if (closing?.tip === tip && !reduced.matches) {
      active = closing;
      closing = null;
      // Re-entry before the first exit frame must not rewind a fully visible tip.
      const time = active.animation.currentTime;
      active.animation.reverse();
      active.animation.currentTime = time;
    } else {
      finishExit();
      active = {button, tip, input};
      tip.showPopover();
      if (!reduced.matches) {
        const panel = active;
        panel.animation = tip.animate([
          {opacity: 0, transform: "translateY(3px)"},
          {opacity: 1, transform: "translateY(0)"}
        ], {duration: input ? 160 : 100, easing: "ease-out", fill: "both"});
        panel.animation.onfinish = () => {
          if (closing === panel && panel.animation.playState === "finished" && panel.animation.currentTime === 0) finishExit();
        };
      }
    }
    position();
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
      showTip(button, tip);
    };
    const close = () => { if (active?.button === button) hide(); };
    button.addEventListener("pointerenter", show);
    button.addEventListener("focus", show);
    button.addEventListener("pointerleave", () => { if (!button.matches(":focus-visible")) close(); });
    button.addEventListener("blur", close);
    button.addEventListener("click", close);
  }
  for (const input of document.querySelectorAll("[data-help]")) {
    const section = input.matches("summary");
    const label = section ? input : input.labels?.[0] || document.getElementById(input.dataset.helpLabel);
    const caption = document.createElement("div");
    const button = document.createElement("button");
    const tip = document.createElement("span");
    if (section) {
      const details = input.parentElement;
      caption.className = "section-help";
      details.before(caption);
      caption.append(details, button, tip);
      details.addEventListener("dismiss-help", () => {
        if (active?.button === button || closing?.button === button) dismiss();
      });
    } else {
      caption.className = "field-caption";
      label.before(caption);
      caption.append(label, button, tip);
    }
    tip.className = "hint field-help";
    tip.id = input.dataset.helpId || input.id + "-help";
    tip.textContent = input.dataset.help;
    tip.popover = "manual";
    // Keep pointer focus inside the popover when selecting text in a modal dialog.
    tip.tabIndex = -1;
    tip.setAttribute("role", "tooltip");
    button.type = "button";
    button.className = "help-trigger";
    button.textContent = "?";
    button.setAttribute("aria-label", section ? "Пояснение к разделу „" + label.textContent + "“" : "Пояснение к полю «" + label.textContent + "»");
    button.setAttribute("aria-controls", tip.id);
    button.setAttribute("aria-expanded", "false");
    button.addEventListener("click", () => {
      const current = active?.button === button;
      hide();
      if (current) return;
      button.setAttribute("aria-expanded", "true");
      button.setAttribute("aria-describedby", tip.id);
      showTip(button, tip, input);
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
  view.addEventListener("resize", position, {signal});
  function dismiss() {
    hide();
    finishExit();
  }
  reduced.addEventListener("change", () => {
    if (!reduced.matches) return;
    active?.animation?.finish();
    finishExit();
  }, {signal});
  signal?.addEventListener("abort", dismiss);
  window.addEventListener("settings-section-change", dismiss);
  window.addEventListener("start-panel-change", dismiss);
}

export const {fetchEditor, post} = installUI();
