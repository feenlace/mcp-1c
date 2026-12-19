import {test} from "node:test";
import assert from "node:assert/strict";
import {installInputNormalization, normalizedValue} from "../../configureui/form-inputs.js";

test("absolute path normalization removes only whitespace before an absolute root", () => {
  for (const [value, expected] of [
    ["  /tmp/Учебная база ", "/tmp/Учебная база "],
    ["/tmp/Папка ", "/tmp/Папка "],
    ["  C:\\Учебная база\\ ", "C:\\Учебная база\\ "],
    ["  \\\\server\\папка ", "\\\\server\\папка "],
    ["  относительный путь ", "  относительный путь "],
    ["  C:relative ", "  C:relative "],
  ]) assert.equal(normalizedValue(value, "path"), expected);
});

test("quoted absolute paths keep their interior spaces and punctuation", () => {
  for (const [value, expected] of [
    ['  "/tmp/Учебная база "  ', "/tmp/Учебная база "],
    [" '/tmp/Папка с \"именем\" ' ", '/tmp/Папка с "именем" '],
    ['  "C:\\Учебная база\\ "  ', "C:\\Учебная база\\ "],
    [' "\\\\server\\папка " ', "\\\\server\\папка "],
    ['  "/tmp/непарная  ', '  "/tmp/непарная  '],
    ['  "относительный путь"  ', '  "относительный путь"  '],
    ['  /tmp/Папка" ', '/tmp/Папка" '],
  ]) assert.equal(normalizedValue(value, "path"), expected);
  assert.equal(normalizedValue('  "/tmp/как значение пароля "  '), '  "/tmp/как значение пароля "  ');
});

test("token and bounded-identifier normalization keep internal content", () => {
  assert.equal(normalizedValue("  feenlace-1c  ", "token"), "feenlace-1c");
  assert.equal(normalizedValue("  https://example.test/1c  ", "token"), "https://example.test/1c");
  assert.equal(normalizedValue("  Учебная база  ", "edges"), "Учебная база");
  assert.equal(normalizedValue("  пароль со значимыми пробелами  ", undefined), "  пароль со значимыми пробелами  ");
});

test("focusout, Enter and submit normalize without removing an internal space or changing picker paths", () => {
  const listeners = new Map();
  const doc = {addEventListener: (type, callback) => listeners.set(type, callback)};
  installInputNormalization(doc);
  const input = (value, kind) => ({
    value, dataset: {normalize: kind}, type: "text", selectionStart: value.length, selectionEnd: value.length,
    matches: () => false, setSelectionRange(start, end) { this.selectionStart = start; this.selectionEnd = end; },
    dispatchEvent() {},
  });
  const name = input("  feenlace-1c  ", "token");
  listeners.get("keydown")({target: name, key: "Enter", isComposing: false});
  assert.equal(name.value, "feenlace-1c");
  const invalidName = input("  a b  ", "token");
  listeners.get("focusout")({target: invalidName});
  assert.equal(invalidName.value, "a b");
  const path = input("  /tmp/Учебная база ", "path");
  listeners.get("keydown")({target: path, key: "Enter", isComposing: false});
  assert.equal(path.value, "/tmp/Учебная база ");
  const picked = input("/tmp/Папка ", "path");
  listeners.get("focusout")({target: picked});
  listeners.get("submit")({target: {querySelectorAll: () => [picked]}});
  assert.equal(picked.value, "/tmp/Папка ");
  const clicked = input("  client-name  ", "token");
  listeners.get("pointerdown")({target: {closest: () => ({type: "submit", form: {querySelectorAll: () => [clicked]}})}});
  assert.equal(clicked.value, "client-name");
});

test("pasted padding cannot truncate an otherwise valid maximum length token", () => {
  const listeners = new Map();
  installInputNormalization({addEventListener: (type, callback) => listeners.set(type, callback)});
  const input = {
    value: "", dataset: {normalize: "token"}, maxLength: 63, selectionStart: 0, selectionEnd: 0,
    setSelectionRange(start, end) { this.selectionStart = start; this.selectionEnd = end; },
    dispatchEvent() { this.notified = true; },
  };
  let prevented = false;
  listeners.get("paste")({
    target: input, clipboardData: {getData: () => `  ${"a".repeat(63)}  `},
    preventDefault() { prevented = true; },
  });
  assert.equal(prevented, true);
  assert.equal(input.value, "a".repeat(63));
  assert.equal(input.selectionStart, 63);
  assert.equal(input.notified, true);
  input.value = "";
  input.dataset.normalize = "edges";
  input.maxLength = 6;
  input.selectionStart = input.selectionEnd = 0;
  prevented = false;
  listeners.get("paste")({
    target: input, clipboardData: {getData: () => "  ab cd  "},
    preventDefault() { prevented = true; },
  });
  assert.equal(prevented, true);
  assert.equal(input.value, "ab cd");
  input.value = "";
  input.selectionStart = input.selectionEnd = 0;
  prevented = false;
  listeners.get("paste")({
    target: input, clipboardData: {getData: () => "a b"},
    preventDefault() { prevented = true; },
  });
  assert.equal(prevented, false);
});
