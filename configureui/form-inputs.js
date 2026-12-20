export function installFocusRings(root) {
  root.addEventListener("pointerdown", () => root.setAttribute("data-pointer-focus", ""), true);
  // Help popovers consume Escape during document capture, before it reaches the root.
  root.ownerDocument.addEventListener("keydown", event => {
    if (event.isComposing || ["Shift", "Control", "Alt", "Meta"].includes(event.key)) return;
    // Editing a clicked field should not switch on its keyboard ring.
    if (event.target.matches?.("input:not([type=checkbox],[type=radio]), textarea, [contenteditable]") &&
        !["Tab", "Enter", "Escape"].includes(event.key)) return;
    root.removeAttribute("data-pointer-focus");
  }, true);
}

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

export function installPasswordVisibility(password, eye) {
  const doc = password.ownerDocument;

  function setVisible(visible) {
    const type = visible ? "text" : "password";
    if (password.type === type) return;
    const {selectionStart, selectionEnd, selectionDirection} = password;
    password.type = type;
    password.setSelectionRange(selectionStart, selectionEnd, selectionDirection);
    eye.setAttribute("aria-label", visible ? "Скрыть пароль" : "Показать пароль");
  }

  const mask = () => setVisible(false);
  function sync() {
    eye.disabled = password.matches(":disabled") || !password.value;
    if (eye.disabled) mask();
  }

  eye.addEventListener("pointerdown", event => {
    if (doc.activeElement === password) event.preventDefault();
  });
  eye.addEventListener("click", () => setVisible(password.type === "password"));
  for (const control of [password, eye]) control.addEventListener("focusout", event => {
    if (event.relatedTarget !== password && event.relatedTarget !== eye) mask();
  });
  password.addEventListener("input", sync);
  doc.defaultView.addEventListener("settings-section-change", mask);
  doc.defaultView.addEventListener("pagehide", mask);
  doc.addEventListener("visibilitychange", () => {
    if (doc.hidden) mask();
  });
  sync();
  return {mask, sync};
}
