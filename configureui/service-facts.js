export function setText(selector, value, root = document) {
  const node = root.querySelector(selector);
  if (node.textContent !== value) node.textContent = value;
}

export function showProfileIdentity(node, settings) {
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

export function updateCheckFacts(node, view) {
  setText("[data-check-result]", view?.Check.Summary ?? "", node);
  node.querySelector("[data-check-result]").dataset.tone = view?.CheckCurrent ? view.Check.Tone : "";
  setText("[data-check-name]", view?.CheckConfiguration ?? "", node);
  node.querySelector("[data-check-name]").parentElement.hidden = !view?.CheckConfiguration;
  setText("[data-check-version]", view?.Check.Version ?? "", node);
  setText("[data-check-timing]", view?.Check.Timing ?? "", node);
}

export function renderServiceFacts(view, ready, sourceLabel) {
  const unknown = "Состояние недоступно";
  const sourceStatus = view?.SourceStatus;
  const match = view?.SettingsMatch === true && view.Saved && view.Applied;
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
}
