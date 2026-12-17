import {test} from "node:test";
import assert from "node:assert/strict";
import {firstChat} from "./first_chat.js";

const live = {Ready: true, Source: "http", SettingsMatch: true, Saved: {Revision: 7}, CheckRevision: 7, Check: {Tone: "success"}};
const guide = (view, suitable = true, name = "my-1c", client = "Codex", draft = false, profile) =>
  firstChat(view, suitable, name, client, draft, profile);

test("only a matching client and a verified current source get a passport prompt", () => {
  assert.deepEqual(guide(live, false), {});
  assert.deepEqual(guide({...live, Ready: false}), {});
  assert.match(guide(live).text, /новый чат в Codex/);
  assert.equal(guide(live).prompt, "Через «my-1c» проверь подключение к 1С с помощью environment_passport. Назови конфигурацию и её версию, если она указана.");
  const claude = guide(live, true, "other", "Claude Code");
  assert.match(claude.text, /Claude Code/);
  assert.match(claude.prompt, /«other»/);
  assert.match(guide(live, true, "my-1c", "Codex", false, "separate").text, /отдельном профиле.*с этим профилем/);
  for (const view of [{...live, CheckRevision: 6}, {...live, SettingsMatch: false}, {...live, Check: {Tone: "error"}}]) {
    assert.equal(guide(view).action, "Проверить подключение");
    assert.equal(guide(view).prompt, undefined);
  }
  assert.equal(guide(live, true, "my-1c", "Codex", true).action, "К настройкам подключения");
});

test("offline and EPF prompts follow the active usable source", () => {
  const offline = {Ready: true, Source: "offline"};
  assert.equal(guide(offline).action, "Открыть выгрузку");
  assert.equal(guide(offline).href, "/dump");
  assert.equal(guide({...offline, Saved: live.Saved}).action, "Подключить выгрузку или вернуться к базе");
  assert.match(guide({...offline, DumpActive: true, DumpFirstQuery: "code"}, true, "my-1c", "Codex", true).prompt, /модуль.*фразу в коде/);
  assert.match(guide({...offline, DumpActive: true, DumpFirstQuery: "configuration"}).prompt, /XML-выгрузке/);
  assert.equal(guide({...offline, DumpActive: true}).prompt, undefined);
  const waiting = {Ready: true, Source: "epf", EPF: {Ready: true, Paired: false}};
  assert.equal(guide(waiting).href, "/epf");
  assert.equal(guide({...waiting, EPF: {Ready: false, Paired: true}}).href, "/epf");
  assert.match(guide({...waiting, EPF: {Ready: true, Paired: true}}).prompt, /проверь подключение к 1С с помощью environment_passport/);
});

test("mixed sources keep file guidance while a live route needs attention", () => {
  const files = {DumpActive: true, DumpFirstQuery: "code"};
  const http = guide({...live, ...files}, true, "my-1c", "Codex", true);
  assert.equal(http.href, "/connection");
  assert.match(http.prompt, /фразу в коде/);
  const epf = guide({Ready: true, Source: "epf", EPF: {Ready: true, Paired: false}, ...files});
  assert.equal(epf.href, "/epf");
  assert.match(epf.prompt, /фразу в коде/);
  assert.match(guide({...live, ...files}).prompt, /проверь подключение к 1С с помощью environment_passport/);
  assert.match(firstChat({...live, ...files}, true, "my-1c", "Codex", false, "", true).prompt, /фразу в коде/);
});
