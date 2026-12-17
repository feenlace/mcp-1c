export function firstChat(view, suitable, name, client, draft, profile, filesOnly = false) {
  if (!suitable || !view?.Ready) return {};
  const start = profile === "separate"
    ? "Запись найдена в отдельном профиле. Откройте новый чат в Codex с этим профилем."
    : `Откройте новый чат в ${client} с этими настройками.`;
  const live = view.Source === "http" && !draft && view.SettingsMatch && view.Saved &&
    view.CheckRevision === view.Saved.Revision && view.Check?.Tone === "success";
  const epf = view.Source === "epf" && view.EPF?.Ready && view.EPF.Paired;
  if (!filesOnly && (live || epf)) {
    return {text: start, prompt: `Через «${name}» проверь подключение к 1С с помощью environment_passport. Назови конфигурацию и её версию, если она указана.`};
  }

  let pending = {};
  if (!filesOnly && view.Source === "epf") {
    pending = {text: view.EPF?.Ready ? "Подключите обработку 1С." : "Проверьте состояние EPF.", action: "Открыть EPF", href: "/epf"};
  } else if (!filesOnly && view.Source === "http" && draft) {
    pending = {text: "Есть несохранённый черновик HTTP.", action: "К настройкам подключения", href: "/connection"};
  } else if (!filesOnly && view.Source === "http" && view.Saved) {
    pending = {text: "Проверьте сохранённое подключение к 1С.", action: "Проверить подключение", href: "/connection"};
  }
  if (view.DumpActive) {
    const prompt = view.DumpFirstQuery === "code"
      ? `Через «${name}» найди в выгрузке модуль по имени или фразу в коде.`
      : view.DumpFirstQuery === "configuration" ? `Через «${name}» назови конфигурацию по XML-выгрузке.` : "";
    if (prompt) {
      return {...pending, text: [pending.text, start].filter(Boolean).join(" "), prompt};
    }
    return {...pending, text: [pending.text, "В доступной выгрузке не определено имя конфигурации и нет модулей."].filter(Boolean).join(" ")};
  }
  if (view.Source === "offline") {
    return {
      text: "Выгрузка не подключена. Запросы к базе выключены.",
      action: view.Saved ? "Подключить выгрузку или вернуться к базе" : "Открыть выгрузку",
      href: "/dump",
    };
  }
  if (pending.text) return pending;
  return {text: "Выберите источник данных.", action: "Выбрать источник", href: "/start#source-choices-title"};
}
