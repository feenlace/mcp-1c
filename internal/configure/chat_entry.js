const url = new URL(location.href);
const legacySection = document.documentElement.dataset.legacySection;
const fragment = url.hash.startsWith("#tab=");
const tab = fragment ? url.hash.slice(5) : legacySection ? url.pathname.slice(6, -1) : history.state?.settingsTab;
const valid = /^[A-Z2-7]{26}$/.test(tab ?? "");
if (legacySection) url.pathname = "/chat/" + legacySection;
if (fragment) url.hash = "";

const error = document.getElementById("chat-entry-error");
const loading = document.getElementById("chat-entry-loading");
const cleanAddress = url.pathname + url.hash;

async function openSettings() {
  try {
    history.replaceState(valid ? {settingsTab: tab} : null, "", cleanAddress);
  } catch {
    if (legacySection || fragment) location.replace(cleanAddress);
    return;
  }
  if (!valid) return;
  error.hidden = true;
  loading.hidden = false;
  try {
    const response = await fetch(url.pathname, {
      headers: {"X-MCP-Settings-Tab": tab},
      redirect: "error",
    });
    if (!response.ok) throw new Error();
    const settings = await response.text();
    document.open();
    document.write(settings);
    document.close();
  } catch {
    history.replaceState(null, "", cleanAddress);
    loading.hidden = true;
    error.hidden = false;
  }
}

openSettings();
