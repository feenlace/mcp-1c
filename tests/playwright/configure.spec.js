const {test, expect} = require("@playwright/test");
const {execFileSync, spawn} = require("node:child_process");
const {createHash} = require("node:crypto");
const {once} = require("node:events");
const {createInterface} = require("node:readline");
const {appendFile, chmod, copyFile, cp, mkdir, mkdtemp, readFile, readdir, realpath, rename, rm, stat, symlink, writeFile} = require("node:fs/promises");
const {tmpdir} = require("node:os");
const {basename, dirname, join, resolve} = require("node:path");
const {createServer} = require("node:http");

const binary = process.env.MCP_1C_TEST_BINARY;
const nativeBase = process.env.MCP_1C_TEST_NATIVE_URL;
const protectedBase = process.env.MCP_1C_TEST_BASIC_URL;
const password = process.env.MCP_1C_TEST_BASIC_PASSWORD;
const configurationName = process.env.MCP_1C_TEST_CONFIGURATION;
const extensionVersion = process.env.MCP_1C_TEST_EXTENSION_VERSION;
const invalidAddress = process.env.MCP_1C_TEST_INVALID_URL;

async function startEditor(home, clientEnv = {}, image = binary) {
  const app = spawn(resolve(image), ["configure"], {
    env: {...process.env, HOME: home, XDG_CONFIG_HOME: home, PATH: "", ...clientEnv},
    stdio: ["ignore", "pipe", "ignore"],
  });
  try {
    let output = "";
    for await (const chunk of app.stdout.iterator({destroyOnReturn: false})) {
      output += chunk;
      const address = output.split("\n").find(line => /^http:\/\/127\.0\.0\.1:\d+\/(?:[A-Z2-7]+\/)?$/.test(line));
      if (address) return {app, launcher: address};
    }
    throw new Error("configure did not return its local settings address");
  } catch (error) {
    await stopEditor(app);
    throw error;
  }
}

async function stopEditor(app) {
  if (app.exitCode !== null || app.signalCode !== null) return;
  const exited = once(app, "exit");
  app.kill("SIGINT");
  await exited;
}

async function openEditor(page, launcher, app, startPage = false) {
  const receipt = {
    documentNavigations: 0, documentStarted: false, documentIsRoot: false, documentStatus: null,
    entryCookie: false, chromeError: false, failureStage: null, netError: null, exitObserved: null,
  };
  const errors = ["net::ERR_CONNECTION_REFUSED", "net::ERR_CONNECTION_TIMED_OUT", "net::ERR_TIMED_OUT",
    "net::ERR_CONNECTION_RESET", "net::ERR_CONNECTION_CLOSED", "net::ERR_ADDRESS_UNREACHABLE",
    "net::ERR_NETWORK_CHANGED", "net::ERR_ABORTED"];
  const destination = new URL(launcher);
  expect(destination.protocol === "http:" && destination.hostname === "127.0.0.1" && !destination.search).toBe(true);
  const special = destination.pathname.startsWith("/chat/");
  if (!startPage && !special) {
    if (destination.pathname === "/") destination.pathname = "/connection";
    else destination.hash = "#connection";
  }
  const expected = new URL(destination);
  expected.hash = "";
  const start = startPage || destination.pathname === "/chat/start";
  let documentRequest;
  const navigated = frame => {
    if (frame === page.mainFrame() && frame.url().startsWith("chrome-error:")) receipt.chromeError = true;
  };
  const requested = request => {
    if (!request.isNavigationRequest() || request.frame() !== page.mainFrame()) return;
    receipt.documentNavigations++;
    if (request.method() === "GET" && request.url() === expected.href) {
      documentRequest = request;
      receipt.documentStarted = true;
      receipt.documentIsRoot = expected.pathname === "/";
    }
  };
  const failed = request => {
    if (request !== documentRequest) return;
    const value = request.failure()?.errorText;
    receipt.failureStage = "document";
    receipt.netError = errors.includes(value) ? value : "other";
  };
  page.on("framenavigated", navigated);
  page.on("request", requested);
  page.on("requestfailed", failed);
  try {
    const response = await page.goto(destination.href);
    receipt.documentStatus = response?.status() ?? null;
    receipt.entryCookie = (await response?.headerValue("set-cookie")) != null;
    expect(receipt).toMatchObject({documentNavigations: 1, documentStarted: true, documentStatus: 200, entryCookie: false});
    await expect(page.locator(start ? "#start-title" : "#settings-title")).toBeVisible();
  } catch (error) {
    receipt.netError ??= errors.find(code => String(error?.message).includes(code)) ?? null;
    receipt.exitObserved = app ? app.exitCode !== null || app.signalCode !== null : null;
    receipt.loopbackAssetStatus = await fetch(new URL("/ui.css", expected), {signal: AbortSignal.timeout(1500)})
      .then(reply => reply.status, () => null);
    console.error("editor-open-failure", JSON.stringify(receipt));
    throw new Error("Editor open failed; see safe diagnostic");
  } finally {
    page.off("framenavigated", navigated);
    page.off("request", requested);
    page.off("requestfailed", failed);
  }
  return receipt;
}

test("first hash route settles immediately and history keeps the hovered primary button opaque", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-first-route-"));
  let editor;
  try {
    editor = await startEditor(home);
    await page.emulateMedia({colorScheme: "dark", reducedMotion: "no-preference"});
    await page.addInitScript(() => {
      window.firstMenu = new Promise(resolve => addEventListener("DOMContentLoaded", () => requestAnimationFrame(() => {
        const nav = document.getElementById("sections");
        resolve([nav.querySelector("[aria-current]")?.pathname, nav.getAnimations({subtree: true}).length]);
      })));
    });
    await page.goto(new URL("/#connection", editor.launcher).href);
    expect(await page.evaluate(() => window.firstMenu)).toEqual(["/connection", 0]);
    await openSection(page, "dump");
    const apply = page.locator('#dump-form button[value="apply"]');
    await apply.hover();
    await page.goBack();
    const observe = () => apply.evaluateHandle(button => {
      const frames = [];
      window.addEventListener("settings-section-change", () => requestAnimationFrame(function tick() {
        let opacity = 1;
        for (let node = button; node; node = node.parentElement) opacity *= Number(getComputedStyle(node).opacity);
        frames.push([button.matches(":hover"), opacity]);
        if (document.getElementById("dump").getAnimations().length) requestAnimationFrame(tick);
      }), {once: true});
      return frames;
    });
    for (const hover of [true, false]) {
      if (!hover) {
        await page.mouse.move(1, 1);
        await openSection(page, "clients");
      }
      const result = await observe();
      if (hover) await page.goForward();
      else await page.goBack();
      await expect(page.locator("#dump-title")).toBeFocused();
      await expect.poll(() => page.locator("#dump").evaluate(node => node.getAnimations().length)).toBe(0);
      const frames = await result.jsonValue();
      expect(frames.length).toBeGreaterThan(1);
      expect(frames.every(([over, opacity]) => over === hover && opacity === 1)).toBe(true);
      await result.dispose();
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("section navigation reveals just the incoming content and respects reduced motion", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-section-motion-"));
  let editor;
  try {
    editor = await startEditor(home);
    await page.emulateMedia({reducedMotion: "no-preference"});
    await page.goto(new URL("/clients", editor.launcher).href);
    const active = page.locator("main > section:not([hidden])");
    const links = page.locator("#sections a");
    const service = links.filter({hasText: "Служба MCP"});
    const clients = links.filter({hasText: "Клиенты"});
    const moving = () => active.evaluate(section => section.getAnimations().length);
    await expect(active).toHaveId("clients");
    expect(await moving()).toBe(0);
    const visit = async (id, action) => {
      const sample = await page.evaluateHandle(id => {
        const section = document.getElementById(id);
        const body = section.querySelector(".overview, .client > summary");
        const frames = [];
        const observe = () => {
          frames.push(Number(getComputedStyle(body).opacity));
          if (section.getAnimations().length) requestAnimationFrame(observe);
        };
        window.addEventListener("settings-section-change", () => requestAnimationFrame(observe), {once: true});
        return frames;
      }, id);
      await action();
      await expect(active).toHaveId(id);
      await expect(active.locator("h1")).toBeFocused();
      await expect(page.locator("#sections a[aria-current]")).toHaveAttribute("href", "/" + id);
      await expect.poll(moving).toBe(0);
      const frames = await sample.jsonValue();
      await sample.dispose();
      expect(frames.some(value => value > 0 && value < 1)).toBe(true);
      expect(frames.at(-1)).toBe(1);
    };
    await visit("service", () => service.click());
    await visit("clients", () => clients.press("Enter"));
    await visit("service", () => page.goBack());
    await visit("clients", () => page.goForward());
    await clients.click();
    expect(await moving()).toBe(0);
    const interrupted = await service.evaluateHandle(link => {
      const section = document.getElementById("service");
      const menu = document.getElementById("sections");
      const frames = [];
      matchMedia("(prefers-reduced-motion: reduce)").addEventListener("change", () => {
        frames.push([section.getAnimations().length, menu.getAnimations({subtree: true}).length,
          Number(getComputedStyle(section.querySelector(".overview")).opacity)]);
      }, {once: true});
      link.click();
      return {running: section.getAnimations().length, frames};
    });
    expect(await interrupted.evaluate(s => s.running)).toBe(1);
    await page.emulateMedia({reducedMotion: "reduce"});
    await expect.poll(() => interrupted.evaluate(s => s.frames)).toEqual([[0, 0, 1]]);
    await interrupted.dispose();
    await clients.press("Enter");
    await expect(active).toHaveId("clients");
    expect(await moving()).toBe(0);
    await page.emulateMedia({reducedMotion: "no-preference"});
    expect(await moving()).toBe(0);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("standalone direct routes open selected documents and follow browser history", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-clean-direct-routes-"));
  let editor;
  try {
    editor = await startEditor(home);
    const origin = new URL(editor.launcher).origin;
    expect.soft(new URL(editor.launcher).pathname === "/", "first launch uses the GUI root").toBe(true);
    const document = await page.goto(origin + "/connection");
    expect.soft(document?.status(), "one direct GET serves the selected document").toBe(200);
    if (document?.status() !== 200) await openEditor(page, editor.launcher, editor.app);
    await expect(page).toHaveTitle("Настройки MCP-1C");
    await expect(page.locator("#settings-title")).toBeVisible();
    const nav = page.getByRole("navigation", {name: "Разделы настроек"});
    const toService = nav.getByRole("link", {name: "Служба MCP", exact: true});
    await toService.click();
    await expect(page.locator("#service-title")).toBeVisible();
    const {pathname, hash} = new URL(page.url());
    expect.soft(pathname === "/service" && hash === "", "navigation writes a clean path").toBe(true);
    if (pathname !== "/service") return;
    await expect(toService).toHaveAttribute("aria-current", "page");
    await page.goBack();
    await expect(page).toHaveTitle("Настройки MCP-1C");
    await expect(page.locator("#settings-title")).toBeVisible();
    await page.goForward();
    await expect(page.locator("#service-title")).toBeVisible();
    await page.reload();
    await expect(page).toHaveTitle("Настройки MCP-1C");
    await expect(page.locator("#service-title")).toBeVisible();
    for (const [name, title] of [["start", "#start-title"], ["dump", "#dump-title"], ["epf", "#epf-title"], ["clients", "#clients-title"]]) {
      const loaded = await page.goto(origin + "/" + name);
      expect(loaded?.status()).toBe(200);
      await expect(page.locator(title)).toBeVisible();
    }
    await page.goto(origin + "/#connection");
    await expect(page.locator("#settings-title")).toBeVisible();
    expect(new URL(page.url()).pathname === "/connection" && new URL(page.url()).hash === "").toBe(true);
    await page.getByLabel("Название подключения").fill("Прямой вход с сохранённой базой");
    await page.getByLabel("Адрес сервиса 1С").fill("http://127.0.0.1:1/fixture");
    await page.getByLabel("Подключаться без пароля").check();
    await save(page);
    await expect(page.locator("#saved-settings [data-profile-revision]")).toHaveText("1");
    await page.goto(origin + "/start");
    await expect(page.locator("#start .b-sheet")).toHaveAttribute("data-step", "2");
    for (const address of ["/start#source-choices-title", "/#source-choices-title"]) {
      // Use a different document before opening the anchor to cover its initial load.
      await page.goto(origin + "/connection");
      await page.goto(origin + address);
      expect.soft(new URL(page.url()).pathname).toBe("/start");
      await expect.soft(page.locator("#start-choices")).toBeVisible({timeout: 2000});
      await page.reload();
      await expect.soft(page.locator("#start-choices")).toBeVisible({timeout: 2000});
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("a newer local copy opens its saved profile and a repeat reopens that owner", async ({page}) => {
  const previous = process.env.MCP_1C_TEST_MANUAL_PREVIOUS;
  test.skip(process.platform === "win32" || !binary || !previous, "Set both compatible GUI builds for the Unix runtime test.");
  const home = await mkdtemp(join(tmpdir(), "mcp-manual-handoff-"));
  const editors = [];
  try {
    const a = await startEditor(home, {}, previous);
    editors.push(a);
    await openEditor(page, a.launcher, a.app);
    const versionA = await page.locator(".version-footer code").textContent();
    await expect(page.locator("#mcp-endpoint")).toHaveText(/^http:\/\/127\.0\.0\.1:\d+\/mcp$/);
    const endpoint = await page.locator("#mcp-endpoint").textContent();
    const before = await localMCP(endpoint, "manual-handoff", page.request);
    expect((await before.tools()).tools.length).toBeGreaterThan(0);
    const theme = page.getByRole("button", {name: "Тёмная тема"});
    await theme.click();
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");

    const b = await startEditor(home);
    editors.push(b);
    await expect.poll(() => a.app.exitCode).toBe(0);
    expect(b.launcher !== a.launcher).toBe(true);
    await openEditor(page, b.launcher, b.app);
    await expect(page.locator(".version-footer code")).not.toHaveText(versionA);
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    expect(await page.locator("#mcp-endpoint").textContent() === endpoint).toBe(true);
    const after = await localMCP(endpoint, "manual-handoff", page.request);
    expect((await after.tools()).tools.length).toBeGreaterThan(0);
    await after.close();
    const repeat = await startEditor(home);
    editors.push(repeat);
    await expect.poll(() => repeat.app.exitCode).toBe(0);
    expect(repeat.launcher === b.launcher && b.app.exitCode === null).toBe(true);
  } finally {
    for (const editor of editors.reverse()) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("direct settings shows the first live status without a separate opener", async ({browser}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-direct-loader-"));
  let editor;
  const contexts = [];
  try {
    editor = await startEditor(home);
    for (const mobile of [false, true]) {
      const context = await browser.newContext({colorScheme: mobile ? "dark" : "light",
        reducedMotion: mobile ? "reduce" : "no-preference", viewport: mobile ? {width: 360, height: 740} : {width: 1280, height: 900}});
      contexts.push(context);
      const page = await context.newPage();
      let release;
      const hold = new Promise(resolve => { release = resolve; });
      await page.route("**/overview", async route => {
        await hold;
        if (mobile) await route.abort();
        else await route.continue();
      }, {times: 1});
      const loader = page.locator("#overview-loading");
      try {
        await openEditor(page, editor.launcher, editor.app, true);
        await expect(loader).toBeVisible();
        await expect(loader).toHaveText("Уточняем состояние службы…");
        await expect(page.locator("#start-title")).toBeVisible();
        await expect(page.locator("#name")).toBeHidden();
        await expect(page.getByRole("button", {name: "Открыть настройки", exact: true})).toHaveCount(0);
        expect(await loader.evaluate(node => getComputedStyle(node, "::before").animationName)).toBe(mobile ? "none" : "overview-spin");
        expect(await page.locator(".workspace").evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
        await page.locator("#start-title").focus();
      } finally {
        release();
      }
      await expect(loader).toBeHidden();
      await expect(page.locator("#start-title")).toBeFocused();
      if (mobile) {
        await expect(page.locator("#connection-error")).toBeVisible();
        await expect(page.locator("#connection-error")).toBeHidden();
        await expect(loader).toBeHidden();
      }
    }
    const noScript = await browser.newContext({javaScriptEnabled: false});
    contexts.push(noScript);
    const page = await noScript.newPage();
    await openEditor(page, editor.launcher, editor.app, true);
    await expect(page.locator("#overview-loading")).toBeHidden();
    await expect(page.locator("#name")).toBeHidden();
    await openEditor(page, editor.launcher, editor.app);
    await expect(page.locator("#name")).toBeVisible();
  } finally {
    for (const context of contexts) await context.close();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});


test("quick start and the connection page share one HTTP draft", async ({page}, testInfo) => {
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-quick-start-")));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app, true);
    const nav = page.getByRole("navigation", {name: "Разделы настроек"});
    const start = nav.getByRole("link", {name: "Быстрый старт"});
    const connection = nav.getByRole("link", {name: "Подключение к 1С"});
    const progress = page.getByRole("list", {name: "Быстрый старт"});
    const current = progress.locator('[aria-current="step"]');
    const methods = page.getByRole("group", {name: "Способы доступа к 1С"});
    const chooseHTTP = methods.getByRole("button", {name: /Есть адрес сервиса 1С/});
    const name = page.locator("#name");
    const secret = page.locator("#password");
    const show = page.getByRole("button", {name: "Показать пароль"});
    const hide = page.getByRole("button", {name: "Скрыть пароль"});
    const writes = [];
    page.on("request", request => {
      const action = new URL(request.url()).pathname.split("/").at(-1);
      if (request.method() === "POST" && (action === "save" || action === "probe")) writes.push(action);
    });

    await expect(start).toHaveAttribute("aria-current", "page");
    await expect(methods.getByRole("button")).toHaveCount(3);
    await expect(current).toContainText("Источник 1С");
    await expect(name).toBeHidden();
    await page.screenshot({path: testInfo.outputPath("start-desktop.png")});
    await chooseHTTP.click();
    await expect(current).toContainText("Проверка доступа");
    await expect(name).toHaveValue("");
    await name.fill("Синтетическое подключение");
    const address = "http://127.0.0.1:1/test/hs/mcp";
    await page.locator("#base").fill(address);
    await expect(show).toBeDisabled();
    await page.locator("#user").fill("fixture-user");
    await secret.fill(" local fixture ");
    await secret.evaluate(el => el.setSelectionRange(2, 6));
    await show.click();
    await expect(secret).toHaveAttribute("type", "text");
    expect(await secret.evaluate(el => [el.selectionStart, el.selectionEnd])).toEqual([2, 6]);
    await hide.press("Enter");
    await expect(secret).toHaveAttribute("type", "password");
    await show.click();
    await connection.click();
    await expect(secret).toHaveAttribute("type", "password");
    await expect(secret).toHaveValue(" local fixture ");
    await expect(name).toHaveValue("Синтетическое подключение");
    await expect(progress).toBeHidden();
    await expect(page.getByText("Изменить способ", {exact: true})).toBeHidden();
    await start.click();
    await expect(current).toContainText("Проверка доступа");
    await expect(page.locator("#settings")).toHaveCount(1);
    await expect(page.locator("#base")).toHaveValue(address);
    await expect(secret).toHaveAttribute("type", "password");
    await expect(secret).toHaveValue(" local fixture ");
    expect(writes).toEqual([]);

    await page.setViewportSize({width: 390, height: 844});
    await page.getByRole("button", {name: "К выбору источника"}).click();
    await expect(current).toContainText("Источник 1С");
    await expect(name).toBeHidden();
    await chooseHTTP.click();
    await expect(page.locator("#base")).toHaveValue(address);
    await expect(secret).toHaveAttribute("type", "password");
    await page.locator("#no-password").check();
    await expect(show).toBeHidden();
    await expect(secret).toHaveValue("");
    await page.locator("#base").focus();
    await expect(progress).toBeInViewport({ratio: 1});
    await expect(page.locator(".workspace")).toHaveJSProperty("scrollWidth", await page.locator(".workspace").evaluate(el => el.clientWidth));
    await page.screenshot({path: testInfo.outputPath("start-http-mobile.png")});
    await page.evaluate(() => { location.hash = "#base"; });
    await expect(page.locator('#sections a[href="/connection"]')).toHaveAttribute("aria-current", "page");
    expect(new URL(page.url()).pathname + new URL(page.url()).hash).toBe("/connection#base");
    await expect(page.locator("#base")).toBeFocused();
    await expect(page.locator("#base")).toHaveValue(address);
    await expect(secret).toHaveValue("");
    expect(writes).toEqual([]);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

// Chrome serializes color-mix() as fractional sRGB, even at the two endpoints.
function buttonColor(css) {
  const match = /^color\(srgb ([\d.]+) ([\d.]+) ([\d.]+)(?: \/ ([\d.]+))?\)$/.exec(css);
  if (!match) return css;
  const channels = match.slice(1, 4).map(n => Math.round(Number(n) * 255)).join(", ");
  return match[4] == null ? `rgb(${channels})` : `rgba(${channels}, ${match[4]})`;
}

test("settings action buttons keep visible borders without changing their size", async ({page}, testInfo) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-action-borders-"));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    const paint = locator => locator.evaluate(node => {
      const style = getComputedStyle(node);
      const size = node.getBoundingClientRect();
      return {color: style.borderTopColor, line: style.borderTopStyle, width: style.borderTopWidth,
        fill: style.backgroundColor, size: [size.width, size.height]};
    });
    const assertBorder = async button => {
      await expect(button).toBeVisible();
      await page.mouse.move(0, 0);
      const rested = await paint(button);
      const label = (await button.textContent()).trim();
      expect.soft(rested.line, label).toBe("solid");
      expect.soft(rested.width, label).toBe("1px");
      expect.soft(rested.color, label).not.toBe("rgba(0, 0, 0, 0)");
      expect.soft(rested.color, label).not.toBe(buttonColor(rested.fill));
      if (await button.isEnabled()) {
        await button.hover();
        expect.soft((await paint(button)).size, label).toEqual(rested.size);
      }
      return rested;
    };
    for (const [width, colorScheme] of [[1180, "light"], [390, "dark"]]) {
      await page.setViewportSize({width, height: 900});
      await page.emulateMedia({colorScheme, reducedMotion: "reduce"});
      await expect(page.locator("html")).toHaveAttribute("data-theme", colorScheme);
      await openSection(page, "connection");
      const primary = await assertBorder(page.getByRole("button", {name: "Сохранить и проверить", exact: true}));
      const secondary = await assertBorder(page.getByRole("button", {name: "Проверить без сохранения", exact: true}));
      const saveOnly = await assertBorder(page.getByRole("button", {name: "Только сохранить", exact: true}));
      expect(primary.fill).not.toBe(secondary.fill);
      expect(buttonColor(saveOnly.fill)).toBe("rgba(0, 0, 0, 0)");
      expect((await paint(page.locator("#password-visibility"))).width).toBe("0px");
      expect((await paint(page.locator("#connection-advanced > summary"))).width).toBe("0px");
      await page.mouse.move(0, 0);
      await page.screenshot({path: testInfo.outputPath(`button-http-${width}-${colorScheme}.png`)});

      await openSection(page, "service");
      await assertBorder(page.locator("#stop"));
      if (!await page.locator("#diagnostics").evaluate(node => node.open)) await page.locator("#diagnostics-title").click();
      await assertBorder(page.getByRole("link", {name: "Открыть журнал", exact: true}));
      await page.mouse.move(0, 0);
      await page.screenshot({path: testInfo.outputPath(`button-service-${width}-${colorScheme}.png`)});
      await openSection(page, "dump");
      await page.locator("#project-options > summary").click();
      const disabled = page.locator('#project-inspection button[type="submit"]');
      await expect(disabled).toBeDisabled();
      await expect(disabled).toHaveCSS("cursor", "not-allowed");
      await assertBorder(disabled);
      await page.locator("#project-options > summary").click();

      await page.setViewportSize({width: 390, height: 900});
      await openSection(page, "start");
      await page.getByRole("button", {name: /Есть адрес сервиса 1С/}).click();
      await assertBorder(page.getByRole("button", {name: "К выбору источника", exact: true}));
      await assertBorder(page.getByRole("button", {name: "Только сохранить", exact: true}));
      await page.getByRole("button", {name: "К выбору источника", exact: true}).click();
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("button hover keeps dark primary contrast and live reduced motion settles the switch", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-control-motion-"));
  let editor;
  try {
    editor = await startEditor(home);
    await page.emulateMedia({colorScheme: "dark", reducedMotion: "no-preference"});
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "dump");
    const apply = page.locator('#dump-form button[value="apply"]');
    await page.mouse.move(1, 1);
    for (const hover of [true, false]) {
      const sample = await apply.evaluateHandle(button => {
        const colors = new Set();
        const record = () => colors.add(getComputedStyle(button).backgroundColor);
        record();
        const timer = () => {
          record();
          if (button.getAnimations().length) requestAnimationFrame(timer);
        };
        button.addEventListener("transitionstart", timer, {once: true});
        return () => { record(); return [...colors]; };
      });
      if (hover) await apply.hover();
      else await page.mouse.move(1, 1);
      await apply.evaluate(button => Promise.allSettled(button.getAnimations().map(anim => anim.finished)));
      const colors = await sample.evaluate(read => read());
      await sample.dispose();
      expect(colors.length).toBeGreaterThan(2);
      for (const color of colors) expect(contrast("#ffffff", buttonColor(color))).toBeGreaterThanOrEqual(4.5);
    }
    await openSection(page, "connection");
    const toggle = page.locator("#no-password");
    await toggle.focus();
    await page.keyboard.press("Space");
    await expect(toggle).toBeChecked();
    expect(await toggle.evaluate(node => node.getAnimations({subtree: true}).length)).toBeGreaterThan(0);
    await page.emulateMedia({reducedMotion: "reduce"});
    expect(await toggle.evaluate(node => node.getAnimations({subtree: true}).length)).toBe(0);
    await page.keyboard.press("Space");
    await expect(toggle).not.toBeChecked();
    await expect(toggle).toBeFocused();
    expect(await toggle.evaluate(node => node.getAnimations({subtree: true}).length)).toBe(0);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test.describe("pointer focus", () => {
  test.use({hasTouch:true});
  test("labels and typing keep the caret without a keyboard ring", async ({page}) => {
    const home = await mkdtemp(join(tmpdir(), "mcp-focus-"));
    let editor;
    try {
      editor = await startEditor(home);
      await openEditor(page, editor.launcher, editor.app);
      const name = page.locator("#name");
      await page.locator('label[for=name] .label-text').click();
      await expect(name).toBeFocused();
      await expect(name).toHaveCSS("outline-style", "none");
      await page.keyboard.type("abc");
      await expect(name).toHaveValue("abc");
      await expect(name).toHaveCSS("outline-style", "none");
      await page.keyboard.press("Tab");
      await expect(page.locator(":focus")).toHaveCSS("outline-style", "solid");
      await page.keyboard.press("Shift+Tab");
      await expect(name).toBeFocused();
      await expect(name).toHaveCSS("outline-style", "solid");
      await name.tap();
      await expect(name).toBeFocused();
      await expect(name).toHaveCSS("outline-style", "none");
    } finally {
      if (editor) await stopEditor(editor.app);
      await rm(home, {recursive: true, force: true});
    }
  });
});

test("password eye and failed HTTP options keep stable appearance and keyboard access", async ({page}, testInfo) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-http-presentation-"));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    const password = page.locator("#password");
    const eye = page.locator("#password-visibility");
    const advanced = page.locator("#connection-advanced");
    const summary = advanced.locator("summary");
    const timeout = page.locator("#timeout");
    const paint = () => eye.evaluate(node => ({
      color: getComputedStyle(node.querySelector("svg")).color, background: getComputedStyle(node).backgroundColor,
      width: node.getBoundingClientRect().width,
    }));
    await page.locator("#name").fill("Учебная база");
    await page.locator("#base").fill("http://127.0.0.1:1/test/hs/mcp");
    await page.locator("#user").fill("fixture");
    await password.fill("synthetic");
    for (const [width, colorScheme] of [[1180, "light"], [390, "dark"]]) {
      await page.setViewportSize({width, height: 900});
      await page.emulateMedia({colorScheme, reducedMotion: "no-preference"});
      await expect(page.locator("html")).toHaveAttribute("data-theme", colorScheme);
      await page.mouse.move(0, 0);
      const before = await paint();
      await eye.hover();
      await expect.poll(async () => (await paint()).color).not.toBe(before.color);
      const hovered = await paint();
      expect.soft(hovered.background).toBe("rgba(0, 0, 0, 0)");
      expect(hovered.width).toBeGreaterThanOrEqual(44);
      await password.focus();
      await page.keyboard.press("Tab");
      await expect(eye).toBeFocused();
      await expect(eye).toHaveCSS("outline-style", "solid");
      await page.keyboard.press("Space");
      await expect(password).toHaveAttribute("type", "text");
      await page.keyboard.press("Enter");
      await expect(password).toHaveAttribute("type", "password");
      await page.screenshot({path: testInfo.outputPath(`password-${width}-${colorScheme}.png`)});
    }
    await summary.click();
    await expect(advanced.locator(".connection-advanced-body")).toHaveCSS("padding", "12px");
    await timeout.fill("0");
    await summary.click();
    await save(page);
    await expect(timeout).toBeFocused();
    await expect(timeout).toHaveAttribute("aria-invalid", "true");
    await expect(advanced).toHaveAttribute("open", "");
    const bodyHeight = () => advanced.evaluate(node =>
      node.getBoundingClientRect().height - node.querySelector("summary").getBoundingClientRect().height);
    const next = page.locator('#settings button[value="save-probe"]');
    await summary.focus();
    const closingTab = await advanced.evaluateHandle(details => {
      const receipt = {};
      function onKey(event) {
        if (event.key !== "Tab") return;
        document.removeEventListener("keydown", onKey, true);
        receipt.open = details.open;
        receipt.contentHeight = details.getBoundingClientRect().height - details.querySelector("summary").getBoundingClientRect().height;
        document.addEventListener("focusin", ({target}) => {
          receipt.destination = target.id || target.value;
        }, {once: true});
      }
      document.addEventListener("keydown", onKey, true);
      return receipt;
    });
    await page.keyboard.press("Space");
    await page.keyboard.press("Tab");
    const duringClose = await closingTab.jsonValue();
    await closingTab.dispose();
    expect(duringClose.open).toBe(false);
    expect(duringClose.contentHeight).toBeGreaterThan(2);
    expect(duringClose.destination).toBe("save-probe");
    await expect.poll(bodyHeight).toBeLessThanOrEqual(2);
    await expect(next).toBeFocused();
    await expect(advanced).not.toHaveAttribute("open", "");
    await page.keyboard.press("Shift+Tab");
    await expect(summary).toBeFocused();
    await page.keyboard.press("Enter");
    await page.keyboard.press("Space");
    await page.keyboard.press("Enter");
    await page.keyboard.press("Tab");
    await expect(advanced.locator('.help-trigger[aria-controls="timeout-help"]')).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(timeout).toBeFocused();
    await expect(timeout).toHaveAttribute("aria-invalid", "true");
    await page.emulateMedia({reducedMotion: "reduce"});
    await summary.focus();
    await page.keyboard.press("Space");
    await expect(advanced).not.toHaveAttribute("open", "");
    expect(await bodyHeight()).toBeLessThanOrEqual(2);
    await page.keyboard.press("Tab");
    await expect(next).toBeFocused();
    await page.keyboard.press("Shift+Tab");
    await expect(summary).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(advanced).toHaveAttribute("open", "");
    await page.keyboard.press("Tab");
    await expect(advanced.locator('.help-trigger[aria-controls="timeout-help"]')).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(timeout).toBeFocused();
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

for (const missing of ["interpolate-size: allow-keywords", "interactivity: inert", ""])
test("disclosure animates height and keeps native focus order " + (missing || "native"), async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-grid-disclosure-"));
  let editor;
  try {
    if (missing) await page.addInitScript(feature => {
      const supports = CSS.supports.bind(CSS);
      CSS.supports = (...args) => args[0] !== feature && supports(...args);
    }, missing);
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.emulateMedia({reducedMotion: "no-preference"});
    const advanced = page.locator("#connection-advanced");
    const summary = advanced.locator(":scope > summary");
    const field = page.locator("#timeout");
    const next = page.locator('#settings button[value="save-probe"]');
    await expect(advanced).toHaveClass(missing ? /grid-disclosure/ : /native-disclosure/);
    const measure = details => details.evaluate(async node => {
      const summary = node.querySelector("summary");
      const height = () => node.getBoundingClientRect().height - summary.getBoundingClientRect().height;
      const start = height();
      summary.click();
      const began = performance.now();
      const frames = [];
      while (performance.now() - began < 320) {
        await new Promise(requestAnimationFrame);
        frames.push({height: height(), radius: parseFloat(getComputedStyle(summary).borderBottomLeftRadius),
          visible: getComputedStyle(node, "::details-content").visibility === "visible" && getComputedStyle(node, "::details-content").contentVisibility !== "hidden"});
      }
      return {start, frames, end: height()};
    });
    const expectMovement = async details => {
      const opening = await measure(details);
      const closing = await measure(details);
      expect(opening.start).toBeLessThanOrEqual(2);
      expect(opening.end).toBeGreaterThan(10);
      expect(closing.end).toBeLessThanOrEqual(2);
      for (const {start, end, frames} of [opening, closing]) {
        expect(frames.some(({height, visible}) => visible && height > Math.min(start, end) + 2 &&
          height < Math.max(start, end) - 2)).toBe(true);
      }
      expect(closing.frames.at(-1).visible).toBe(false);
      for (const {frames} of [opening, closing]) expect(frames.some(({radius}) => radius > 0 && radius < 9)).toBe(true);
    };
    await expectMovement(advanced);

    // Check an interrupted transition at the preference change, before a stale animation can finish.
    const interrupted = await advanced.evaluateHandle(async node => {
      const summary = node.firstElementChild, frames = [];
      const measure = () => ({
        height: node.getBoundingClientRect().height,
        radius: parseFloat(getComputedStyle(summary).borderBottomLeftRadius),
        transitions: node.getAnimations({subtree: true}).filter(a => a.transitionProperty).map(a => a.transitionProperty),
      });
      matchMedia("(prefers-reduced-motion: reduce)").addEventListener("change", () => frames.push(measure()), {once: true});
      summary.click();
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      return {frames, running: measure().transitions};
    });
    expect(await interrupted.evaluate(o => o.running)).toContain("transform");
    await page.emulateMedia({reducedMotion: "reduce"});
    await expect.poll(() => interrupted.evaluate(o => o.frames.length)).toBe(1);
    const [frame] = (await interrupted.jsonValue()).frames;
    expect(frame.transitions).toEqual([]);
    expect(frame.radius).toBe(0);
    expect(frame.height).toBeCloseTo(await advanced.evaluate(node => node.getBoundingClientRect().height), 1);
    await summary.click();
    await page.emulateMedia({reducedMotion: "no-preference"});
    await summary.focus();
    await page.keyboard.press("Enter");
    await page.keyboard.press("Tab");
    await expect(advanced.locator(".help-trigger").first()).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(field).toBeFocused();
    await page.keyboard.press("Shift+Tab");
    await expect(advanced.locator(".help-trigger").first()).toBeFocused();
    await page.keyboard.press("Shift+Tab");
    await expect(summary).toBeFocused();
    await page.keyboard.press("Space");
    await page.keyboard.press("Tab");
    await expect(next).toBeFocused();
    await page.keyboard.press("Shift+Tab");
    await expect(summary).toBeFocused();
    await page.keyboard.press("Enter");
    await page.keyboard.press("Space");
    await page.keyboard.press("Enter");
    await page.keyboard.press("Tab");
    await expect(advanced.locator(".help-trigger").first()).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(field).toBeFocused();
    await page.locator("#name").fill("Учебная база");
    await page.locator("#base").fill("http://127.0.0.1:1/test/hs/mcp");
    await page.locator("#no-password").check();
    await field.fill("0");
    await summary.click();
    await save(page);
    await expect(field).toHaveAttribute("aria-invalid", "true");
    await expect(field).toBeFocused();

    await openSection(page, "dump");
    const project = page.locator("#project-options");
    await project.locator(":scope > summary").click();
    const nested = project.locator("#project-designer-options");
    await nested.locator(":scope > summary").scrollIntoViewIfNeeded();
    await expectMovement(nested);
    await expect(project).toHaveAttribute("open", "");
    await page.emulateMedia({reducedMotion: "reduce"});
    const reduced = await measure(nested);
    expect(reduced.frames.every(({height}) => Math.abs(height - reduced.end) < 1)).toBe(true);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("quick start advances only after the saved HTTP check", async ({page}) => {
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-quick-start-check-")));
  const reached = [];
  let healthy = true;
  const upstream = firstChatUpstream(() => {
    reached.push(healthy);
    return healthy;
  });
  let editor;
  try {
    upstream.listen(0, "127.0.0.1");
    await once(upstream, "listening");
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app, true);
    const progress = page.getByRole("list", {name: "Быстрый старт"});
    const current = progress.locator('[aria-current="step"]');
    const next = page.getByRole("button", {name: "Выбрать приложение"});
    const writes = [];
    page.on("request", request => {
      const action = new URL(request.url()).pathname.split("/").at(-1);
      if (request.method() === "POST" && (action === "save" || action === "probe")) writes.push(action);
    });
    const check = async (action, tone) => {
      const checked = page.waitForResponse(item => item.request().method() === "POST" && item.url().endsWith("/probe"), {timeout: 11_000});
      await action();
      const response = await checked;
      expect(response.status()).toBe(200);
      const reply = await response.json();
      expect(reply.Status.Tone, `publication calls ${reached.length}`).toBe(tone);
      await expect(page.locator("#status")).toHaveAttribute("data-tone", tone);
    };
    await page.getByRole("button", {name: /Есть адрес сервиса 1С/}).click();
    const address = `http://127.0.0.1:${upstream.address().port}/test/hs/mcp`;
    await page.locator("#base").fill(address);
    await page.locator("#name").fill("Синтетическое подключение");
    await page.locator("#no-password").check();
    await check(() => page.locator("#base").press("Enter"), "success");
    await expect(next).toBeHidden();
    expect(writes).toEqual(["probe"]);
    healthy = false;
    await check(() => page.locator('#settings button[value="save-probe"]').click(), "error");
    await expect(next).toBeHidden();
    expect(writes).toEqual(["probe", "save", "probe"]);
    healthy = true;
    await check(() => page.getByRole("button", {name: "Повторить проверку"}).click(), "success");
    await expect(next).toBeVisible();
    expect(writes).toEqual(["probe", "save", "probe", "probe"]);
    await openSection(page, "connection");
    await expect(page.getByRole("link", {name: "Перейти к клиентам"})).toBeVisible();
    await expect(next).toBeHidden();
    await openSection(page, "start");
    await next.click();
    await expect(current).toContainText("Приложение");
    await expect(page.locator("#start .client-toggle")).toHaveCount(2);
    await expandClient(page.locator('#start [data-client="codex"]'));
    await expect(page.locator("#client-codex")).toBeVisible();
    await openSection(page, "clients");
    await expect(page.locator("#clients #client-codex")).toBeVisible();
    await page.goBack();
    await expect(page.locator("#start #client-codex")).toBeVisible();
    await progress.getByRole("button", {name: "Проверка доступа, пройдено"}).click();
    await expect(next).toBeVisible();
    await page.reload();
    await expect(next).toBeVisible();
    await expect(page.locator("#base")).toHaveValue(address);
    await expect(page.locator("#password")).toHaveValue("");
  } finally {
    if (editor) await stopEditor(editor.app);
    if (upstream.listening) await new Promise(resolve => upstream.close(resolve));
    await rm(home, {recursive: true, force: true});
  }
});

test("quick start and the working sections share EPF and dump forms", async ({page}) => {
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-quick-start-sources-")));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app, true);
    const start = page.locator("#start");
    const startLink = page.locator('#sections a[href="/start"]');
    const sources = start.getByRole("group", {name: "Способы доступа к 1С"});
    const current = start.locator('[aria-current="step"]');
    const actions = [];
    page.on("request", request => {
      if (request.method() === "POST") actions.push(new URL(request.url()).pathname.split("/").at(-1));
    });
    await sources.getByRole("button", {name: /1С открыта на этом компьютере/}).click();
    await expect(startLink).toHaveAttribute("aria-current", "page");
    await expect(current).toContainText("Проверка доступа");
    await expect(start.locator("#epf-toggle")).toBeVisible();
    await expect(page.locator("#epf")).toBeHidden();
    await openSection(page, "epf");
    await expect(page.locator("#epf #epf-toggle")).toBeVisible();
    await expect(page.locator("#epf > header p")).toHaveCount(0);
    await expect(page.locator("#epf .epf-instructions li").first()).toContainText("При удалённом рабочем столе используйте тот же удалённый сеанс.");
    await openSection(page, "start");
    await expect(start.locator("#epf-toggle")).toBeVisible();
    await start.locator('[data-start-step="1"]').click();
    await sources.getByRole("button", {name: /Есть папка с выгрузкой/}).click();
    await expect(startLink).toHaveAttribute("aria-current", "page");
    await expect(start.locator("#dump-form")).toBeVisible();
    await expect(start.locator('[data-choose-folder="dump-path"]')).toBeVisible();
    await expect(start.locator("#dump-path")).toHaveAccessibleDescription(/^Можно вставить полный путь\. В Конфигураторе/);
    const folder = await dumpFixture(home, "WizardXML", 0);
    await page.locator("#dump-path").fill(folder);
    await page.locator("#dump-mode").selectOption("epf");
    await start.locator("#dump-advanced > summary").click();
    const cache = join(home, "draft cache");
    await start.locator("#dump-cache-directory").fill(cache);
    await start.locator("#project-options > summary").click();
    await start.locator("#project-root").fill(folder);
    await openSection(page, "dump");
    await expect(page.locator("#dump #dump-form")).toBeVisible();
    await expect(page.locator("#dump > header p")).toHaveText("MCP использует выгрузку для поиска по структуре и коду конфигурации 1С.");
    await expect(page.locator("#dump-path")).toHaveValue(folder);
    await expect(page.locator("#dump-mode")).toHaveValue("epf");
    await expect(page.locator("#dump-cache-directory")).toHaveValue(cache);
    await expect(page.locator("#project-root")).toHaveValue(folder);
    await openSection(page, "start");
    await expect(start.locator("#dump-path")).toHaveValue(folder);
    await expect(page.locator("#dump-form")).toHaveCount(1);
    await expect(page.locator("#epf-toggle")).toHaveCount(1);
    await start.locator('[data-start-step="1"]').click();
    await sources.getByRole("button", {name: /Есть адрес сервиса 1С/}).click();
    await start.locator("#start-install > summary").click();
    const install = start.locator("#extension-install");
    await expect(install).toBeVisible();
    await install.locator("#extension-base-type").selectOption("server");
    await install.locator("#extension-server").fill("synthetic-server");
    await install.locator("#extension-user").fill("synthetic-user");
    await install.locator("#extension-password").fill(" synthetic password ");
    await openSection(page, "connection");
    await expect(page.locator("#connection #extension-install")).toBeVisible();
    await expect(page.locator("#extension-server")).toHaveValue("synthetic-server");
    await expect(page.locator("#extension-user")).toHaveValue("");
    await expect(page.locator("#extension-password")).toHaveValue("");
    await expect(page.locator("#extension-install")).toHaveCount(1);
    expect(actions).toEqual([]);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("quick start runs EPF and dump operations with confirmation and a private copy receipt", async ({page}, testInfo) => {
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-quick-start-live-sources-")));
  let editor, session;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app, true);
    const start = page.locator("#start");
    const sources = start.getByRole("group", {name: "Способы доступа к 1С"});
    const chooseSource = start.locator('[data-start-step="1"]');
    const dialog = page.locator("#source-confirmation");
    const actions = [];
    page.on("request", request => {
      if (request.method() === "POST") actions.push(new URL(request.url()).pathname.split("/").at(-1));
    });
    await page.evaluate(() => {
      const receipt = {writes: 0, matched: false, reject: false};
      window.quickStartCodeCopy = receipt;
      Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
        writeText: async value => {
          receipt.writes++;
          receipt.matched = value === document.querySelector("#epf-code").textContent;
          if (receipt.reject) throw new Error("clipboard unavailable");
        },
      }});
    });

    await sources.getByRole("button", {name: /1С открыта на этом компьютере/}).click();
    await expectEPFStartMarker(start.locator(".epf-instructions"), testInfo.outputPath("wizard-epf-number-before-enable.png"));
    await start.getByRole("button", {name: "Включить EPF", exact: true}).click();
    await expect(dialog).toBeHidden();
    await expect(start.locator("#epf-availability")).toHaveText("Ожидает подключения из 1С");
    await expect(start.locator("#epf-port")).toHaveText(/^\d+$/);
    await expectGap(start.locator("#epf-port-row"), "dt", "dd", 8);
    await expect(start.getByRole("button", {name: "Выбрать приложение"})).toBeHidden();
    await start.getByRole("button", {name: "Получить код", exact: true}).click();
    const copy = start.getByRole("button", {name: "Скопировать код", exact: true});
    const status = start.locator("#epf-copy-code-status");
    await expect(copy).toHaveClass(/button-secondary action-icon/);
    await expect(copy).toHaveAccessibleName("Скопировать код");
    await expect(start.locator("#epf-deadline")).toHaveAttribute("datetime", /^\d{4}-/);
    const code = start.locator("#epf-code-row");
    await expectGap(code, "dt:first-of-type", "dd:first-of-type", 8);
    await expectGap(code, "dt:last-of-type", "dd:last-of-type", 8);
    await copy.click();
    await expectCopyNotice(page, status, "Код скопирован");
    await page.evaluate(() => { window.quickStartCodeCopy.reject = true; });
    await copy.click();
    await expect(status).toHaveText("Скопируйте код вручную.");
    expect(await page.evaluate(() => window.quickStartCodeCopy)).toEqual({writes: 2, matched: true, reject: true});
    await chooseSource.click();
    await expect(start.locator("#epf-code-row")).toBeHidden();
    await expect(page.locator("#epf-code")).toBeEmpty();
    await sources.getByRole("button", {name: /1С открыта на этом компьютере/}).click();
    await expect(start.locator("#epf-availability")).toHaveText("Ожидает подключения из 1С");
    await expect(copy).toBeHidden();
    expect(actions).toEqual(["epf", "epf-code"]);

    await chooseSource.click();
    await sources.getByRole("button", {name: /Есть папка с выгрузкой/}).click();
    const folder = await dumpFixture(home, "WizardXML", 0);
    const mode = start.locator("#dump-mode");
    const apply = start.getByRole("button", {name: "Подключить выгрузку", exact: true});
    await start.locator("#dump-path").fill(folder);
    await mode.selectOption("epf");
    await apply.click();
    await expect(start.locator("#dump-active")).toHaveText(folder);
    const cache = start.locator("#dump-advanced");
    await cache.locator(":scope > summary").click();
    await expect(cache.locator(".dump-index-path")).toBeVisible();
    await expectGap(cache, ".dump-index-path", "#diagnostics-cache-dump", 12);
    await cache.locator(":scope > summary").click();
    await expect(start.locator("#dump-source")).toHaveText("Выгрузка и EPF");
    await expect(start.locator("#dump-source-status")).toContainText("EPF ожидает подключения");
    const next = start.getByRole("button", {name: "Выбрать приложение"});
    await expect(next).toBeVisible();
    await mode.selectOption("offline");
    await expect(next).toBeHidden();
    const previousViewport = page.viewportSize();
    const keepEPF = "Отключить выгрузку и оставить EPF";
    const disable = start.getByRole("button", {name: keepEPF, exact: true});
    await expect(disable).toHaveClass(/button-danger/);
    for (const [width, colorScheme] of [[1180, "light"], [390, "dark"]]) {
      await page.setViewportSize({width, height: 844});
      await page.emulateMedia({colorScheme});
      await expect(page.locator("html")).toHaveAttribute("data-theme", colorScheme);
      await expectDumpActionLayout(start, width === 390);
      await start.locator("#dump-form > .dump-actions").screenshot({path: testInfo.outputPath(`wizard-dump-actions-${width}.png`)});
    }
    expect(await disable.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
    await expect.soft(start.locator("#dump-remove-note")).toBeHidden({timeout: 1000});
    await expect.soft(disable).toHaveAccessibleDescription("", {timeout: 1000});
    await expect(disable).toHaveAttribute("type", "button");
    await expect(start.locator("#dump-live-epf")).toBeHidden();
    const connectEPF = start.getByRole("link", {name: "Подключить обработку", exact: true});
    await expectSecondaryActionLink(connectEPF, "/epf");
    await connectEPF.focus();
    await page.keyboard.press("Shift+Tab");
    await page.keyboard.press("Tab");
    await expect(connectEPF).toBeFocused();
    await expect(connectEPF).toHaveCSS("outline-style", "solid");
    const wizardURL = page.url();
    const work = start.locator("#start-work");
    const watchSwitch = () => work.evaluateHandle(panel => {
      const frames = {heights: [panel.offsetHeight], opaque: true};
      window.addEventListener("start-panel-change", () => requestAnimationFrame(function tick() {
        frames.heights.push(panel.offsetHeight);
        frames.opaque &&= getComputedStyle(panel.lastElementChild).opacity === "1";
        if (panel.getAnimations().length) requestAnimationFrame(tick);
      }), {once: true});
      return frames;
    });
    const expectSwitch = async recording => {
      await expect.poll(() => work.evaluate(panel => panel.getAnimations().length)).toBe(0);
      const {heights, opaque} = await recording.jsonValue();
      expect(new Set(heights).size).toBeGreaterThan(2);
      expect(opaque).toBe(true);
      await expect(start.locator("#start-title")).toBeFocused();
      expect(page.url()).toBe(wizardURL);
    };
    const toEPF = await watchSwitch();
    await page.keyboard.press("Enter");
    await expect(start.locator("#epf-availability")).toHaveText("Ожидает подключения из 1С");
    await expectSwitch(toEPF);
    const toDump = await watchSwitch();
    await start.locator('[data-start-route][href="/dump"]:visible').click();
    await expectSwitch(toDump);
    await expect(mode).toHaveValue("offline");
    await expect(start.locator("#dump-active")).toHaveText(folder);
    await chooseSource.click();
    await sources.getByRole("button", {name: /Есть папка с выгрузкой/}).click();
    await expect(mode).toHaveValue("offline");
    await expect(start.locator("#dump-active")).toHaveText(folder);
    await disable.click();
    await expect(dialog.locator("p")).toHaveText(/Для запросов к базе по-прежнему нужен EPF.*Чтение файлов выгрузки прекратится.*Выбор папки снимется.*Файлы останутся/);
    await page.keyboard.press("Escape");
    await expect(disable).toBeFocused();
    await expect(dialog).toBeHidden();
    await disable.click();
    expect(actions.filter(item => item === "dump-action")).toHaveLength(1);
    await dialog.getByRole("button", {name: keepEPF, exact: true}).click();
    await expect(start.locator("#dump-source")).toHaveText("EPF");
    await expect(start.locator("#dump-active")).toHaveText("Выгрузка не подключена");
    expect(actions.filter(item => item === "dump-action")).toHaveLength(2);
    await page.setViewportSize(previousViewport);
    await page.emulateMedia({colorScheme: null});
    await start.locator("#dump-path").fill(folder);
    await mode.selectOption("epf");
    await clickSourceAction(apply);
    await expect(start.locator("#dump-active")).toHaveText(folder);
    await mode.selectOption("offline");
    await apply.click();
    await expect(dialog).toBeVisible();
    await expect(dialog).toContainText("Запросы к 1С будут выключены");
    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await expect(apply).toBeFocused();
    expect(actions.filter(item => item === "dump-action")).toHaveLength(3);
    await apply.click();
    await dialog.getByRole("button", {name: "Продолжить", exact: true}).click();
    await expect(start.locator("#dump-source")).toHaveText("Только выгрузка");
    await expect(start.locator("#dump-active")).toHaveText(folder);
    await expect(next).toBeVisible();
    expect(actions.filter(item => item === "dump-action")).toHaveLength(4);
    await next.click();
    await expect(start.locator('[aria-current="step"]')).toContainText("Приложение");
    await start.getByRole("button", {name: "Проверка доступа, пройдено"}).click();
    await expect(mode).toHaveValue("offline");
    await expect(start.locator("#dump-path")).toHaveValue(folder);
    session = await localMCP(await page.locator("#mcp-endpoint").textContent(), "wizard-dump", page.request);
    const metadata = await session.call("metadata_summary", {kind: "configuration"});
    expect(metadata.error).toBe(false);
    expect(metadata.text).toContain("WizardXML");
    const query = await session.call("execute_query", {query: "ВЫБРАТЬ 1"});
    expect(query.error).toBe(true);
    expect(query.text).toContain("Только выгрузка");
  } finally {
    try {
      if (session) await session.close();
    } finally {
      if (editor) await stopEditor(editor.app);
      await rm(home, {recursive: true, force: true});
    }
  }
});

test("quick start opens a real first question for the selected client", async ({page}, testInfo) => {
  test.skip(process.platform === "win32", "This scenario uses a controlled Unix PATH.");
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-quick-start-client-")));
  const codex = join(home, "codex"), claude = join(home, "claude"), bins = join(home, "bin");
  let editor;
  try {
    for (const dir of [codex, claude, bins]) await mkdir(dir, {mode: 0o700});
    editor = await startEditor(home, {PATH: bins, CODEX_HOME: codex, CLAUDE_CONFIG_DIR: claude});
    const folder = await dumpFixture(home, "FirstQuestionXML", 0);
    await openEditor(page, editor.launcher, editor.app, true);
    await page.setViewportSize({width: 390, height: 844});
    const start = page.locator("#start");
    const current = start.locator('[aria-current="step"]');
    await start.getByRole("button", {name: /Есть папка с выгрузкой/}).click();
    await start.locator("#dump-path").fill(folder);
    await start.getByRole("button", {name: "Подключить выгрузку", exact: true}).click();
    await start.getByRole("button", {name: "Выбрать приложение"}).click();
    await expect(current).toContainText("Приложение");
    expect(await start.evaluate(step => ({
      tabs: step.querySelectorAll("[data-start-client]").length,
      visible: [...step.querySelectorAll(".client-toggle")].filter(s => s.getClientRects().length).map(s => s.parentElement.dataset.client),
    }))).toEqual({tabs: 0, visible: ["codex", "claude"]});
    const panel = start.locator(".client-panel");
    const endpoint = await panel.locator("#client-list").getAttribute("data-endpoint");
    const codexRow = panel.locator('[data-client="codex"]');
    const claudeRow = panel.locator('[data-client="claude"]');
    for (const [row, status, style] of [[codexRow, "Требуется проверка", /button-secondary/], [claudeRow, "Записи нет", /button-primary/]]) {
      await expect(row.locator("form")).toBeHidden();
      await expect(row.locator("[data-registration]")).toHaveText(status);
      await expect(row.locator("[value=add]")).toHaveClass(style);
      await expect(row.locator("[value=add]")).toBeEnabled();
    }
    await expect(panel.locator("#client-source-facts")).toBeVisible();
    await expect(panel.locator("#client-source-current")).toHaveText("Только выгрузка");
    await expect(start.locator("#start-source")).toBeHidden();
    await expect(panel.locator(".client-other")).toBeVisible();
    await expect(panel.locator("[data-first-guide]:visible")).toHaveCount(0);
    for (const colorScheme of ["dark", "light"]) {
      await page.emulateMedia({colorScheme});
      await expect(page.locator("html")).toHaveAttribute("data-theme", colorScheme);
      for (const width of [1280, 320, 390]) {
        await page.setViewportSize({width, height: 844});
        expect(await start.evaluate(node => node.scrollWidth - node.clientWidth)).toBeLessThanOrEqual(1);
        await page.screenshot({path: testInfo.outputPath(`wizard-clients-${width}-${colorScheme}.png`)});
      }
    }
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
      writeText: async text => { window.stageClipboard = text; },
    }}));
    await panel.locator(".service-instructions > summary").press("Enter");
    await expect(panel.locator("#mcp-format option")).toHaveCount(11);
    await panel.locator("#mcp-format").selectOption("zcode");
    await expect(panel.locator("#mcp-entry")).toContainText(endpoint);
    await panel.locator("#mcp-copy").click();
    expect(await page.evaluate(() => window.stageClipboard)).toBe(await panel.locator("#mcp-entry").textContent());
    await panel.locator(".service-instructions > summary").press("Space");
    let loads = 0;
    page.on("request", r => { if (r.method() === "GET" && r.url().endsWith("/stdio-export")) loads++; });
    const sharedPanel = await panel.elementHandle();
    await panel.locator("#stdio-export > summary").press("Enter");
    await expect(panel.locator("#stdio-client")).toBeEnabled();
    await panel.locator("#stdio-source").selectOption("offline");
    await panel.locator("#stdio-use-dump").check();
    expect(loads).toBe(1);
    await openSection(page, "clients");
    await expect(page.locator("#clients #stdio-client")).toBeEnabled();
    expect(await sharedPanel.evaluate(node => node === document.querySelector("#clients .client-panel"))).toBe(true);
    expect(loads).toBe(2);
    await page.goBack();
    await expect(panel.locator("#stdio-client")).toBeEnabled();
    expect(await sharedPanel.evaluate(node => node === document.querySelector("#start .client-panel"))).toBe(true);
    expect(loads).toBe(3);
    await expect(panel.locator("#stdio-source")).toHaveValue("offline");
    await expect(panel.locator("#stdio-use-dump")).toBeChecked();
    await expect(panel.locator("#stdio-dump-path")).toHaveText(folder);
    await panel.locator("#stdio-export > summary").press("Space");
    await expandClient(codexRow);
    const checkDisclosure = async row => {
      const summary = row.locator(":scope > summary");
      const form = row.locator("form");
      await expect(form).toBeVisible();
      await expectClientActivitySurface(row, "Подключений нет.");
      await summary.click();
      await expect(form).toBeHidden();
      await summary.press("Enter");
      await expect(form).toBeVisible();
      await summary.press("Space");
      await expect(form).toBeHidden();
      await summary.press("Enter");
      await expect(form).toBeVisible();
      return summary.evaluate(node => !["none", "normal"].includes(getComputedStyle(node, "::before").content));
    };
    const codexMarker = await checkDisclosure(codexRow);
    const manual = codexRow.locator("[data-manual]");
    const httpSummary = page.locator("#connection-advanced > summary");
    const commonColor = await httpSummary.evaluate(node => getComputedStyle(node).backgroundColor);
    const manualSummary = manual.locator(":scope > summary");
    await expect.soft(manualSummary).toHaveCSS("background-color", commonColor);
    await manualSummary.click();
    const toml = `[mcp_servers.feenlace-1c]
url = "${endpoint}"`;
    await expect(manual.locator("pre")).toHaveText(toml);
    const check = codexRow.getByRole("button", {name: "Проверить запись"});
    const release = await holdBrowserReply(page, "client");
    try {
      await check.click();
      await expect(codexRow.locator("[data-registration]")).toHaveText("Проверяем запись клиента…");
      await expect(manual).toHaveAttribute("open", "");
      await expect(manual.locator("pre")).toBeHidden();
      await expect(manual.getByRole("button", {name: "Скопировать запись"})).toBeHidden();
    } finally {
      await release.evaluate(done => done());
      await release.dispose();
    }
    await expect(manual).toHaveAttribute("open", "");
    await expect(manual.locator("pre")).toHaveText(toml);
    await expectGap(manual, "pre", "[data-copy-manual]", 8);
    await expect(page.locator(".action-toast").filter({hasText: "Запись клиента проверена"})).toHaveCount(0);

    await manual.getByRole("button", {name: "Скопировать запись"}).click();
    await expectCopyNotice(page, manual.locator("[data-copy-manual-status]"), "Запись скопирована.");
    expect(await page.evaluate(() => window.stageClipboard)).toBe(toml);
    const codexConfig = join(codex, "config.toml");
    await writeFile(join(bins, "codex"), "#!/bin/sh\nexit 9\n", {mode: 0o700});
    await writeFile(codexConfig, toml + "\n", {mode: 0o600});
    const lateStatus = await holdBrowserReply(page, "client");
    try {
      await check.click();
      await expect(codexRow.locator("[data-registration]")).toHaveText("Проверяем запись клиента…");
      await claudeRow.locator(".client-toggle").focus();
    } finally {
      await lateStatus.evaluate(done => done());
      await lateStatus.dispose();
    }
    await expect(codexRow.locator("[data-start-client-next] button")).toBeVisible();
    await expect(current).toContainText("Приложение");
    await expect(claudeRow.locator(".client-toggle")).toBeFocused();
    await check.click();
    await expect(current).toContainText("Первый вопрос");

    const prompt = start.locator("[data-first-prompt]");
    await expect(prompt).toContainText("XML-выгрузке");
    await expect(start.locator("[data-first-chat]")).toContainText("новый чат в Codex");
    await expect(start.locator("#start-passport")).toHaveText("Ответ по файлам проверяйте в чате приложения.");
    const copy = start.getByRole("button", {name: "Скопировать вопрос"});
    await expect(copy).toHaveText("Скопировать вопрос");
    await expect(copy.locator("svg")).toHaveCount(0);
    await copy.focus();
    await page.keyboard.press("Shift+Tab");
    await page.keyboard.press("Tab");
    await expect(copy).toBeFocused();
    expect(await copy.evaluate(el => {
      const r = el.getBoundingClientRect(), style = getComputedStyle(el);
      const outline = parseFloat(style.outlineOffset) + parseFloat(style.outlineWidth);
      return outline > 0 && r.left >= outline && r.right + outline <= innerWidth;
    })).toBe(true);
    await copy.click();
    await expectCopyNotice(page, start.locator("[data-copy-prompt-status]"), "Вопрос скопирован.");
    expect(await page.evaluate(() => window.stageClipboard)).toBe(await prompt.textContent());
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
      writeText: async () => { throw new Error("test clipboard denied"); },
    }}));
    await copy.click();
    await expect(start.locator("[data-copy-prompt-status]")).toContainText("Скопируйте вопрос с клавиатуры");
    expect(await page.evaluate(() => getSelection().toString())).toBe(await prompt.textContent());
    const promptCopied = page.locator('.action-toast[data-kind="success"]').filter({hasText: "Вопрос скопирован."});
    await page.evaluate(() => {
      const writes = window.pendingPromptWrites = [];
      Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
        writeText: () => new Promise((resolve, reject) => writes.push({resolve, reject})),
      }});
    });
    await copy.click();
    await copy.click();
    await page.evaluate(() => window.pendingPromptWrites[1].resolve());
    await expectCopyNotice(page, start.locator("[data-copy-prompt-status]"), "Вопрос скопирован.");
    await page.evaluate(() => window.pendingPromptWrites[0].reject(new Error("earlier receipt")));
    await expect(promptCopied).toHaveCount(1);
    await expect(start.locator("[data-copy-prompt-status]")).toBeHidden();

    await start.getByRole("button", {name: "Приложение, пройдено"}).click();
    await expect(codexRow.getByRole("button", {name: "К первому вопросу"})).toBeVisible();
    await expandClient(claudeRow);
    const claudeMarker = await checkDisclosure(claudeRow);
    expect({codexMarker, claudeMarker}).toEqual({codexMarker: true, claudeMarker: true});
    const claudeCheck = claudeRow.getByRole("button", {name: "Проверить запись"});
    await claudeRow.evaluate(row => Promise.all(row.getAnimations({subtree: true}).map(animation => animation.finished.catch(() => {}))));
    await claudeCheck.scrollIntoViewIfNeeded();
    await expect(claudeCheck).toBeInViewport({ratio: 1});
    await page.screenshot({path: testInfo.outputPath("wizard-app-390.png")});
    await expect(codexRow.locator("form")).toBeVisible();
    await expect(claudeRow.getByRole("button", {name: "Проверить запись"})).toBeEnabled();
    await writeFile(join(bins, "claude"), "#!/bin/sh\nexit 9\n", {mode: 0o700});
    await claudeRow.getByRole("button", {name: "Настроить Claude Code"}).click();
    await expect(current).toContainText("Первый вопрос");
    await expect(start.locator("[data-first-chat]")).toContainText("новый чат в Claude Code");
    await expect(start.locator("#start-announcement")).toHaveText(await start.locator("[data-first-chat]").textContent());
    await expect(prompt).toBeInViewport({ratio: 1});
    await expect(copy).toBeInViewport({ratio: 1});
    expect(await start.locator("#start-title").evaluate(title =>
      title.getBoundingClientRect().top >= document.querySelector("#start .b-progress").getBoundingClientRect().bottom)).toBe(true);
    await expect(page.locator(".action-toast").filter({hasText: /Запись клиента добавлена|Прямое MCP-подключение добавлено/})).toHaveCount(0);
    const claudeRecord = JSON.parse(await readFile(join(claude, ".claude.json"), "utf8")).mcpServers["feenlace-1c"];
    expect({directHTTP: claudeRecord.type === "http" && claudeRecord.url === endpoint,
      markerPresent: /^[A-Z2-7]{26}$/.test(claudeRecord.headers?.["X-Feenlace-Connection"])}).toEqual({
      directHTTP: true, markerPresent: true,
    });
    expect(await readFile(codexConfig, "utf8")).toBe(toml + "\n");

    for (const [row, client] of [[codexRow, "Codex"], [claudeRow, "Claude Code"]]) {
      await start.getByRole("button", {name: "Приложение, пройдено"}).click();
      await expect(panel.locator("[data-start-client-next] button:visible")).toHaveCount(2);
      await expect(panel.locator("[data-first-guide]:visible")).toHaveCount(0);
      await row.getByRole("button", {name: "К первому вопросу"}).click();
      await expect(current).toContainText("Первый вопрос");
      await expect(start.locator("[data-first-chat]")).toContainText(`новый чат в ${client}`);
      await expect(prompt).toContainText("XML-выгрузке");
    }
    await openSection(page, "clients");
    await expect(page.locator('#clients [data-client="claude"]')).toHaveCount(1);
    await page.locator("#clients .service-instructions summary").click();
    await expect(page.locator("#clients #mcp-format")).toHaveValue("zcode");
    await page.locator("#clients #mcp-format").selectOption("address");
    const endpointGuide = page.locator("#mcp-support-endpoint");
    await expect.soft(endpointGuide.locator("p")).toHaveText(["Для подключения по Streamable HTTP укажите этот адрес в клиенте."]);
    await expect(endpointGuide.locator("p")).toBeVisible();
    const shownEndpoint = page.locator("#mcp-endpoint");
    await expect(shownEndpoint).toHaveText(endpoint);
    await expect(shownEndpoint).toBeVisible();
    expect(await endpointGuide.evaluate(node => node.querySelector("p").nextElementSibling?.id)).toBe("mcp-endpoint");
    const directClaude = page.locator('#clients [data-client="claude"]');
    await expandClient(directClaude);
    const checkClaude = directClaude.getByRole("button", {name: "Проверить запись"});
    await expect(checkClaude).toBeEnabled();
    const waiting = await holdBrowserReply(page, "client");
    try {
      const completed = page.waitForResponse(item => item.request().method() === "POST" && item.url().endsWith("/client"), {timeout: 9000});
      await checkClaude.click();
      await expect(directClaude.locator("[data-registration]")).toHaveText("Проверяем запись клиента…");
      expect((await completed).ok()).toBe(true);
      await rm(join(claude, ".claude.json"));
      await openSection(page, "start");
      await expect(current).toContainText("Приложение");
      await expect(claudeRow.getByRole("button", {name: "К первому вопросу"})).toBeHidden();
    } finally {
      await waiting.evaluate(done => done());
      await waiting.dispose();
    }
    await expect(claudeRow.locator("[data-registration]")).toHaveText("Записи нет");
    await expect(claudeRow.getByRole("button", {name: "К первому вопросу"})).toBeHidden();
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("quick start rechecks its actual dump after another settings tab changes source", async ({page, context}) => {
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-wizard-dump-peer-")));
  let editor, peer;
  try {
    const first = await dumpFixture(home, "FirstWizardXML ", 0);
    const second = await dumpFixture(home, "SecondWizardXML", 0);
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app, true);
    const start = page.locator("#start");
    const current = start.locator('[aria-current="step"]');
    await start.getByRole("button", {name: /Есть папка с выгрузкой/}).click();
    await start.locator("#dump-path").fill(`  "${first}"  `);
    await start.getByRole("button", {name: "Подключить выгрузку", exact: true}).click();
    const removeInStart = start.getByRole("button", {name: "Отключить выгрузку", exact: true});
    await expect.soft(removeInStart).toHaveClass(/button-danger/, {timeout: 1000});
    await start.getByRole("button", {name: "Выбрать приложение"}).click();
    await expect(current).toContainText("Приложение");
    peer = await context.newPage();
    await openEditor(peer, editor.launcher, editor.app);
    await openSection(peer, "dump");
    await peer.locator("#dump-path").fill(second);
    await clickSourceAction(peer.getByRole("button", {name: "Подключить выгрузку", exact: true}));
    await expect(peer.locator("#dump-active")).toHaveText(second);
    await page.bringToFront();
    await expect(current).toContainText("Проверка доступа");
    await expect(start.locator("#dump-path")).toHaveValue(first);
    await expect(start.locator('[data-start-step="3"]')).toBeDisabled();

    await clickSourceAction(start.getByRole("button", {name: "Подключить выгрузку", exact: true}));
    await start.getByRole("button", {name: "Выбрать приложение"}).click();
    await peer.bringToFront();
    await expect(peer.locator("#dump-active")).toHaveText(first);
    const disable = peer.getByRole("button", {name: "Отключить выгрузку", exact: true});
    const disposal = peer.locator("#source-confirmation");
    const accept = disposal.locator('[value="confirm"]');
    for (const [width, colorScheme] of [[1180, "light"], [390, "dark"]]) {
      await peer.setViewportSize({width, height: 900});
      await peer.emulateMedia({colorScheme, reducedMotion: "reduce"});
      await expect(peer.locator("html")).toHaveAttribute("data-theme", colorScheme);
      await expect.soft(disable).toHaveClass(/button-danger/, {timeout: 1000});
      await expectDumpActionLayout(peer.locator("#dump"), width === 390);
      await expect.soft(peer.locator("#dump-remove-note")).toBeHidden({timeout: 1000});
      const buttonSize = () => disable.evaluate(node => [node.offsetWidth, node.offsetHeight]);
      const quiet = await buttonSize();
      await expect(disable).toHaveCSS("border-top-style", "solid");
      await expect(disable).not.toHaveCSS("border-top-color", "rgba(0, 0, 0, 0)");
      await disable.hover();
      expect(await buttonSize()).toEqual(quiet);
      await peer.locator('#dump-form button[value="apply"]').focus();
      await peer.keyboard.press("Tab");
      await expect(peer.locator('#dump-form button[value="reload"]')).toBeFocused();
      await peer.keyboard.press("Tab");
      await expect(disable).toBeFocused();
      await peer.keyboard.press("Enter");
      await expect(disposal).toBeVisible();
      await expect.soft(accept).toHaveText("Отключить выгрузку", {timeout: 1000});
      await expect.soft(accept).toHaveClass(/button-danger/, {timeout: 1000});
      await peer.keyboard.press("Escape");
      await expect(disposal).toBeHidden();
      await expect(disable).toBeFocused();
      expect(await buttonSize()).toEqual(quiet);
      await expect(peer.locator("#dump-active")).toHaveText(first);
    }
    await disable.click();
    const heldDisable = await holdBrowserReply(peer, "dump-action");
    try {
      await accept.click();
      await expect(disable).toBeDisabled();
    } finally {
      await heldDisable.evaluate(release => release());
      await heldDisable.dispose();
    }
    await expect(peer.locator("#dump-active")).not.toHaveText(first);
    await page.bringToFront();
    await expect(current).toContainText("Проверка доступа");
    await expect(start.getByRole("button", {name: "Выбрать приложение"})).toBeHidden();
  } finally {
    if (peer) await peer.close();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("explicit first question rechecks a record removed in the other settings tab", async ({page, context}) => {
  test.skip(process.platform === "win32", "This scenario uses a controlled Unix PATH.");
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-wizard-client-peer-")));
  let editor, peer;
  try {
    const bins = join(home, "bin"), claude = join(home, "claude");
    for (const dir of [bins, claude]) await mkdir(dir, {mode: 0o700});
    await writeFile(join(bins, "claude"), "#!/bin/sh\nexit 9\n", {mode: 0o700});
    const config = join(claude, ".claude.json");
    const folder = await dumpFixture(home, "PeerClientXML", 0);
    editor = await startEditor(home, {PATH: bins, CLAUDE_CONFIG_DIR: claude});
    await openEditor(page, editor.launcher, editor.app, true);
    const start = page.locator("#start");
    const current = start.locator('[aria-current="step"]');
    await start.getByRole("button", {name: /Есть папка с выгрузкой/}).click();
    await start.locator("#dump-path").fill(folder);
    await clickSourceAction(start.getByRole("button", {name: "Подключить выгрузку", exact: true}));
    await start.getByRole("button", {name: "Выбрать приложение"}).click();
    await expandClient(start.locator('[data-client="claude"]'));
    peer = await context.newPage();
    await openEditor(peer, editor.launcher, editor.app);
    await openSection(peer, "clients");
    const otherClaude = peer.locator('[data-client="claude"]');
    await expandClient(otherClaude);
    const add = start.getByRole("button", {name: "Настроить Claude Code"});
    const progress = step => start.locator(`[data-start-step="${step}"]`);
    for (const fromAccess of [false, true]) {
      await page.bringToFront();
      await add.click();
      await expect(current).toContainText("Первый вопрос");
      await progress(fromAccess ? 2 : 3).click();
      const next = fromAccess ? progress(4) : start.getByRole("button", {name: "К первому вопросу"});
      await expect(next).toBeEnabled();

      await peer.bringToFront();
      await otherClaude.getByRole("button", {name: "Проверить запись"}).click();
      await expect(otherClaude.locator("[data-management]")).toBeVisible();
      await (await startClientRemoval(otherClaude)).click();
      await expect(otherClaude.locator("[data-registration]")).toContainText("Прямая запись MCP удалена");
      expect(JSON.parse(await readFile(config, "utf8")).mcpServers).toEqual({});

      await page.bringToFront();
      await next.click();
      await expect(current).toContainText("Приложение");
      await expect(start.locator('[data-client="claude"] [data-registration]')).toHaveText("Записи нет");
      await expect(add).toBeVisible();
      await expect(start.locator("[data-first-prompt]:visible")).toHaveCount(0);
    }
  } finally {
    if (peer) await peer.close();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("dump cache in quick start tracks another settings tab and keeps a local draft", async ({page, context}) => {
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-wizard-cache-peer-")));
  let editor, peer;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app, true);
    const start = page.locator("#start");
    await start.getByRole("button", {name: /Есть папка с выгрузкой/}).click();
    await start.getByText("Кеш и индексирование", {exact: true}).click();
    const cache = start.locator("#diagnostics-cache-dump");
    const input = cache.locator('[name="cache"]');
    const revision = cache.locator('[name="revision"]');
    const original = await revision.inputValue();
    peer = await context.newPage();
    await openEditor(peer, editor.launcher, editor.app);
    await openSection(peer, "service");
    await peer.locator("#diagnostics-title").click();
    const serviceCache = peer.locator("#diagnostics-cache");
    const changeCache = async root => {
      await peer.bringToFront();
      const before = await serviceCache.locator('[name="revision"]').inputValue();
      await serviceCache.getByRole("textbox", {name: "Общая папка кеша"}).fill(root);
      await serviceCache.getByRole("button", {name: "Применить папку кеша"}).click();
      await expect(serviceCache.locator('[name="revision"]')).not.toHaveValue(before);
      await page.bringToFront();
    };
    const accepted = join(home, "Первый кеш");
    await changeCache(accepted);
    await expect(input).toHaveValue(accepted);
    await expect(revision).not.toHaveValue(original);

    const draft = join(home, "Черновик кеша");
    await input.fill(draft);
    await changeCache(join(home, "Второй кеш"));
    await expect(input).toHaveValue(draft);
  } finally {
    if (peer) await peer.close();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

async function checkSettingsAssets(page, request) {
  const pageURL = new URL(page.url());
  for (const [file, type] of [
    ["ui.css", "text/css"], ["layout.css", "text/css"], ["settings.css", "text/css"],
    ...["form-inputs", "select-choices", "service-facts", "service-journal", "folder-picker"].map(name => [name + ".js", "text/javascript"]),
    ["ui.js", "text/javascript"], ["settings.js", "text/javascript"], ["first_chat.js", "text/javascript"], ["inputs.js", "text/javascript"],
  ]) {
    const url = new URL("/" + file, pageURL);
    const response = await page.request.get(url.href);
    expect(response.status()).toBe(200);
    expect(response.headers()).toMatchObject({
      "content-type": `${type}; charset=utf-8`,
      "cache-control": "no-store",
      "referrer-policy": "no-referrer",
      "x-content-type-options": "nosniff",
    });
    expect((await response.text()).length).toBeGreaterThan(0);
    expect((await request.get(url.href)).status()).toBe(200);
    expect((await page.request.get(url.href, {headers: {Host: `localhost:${url.port}`}})).status()).toBe(404);
    for (const path of [`/settings-assets/${file}`, `/${file}?unexpected=true`]) {
      expect((await page.request.get(new URL(path, pageURL).href)).status()).toBe(404);
    }
    if (pageURL.pathname.includes("/chat/")) {
      expect((await page.request.get(new URL(`/chat/unknown-tab/${file}`, pageURL).href)).status()).toBe(404);
    }
  }
}

async function settingsContextHeaders(page) {
  const csrf = await page.locator('meta[name="csrf-token"]').getAttribute("content");
  const headers = {Origin: new URL(page.url()).origin, "X-CSRF-Token": csrf};
  const tab = await page.evaluate(() => history.state?.settingsTab);
  if (tab) headers["X-MCP-Settings-Tab"] = tab;
  return headers;
}

async function checkProductVersion(page, request) {
  const cli = execFileSync(resolve(binary), ["--version"], {encoding: "utf8"}).trim();
  const prefix = "mcp-1c version ";
  expect(cli.startsWith(prefix)).toBe(true);
  const footer = page.locator(".version-footer");
  await expect(footer).toHaveCount(1);
  await expect(footer).toContainText("Версия MCP");
  await expect(footer.locator("code")).toHaveText(cli.slice(prefix.length));
  const response = await request.get(page.url().split("#")[0], {headers: await settingsContextHeaders(page)});
  expect(response.status()).toBe(200);
  expect((await response.text()).includes('id="mcp-endpoint"')).toBe(true);
  return footer;
}

async function clickSourceAction(control, acceptLabel = "Продолжить") {
  await control.click();
  const confirmation = control.page().locator("#source-confirmation");
  if (await confirmation.isVisible()) {
    await expect(confirmation.locator("p")).not.toBeEmpty();
    await confirmation.getByRole("button", {name: acceptLabel, exact: true}).click();
  }
}

async function confirmServiceStop(page) {
  await page.locator("#stop").click();
  await page.getByRole("dialog", {name: "Завершить службу MCP?"}).getByRole("button", {name: "Завершить", exact: true}).click();
}

async function openSection(page, id) {
  const root = new URL(page.url()).pathname.startsWith("/chat/") ? "/chat/" : "/";
  const link = page.locator(`#sections a[href="${root}${id}"], #sections a[href="#${id}"]`);
  const menu = page.locator("#menu");
  if (await menu.isVisible() && await menu.getAttribute("aria-expanded") !== "true") await menu.click();
  await link.click();
  await expect(link).toHaveAttribute("aria-current", "page");
  await expect(page.locator(`#${id} h1:visible`)).toBeFocused();
}

async function expectCopyNotice(page, status, message) {
  await expect(page.locator('.action-toast[data-kind="success"]').filter({hasText: message})).toHaveCount(1);
  await expect(status).toBeHidden();
}

async function expectSecondaryActionLink(link, href) {
  await expect(link).toBeVisible();
  await expect(link).toHaveAttribute("href", href);
  const style = await link.evaluate(node => {
    const css = getComputedStyle(node);
    const box = node.getBoundingClientRect();
    const workspace = node.closest(".workspace").getBoundingClientRect();
    return {border: css.borderTopStyle, decoration: css.textDecorationLine, tall: box.height >= 38,
      fits: box.left >= workspace.left && box.right <= workspace.right};
  });
  expect.soft(style).toEqual({border: "solid", decoration: "none", tall: true, fits: true});
}

async function expectDumpActionLayout(scope, stacked) {
  const boxes = await scope.evaluate(node => ['#dump-form [value="apply"]', '#dump-form [value="reload"]', '#dump-remove']
    .map(selector => node.querySelector(selector).getBoundingClientRect().toJSON()));
  for (let index = 1; index < boxes.length; index++) {
    const previous = boxes[index - 1];
    const current = boxes[index];
    if (stacked) {
      expect.soft(Math.abs(current.left - previous.left)).toBeLessThan(1);
      expect.soft(current.top - previous.bottom).toBeGreaterThanOrEqual(7.5);
    } else {
      expect.soft(Math.abs(current.top - previous.top)).toBeLessThan(1);
      expect.soft(current.left - previous.right).toBeGreaterThanOrEqual(7.5);
    }
  }
}

async function expectGap(scope, above, below, minimum) {
  const gap = await scope.evaluate((node, [before, after]) =>
    node.querySelector(after).getBoundingClientRect().top - node.querySelector(before).getBoundingClientRect().bottom,
  [above, below]);
  expect.soft(gap, `${above} to ${below}`).toBeGreaterThanOrEqual(minimum);
}

async function expectClientActivitySurface(row, text, tone = "") {
  const note = row.locator("[data-activity-note]");
  await expect(note).toBeVisible();
  await expect(note).toContainText(text);
  if (tone) await expect(note).toHaveAttribute("data-tone", tone);
  else expect(await note.getAttribute("data-tone")).toBeNull();
  const surface = await note.evaluate(node => {
    const css = getComputedStyle(node);
    const card = getComputedStyle(node.closest(".client"));
    const pair = node.closest(".fact-pair") ?? node;
    const siblings = [...pair.parentElement.children];
    // A height wrapper with a hidden message is not a visible neighbor.
    const next = siblings.slice(siblings.indexOf(pair) + 1)
      .map(element => element.matches(".action-panel") ? element.firstElementChild : element)
      .find(element => element?.getBoundingClientRect().height > 0);
    return {background: css.backgroundColor, card: card.backgroundColor, left: parseFloat(css.paddingInlineStart),
      top: parseFloat(css.paddingBlockStart), gap: next ? next.getBoundingClientRect().top - node.getBoundingClientRect().bottom : null};
  });
  expect(surface.background).not.toBe("rgba(0, 0, 0, 0)");
  expect(surface.background).not.toBe(surface.card);
  expect(surface.left).toBeGreaterThanOrEqual(8);
  expect(surface.top).toBeGreaterThanOrEqual(8);
  if (surface.gap !== null) expect(surface.gap).toBeGreaterThanOrEqual(8);
}

async function expectCaptionHits(page, selector) {
  const baseline = page.locator("#theme");
  const field = page.locator(selector);
  await expect(field).toBeVisible();
  const label = page.locator(`label[for="${selector.slice(1)}"]`).or(page.locator("label.checkbox, label.toggle").filter({has: field}));
  await expect(label).toHaveCount(1);
  await expect(field).toHaveAccessibleName((await label.textContent()).trim().replace(/\s+/g, " "));
  await label.evaluate(node => node.scrollIntoView({block: "center", behavior: "instant"}));
  const boxes = await label.evaluate(node => {
    const walker = document.createTreeWalker(node, NodeFilter.SHOW_TEXT);
    const range = document.createRange();
    const lines = [];
    for (let word; (word = walker.nextNode());) {
      if (!word.textContent.trim()) continue;
      range.selectNodeContents(word);
      for (const rect of range.getClientRects()) {
        if (rect.width) lines.push({left: rect.left, right: rect.right, top: rect.top, bottom: rect.bottom});
      }
    }
    const control = node.control.getBoundingClientRect();
    const labelBox = node.getBoundingClientRect();
    const parent = node.parentElement.getBoundingClientRect();
    const help = node.parentElement.querySelector(".help-trigger");
    const right = help ? help.getBoundingClientRect().left : parent.right;
    return {lines, right: Math.min(right, innerWidth), top: control.top, bottom: control.bottom,
      controlRight: control.right, labelBottom: labelBox.bottom, type: node.control.type};
  });
  const {lines, right, type} = boxes;
  expect(lines.length).toBeGreaterThan(0);
  const wasChecked = type === "checkbox" && await field.isChecked();
  const engaged = () => field.evaluate(node => node.matches(":focus, select:open"));
  const reset = async () => {
    if (type === "select-one") await page.keyboard.press("Escape");
    await baseline.focus();
  };
  for (const line of lines) {
    const y = (line.top + line.bottom) / 2;
    if (right - line.right >= 6) {
      await reset();
      await page.mouse.click(line.right + Math.min(12, (right - line.right) / 2), y);
      expect.soft(await engaged(), `${selector} empty line end`).toBe(false);
      if (type === "checkbox") expect.soft(await field.isChecked(), `${selector} blank state`).toBe(wasChecked);
    }
  }
  if (type === "checkbox" && lines[0].left - boxes.controlRight > 2) {
    await reset();
    await page.mouse.click((boxes.controlRight + lines[0].left) / 2, (boxes.top + boxes.bottom) / 2);
    expect.soft(await engaged(), `${selector} gap after the control`).toBe(false);
    expect.soft(await field.isChecked(), `${selector} gap state`).toBe(wasChecked);
  }
  if (type !== "checkbox" && boxes.top - boxes.labelBottom > 2) {
    await reset();
    await page.mouse.click(lines[0].left + 3, (boxes.top + boxes.labelBottom) / 2);
    expect.soft(await engaged(), `${selector} vertical gap`).toBe(false);
  }
  for (const line of lines) {
    await reset();
    const before = type === "checkbox" && await field.isChecked();
    await page.mouse.click((line.left + line.right) / 2, (line.top + line.bottom) / 2);
    expect.soft(await engaged(), `${selector} actual text`).toBe(true);
    if (type === "checkbox") expect.soft(await field.isChecked()).toBe(!before);
    else if (type === "select-one") await page.keyboard.press("Escape");
  }
  await field.click();
  expect.soft(await engaged(), `${selector} actual field`).toBe(true);
  if (type === "select-one") await page.keyboard.press("Escape");
  await field.focus();
  await page.keyboard.press("Shift+Tab");
  await expect(field).not.toBeFocused();
  if (await field.getAttribute("data-help")) {
    const button = page.getByRole("button", {name: "Пояснение к полю «" + await label.textContent() + "»", exact: true});
    await expect(button).toBeFocused();
    await expect(button).toHaveCSS("outline-style", "solid");
    await button.press("Enter");
    const tip = page.locator(selector + "-help");
    await expect(tip).toBeVisible();
    expect(await tip.evaluate(node => {
      const box = node.getBoundingClientRect();
      return box.left >= 0 && box.right <= innerWidth && box.top >= 0 && box.bottom <= innerHeight &&
        node.scrollWidth <= node.clientWidth;
    })).toBe(true);
    expect(await engaged()).toBe(false);
    await page.keyboard.press("Escape");
    await expect(button).toBeFocused();
    await expect(tip).toBeHidden();
  }
  if (type === "checkbox") await field.setChecked(wasChecked);
}

async function expectEPFStartMarker(card, path) {
  const bytes = await card.screenshot({scale: "css", path});
  const marker = await card.evaluate(async (panel, data) => {
    const picture = await createImageBitmap(new Blob([Uint8Array.from(data)], {type: "image/png"}));
    const canvas = new OffscreenCanvas(picture.width, picture.height).getContext("2d");
    canvas.drawImage(picture, 0, 0);
    const pixels = canvas.getImageData(0, 0, picture.width, picture.height).data;
    const panelBox = panel.getBoundingClientRect();
    const button = panel.querySelector("#epf-start-controls button");
    const buttonBox = button.getBoundingClientRect();
    const buttonLeft = buttonBox.left - panelBox.left;
    const axis = buttonBox.top - panelBox.top + buttonBox.height / 2;
    const ink = getComputedStyle(button.closest("li")).color.match(/\d+/g).map(Number);
    const glyph = [];
    for (let y = Math.max(0, Math.floor(axis - 10)); y < Math.min(picture.height, Math.ceil(axis + 10)); y++) {
      for (let x = Math.max(2, Math.floor(buttonLeft - 45)); x < Math.floor(buttonLeft) - 1; x++) {
        const offset = (y * picture.width + x) * 4;
        if (ink.reduce((distance, channel, index) => distance + Math.abs(channel - pixels[offset + index]), 0) <= 45) {
          glyph.push({x, y});
        }
      }
    }
    if (!glyph.length) return {visible: false, gap: 0, offset: null};
    return {visible: true, gap: buttonLeft - Math.max(...glyph.map(({x}) => x + 1)),
      offset: Math.abs((Math.min(...glyph.map(({y}) => y)) + Math.max(...glyph.map(({y}) => y + 1))) / 2 - axis)};
  }, [...bytes]);
  expect.soft(marker.visible).toBe(true);
  expect.soft(marker.gap).toBeGreaterThanOrEqual(8);
  expect.soft(marker.offset).toBeLessThanOrEqual(2);
}

async function focusAtWorkspaceBottom(control) {
  await control.evaluate(node => {
    node.focus({preventScroll: true});
    node.scrollIntoView({block: "end", behavior: "instant"});
    node.closest(".workspace").scrollTop += 2;
  });
}

async function expandClient(row) {
  const toggle = row.locator(".client-toggle");
  if (await toggle.getAttribute("aria-expanded") === "false") await toggle.click();
}

async function startClientRemoval(row) {
  const management = row.locator("[data-management]");
  await management.getByRole("button", {name: "Удалить запись"}).click();
  return row.getByRole("dialog").getByRole("button", {name: "Удалить", exact: true});
}

async function repeatClientRegistration(row) {
  return row.evaluate(async element => {
    const {post} = await import(new URL("ui.js", location.href));
    return (await post("client", {
      client: element.dataset.client, action: "add", name: element.querySelector("[name=name]").value,
      endpoint: element.closest("#client-list").dataset.endpoint,
    })).Registration;
  });
}

function clientLayout(panel) {
  const box = node => node.getBoundingClientRect();
  const gap = (above, below) => box(below).top - box(above).bottom;
  const rows = [...panel.querySelectorAll("[data-client]")];
  const aside = panel.querySelector(".client-aside");
  const gaps = [["heading-list", gap(panel.querySelector(".client-head"), rows[0]), 12]];
  for (const [index, row] of rows.entries()) {
    const form = row.querySelector("form");
    gaps.push([`activity-form-${index}`, gap(row.querySelector(".activity-note"), form), 12],
      [`label-controls-${index}`, gap(form.querySelector("label"), form.querySelector(".client-control")), 5],
      [`field-help-${index}`, gap(form.querySelector(".client-control input"), form.querySelector(".client-control .hint")), 3],
      [`controls-manual-${index}`, gap(form.querySelector(".client-control"), form.querySelector("[data-manual]")), 7]);
  }
  const adjacent = box(aside).top >= box(rows[1]).bottom &&
    rows.every(row => Math.abs(box(row).left - box(aside).left) <= 1 &&
      Math.abs(box(row).right - box(aside).right) <= 1);
  const cardGap = gap(rows[0], rows[1]);
  const separated = Math.abs(cardGap - 12) <= 1;
  const fits = [...panel.querySelectorAll("input, button, summary, [data-registration], .activity-note")]
    .filter(node => node.getClientRects().length)
    .every(node => box(node).left >= box(panel).left && box(node).right <= box(panel).right);
  return {gaps, adjacent, fits, separated, left: box(panel).left, width: box(panel).width,
    overflow: document.documentElement.scrollWidth > document.documentElement.clientWidth ||
      [...rows, aside].some(row => row.scrollWidth > row.clientWidth + 1)};
}

function probe(page) {
  return page.locator('#settings button[value="probe"]').click();
}

function save(page) {
  return page.getByRole("button", {name: "Только сохранить", exact: true}).click();
}

// The final layout cannot show whether a focused control spent a frame inside a clipped panel.
async function observeFocusClip(target) {
  await target.evaluate(node => {
    delete node.clippedAtFocus;
    node.addEventListener("focusin", () => {
      const field = node.getBoundingClientRect();
      const bounds = node.closest(".workspace").getBoundingClientRect();
      let clipped = Math.max(0, bounds.top - field.top, field.bottom - bounds.bottom);
      for (let parent = node.parentElement; parent; parent = parent.parentElement) {
        if (getComputedStyle(parent).overflowY !== "clip") continue;
        const bounds = parent.getBoundingClientRect();
        clipped = Math.max(clipped, field.bottom - bounds.bottom, bounds.top - field.top);
      }
      node.clippedAtFocus = Math.round(clipped);
    }, {once: true});
  });
  return () => target.evaluate(node => node.clippedAtFocus);
}

// An outer animation can hide a one-frame jump inside it. Track the next control relative to its own section.
async function trackActionOffset(control, container) {
  const capture = await control.evaluateHandle((node, selector) => {
    const section = node.closest(selector);
    const top = () => node.getBoundingClientRect().top - section.getBoundingClientRect().top;
    const frames = [];
    let finished = false;
    const sample = () => {
      const current = top();
      if (current !== frames.at(-1)) frames.push(current);
      if (!finished || section.querySelector(".resizing")) requestAnimationFrame(sample);
      else resolve(frames);
    };
    let resolve;
    const result = new Promise(done => { resolve = done; });
    sample();
    return () => { finished = true; return result; };
  }, container);
  return async (reduced = false) => {
    const frames = await capture.evaluate(finish => finish());
    await capture.dispose();
    const start = frames[0], end = frames.at(-1);
    const trace = [container, ...frames.map(Math.round)].join(" ");
    console.log("motion-trace", trace);
    expect.soft(end - start, trace).toBeGreaterThan(10);
    // A fast reply can present both pending and final text within a frame each.
    const between = frames.filter(y => y > start + 1 && y < end - 1);
    if (reduced) expect.soft(between, trace).toEqual([]);
    else expect.soft(between.length, trace).toBeGreaterThan(1);
  };
}

async function observePanelHeight(target) {
  await target.evaluate(node => {
    const animate = Element.prototype.animate;
    node.reveals = [];
    Element.prototype.animate = function (frames, options) {
      if (this.contains(node) && frames[0]?.height && frames[0].height !== frames.at(-1).height) {
        node.reveals.push(!node.hidden);
      }
      return animate.call(this, frames, options);
    };
  });
  return () => target.evaluate(node => node.reveals);
}

async function observeResultAccents(page, selector) {
  await page.evaluate(selector => {
    const animate = Element.prototype.animate;
    window.resultAccents = [];
    Element.prototype.animate = function (keyframes, options) {
      if (this.matches(selector)) window.resultAccents.push(options.duration);
      return animate.call(this, keyframes, options);
    };
  }, selector);
  return () => page.evaluate(() => window.resultAccents);
}

async function checkPending(page, endpoint, button, status, message) {
  let resume;
  const held = new Promise(resolve => { resume = resolve; });
  await page.route(`**/${endpoint}`, async route => {
    await held;
    await route.continue();
  }, {times: 1});
  try {
    await button.click();
    await expect(status).toHaveText(message);
    await expect(button).toBeDisabled();
  } finally {
    resume();
  }
}

function holdBrowserReply(page, action, selector) {
  return page.evaluateHandle(({action, selector}) => {
    const fetchReply = window.fetch;
    let release;
    const held = new Promise(resolve => { release = resolve; });
    window.fetch = async (path, options) => {
      if (path !== action || (selector && !document.querySelector(selector))) return fetchReply(path, options);
      window.fetch = fetchReply;
      const response = await fetchReply(path, options);
      await held;
      return response;
    };
    return release;
  }, {action, selector});
}

function contrast(foreground, background) {
  const luminance = color => {
    const values = color.startsWith("#") ? color.match(/[\da-f]{2}/gi).map(value => parseInt(value, 16)) : color.match(/\d+/g).map(Number);
    return values.map(value => value / 255).map(value => value <= .04045 ? value / 12.92 : ((value + .055) / 1.055) ** 2.4)
      .reduce((sum, value, index) => sum + value * [.2126, .7152, .0722][index], 0);
  };
  const a = luminance(foreground), b = luminance(background);
  return (Math.max(a, b) + .05) / (Math.min(a, b) + .05);
}

async function checkLayout(page, width, section = "connection", height = 900) {
  await page.setViewportSize({width, height});
  expect(await page.locator(`#${section} .form-input:visible`).evaluateAll(inputs => {
    const lightness = color => color.match(/\d+/g).slice(0, 3).map(Number)
      .map(value => value / 255).map(value => value <= .04045 ? value / 12.92 : ((value + .055) / 1.055) ** 2.4)
      .reduce((sum, value, index) => sum + value * [.2126, .7152, .0722][index], 0);
    const contrast = (a, b) => (Math.max(a, b) + .05) / (Math.min(a, b) + .05);
    return inputs.every(input => {
      const styles = getComputedStyle(input);
      const border = lightness(styles.borderTopColor);
      return contrast(border, lightness(styles.backgroundColor)) >= 3 &&
        contrast(border, lightness(getComputedStyle(input.closest(".card")).backgroundColor)) >= 3;
    });
  })).toBe(true);
  expect(await page.locator(".workspace").evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
  await expect(page.locator(`#${section}`)).toBeVisible();
  if (section === "service" || section === "clients") return;
  if (width === 390) {
    const title = await page.locator("#settings-title").boundingBox();
    expect(title.y).toBeLessThan(550);
    await expect(page.locator("#clients-title")).toBeHidden();
  } else {
    const advanced = page.locator("#connection-advanced");
    const wasOpen = await advanced.evaluate(node => { const open = node.open; node.open = true; return open; });
    const limits = await Promise.all([page.locator("#timeout").boundingBox(), page.locator("#max-response").boundingBox()]);
    expect(limits[0].y).toBe(limits[1].y);
    if (!wasOpen) await advanced.evaluate(node => { node.open = false; });
    await expect(page.locator(".sidebar")).toHaveCSS("width", (await page.locator("#start").count()) ? "235px" : width > 1296 ? "224px" : width > 1120 ? "216px" : "204px");
  }
}

test("recover the shared disconnect banner in the same Chrome tab", async ({page, context}, testInfo) => {
  test.setTimeout(90_000);
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  for (const dark of [false, true]) {
    const home = await mkdtemp(join(tmpdir(), "mcp-1c-warning-layout-"));
    let editor;
    try {
      editor = await startEditor(home);
      await openEditor(page, editor.launcher);
      const theme = page.locator("#theme");
      if ((await theme.getAttribute("aria-pressed")) !== String(dark)) await theme.click();
      await expect(theme).toHaveAttribute("aria-pressed", String(dark));
      await expect(page.locator("#connection-error")).toBeHidden();
      await expect(page.locator("#theme-error")).toBeHidden();
      const disconnected = page.locator("#connection-error");
      const failures = [];
      const failed = request => {
        if (new URL(request.url()).pathname.endsWith("/overview")) failures.push(request);
      };
      page.on("requestfailed", failed);
      await page.evaluate(() => {
        const banner = document.querySelector("#connection-error");
        window.disconnectAnnouncements = 0;
        const announcements = new MutationObserver(() => {
          if (!banner.hidden && banner.textContent) window.disconnectAnnouncements++;
        });
        announcements.observe(banner, {attributes: true, attributeFilter: ["hidden"], childList: true, characterData: true, subtree: true});
      });
      await theme.focus();
      await context.setOffline(true);
      await expect(disconnected).toHaveCount(1);
      await expect(disconnected).toHaveAttribute("role", "alert");
      await expect(disconnected).toBeVisible();
      await expect(disconnected).toHaveText(/Окно потеряло связь со службой/);
      await expect.poll(() => failures.length, {timeout: 12_000}).toBeGreaterThanOrEqual(2);
      await expect(theme).toBeFocused();
      expect(await page.evaluate(() => window.disconnectAnnouncements)).toBe(1);
      for (const width of [1180, 390]) {
        await page.setViewportSize({width, height: 900});
        for (const id of ["start", "connection", "dump", "epf", "clients", "service"]) {
          const link = page.locator(`#sections a[href="/${id}"]`);
          const menu = page.locator("#menu");
          if (await menu.isVisible() && await menu.getAttribute("aria-expanded") !== "true") {
            await menu.focus();
            await page.keyboard.press("Enter");
          }
          await link.focus();
          await page.keyboard.press("Enter");
          await expect(page.locator(`#${id} h1`)).toBeFocused();
          await expect(link).toHaveAttribute("aria-current", "page");
          await expect(page.locator("#mcp-issue")).toBeHidden();
          await expect(page.getByRole("alert").filter({hasText: "Окно потеряло связь со службой"})).toHaveCount(1);
          const geometry = await page.evaluate(id => {
            const box = element => {
              const {left, right, width} = element.getBoundingClientRect();
              return {left, right, width};
            };
            return {section: box(document.getElementById(id)),
              warning: box(document.getElementById("connection-error")),
              main: box(document.querySelector("main")), footer: box(document.querySelector(".workspace > .version-footer")),
              clientWidth: document.querySelector(".workspace").clientWidth,
              overflow: document.querySelector(".workspace").scrollWidth > document.querySelector(".workspace").clientWidth};
          }, id);
          console.log(`warning layout ${dark ? "dark" : "light"} ${width} ${id}`, JSON.stringify(geometry));
          expect(geometry.overflow).toBe(false);
          expect(Math.abs(geometry.warning.left - geometry.main.left - 24)).toBeLessThanOrEqual(1);
          expect(Math.abs(geometry.warning.width - Math.min(geometry.main.width - 48, 680))).toBeLessThanOrEqual(1);
          expect(geometry.warning.right).toBeLessThanOrEqual(geometry.main.right - 24 + 1);
          const inset = width === 390 ? 16 : 24;
          expect(Math.abs(geometry.footer.left - geometry.main.left - inset)).toBeLessThanOrEqual(1);
          expect(Math.abs(geometry.footer.right - geometry.main.right + inset)).toBeLessThanOrEqual(1);
          expect(geometry.section.width).toBeLessThanOrEqual(geometry.main.width);
          if (width === 390) expect(geometry.section.width).toBe(geometry.clientWidth);
        }
        await page.screenshot({path: testInfo.outputPath(`warning-${width}-${dark ? "dark" : "light"}.png`), fullPage: true});
      }
      const recovered = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/overview") && response.ok());
      await context.setOffline(false);
      await recovered;
      page.off("requestfailed", failed);
      await expect(disconnected).toBeHidden();
      await expect(page.locator("#service-title")).toBeFocused();
      await expect(page.locator("#mcp-ready")).toHaveText("Готова принимать подключения");
      expect(await page.evaluate(() => window.disconnectAnnouncements)).toBe(1);
    } finally {
      await context.setOffline(false);
      if (editor) await stopEditor(editor.app);
      await rm(home, {recursive: true, force: true});
    }
  }
});

test("compose a settings window from a separate Go module", async ({page}) => {
  const root = resolve(__dirname, "../..");
  const source = join(__dirname, "testdata", "settings-window");
  const moduleDir = await mkdtemp(join(tmpdir(), "settings-window-test-"));
  const goVersion = (await readFile(join(root, "go.mod"), "utf8")).match(/^go (\S+)$/m)[1];
  const options = {cwd: moduleDir, env: {...process.env, GOWORK: "off"}, stdio: "pipe"};
  let app;
  try {
    await writeFile(join(moduleDir, "go.mod"), [
      "module example.org/settings-window",
      `go ${goVersion}`,
      "require github.com/feenlace/mcp-1c v0.0.0",
      `replace github.com/feenlace/mcp-1c => ${JSON.stringify(root)}`,
    ].join("\n") + "\n");
    for (const name of ["main.go", "window.html", "preference.css", "preference.js"]) {
      await copyFile(join(source, name), join(moduleDir, name));
    }
    const executable = join(moduleDir, process.platform === "win32" ? "window.exe" : "window");
    execFileSync("go", ["build", "-mod=readonly", "-o", executable, "."], options);
    await copyFile(join(root, "go.sum"), join(moduleDir, "go.sum"));
    await mkdir(join(moduleDir, "internalcheck"));
    await writeFile(join(moduleDir, "internalcheck", "main.go"), 'package main\nimport _ "github.com/feenlace/mcp-1c/internal/configure"\nfunc main() {}\n');
    expect(() => execFileSync("go", ["build", "-mod=mod", "./internalcheck"], options))
      .toThrow(/use of internal package github\.com\/feenlace\/mcp-1c\/internal\/configure not allowed/);
    app = spawn(executable, {stdio: ["ignore", "pipe", "ignore"]});
    const lines = createInterface({input: app.stdout})[Symbol.asyncIterator]();
    const {value: url} = await lines.next();
    expect(url).toMatch(/^http:\/\/127\.0\.0\.1:\d+\/$/);

    const errors = [];
    const paths = new Set();
    page.on("pageerror", error => errors.push(error.message));
    page.on("request", request => paths.add(new URL(request.url()).pathname));
    await page.goto(url);
    const first = page.getByRole("heading", {name: "Обзор"});
    const second = page.getByRole("heading", {name: "Предпочтения"});
    const firstLink = page.getByRole("link", {name: "Обзор"});
    const secondLink = page.getByRole("link", {name: "Предпочтения", exact: true});
    await expect(page.locator("header .edition")).toHaveText("Локальные предпочтения");
    await expect(first).toBeVisible();
    await expect(first).not.toBeFocused();
    await expect(firstLink).toHaveAttribute("aria-current", "page");
    await secondLink.focus();
    await page.keyboard.press("Enter");
    await expect(second).toBeFocused();
    await expect(secondLink).toHaveAttribute("aria-current", "page");
    await expect(first).toBeHidden();
    await page.goBack();
    await expect(first).toBeFocused();
    await expect(second).toBeHidden();
    await page.goForward();
    await expect(second).toBeFocused();

    const choice = page.getByRole("switch", {name: "Хранить <черновик>"});
    await expect(choice).toHaveAttribute("type", "checkbox");
    expect(await page.evaluate(async () => {
      const {createSwitch} = await import("/ui.js");
      const input = createSwitch();
      return [input.type, input.getAttribute("role"), input.checked];
    })).toEqual(["checkbox", "switch", false]);
    await expect(choice).not.toBeChecked();
    await choice.check();
    await page.getByRole("button", {name: "Сохранить"}).click();
    await expect(page.getByRole("status")).toHaveText("Сохранено");
    await expect(page.getByRole("status")).toHaveCSS("font-weight", "650");
    const theme = page.getByRole("button", {name: "Тёмная тема"});
    await theme.click();
    await expect(theme).toHaveAttribute("aria-pressed", "true");
    await page.reload();
    await expect(second).toBeVisible();
    await expect(second).not.toBeFocused();
    await expect(secondLink).toHaveAttribute("aria-current", "page");
    await expect(choice).toBeChecked();
    await expect(theme).toHaveAttribute("aria-pressed", "true");
    await expect(page.locator("main > section:visible")).toHaveCount(1);
    await expect(page.locator("form")).toHaveCount(1);
    expect(errors).toEqual([]);
    expect([...paths].sort()).toEqual(["/", "/preference", "/preference.css", "/preference.js", "/theme", "/ui.css", "/ui.js"]);

    const footer = page.locator(".version-footer");
    await expect(footer).toHaveText(/Версия MCP fixture-7/);
    await expect(page.locator('a[href^="https://github.com/"]')).toHaveCount(0);
    await firstLink.click();
    await expect(first).toBeFocused();
    await footer.getByRole("link", {name: "Проверить предпочтения"}).focus();
    await page.keyboard.press("Enter");
    await expect(second).toBeFocused();
    await expect(secondLink).toHaveAttribute("aria-current", "page");
    await expect(choice).toBeChecked();

    const direct = await page.context().newPage();
    await direct.goto(new URL("#предпочтения", url).href);
    const directHeading = direct.getByRole("heading", {name: "Предпочтения"});
    await expect(directHeading).toBeVisible();
    await expect(directHeading).not.toBeFocused();
    await expect(direct.getByRole("link", {name: "Предпочтения", exact: true})).toHaveAttribute("aria-current", "page");
    await direct.goto(new URL("#%broken", url).href);
    await expect(direct.getByRole("heading", {name: "Обзор"})).toBeFocused();
    await direct.close();
  } finally {
    if (app) await stopEditor(app);
    await rm(moduleDir, {recursive: true, force: true});
  }
});

test("edit and reuse a connection to a native publication", async ({page, context, browser}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  if (!binary || !nativeBase || !protectedBase || !password || !configurationName || !extensionVersion || !invalidAddress) {
    throw new Error("Set the MCP_1C_TEST_ variables for the binary, fixture URLs, synthetic password and expected passport.");
  }
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-gui-test-"));
  const editors = [];
  try {
    let editor = await startEditor(home);
    editors.push(editor);
    await openEditor(page, editor.launcher);
    expect(await page.evaluate(() => navigator.userAgentData.brands.some(item => item.brand === "Google Chrome"))).toBe(true);
    console.log(`Google Chrome ${browser.version()}`);
    await page.locator('#sections a[href="/start"]').focus();
    await page.keyboard.press("Shift+Tab");
    await expect(page.getByRole("button", {name: "Тёмная тема"})).toBeFocused();
    await expect(page.getByRole("button", {name: "Тёмная тема"})).toHaveCSS("outline-style", "solid");
    for (const locator of [
      ...["start", "connection", "dump", "epf", "clients", "service"].map(id => page.locator(`#sections a[href="/${id}"]`)),
      ...["name", "base", "user", "password", "no-password", "use-in-marketplace"].map(id => page.locator(`#${id}`)),
      page.locator("#connection-advanced > summary"),
      page.getByRole("button", {name: "Сохранить и проверить"}),
      page.getByRole("button", {name: "Проверить без сохранения"}), page.getByRole("button", {name: "Только сохранить"}),
      page.locator(".connection-actions-help summary"),
    ]) {
      await page.keyboard.press("Tab");
      await expect(locator).toBeFocused();
    }
    await checkLayout(page, 1180);

    const summary = page.locator("#status");
    const sourceStatus = page.locator("#source-status");
    await expect(sourceStatus).toBeHidden();
    await expect(page.locator("#service-source-state")).toHaveText("Подключение по HTTP не настроено");
    await expect(page.locator("#mcp-ready")).toHaveText("Готова принимать подключения");
    await expect(page.getByLabel("Таймаут запроса к 1С, с", {exact: true})).toHaveValue("300");
    await expect(page.getByLabel("Максимальный размер ответа 1С, МБ", {exact: true})).toHaveValue("128");
    await expect(page.locator("#applied-group")).toBeHidden();
    const name = page.getByLabel("Название подключения");
    const address = page.getByLabel("Адрес сервиса 1С");
    const user = page.getByLabel("Логин", {exact: true});
    const secret = page.getByLabel("Пароль", {exact: true});
    const noPassword = page.getByRole("switch", {name: "Подключаться без пароля"});
    await expect(secret).not.toHaveAttribute("aria-describedby", /\bpassword-hint\b/);
    await save(page);
    await expect(name).toBeFocused();
    await expect(name).toHaveAttribute("aria-invalid", "true");
    await expect(name).toHaveAttribute("aria-describedby", /\bname-error\b/);
    await expect(name).toHaveAccessibleDescription("Введите название подключения");
    await expect(address).toHaveAttribute("aria-invalid", "true");
    await name.fill("Учебная база");
    await expect(name).not.toHaveAttribute("aria-invalid", "true");
    await expect(page.locator("#draft-state")).toBeVisible();
    await address.fill(protectedBase);
    await user.fill("reader");
    const invalid = "synthetic-incorrect-password";
    await secret.fill(invalid);
    const denied = page.waitForResponse(resp => resp.url().endsWith("/probe"));
    await probe(page);
    await expect(summary).toContainText("Доступ отклонён");
    expect(!(await (await denied).text()).includes(invalid)).toBe(true);
    expect(await secret.inputValue() === "").toBe(true);
    await expect(address).toHaveValue(protectedBase);

    await secret.fill(password);
    await probe(page);
    await expect(summary).toContainText(`Связь с 1С подтверждена (${configurationName})`, {timeout: 10_000});
    await expect(summary).toContainText("Проверка введённых настроек");
    await expect(summary).toContainText(`Расширение ${extensionVersion}`);
    await expect(page.locator("#check-group")).toBeHidden();
    await page.reload();
    await expect(name).toHaveValue("");
    await expect(summary).toBeHidden();
    await expect(page.locator("#connection-history")).toBeHidden();
    await expect(page.locator("#clients-after-check")).toBeHidden();

    await name.fill("Учебная база");
    await address.fill(protectedBase);
    await user.fill("reader");
    await secret.fill(password);
    await probe(page);
    await expect(summary).toContainText(configurationName, {timeout: 10_000});
    const timeout = page.getByLabel("Таймаут запроса к 1С, с", {exact: true});
    const maxResponse = page.getByLabel("Максимальный размер ответа 1С, МБ", {exact: true});
    await page.locator("#connection-advanced > summary").click();
    await timeout.fill("9223372036854775807");
    await maxResponse.fill("9223372036854775807");
    await save(page);
    await expect(timeout).toBeFocused();
    await expect(timeout).toHaveAccessibleDescription("Укажите допустимый таймаут в целых секундах");
    await expect(maxResponse).toHaveAccessibleDescription("Укажите допустимый размер ответа в целых МБ");
    expect(await secret.inputValue() === "").toBe(true);
    await timeout.fill("17");
    await maxResponse.fill("8");
    await secret.fill(password);
    const saved = page.waitForResponse(resp => resp.url().endsWith("/save"));
    await save(page);
    await expect(summary).toContainText("Связь с 1С не проверена");
    await expect(page.locator("#saved-label")).toHaveText("Сохранённое подключение применено");
    await expect(page.locator("#saved-settings [data-profile-timeout]")).toHaveText("17 с");
    await expect(page.locator("#saved-settings [data-profile-size]")).toHaveText("8 МБ");
    await expect(page.locator("#applied-settings")).toBeHidden();
    const body = await (await saved).text();
    expect(!body.includes(password) && !/"Password"\s*:/.test(body)).toBe(true);
    expect(JSON.parse(body).Connection.HasPassword).toBe(true);
    expect(await secret.inputValue() === "").toBe(true);
    await expect(secret).toHaveAttribute("aria-describedby", "password-hint");
    await probe(page);
    await expect(summary).toContainText(configurationName, {timeout: 10_000});
    await expect(page.locator("#last-probe [data-check-name]")).toHaveText(configurationName);
    await expect(page.locator("#draft-state")).toBeHidden();
    const editorURL = page.url();
    const browserTab = await context.newPage();
    await browserTab.goto(editorURL);
    await expect(browserTab.locator("#connection-history [data-check-name]")).toHaveText(configurationName);
    await expect(browserTab.locator("#clients-after-check a")).toBeVisible();
    await expect(browserTab.locator("#source-status")).toHaveText("Источник — 1С по HTTP");
    await expect(browserTab.locator("#service-source-state")).toHaveText("Связь с 1С по HTTP проверена");
    await browserTab.close();
    expect(!(await page.content()).includes(password)).toBe(true);
    await page.screenshot({path: testInfo.outputPath("settings-light.png"), fullPage: true});
    await checkLayout(page, 390);
    await page.screenshot({path: testInfo.outputPath("settings-mobile-light.png"), fullPage: true});
    await checkLayout(page, 1180);

    const theme = page.getByRole("button", {name: "Тёмная тема"});
    await theme.click();
    await expect(theme).toHaveAttribute("aria-pressed", "true");
    await expect(theme).toHaveCSS("border-top-color", "rgb(180, 193, 255)");
    await stopEditor(editor.app);
    editor = await startEditor(home);
    editors.push(editor);
    await openEditor(page, editor.launcher);
    await expect(name).toHaveValue("Учебная база");
    await expect(page.getByLabel("Таймаут запроса к 1С, с", {exact: true})).toHaveValue("17");
    await expect(page.locator("#saved-label")).toHaveText("Сохранённое подключение применено");
    await expect(page.locator("#saved-settings [data-profile-timeout]")).toHaveText("17 с");
    await expect(page.locator("#saved-settings [data-profile-size]")).toHaveText("8 МБ");
    await expect(page.locator("#applied-settings")).toBeHidden();
    await expect(page.locator("#connection-history [data-check-name]")).toHaveText(configurationName, {timeout: 10_000});
    await expect(page.locator("#clients-after-check a")).toBeVisible();
    await expect(theme).toHaveAttribute("aria-pressed", "true");
    expect(await secret.inputValue() === "").toBe(true);
    await checkLayout(page, 1180);
    await page.screenshot({path: testInfo.outputPath("settings-dark.png"), fullPage: true});
    await checkLayout(page, 390);
    await page.screenshot({path: testInfo.outputPath("settings-mobile-dark.png"), fullPage: true});
    await checkLayout(page, 1180);

    await name.fill("Учебная база · обновлено");
    await expect(page.locator("#draft-state")).toHaveText("Изменения не сохранены");
    await expect(page.locator("#summary")).toBeHidden();
    await save(page);
    await expect(summary).toContainText("Связь с 1С не проверена");
    await probe(page);
    await expect(summary).toContainText(configurationName, {timeout: 10_000});

    await noPassword.check();
    await expect(secret).toBeDisabled();
    await save(page);
    await expect(summary).toContainText("Связь с 1С не проверена");
    await expect(secret).toBeEnabled();
    await probe(page);
    await expect(summary).toContainText("Доступ отклонён");
    await expect(sourceStatus).toHaveText("Источник — 1С по HTTP");
    await expect(sourceStatus).toHaveAttribute("data-tone", "");
    await expect(page.locator("#service-source-state")).toHaveText("Проверка связи с 1С по HTTP не прошла");
    await expect(page.locator("#service-source-state")).toHaveAttribute("data-tone", "error");
    await address.fill(nativeBase);
    await user.fill("");
    await save(page);
    await expect(secret).toBeFocused();
    await expect(secret).toHaveAttribute("aria-invalid", "true");
    await expect(secret).toHaveAttribute("aria-describedby", "password-error");
    await expect(secret).toHaveAccessibleDescription("Введите пароль или выберите подключение без пароля");
    const syntheticSecret = "synthetic-password-without-user";
    await secret.fill(syntheticSecret);
    const missingUser = page.waitForResponse(resp => resp.url().endsWith("/save"));
    await save(page);
    await expect(user).toBeFocused();
    await expect(user).toHaveAttribute("aria-invalid", "true");
    await expect(user).toHaveAccessibleDescription("Введите логин или выберите подключение без пароля");
    expect(!(await (await missingUser).text()).includes(syntheticSecret)).toBe(true);
    expect(await secret.inputValue() === "").toBe(true);
    await noPassword.check();
    await expect(user).not.toHaveAttribute("aria-invalid", "true");
    await save(page);
    await expect(summary).toContainText("Связь с 1С не проверена");
    await probe(page);
    await expect(summary).toContainText(configurationName, {timeout: 10_000});

    await address.fill(invalidAddress);
    const rejectedProbe = page.waitForResponse(resp => resp.url().endsWith("/probe"));
    await probe(page);
    await expect(address).toBeFocused();
    await expect(address).toHaveAttribute("aria-invalid", "true");
    await expect(address).toHaveAccessibleDescription(/Полный адрес.*Укажите полный адрес сервиса 1С/);
    expect(!(await (await rejectedProbe).text()).includes(invalidAddress)).toBe(true);
    await address.fill(invalidAddress);
    const rejected = page.waitForResponse(resp => resp.url().endsWith("/save"));
    await save(page);
    await expect(address).toBeFocused();
    await expect(address).toHaveAttribute("aria-invalid", "true");
    await expect(address).toHaveAccessibleDescription(/Полный адрес.*Укажите полный адрес сервиса 1С/);
    expect(!(await (await rejected).text()).includes(invalidAddress)).toBe(true);
    await expect(address).toHaveValue("");
    await page.reload();
    await expect(address).toHaveValue(nativeBase);

    await address.fill(`${nativeBase}/Регион/%40архив/`);
    await noPassword.check();
    await save(page);
    await expect(summary).toContainText("Связь с 1С не проверена");
    const savedAddress = await address.inputValue();
    expect(savedAddress.includes("%40") && !savedAddress.endsWith("/")).toBe(true);
    await page.reload();
    await expect(address).toHaveValue(savedAddress);
  } finally {
    for (const editor of editors) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("ignore an older overview and keep inactive clients’ history inspectable", async ({page}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-overview-test-"));
  let editor;
  try {
    editor = await startEditor(home, {CODEX_HOME: join(home, "codex"), CLAUDE_CONFIG_DIR: join(home, "claude")});
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "clients");
    await expandClient(page.locator('[data-client="codex"]'));
    const codex = page.locator('[data-client="codex"]');
    await codex.locator("input").fill("x".repeat(63));
    await codex.getByRole("button", {name: "Проверить запись"}).click();
    const manual = codex.locator("[data-manual]");
    const manualSummary = manual.locator("summary");
    await expect(manual).toBeVisible();
    await expect(manual).not.toHaveAttribute("open", "");
    await page.keyboard.press("Tab");
    await expect(manualSummary).toBeFocused();
    await expect(manualSummary).toHaveCSS("outline-style", "solid");
    const chevronRotation = () => manualSummary.evaluate(node =>
      Math.round(new DOMMatrixReadOnly(getComputedStyle(node, "::before").transform).b * 100) / 100);
    expect(await chevronRotation()).toBe(-0.71);
    await page.keyboard.press("Enter");
    await expect(manual).toHaveAttribute("open", "");
    await expect.poll(chevronRotation).toBe(0.71);
    await expect(codex.locator("[data-registration]")).not.toContainText("Редактор не нашёл команду codex в PATH.");
    const explanation = codex.locator("[data-client-notice]");
    await expect(explanation).toBeVisible();
    await expect(explanation).toContainText("Редактор не нашёл команду codex в PATH.");
    await expect(manual.locator("pre")).toContainText(`[mcp_servers.${"x".repeat(63)}]`);
    await expect(manual.locator("pre")).not.toContainText("Редактор не нашёл команду");
    const theme = page.getByRole("button", {name: "Тёмная тема"});
    for (const dark of [false, true]) {
      if ((await theme.getAttribute("aria-pressed")) !== String(dark)) await theme.click();
      await expect(theme).toHaveAttribute("aria-pressed", String(dark));
      for (const width of [1180, 390]) {
        await page.setViewportSize({width, height: 900});
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);
        expect(await manual.locator("pre").evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
        if ((width === 1180 && !dark) || (width === 390 && dark)) {
          await page.locator("#clients").screenshot({path: testInfo.outputPath(`disclosure-${width}-${dark ? "dark" : "light"}.png`)});
        }
      }
    }
    await manualSummary.focus();
    await page.keyboard.press("Space");
    await expect(manual).not.toHaveAttribute("open", "");
    const other = page.locator(".client-activity").last();
    const emptyRows = page.locator(".client .activity-note");
    await expect(emptyRows).toHaveText(Array(3).fill("Подключений нет."));
    const empty = emptyRows.last();
    await expect(empty).toBeVisible();
    await expect(page.locator(".client-other")).toHaveCSS("border-top-style", "solid");
    await expect(page.locator(".client-other")).toHaveCSS("border-top-width", "1px");
    await expect(other).toBeHidden();
    await page.evaluate(() => {
      const original = window.fetch;
      window.fetch = async (target, options) => {
        window.fetch = original;
        const response = await original(target, options);
        window.oldOverview = (await response.clone().json()).Overview;
        await new Promise(resolve => { window.releaseOldOverview = resolve; });
        return response;
      };
    });
    try {
      await page.waitForFunction(() => window.oldOverview?.Ready);
      await openSection(page, "connection");
      await page.getByLabel("Название подключения").fill("Учебная база");
      await page.getByLabel("Адрес сервиса 1С").fill("http://127.0.0.1:1/1c/hs/mcp-1c");
      await page.getByRole("switch", {name: "Подключаться без пароля"}).check();
      await save(page);
      await expect(page.locator("#saved-label")).toHaveText("Сохранённое подключение применено");
    } finally {
      await page.evaluate(() => window.releaseOldOverview?.());
    }
    expect(await page.evaluate(() => window.oldOverview.Saved)).toBeNull();
    await openSection(page, "service");
    await expect(page.locator("#saved-settings")).toContainText("Учебная база");
    await expect(page.locator("#applied-settings")).toBeHidden();
    await openSection(page, "clients");
    await expect(other).toBeHidden();
    await expect(empty).toBeVisible();
    await expect(page.locator("#source-status")).toHaveText("Источник — 1С по HTTP");
    await expect(page.locator("#service-source-state")).toHaveText("Связь с 1С по HTTP не проверена");
    await expect(page.locator("#source-status")).toHaveAttribute("data-tone", "");

    const mcpURL = await page.locator("#mcp-endpoint").textContent();
    const connection = await localMCP(mcpURL, "playwright");
    try {
      await expect(other.locator("[data-session]")).toHaveText("1");
      await expect(other).toHaveJSProperty("open", false);
      await other.locator("summary").press("Enter");
      await expect(other.locator("[data-session]")).toBeVisible();
      await expect(empty).toHaveText("Подключений: 1. Успешных проверок конфигурации пока нет.");
      await expect(other.locator("summary")).toBeVisible();
    } finally {
      await connection.close();
    }
    await expect(other.locator("summary")).toHaveText("Активность клиента");
    await expect(other.locator("[data-session]")).toHaveText("0");
    await expect(other.locator("[data-session]")).toBeVisible();
    await expect(empty).toHaveText("Подключений нет.");
    await page.reload();
    await expect(empty).toHaveText("Подключений нет.");
    await expect(other.locator("summary")).toBeVisible();
    await expect(other.locator("summary")).toHaveText("Активность клиента");
    await other.locator("summary").focus();
    await page.keyboard.press("Space");
    await expect(other.locator("summary")).toBeFocused();
    await expect(other.locator("[data-session]")).toHaveText("0");
    await expect(other.locator("[data-seen]")).toBeVisible();
    await expect(other.locator("[data-seen]")).toHaveText(/^\d{2}\.\d{2}\.\d{4} \d{2}:\d{2}:\d{2}$/);

    await openSection(page, "connection");
    await page.evaluate(() => {
      const original = window.fetch;
      window.fetch = async (target, options) => {
        const response = await original(target, options);
        if (target === "save") {
          window.fetch = original;
          await new Promise(resolve => { window.releaseLateSave = resolve; });
        }
        return response;
      };
    });
    await page.getByLabel("Название подключения").fill("Сохранено в прежнем режиме");
    await page.getByLabel("Подключаться без пароля").check();
    await save(page);
    await page.waitForFunction(() => window.releaseLateSave != null);
    const togglingTab = await page.context().newPage();
    await togglingTab.goto(page.url());
    await openSection(togglingTab, "epf");
    await clickSourceAction(togglingTab.getByRole("button", {name: "Включить EPF"}));
    await expect(togglingTab.getByRole("button", {name: "Выключить EPF"})).toBeVisible();
    await openSection(page, "service");
    const currentSource = page.locator("#source-status-label");
    await expect(currentSource).toHaveText("EPF ожидает подключения");
    await currentSource.evaluate(node => {
      new MutationObserver(() => {
        if (node.textContent !== "EPF ожидает подключения") node.dataset.rolledBack = "true";
      }).observe(node, {childList: true});
      window.releaseLateSave();
    });
    await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
    await expect(page.locator('#settings input[name="revision"]')).toHaveValue("2");
    await expect(currentSource).toHaveText("EPF ожидает подключения");
    await expect(currentSource).not.toHaveAttribute("data-rolled-back", "true");
    await togglingTab.close();
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

async function checkServiceSpacing(page, testInfo, state) {
  const theme = page.getByRole("button", {name: "Тёмная тема"});
  for (const dark of [false, true]) {
    if ((await theme.getAttribute("aria-pressed")) !== String(dark)) await theme.click();
    await expect(theme).toHaveAttribute("aria-pressed", String(dark));
    for (const width of [1180, 390]) {
      await page.setViewportSize({width, height: 900});
      const spacing = await page.locator(".service-layout").evaluate(card => {
        const box = selector => card.querySelector(selector).getBoundingClientRect();
        const groups = [...card.querySelectorAll(".service-section:not([hidden])")];
        const first = groups[0].getBoundingClientRect(), last = groups.at(-1).getBoundingClientRect();
        const stop = box("#stop");
        const hint = box("#stop-hint");
        const retry = box("#retry");
        return {
          beforeStop: stop.top - last.bottom,
          hintGap: Math.max(stop.top - hint.bottom, stop.left - hint.right),
          retry: retry.height ? {above: retry.top - box("#mcp-issue").bottom, below: first.top - retry.bottom} : null,
        };
      });
      expect(spacing.beforeStop).toBeGreaterThanOrEqual(10);
      expect(spacing.hintGap).toBeGreaterThanOrEqual(6);
      if (state === "occupied") {
        expect(spacing.retry).not.toBeNull();
        expect(spacing.retry.above).toBeGreaterThanOrEqual(8);
        expect(spacing.retry.below).toBeGreaterThanOrEqual(10);
      } else {
        expect(spacing.retry).toBeNull();
      }
      const label = `${state}-${width}-${dark ? "dark" : "light"}`;
      console.log(`Service spacing ${label} ${JSON.stringify(spacing)}`);
      await page.locator(".service-layout").screenshot({path: testInfo.outputPath(`service-${label}.png`)});
    }
  }
  await theme.click();
  await page.setViewportSize({width: 1180, height: 900});
}

test("service actions stay within their cards on narrow screens", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-service-width-"));
  let editor;
  try {
    editor = await startEditor(home, {CODEX_HOME: join(home, "codex"), CLAUDE_CONFIG_DIR: join(home, "claude")});
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "clients");
    await expect(page.locator("#codex-switch")).toHaveCount(0);
    const template = await readFile(join(__dirname, "../../internal/configure/page.html"), "utf8");
    const markup = template.match(/\{\{if \.CodexSwitch\}\}([\s\S]*?)\{\{end\}\}/)?.[1];
    expect(markup).toBeTruthy();
    await page.locator(".client-panel").evaluate((node, html) => node.insertAdjacentHTML("beforeend", html), markup);
    const action = page.getByRole("button", {name: "Оставить одно подключение 1c в новых чатах Codex"});
    const theme = page.locator("#theme");
    for (const dark of [false, true]) {
      if ((await theme.getAttribute("aria-pressed")) !== String(dark)) await theme.click();
      await expect(theme).toHaveAttribute("aria-pressed", String(dark));
      await expect(page.locator("html")).toHaveAttribute("data-theme", dark ? "dark" : "light");
      for (const width of [390, 460, 1440]) {
        await page.setViewportSize({width, height: 900});
        await openSection(page, "clients");
        await expect(action).toBeVisible();
        const actionLayout = await page.locator("#clients").evaluate(clients => {
          const button = clients.querySelector("#codex-switch");
          const card = button.closest(".card");
          const cardBox = card.getBoundingClientRect();
          const buttonBox = button.getBoundingClientRect();
          const cardStyle = getComputedStyle(card);
          const left = cardBox.left + parseFloat(cardStyle.borderLeftWidth) + parseFloat(cardStyle.paddingLeft);
          const right = cardBox.right - parseFloat(cardStyle.borderRightWidth) - parseFloat(cardStyle.paddingRight);
          return {left: buttonBox.left - left, right: right - buttonBox.right, height: buttonBox.height,
            contentFits: button.scrollWidth <= button.clientWidth,
            hintGap: button.nextElementSibling.getBoundingClientRect().top - buttonBox.bottom};
        });
        await openSection(page, "service");
        const serviceLayout = await page.locator("#service").evaluate(service => {
          const cardStyle = getComputedStyle(service.querySelector(".overview"));
          const short = service.querySelector("#stop");
          const shortWidth = short.getBoundingClientRect().width;
          const oldStyle = short.style.cssText;
          Object.assign(short.style, {maxWidth: "none", minWidth: "auto", whiteSpace: "nowrap"});
          const previousShortWidth = short.getBoundingClientRect().width;
          short.style.cssText = oldStyle;
          const label = service.querySelector(".service-section h2");
          const value = label.nextElementSibling;
          const heading = service.querySelector("#service-title");
          const background = cardStyle.backgroundColor;
          const labelColor = getComputedStyle(label).color;
          const valueColor = getComputedStyle(value).color;
          const headingColor = getComputedStyle(heading).color;
          const labels = [...service.querySelectorAll(".service-section h2")].filter(node => node.getClientRects().length);
          const labelStyle = label.style.cssText;
          label.style.color = "var(--ink-muted)";
          const previousLabelColor = getComputedStyle(label).color;
          label.style.cssText = labelStyle;
          const luminance = color => color.match(/\d+/g).slice(0, 3).map(Number)
            .map(component => component / 255)
            .map(component => component <= .04045 ? component / 12.92 : ((component + .055) / 1.055) ** 2.4)
            .reduce((sum, component, i) => sum + component * [.2126, .7152, .0722][i], 0);
          const contrast = color => {
            const a = luminance(color), b = luminance(background);
            return (Math.max(a, b) + .05) / (Math.min(a, b) + .05);
          };
          return {
            pageFits: document.documentElement.scrollWidth <= document.documentElement.clientWidth,
            shortDifference: Math.abs(shortWidth - previousShortWidth),
            colors: {background, labelColor, previousLabelColor, valueColor, headingColor,
              labelContrast: contrast(labelColor), previousLabelContrast: contrast(previousLabelColor),
              valueContrast: contrast(valueColor), headingContrast: contrast(headingColor),
              labelLuminance: luminance(labelColor), valueLuminance: luminance(valueColor),
              labelCount: labels.length, labelColorsMatch: labels.every(node => getComputedStyle(node).color === labelColor),
              valueColorsMatch: labels.every(node => getComputedStyle(node.nextElementSibling).color === valueColor)},
          };
        });
        const layout = {...actionLayout, ...serviceLayout};
        expect(layout.left).toBeGreaterThanOrEqual(-0.5);
        expect(layout.right).toBeGreaterThanOrEqual(-0.5);
        expect(layout.height).toBeGreaterThanOrEqual(40);
        expect(layout.contentFits && layout.pageFits).toBe(true);
        expect(layout.hintGap).toBeGreaterThanOrEqual(0);
        if (width <= 460) expect(layout.height).toBeGreaterThan(40);
        expect(layout.shortDifference).toBeLessThan(1);
        const colors = layout.colors;
        expect(colors.labelCount).toBeGreaterThanOrEqual(1);
        expect(colors.labelColorsMatch && colors.valueColorsMatch).toBe(true);
        expect(colors.labelContrast).toBeGreaterThanOrEqual(4.5);
        expect(colors.valueContrast).toBeGreaterThanOrEqual(4.5);
        expect(colors.headingContrast).toBeGreaterThanOrEqual(4.5);
        if (dark) {
          expect(colors.labelColor).toBe(colors.previousLabelColor);
        } else {
          expect(colors.labelColor).not.toBe(colors.previousLabelColor);
          expect(colors.labelLuminance).toBeGreaterThan(colors.valueLuminance);
        }
        if (width === 460 || width === 1440) console.log(`service colors ${dark ? "dark" : "light"} ${width}`, JSON.stringify(colors));
        await openSection(page, "clients");
        for (const client of ["codex", "claude"]) {
          const row = page.locator(`[data-client="${client}"]`);
          await expandClient(row);
          const buttons = row.locator(".client-control .button:visible");
          await expect(buttons).toHaveCount(2);
          const bounds = await buttons.evaluateAll(items => items.every(button => {
            const group = button.parentElement.getBoundingClientRect();
            const box = button.getBoundingClientRect();
            return box.left >= group.left - 0.5 && box.right <= group.right + 0.5 && box.height >= 40;
          }));
          expect(bounds).toBe(true);
        }
        if (!dark && width === 460 && process.env.MCP_1C_NARROW_SCREENSHOT) {
          await openSection(page, "service");
          await page.locator(".overview").screenshot({path: process.env.MCP_1C_NARROW_SCREENSHOT});
          await openSection(page, "clients");
        }
      }
    }
    await page.keyboard.press("Tab");
    await action.focus();
    await expect(action).toBeFocused();
    await expect(action).toHaveCSS("outline-style", "solid");
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("keep Stop and Retry spaced in the service card", async ({page}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-service-spacing-"));
  const holder = createServer();
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher);
    await openSection(page, "service");
    await expect(page.locator("#mcp-ready")).toHaveText("Готова принимать подключения");
    const port = Number(new URL(await page.locator("#mcp-endpoint").textContent()).port);
    await checkServiceSpacing(page, testInfo, "ready");
    await stopEditor(editor.app);

    holder.listen(port, "127.0.0.1");
    await once(holder, "listening");
    editor = await startEditor(home);
    await openEditor(page, editor.launcher);
    await openSection(page, "service");
    await expect(page.locator("#retry")).toBeVisible();
    await expect(page.locator("#service-url")).toBeEmpty();
    await expect(page.locator("#service-copy")).toBeHidden();
    await checkServiceSpacing(page, testInfo, "occupied");
    const retry = page.getByRole("button", {name: "Повторить запуск"});
    const unknown = page.locator(".action-toast").filter({hasText: "Исход действия не подтверждён."});
    await page.route("**/retry", route => route.abort(), {times: 1});
    const retryMotion = await trackActionOffset(retry, ".service-summary");
    await retry.click();
    await expect(unknown).toBeVisible();
    await retryMotion();
    await new Promise(resolve => holder.close(resolve));
    await retry.click();
    await expect(page.locator(".action-toast").filter({hasText: "Служба MCP запущена."})).toBeVisible();
    await expect(page.locator("#mcp-ready")).toHaveText("Готова принимать подключения");
    await expect(unknown).toHaveCount(0, {timeout: 1000});
  } finally {
    if (editor) await stopEditor(editor.app);
    if (holder.listening) await new Promise(resolve => holder.close(resolve));
    await rm(home, {recursive: true, force: true});
  }
});

test("service Stop confirms once and cancellation leaves the running editor alone", async ({page}) => {
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-service-confirmation-")));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.evaluate(() => { location.hash = "#base"; });
    const base = page.locator("#base");
    await expect(base).toBeFocused();
    const savedURL = "http://127.0.0.1:1/fixture/hs/mcp";
    await base.fill(savedURL);
    await page.locator("#name").fill("Подключение для повторного запуска");
    await page.locator("#no-password").check();
    await save(page);
    await expect(page.locator("#summary")).toContainText("Настройки подключения сохранены");
    await openSection(page, "clients");
    await page.locator("#stdio-export summary").click();
    await page.getByRole("button", {name: "Подготовить запись stdio"}).click();
    const prepared = page.getByLabel("Готовая запись");
    await expect(prepared).toBeVisible();
    const preparedText = await prepared.inputValue();
    expect(preparedText).toContain("[mcp_servers.1c-stdio]");
    await openSection(page, "service");
    const stop = page.locator("#stop");
    const confirmation = page.getByRole("dialog", {name: "Завершить службу MCP?"});
    let requests = 0;
    page.on("request", item => {
      if (item.method() === "POST" && item.url().endsWith("/stop")) requests++;
    });
    await stop.click();
    await expect(confirmation).toBeVisible();
    await expect(confirmation).toContainText("Клиенты отключатся");
    const cancel = confirmation.getByRole("button", {name: "Отмена"});
    await expect(cancel).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(confirmation).toBeHidden();
    await expect(stop).toBeFocused();
    expect(requests).toBe(0);
    await stop.click();
    await cancel.click();
    expect(requests).toBe(0);
    await expect(page.locator("#mcp-ready")).toHaveText("Готова принимать подключения");

    const stopMotion = await trackActionOffset(stop, ".stop-action");
    await page.locator("#stop-result").evaluate(result => {
      const group = result.closest(".stop-action");
      window.firstStopFrame = new Promise(resolve => {
        const observer = new MutationObserver(() => {
          if (!result.textContent.includes("Служба остановлена")) return;
          observer.disconnect();
          requestAnimationFrame(() => {
            const box = group.getBoundingClientRect();
            const center = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
            resolve({focused: document.activeElement === group, visible: group.contains(center),
              resizing: result.parentElement.classList.contains("resizing")});
          });
        });
        observer.observe(result, {childList: true});
      });
    });
    await stop.click();
    const response = page.waitForResponse(item => item.request().method() === "POST" && item.url().endsWith("/stop"));
    await confirmation.getByRole("button", {name: "Завершить", exact: true}).click();
    expect((await (await response).json()).Stopped).toBe(true);
    expect(requests).toBe(1);
    await expect(page.locator("#stop-result")).toContainText("Служба остановлена");
    await expect(stop).toBeDisabled();
    expect(await page.evaluate(() => window.firstStopFrame)).toEqual({focused: true, visible: true, resizing: true});
    await page.keyboard.press("Shift+Tab");
    await expect(page.locator("#diagnostics-title")).toBeFocused();
    await stopMotion();
    await expect(page.locator("#diagnostics-title")).toBeFocused();
    await expectGap(page.locator(".stop-action"), "#stop-result", "h3", 18);
    await expect(page.locator("#service-url")).toBeEmpty();
    await openSection(page, "connection");
    await expect(page.locator('#settings button[value="save-probe"]')).toBeDisabled();
    await openSection(page, "service");
    await expect(page.locator("#mcp-ready")).toHaveText("Служба завершена");
    await openSection(page, "start");
    for (const choice of await page.locator("#start-choices button").all()) await expect(choice).toBeDisabled();
    await openSection(page, "clients");
    await expect(prepared).toHaveValue(preparedText);
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
      writeText: async text => { window.copiedAfterStop = text; },
    }}));
    const afterStop = [];
    page.on("request", item => afterStop.push(item.method()));
    await page.getByRole("button", {name: "Скопировать запись stdio"}).click();
    await expectCopyNotice(page, page.locator("#stdio-copy-status"), "Запись stdio скопирована.");
    expect(await page.evaluate(() => window.copiedAfterStop)).toBe(preparedText);
    expect(afterStop).toEqual([]);
    await stopEditor(editor.app);
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await expect(base).toHaveValue(savedURL);
    await openSection(page, "service");
    await expect(page.locator("#mcp-ready")).toHaveText("Готова принимать подключения");
    await expect(page.locator("#saved-settings [data-profile-base]")).toHaveText(savedURL);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("recent service events scroll independently of the refresh button", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-recent-events-"));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "service");
    await page.setViewportSize({width: 320, height: 568});
    await page.locator("#diagnostics-title").click();
    const refresh = page.getByRole("button", {name: "Обновить журнал"});
    const events = page.getByRole("list", {name: "Последние события"});
    await expect(events).toContainText("Запуск службы");
    let count = 12;
    await page.route("**/diagnostics", async route => {
      if (count === null) return route.fulfill({status: 503});
      const response = await route.fetch();
      const json = await response.json();
      json.Diagnostics.Recent = Array(count).fill({...json.Diagnostics.Recent[0], operation: "x".repeat(90)});
      await route.fulfill({response, json});
    });
    await refresh.click();
    await expect(events.locator("li")).toHaveCount(12);
    await expect(refresh).toBeEnabled();
    await refresh.press("Tab");
    await expect(events).toBeFocused();
    expect(await events.evaluate(list => list.clientHeight <= 180 && list.scrollHeight > list.clientHeight &&
      list.scrollWidth === list.clientWidth)).toBe(true);
    await expect(events).toHaveCSS("outline-style", "solid");
    const top = (await refresh.boundingBox()).y;
    await events.press("End");
    await expect.poll(() => events.evaluate(list => list.scrollTop)).toBeGreaterThan(0);
    await expect(refresh).toBeInViewport();
    expect((await refresh.boundingBox()).y).toBeCloseTo(top, 0);
    const open = page.getByRole("link", {name: "Открыть журнал", exact: true});
    await events.press("Tab");
    await expect(open).toBeFocused();
    count = 0;
    await refresh.click();
    await expect(events).toBeHidden();
    await expect(page.locator("#diagnostics-recent-state")).toHaveText("В журнале пока нет событий.");
    await refresh.press("Tab");
    await expect(open).toBeFocused();
    count = null;
    await refresh.click();
    await expect(page.locator("#diagnostics-recent-state")).toContainText("Не удалось прочитать");
    await page.unroute("**/diagnostics");
    await refresh.click();
    await expect(events.locator("li")).toHaveCount(1);
    expect(await events.evaluate(list => list.clientHeight < 180 && list.scrollHeight === list.clientHeight)).toBe(true);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("service journal reports one late setting receipt and keeps the selected section", async ({page}, testInfo) => {
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-journal-receipt-")));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "service");
    await page.locator("#diagnostics-title").click();
    const journal = page.locator("#diagnostics");
    const summary = journal.locator(":scope > summary");
    const setting = page.locator("#diagnostics-verbosity");
    const localStatus = page.locator("#diagnostics-options-status");
    const toast = page.locator(".action-toast").filter({hasText: "Настройки журнала применены."});
    await expect(page.locator("#diagnostics-events")).toContainText("Запуск службы");
    await expect(page.getByRole("heading", {name: "Источник данных", exact: true})).toBeVisible();
    await expect(page.locator("#service-source-label")).toHaveText("Подключение по HTTP не настроено");
    await expect(page.locator("#service-saved-group")).toBeHidden();
    const stopStyle = await page.locator("#stop").evaluate(button => {
      const css = getComputedStyle(button);
      return {contour: css.color === css.borderTopColor, filled: css.backgroundColor === css.color};
    });
    expect(stopStyle).toEqual({contour: true, filled: false});
    await page.setViewportSize({width: 1920, height: 1080});
    await page.screenshot({path: testInfo.outputPath("service-1920-light.png")});
    await page.setViewportSize({width: 390, height: 844});
    await page.emulateMedia({colorScheme: "dark", reducedMotion: "reduce"});
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await journal.locator("#diagnostics-refresh").scrollIntoViewIfNeeded();
    await page.screenshot({path: testInfo.outputPath("journal-390-dark.png")});
    expect(await page.locator(".workspace").evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
    await setting.selectOption("quiet");
    const held = await holdBrowserReply(page, "diagnostics-options");
    try {
      const completed = page.waitForResponse(item => item.request().method() === "POST" && item.url().endsWith("/diagnostics-options"));
      await page.getByRole("button", {name: "Применить настройки журнала"}).click();
      expect((await completed).ok()).toBe(true);
      await summary.click();
      await expect(journal).not.toHaveAttribute("open", "");
      await expect(localStatus).toBeHidden();
      await openSection(page, "connection");
    } finally {
      await held.evaluate(done => done());
      await held.dispose();
    }
    await expect(toast).toHaveCount(1);
    await expect(page.locator("#settings-title")).toBeFocused();
    await openSection(page, "service");
    await journal.evaluate(node => {
      window.journalReopened = new Promise(resolve => node.addEventListener("toggle", () => resolve(node.open), {once: true}));
    });
    await summary.focus();
    await page.keyboard.press("Enter");
    expect(await page.evaluate(() => window.journalReopened)).toBe(true);
    await expect(journal).toHaveAttribute("open", "");
    await expect(localStatus).toBeHidden();
    await expect(toast).toHaveCount(1);
    await expect(setting).toHaveValue("quiet");
    await expect(summary).toBeFocused();
    const apply = page.getByRole("button", {name: "Применить настройки журнала"});
    await setting.selectOption("default");
    const delayed = await holdBrowserReply(page, "diagnostics-options");
    try {
      const completed = page.waitForResponse(item => item.request().method() === "POST" && item.url().endsWith("/diagnostics-options"));
      await apply.click();
      expect((await completed).ok()).toBe(true);
      await setting.selectOption("verbose");
    } finally {
      await delayed.evaluate(done => done());
      await delayed.dispose();
    }
    const previous = page.locator('.action-toast[data-kind="success"]').filter({hasText: "Применены предыдущие настройки. Для новых нажмите «Применить настройки журнала»."});
    await expect(previous).toHaveCount(1);
    await expect(toast).toHaveCount(0);
    await expect(localStatus).toBeHidden();
    await expect(setting).toHaveValue("verbose");
    await expect(apply).toBeEnabled();

    const refresh = page.getByRole("button", {name: "Обновить журнал"});
    const refreshWarning = page.locator('.action-toast[data-kind="warning"]').filter({hasText: "Не удалось обновить журнал."});
    await page.route("**/diagnostics", route => route.fulfill({status: 503}));
    try {
      await refresh.click();
      await expect(refreshWarning).toHaveCount(1);
      await expect(refresh).toBeEnabled();
      await expect(page.locator("#diagnostics-refresh-status")).toBeHidden();
      await summary.click();
      await expect(journal).not.toHaveAttribute("open", "");
    } finally {
      await page.unroute("**/diagnostics");
    }
    const refreshed = page.waitForResponse(item => item.url().endsWith("/diagnostics") && item.ok());
    await summary.click();
    const {Diagnostics: view} = await (await refreshed).json();
    await expect(journal).toHaveAttribute("open", "");
    await expect(refreshWarning).toHaveCount(0);
    const events = page.locator("#diagnostics-events");
    await expect(events.locator("li")).toHaveCount(view.Recent?.length ?? 0);
    if (view.Recent?.length) await expect(events).toBeVisible();
    else await expect(page.locator("#diagnostics-recent-state")).toHaveText("В журнале пока нет событий.");
    await expect(setting).toHaveValue("verbose");
    await refresh.press("Enter");
    await expect(page.locator(".action-toast").filter({hasText: "События журнала обновлены."})).toBeVisible();
    await expect(refresh).toBeEnabled();
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("announce late project save and discard Retry after confirmed Stop", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-toast-held-replies-"));
  const holder = createServer();
  let editor;
  const replyTo = action => page.waitForResponse(response => response.url().endsWith(`/${action}`) && response.request().method() === "POST");
  const stop = async () => {
    const exited = waitForChild(editor.app);
    await confirmServiceStop(page);
    await expect(page.locator("#mcp-ready")).toHaveText("Служба завершена");
    expect((await exited).code).toBe(0);
  };
  try {
    await page.emulateMedia({reducedMotion: "reduce"});
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    const port = Number(new URL(await page.locator("#mcp-endpoint").textContent()).port);
    await openSection(page, "dump");
    const disclosure = page.locator("#project-options > summary");
    const projectStatus = page.locator('#project-status[role="status"]');
    const urgent = page.locator('#action-toasts [data-announcement="assertive"]');
    const restart = "Параметры сохранены. Для применения перезапустите службу.";
    const projectSave = page.getByRole("button", {name: "Сохранить параметры проекта"});
    const chooseRoot = async root => {
      await page.getByRole("textbox", {name: "Папка рабочего проекта", exact: true}).fill(await dumpFixture(home, root, 0));
      await page.getByLabel("Разрешить общей службе запись в проект").check();
    };
    await disclosure.click();
    await chooseRoot("OpenProject");
    await projectSave.click();
    await expect(projectStatus).toHaveText(restart);
    await expect(urgent).toBeEmpty();
    await page.getByRole("button", {name: "Закрыть уведомление"}).click();
    await chooseRoot("ClosedProject");
    const heldProject = await holdBrowserReply(page, "project-options");
    const projectReply = replyTo("project-options");
    await projectSave.click();
    expect((await projectReply).ok()).toBe(true);
    await disclosure.click();
    await page.evaluate(release => release(), heldProject);
    await expect(urgent).toHaveText(restart);
    await expect(projectStatus).toBeHidden();
    await disclosure.click();
    await expect(projectStatus).toHaveText(restart);
    await openSection(page, "service");
    await stop();

    holder.listen(port, "127.0.0.1");
    await once(holder, "listening");
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "service");
    const retry = page.getByRole("button", {name: "Повторить запуск"});
    await expect(retry).toBeVisible();
    await new Promise(resolve => holder.close(resolve));
    const heldRetry = await holdBrowserReply(page, "retry");
    const retryReply = replyTo("retry");
    await retry.click();
    const response = await retryReply;
    expect(response.ok()).toBe(true);
    // The browser deliberately holds the Retry response. A fresh overview confirms the running listener.
    await expect(page.locator("#mcp-ready")).toHaveText("Готова принимать подключения");
    await stop();
    await page.evaluate(release => release(), heldRetry);
    await expect(page.locator("#retry")).toHaveText("Повторить запуск");
    await expect(page.locator("#retry")).toBeDisabled();
    await expect(page.locator(".action-toast").filter({hasText: "Служба MCP запущена."})).toHaveCount(0);
    await expect(page.locator("#mcp-ready")).toHaveText("Служба завершена");
  } finally {
    if (editor) await stopEditor(editor.app);
    if (holder.listening) await new Promise(resolve => holder.close(resolve));
    await rm(home, {recursive: true, force: true});
  }
});

test("manual client formats copy one current local endpoint", async ({page, context}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-manual-"));
  const editor = await startEditor(home, {MCP_1C_BASE_URL: ""});
  try {
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "clients");
    const guide = page.locator("#clients .service-instructions");
    await expect(guide).toHaveJSProperty("open", false);
    await guide.locator("summary").press("Enter");
    const select = page.locator("#mcp-format");
    await expect(select).toHaveValue("address");
    await expect(guide.locator("#mcp-support-unavailable")).toBeHidden();
    await expect(guide).not.toContainText("свободен ли порт");
    const copy = guide.locator("#mcp-copy");
    const status = guide.locator("#mcp-copy-status");
    const entry = guide.locator("pre");
    await expect(copy).toHaveAccessibleName("Скопировать адрес");
    await expect(guide).toContainText("на одном компьютере");
    await expect(page.locator("#client-list .client")).toHaveCount(3);
    await expect(page.locator("#client-list .registration")).toHaveCount(2);
    const url = await page.locator("#service-url").textContent();
    expect(url).toMatch(/^http:\/\/127\.0\.0\.1:\d+\/mcp$/);
    const writes = [];
    page.on("request", req => {
      if (new URL(req.url()).pathname === "/client") writes.push(new URLSearchParams(req.postData()).get("action"));
    });
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
      writeText: async text => { window.manualCopy = text; },
    }}));
    const server = config => ({mcpServers: {"mcp-1c": config}});
    const nested = config => ({mcp: {servers: {"mcp-1c": config}}});
    const cases = [
      ["zcode", "New → JSON", "/reload", server({type:"http", url})],
      ["hermes", "$HERMES_HOME/config.yaml", "hermes mcp test mcp-1c", `mcp_servers:\n  mcp-1c:\n    url: '${url}'`],
      ["deepseek", "mcp-1c.yml", "dsh --profile web --patch ./mcp-1c.yml",
        ["- insert:", "    - id: mcp-server-mcp-1c", "      name: '@deepseek-ai/dsh-mcp-manager/server'", "      config:",
          "        serverName: mcp-1c", "        transport: streamable-http", `        url: '${url}'`].join("\n")],
      ["copilot", "$COPILOT_HOME/mcp-config.json", "Copilot", server({type:"http", url, tools:["*"]})],
      ["grok", ".cursor/mcp.json", "Customize", server({url})],
      ["gemini", "~/.gemini/settings.json", "gemini mcp list", server({httpUrl:url})],
      ["opencode", "opencode.jsonc", "opencode mcp list", nested({type:"remote", url})],
      ["cline", "Configure MCP Servers", "MCP Servers", server({type:"streamableHttp", url})],
      ["devin", ".devin/mcp_config.local.json", "Devin Local", server({url, transport:"http"})],
      ["openclaw", "~/.openclaw/openclaw.json", "openclaw mcp probe mcp-1c", nested({url, transport:"streamable-http", enabled:true})],
    ];
    await expect(select.locator("option")).toHaveCount(1 + cases.length);
    for (const [key, path, check, expected] of cases) {
      await select.click();
      await page.keyboard.press("ArrowDown");
      await page.keyboard.press("Enter");
      await expect(select).toHaveValue(key);
      await expect(guide.locator("#mcp-destination")).toContainText(path);
      await expect(guide.locator("#mcp-verify")).toContainText(check);
      await expect(entry).toBeVisible();
      await expect(copy).toHaveAccessibleName("Скопировать запись");
      await copy.click();
      const text = await page.evaluate(() => window.manualCopy);
      expect(text).toBe(await entry.textContent());
      expect(typeof expected === "string" ? text : JSON.parse(text)).toEqual(expected);
      await expectCopyNotice(page, status, "Запись скопирована.");
    }
    await select.selectOption("address");
    await expect(entry).toBeEmpty();
    await expect(copy).toHaveAccessibleName("Скопировать адрес");
    await copy.click();
    expect(await page.evaluate(() => window.manualCopy)).toBe(url);
    await expectCopyNotice(page, status, "Адрес скопирован.");
    expect(writes.filter(action => action !== "status")).toEqual([]);
    const session = await localMCP(url, "manual-fixture", page.request);
    try {
      expect((await session.tools()).tools.map(tool => tool.name)).toContain("bsl_syntax_help");
      const reply = await session.call("bsl_syntax_help", {query:"СтрНайти"});
      expect(reply.error).toBe(false);
      expect(reply.text).toContain("СтрНайти");
    } finally { await session.close(); }
    expect((await page.request.post(url + "/", {maxRedirects:0})).status()).toBe(404);

    await select.selectOption("gemini");
    await page.evaluate(() => {
      navigator.clipboard.writeText = async () => { throw new Error("denied"); };
    });
    await copy.click();
    await expect(status).toContainText("вручную");
    expect(await page.evaluate(() => getSelection().toString())).toBe(await entry.textContent());
    await page.waitForResponse("**/overview");
    expect(await page.evaluate(() => getSelection().toString())).toBe(await entry.textContent());
    await page.evaluate(() => {
      navigator.clipboard.writeText = () => new Promise(resolve => { window.completeManualCopy = resolve; });
    });
    const copied = page.locator(".action-toast").filter({hasText:"Запись скопирована."});
    await copy.click();
    await select.selectOption("hermes");
    await select.selectOption("gemini");
    await page.evaluate(() => window.completeManualCopy());
    await expect(copied).toHaveCount(0);
    await copy.click();
    await openSection(page, "service");
    await page.goBack();
    await expect(copy).toBeVisible();
    await page.evaluate(() => window.completeManualCopy());
    await expect(copied).toHaveCount(0);
    await copy.click();
    await context.setOffline(true);
    await expect(guide.locator("#mcp-support-unavailable")).toContainText("потеряло связь", {timeout:12000});
    await expect(entry).toBeEmpty();
    await expect(copy).toBeHidden();
    await expect(guide.locator("summary")).toBeFocused();
    await context.setOffline(false);
    await expect(select).toHaveValue("gemini");
    await expect(entry).toContainText(url);
    await page.evaluate(() => window.completeManualCopy());
    await expect(copied).toHaveCount(0);
    await copy.click();
    await page.evaluate(() => window.completeManualCopy());
    await expectCopyNotice(page, status, "Запись скопирована.");
    await page.reload();
    await expect(guide).toHaveJSProperty("open", false);
    await expect(select).toHaveValue("address");
  } finally {
    await context.setOffline(false);
    await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("manual client instructions distinguish a lost overview from a confirmed Stop", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-manual-stop-"));
  const editor = await startEditor(home);
  try {
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "clients");
    const guide = page.locator("#clients .service-instructions");
    await guide.locator("summary").click();
    await page.locator("#mcp-format").selectOption("hermes");
    await expect(page.locator("#mcp-entry")).toContainText("mcp_servers:");
    await page.route("**/overview", route => route.abort());
    const reason = page.locator("#mcp-support-issue");
    await expect(reason).toContainText("потеряло связь", {timeout:12000});
    await openSection(page, "service");
    await confirmServiceStop(page);
    await expect(page.locator("#mcp-ready")).toHaveText("Служба завершена");
    await openSection(page, "clients");
    await expect(reason).toHaveText("Служба остановлена. Запустите mcp-1c заново.");
    await expect(guide.locator("a")).toBeHidden();
    await expect(page.locator("#mcp-endpoint")).toBeEmpty();
    await expect(page.locator("#mcp-entry")).toBeEmpty();
    await expect(page.locator("#mcp-copy")).toBeDisabled();
    await expect(page.locator("#mcp-copy")).toBeHidden();
  } finally {
    await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("return to the running service, retry the same port and keep editor actions private", async ({page, context}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-service-test-"));
  const clientEnv = {CODEX_HOME: join(home, ".codex"), CLAUDE_CONFIG_DIR: ""};
  const editors = [];
  let holder;
  const foreign = createServer((request, response) => response.end("<!doctype html><title>Other page</title>"));
  try {
    const launches = await Promise.allSettled([startEditor(home, clientEnv), startEditor(home, clientEnv)]);
    const pair = launches.filter(launch => launch.status === "fulfilled").map(launch => launch.value);
    editors.push(...pair);
    const failedLaunch = launches.find(launch => launch.status === "rejected");
    if (failedLaunch) throw failedLaunch.reason;
    await expect.poll(() => pair.filter(({app}) => app.exitCode === 0).length).toBe(1);
    let primary = pair.find(({app}) => app.exitCode === null);
    const secondary = pair.find(({app}) => app.exitCode === 0);
    await openEditor(page, primary.launcher, primary.app);
    const editorURL = page.url();
    const another = await context.newPage();
    await openEditor(another, secondary.launcher);
    expect(another.url()).toBe(editorURL);
    await another.goto("about:blank");
    await openEditor(another, secondary.launcher);
    expect(await context.cookies()).toHaveLength(0);
    await another.close();
    const resume = await startEditor(home, clientEnv);
    editors.push(resume);
    await page.goto("about:blank");
    await openEditor(page, resume.launcher);
    expect(page.url()).toBe(editorURL);
    const mcpURL = await page.locator("#mcp-endpoint").textContent();

    foreign.listen(0, "127.0.0.1");
    await once(foreign, "listening");
    const foreignURL = `http://127.0.0.1:${foreign.address().port}`;
    const hostile = await context.newPage();
    await hostile.goto(foreignURL);
    const forgedURL = new URL("save", editorURL).href;
    const rejectedSave = hostile.waitForResponse(response => response.url() === forgedURL && response.request().method() === "POST");
    await hostile.evaluate(target => fetch(target, {
      method: "POST", mode: "no-cors", credentials: "include",
      body: new URLSearchParams({
        name: "Synthetic attempted update", base: "http://127.0.0.1:1",
        revision: "0", timeout: "17", "max-response": "8", "no-password": "on",
      }),
    }), forgedURL);
    expect((await rejectedSave).status()).toBe(403);
    await page.reload();
    await expect(page.locator("#saved-settings [data-profile-note]")).toHaveText("Подключение не настроено");
    await expect(page.locator('#settings input[name="revision"]')).toHaveValue("0");
    const refusal = await page.request.post(mcpURL, {headers: {Origin: foreignURL}});
    expect(refusal.status()).toBe(403);
    expect((await page.request.post(new URL("save", mcpURL).href)).status()).toBe(404);

    const name = page.getByLabel("Название подключения");
    await name.fill("Несохранённое название");
    await openSection(page, "clients");
    await expandClient(page.locator('[data-client="codex"]'));
    const manual = page.locator('[data-client="codex"] [data-manual]');
    await expect(manual).toBeVisible();
    await manual.locator("summary").click();
    await expect(manual.locator("pre")).toContainText(mcpURL);
    const closed = once(primary.app, "exit");
    primary.app.kill("SIGKILL");
    await closed;
    await expect(page.locator("#mcp-ready")).toHaveText("Состояние недоступно", {timeout: 12_000});
    await expect(manual).toBeHidden();
    await expect(manual.locator("pre")).toBeEmpty();
    await expect(manual.locator("[data-manual-details]")).toBeEmpty();
    await expect(page.locator("#mcp-issue")).toBeHidden();
    await expect(page.locator("#connection-error")).toHaveText(/Окно потеряло связь со службой/);
    await page.locator(".service-instructions summary").click();
    await expect(page.locator("#mcp-endpoint")).toBeHidden();
    await expect(page.locator("#mcp-endpoint")).toBeEmpty();
    await expect(page.locator("#mcp-copy")).toBeDisabled();
    await expect(page.locator("#retry")).toBeHidden();
    await expect(name).toHaveValue("Несохранённое название");
    await expect(page.locator(".client .activity-note").first()).toHaveText("Активность недоступна.");
    await expect(page.locator("#saved-settings [data-profile-note]")).toHaveText("Состояние недоступно");
    await expect(page.locator("#check-group")).toBeHidden();
    await openSection(page, "service");
    await expect(page.locator("#applied-group")).toBeHidden();
    await expect(page.locator(".client-activity").first()).toBeHidden();
    await expect(page.locator("#source-status")).toHaveText("Источник 1С недоступен");
    holder = createServer();
    holder.listen(Number(new URL(mcpURL).port), "127.0.0.1");
    await once(holder, "listening");
    primary = await startEditor(home, clientEnv);
    editors.push(primary);
    await openEditor(page, primary.launcher);
    await openSection(page, "service");
    const retry = page.locator("#retry");
    await expect(retry).toBeVisible();
    await expect(page.locator("#mcp-issue")).toContainText("«Завершить службу» в её настройках. Затем нажмите «Повторить запуск» в разделе «Служба MCP»");
    await expect(page.locator("#mcp-issue")).toContainText("Проверьте, свободен ли порт");
    await page.route("**/retry", route => route.abort(), {times: 1});
    await retry.click();
    await expect(page.locator("#retry-error")).toBeVisible();
    const retryWarning = page.locator('.action-toast[data-kind="warning"]');
    await expect(retryWarning).toHaveCount(1);
    await expect(page.locator("#action-toasts [data-announcement]")).toHaveText(["", ""]);
    await retryWarning.getByRole("button", {name: "Закрыть уведомление"}).click();
    const occupiedPage = await page.request.get(page.url());
    const occupiedHTML = await occupiedPage.text();
    const occupiedEndpoint = await page.evaluate(html =>
      new DOMParser().parseFromString(html, "text/html").querySelector("#mcp-endpoint")?.textContent,
      occupiedHTML);
    expect(occupiedEndpoint).toBe("");
    expect(occupiedHTML.match(/id="mcp-support-issue">([^<]*)/)[1]).toContain("Проверьте, свободен ли порт.");
    await openSection(page, "clients");
    await page.locator(".service-instructions summary").click();
    await expect(page.locator("#mcp-endpoint")).toBeHidden();
    await expect(page.locator("#mcp-manual")).toBeHidden();
    const reason = page.locator("#mcp-support-issue");
    await expect(reason).toBeVisible();
    await expect(reason).toContainText("Проверьте, свободен ли порт.");
    await expect(reason).toContainText("Повторить запуск");
    await expect(reason).toContainText("Служба MCP");
    await page.waitForResponse("**/overview");
    await expect(reason).toHaveText(await page.locator("#mcp-issue").textContent());
    await expect(page.locator("#mcp-entry")).toBeEmpty();
    await expect(page.locator("#mcp-copy")).toBeDisabled();
    await expect(page.locator("#mcp-endpoint")).toBeEmpty();
    for (const kind of ["codex", "claude"]) {
      const row = page.locator(`[data-client="${kind}"]`);
      await expect(row.locator("[data-registration]")).toHaveText("Проверка не удалась");
      await expandClient(row);
      const notice = row.locator("[data-client-notice]");
      await expect(notice).toBeVisible();
      if (kind === "claude") {
        await expect(notice).toHaveText("Прямой записи в личных настройках Claude Code нет. Claude Code не найден");
      } else {
        await expect(notice).toContainText("Не удалось проверить настройки");
      }
      await expect(row.locator("[data-manual] pre")).toBeHidden();
      await expect(row.locator("[data-manual]")).not.toContainText(mcpURL);
    }
    await new Promise(resolve => holder.close(resolve));
    const pid = primary.app.pid;
    const serviceLink = page.locator("#mcp-support-unavailable a");
    await expect(serviceLink).toHaveAttribute("href", "/service");
    await serviceLink.click();
    await expect(page.locator("#service-title")).toBeFocused();
    await expect(retry).toBeVisible();
    let releaseRetry;
    const retryHeld = new Promise(resolve => { releaseRetry = resolve; });
    await page.route("**/retry", async route => {
      const response = await route.fetch();
      await retryHeld;
      await route.fulfill({response});
    }, {times: 1});
    const retryDone = page.waitForResponse(response => response.url().endsWith("/retry"));
    try {
      await retry.click();
      await expect(retry).toHaveText("Запускаем службу…");
      await expect(page.locator("#mcp-ready")).toHaveText("Готова принимать подключения");
    } finally {
      releaseRetry();
    }
    expect((await retryDone).ok()).toBe(true);
    await expect(page.locator('.action-toast[data-kind="success"]').filter({hasText: "Служба MCP запущена."})).toHaveCount(1);
    await openSection(page, "clients");
    await expect(page.locator("#mcp-endpoint")).toBeVisible();
    await expect(page.locator("#mcp-endpoint")).toHaveText(mcpURL);
    await expect(page.locator("#mcp-copy")).toBeEnabled();
    await expect(reason).toBeHidden();
    await expect(reason).toBeEmpty();
    await expect(serviceLink).toBeHidden();
    const claude = page.locator('[data-client="claude"]');
    await expandClient(claude);
    await checkPending(page, "client", claude.getByRole("button", {name: "Проверить запись"}),
      claude.locator("[data-registration]"), "Проверяем запись клиента…");
    await expect(claude.locator("[data-manual] pre")).toBeHidden();
    await claude.getByText("Ручная настройка Claude Code").click();
    await expect(claude.locator("[data-manual] pre")).toBeVisible();
    const claudeHelp = await claude.locator("[data-manual-instructions]").textContent();
    const claudeJSON = await claude.locator("[data-manual] pre").textContent();
    await expect(claude.locator("[data-manual-config-path]")).toHaveText(join(await realpath(home), ".claude.json"));
    expect(claudeHelp).toMatch(/^Добавьте в этот файл /);
    expect(claudeHelp).not.toContain(".claude.json");
    expect(claudeHelp).toContain("добавьте только запись «feenlace-1c»");
    expect(JSON.parse(claudeJSON)).toEqual({mcpServers: {"feenlace-1c": {type: "http", url: mcpURL}}});
    const reserved = join(home, ".claude", "skills", "feenlace-1c");
    await mkdir(reserved, {recursive: true});
    await writeFile(join(reserved, "SKILL.md"), "existing plain skill");
    await claude.getByRole("button", {name: "Проверить запись"}).click();
    await expect(claude.locator("#client-claude-error")).toBeHidden();
    await expect(claude.locator("[data-manual]")).toBeVisible();
    expect(await readdir(reserved)).toEqual(["SKILL.md"]);
    expect(primary.app.pid).toBe(pid);
    const secondRetry = await page.evaluate(async () => (await fetch("retry", {
      method: "POST", headers: {"X-CSRF-Token": document.querySelector('meta[name="csrf-token"]').content},
    })).status);
    expect(secondRetry).toBe(200);
    const initialized = await page.request.post(mcpURL, {headers: {Accept: "application/json, text/event-stream"}, data: {
      jsonrpc: "2.0", id: 1, method: "initialize", params: {
        protocolVersion: "2025-11-25", capabilities: {}, clientInfo: {name: "playwright", version: "1"},
      },
    }});
    expect(initialized.status()).toBe(200);
    await initialized.dispose();
    const deniedStop = await page.evaluate(async () => (await fetch("stop", {method: "POST"})).status);
    expect(deniedStop).toBe(403);
    const stopped = once(primary.app, "exit");
    await openSection(page, "service");
    await confirmServiceStop(page);
    await expect(page.locator("#mcp-ready")).toHaveText("Служба завершена");
    expect(await stopped).toEqual([0, null]);
    await expect(fetch(mcpURL)).rejects.toThrow();
    primary = await startEditor(home, clientEnv);
    editors.push(primary);
    await openEditor(page, primary.launcher);
    await expect(page.locator("#mcp-endpoint")).toHaveText(mcpURL);
    await expect(page.locator("#mcp-ready")).toHaveText("Готова принимать подключения");
  } finally {
    if (holder?.listening) await new Promise(resolve => holder.close(resolve));
    if (foreign.listening) await new Promise(resolve => foreign.close(resolve));
    for (const editor of editors) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

for (const stopReply of ["lost", "unparseable", "unconfirmed", "confirmed"]) {
  test(`clear stale service availability after Stop with a ${stopReply} reply`, async ({page}) => {
    test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
    const home = await mkdtemp(join(tmpdir(), "mcp-1c-stop-reply-test-"));
    let editor;
    try {
      await page.addInitScript(mode => {
        const fixture = window.stopReplyFixture = {};
        const overviewHeld = new Promise(resolve => { fixture.releaseOverview = resolve; });
        const saveHeld = new Promise(resolve => { fixture.releaseSave = resolve; });
        const freshHeld = new Promise(resolve => { fixture.releaseFresh = resolve; });
        const fetchFromEditor = window.fetch.bind(window);
        let capturedOverview = false;
        window.fetch = async (action, options) => {
          if (action === "overview" && !capturedOverview) {
            capturedOverview = true;
            const response = await fetchFromEditor(action, options);
            fixture.oldReady = (await response.clone().json()).Overview.Ready;
            await overviewHeld;
            return response;
          }
          if (action === "overview" && fixture.stopStatus) {
            fixture.reconciling = true;
            await freshHeld;
          }
          const response = await fetchFromEditor(action, options);
          if (action === "save" && mode !== "unparseable") {
            fixture.saveReady = (await response.clone().json()).Overview.Ready;
            await saveHeld;
          }
          if (action === "stop") {
            fixture.stopStatus = response.status;
            if (mode === "lost") throw new TypeError("Stop reply was lost");
            if (mode === "unparseable") return new Response("{", {status: response.status});
            if (mode === "unconfirmed") return new Response("{}", {status: response.status});
          }
          return response;
        };
      }, stopReply);
      editor = await startEditor(home);
      await openEditor(page, editor.launcher);
      await openSection(page, "clients");
      await page.locator(".service-instructions summary").click();
      const address = page.locator("#mcp-endpoint");
      const ready = page.locator("#mcp-ready");
      await expect(address).toBeVisible();
      await page.locator("#mcp-format").selectOption("deepseek");
      await expect(page.locator("#mcp-entry")).toContainText("streamable-http");
      await page.waitForFunction(() => window.stopReplyFixture.oldReady === true);
      if (stopReply !== "unparseable") {
        await openSection(page, "connection");
        await page.getByLabel("Название подключения").fill("Учебная база");
        await page.getByLabel("Адрес сервиса 1С").fill("http://127.0.0.1:1/synthetic");
        await page.getByLabel("Подключаться без пароля").check();
        await save(page);
        await page.waitForFunction(() => window.stopReplyFixture.saveReady === true);
        await openSection(page, "service");
      }
      await openSection(page, "service");
      const stopped = once(editor.app, "exit");
      const stop = page.getByRole("button", {name: "Завершить службу"});
      if (stopReply === "confirmed") await page.emulateMedia({reducedMotion: "reduce"});
      const stopMotion = stopReply === "confirmed" ? await trackActionOffset(stop, ".stop-action") : null;
      await confirmServiceStop(page);
      const stoppedStatus = stopReply === "confirmed" ? "Служба завершена" : "Состояние недоступно";
      await expect(ready).toHaveText(stoppedStatus);
      if (stopMotion) {
        await stopMotion(true);
        await expect(page.getByRole("group", {name: "Завершить службу", exact: true})).toBeFocused();
        await expect(page.locator("#theme")).toBeDisabled();
      }
      await expect(address).toBeHidden();
      await expect(address).toBeEmpty();
      await expect(page.locator('[data-client="codex"] button[value="add"]')).toBeDisabled();
      expect(await stopped).toEqual([0, null]);
      expect(await page.evaluate(() => window.stopReplyFixture.stopStatus)).toBe(200);
      if (stopReply !== "confirmed") {
        await page.waitForFunction(() => window.stopReplyFixture.reconciling);
      }
      await address.evaluate(node => {
        new MutationObserver(() => {
          if (node.textContent) node.dataset.restored = "true";
        }).observe(node, {childList: true});
        window.stopReplyFixture.releaseOverview();
        window.stopReplyFixture.releaseSave();
      });
      if (stopReply !== "unparseable") {
        await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
      }
      if (stopReply === "confirmed") {
        await expect(stop).toBeDisabled();
        await openSection(page, "connection");
        await expect(page.getByLabel("Название подключения")).toBeDisabled();
        await expect(page.getByRole("button", {name: "Только сохранить"})).toBeDisabled();
        const offOrigin = new URL(page.url()).origin;
        const lateRequests = [];
        page.on("request", item => {
          if (new URL(item.url()).origin === offOrigin && ["xhr", "fetch"].includes(item.resourceType())) lateRequests.push(item.method());
        });
        await expect(page.locator("#extension-check")).toBeDisabled();
        await openSection(page, "epf");
        await expect(page.locator("#epf-toggle")).toBeDisabled();
        await expect(page.locator("#epf-port")).toBeEmpty();
        await expect(page.locator("#epf-code")).toBeEmpty();
        await page.locator("#epf-expert > summary").click();
        await expect(page.locator("#epf-mode")).toBeDisabled();
        await openSection(page, "clients");
        await expect(page.locator('[data-client="codex"] button[value="status"]')).toBeDisabled();
        await expandClient(page.locator('[data-client="claude"]'));
        await expect(page.locator('[data-client="claude"] button[value="status"]')).toBeDisabled();
        await page.locator("#stdio-export > summary").click();
        await expect(page.locator("#stdio-client")).toBeDisabled();
        await expect(page.locator('#stdio-form button[type="submit"]')).toBeDisabled();
        await openSection(page, "dump");
        await expect(page.locator("#dump-path")).toBeDisabled();
        await expect(page.locator('#dump button[value="apply"]')).toBeDisabled();
        await page.locator("#dump-advanced > summary").click();
        await expect(page.locator("#diagnostics-cache-dump input[name=cache]")).toBeDisabled();
        await page.locator("#project-options > summary").click();
        await expect(page.locator("#project-root")).toBeDisabled();
        await expect(page.locator('#project-settings button[type="submit"]')).toBeDisabled();
        const serviceLink = page.locator('#sections a[href="/service"]');
        await serviceLink.focus();
        await page.keyboard.press("Enter");
        await expect(page.locator("#service-title")).toBeFocused();
        await expect(page.locator("#stop-result")).toHaveText("Служба остановлена. Закройте вкладку и снова запустите mcp-1c, чтобы продолжить.");
        await expect(page.locator("#stop-hint")).toBeHidden();
        await expect(page.locator("#diagnostics-refresh")).toBeDisabled();
        await expect(page.locator("#diagnostics-open")).toHaveAttribute("aria-disabled", "true");
        await expect(page.locator("#diagnostics-open")).not.toHaveAttribute("href");
        await expect(page.locator("#diagnostics-verbosity")).toBeDisabled();
        await page.locator("#diagnostics-title").click();
        await page.locator("#diagnostics-technical > summary").click();
        // Cover the next ordinary two-second overview polling deadline.
        await page.waitForTimeout(2100);
        expect(lateRequests).toEqual([]);
      } else {
        await page.evaluate(() => window.stopReplyFixture.releaseFresh());
        await expect(stop).toBeEnabled({timeout: 9_000});
      }
      await expect(ready).toHaveText(stoppedStatus);
      await expect(address).toBeEmpty();
      await expect(address).not.toHaveAttribute("data-restored", "true");
      await expect(page.locator("#mcp-entry")).toBeEmpty();
      await expect(page.locator("#mcp-copy")).toBeDisabled();
    } finally {
      if (editor) await stopEditor(editor.app);
      await rm(home, {recursive: true, force: true});
    }
  });
}

for (const fresh of [true, false]) test(fresh ? "choose every unsaved chat source with the keyboard" :
  "open settings from Marketplace and apply the saved revision in the same chat", async ({page, request}) => {
  test.skip(process.platform !== "darwin", "Intercepts the macOS browser opener for an isolated Chrome profile.");
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-1c-marketplace-gui-")));
  const localCatalog = process.env.MCP_1C_TEST_SHORTCUT_CATALOG;
  const shortcutTag = process.env.MCP_1C_TEST_SHORTCUT_TAG;
  const shortcutFixture = process.arch === "arm64" && localCatalog && shortcutTag;
  const appBundle = join(home, "Applications", "Настройки MCP для 1С.app");
  const asset = "mcp-1c-darwin-arm64";
  const cache = join(home, "Library", "Caches", "Feenlace", "mcp-1c", shortcutTag || "unused", asset);
  const upstream = createServer((request, response) => {
    response.setHeader("Content-Type", "application/json");
    response.end(request.url.endsWith("/version") ? '{"version":"0.4.10"}' : '{"name":"Учебная база"}');
  });
  upstream.listen(0, "127.0.0.1");
  await once(upstream, "listening");
  const target = `http://127.0.0.1:${upstream.address().port}/synthetic`;
  const chats = [];
  const openedPages = [];
  async function startChat(client, launch, cwd) {
    const args = ["--stdio", "--marketplace"];
    if (shortcutFixture) args.unshift(join(cwd ?? join(localCatalog, "plugins", asset), "bin", "launch.sh"));
    const app = spawn(shortcutFixture ? "/bin/sh" : resolve(binary), args, {
      cwd, env: {HOME: home, PATH: home, MCP_GUI_TEST_LAUNCH: launch},
      stdio: ["pipe", "pipe", "ignore", "pipe"],
    });
    app.stdio[3].resume();
    chats.push(app);
    const lines = createInterface({input: app.stdout})[Symbol.asyncIterator]();
    let id = 0;
    async function rpc(method, params) {
      const request = ++id;
      app.stdin.write(JSON.stringify({jsonrpc: "2.0", id: request, method, params}) + "\n");
      for (;;) {
        const {value, done} = await lines.next();
        if (done) throw new Error("Marketplace stdio closed before responding");
        const reply = JSON.parse(value);
        if (reply.id === request) return reply.result;
      }
    }
    await rpc("initialize", {protocolVersion: "2025-11-25", capabilities: {}, clientInfo: {name: client, version: "test"}});
    app.stdin.write('{"jsonrpc":"2.0","method":"notifications/initialized"}\n');
    return {app, rpc, tool: name => rpc("tools/call", {name, arguments: {}})};
  }
  try {
    if (shortcutFixture) {
      await mkdir(dirname(cache), {recursive: true, mode: 0o700});
      await copyFile(resolve(binary), cache);
      await chmod(cache, 0o700);
    }
    if (!fresh) {
      const seed = await startEditor(home);
      try {
        await openEditor(page, seed.launcher);
        await expect(page.locator("#use-in-marketplace")).not.toBeChecked();
        await page.getByLabel("Название подключения").fill("Прежнее учебное подключение");
        await page.getByLabel("Адрес сервиса 1С").fill(target);
        await page.getByLabel("Подключаться без пароля").check();
        await page.locator("#use-in-marketplace").check();
        await save(page);
        await expect(page.locator("#saved-settings [data-profile-revision]")).toHaveText("1");
      } finally {
        await stopEditor(seed.app);
      }
    }
    const launch = join(home, "launch-path");
    const peerLaunch = join(home, "peer-launch-path");
    await writeFile(join(home, "open"), '#!/bin/sh\nprintf "%s\\n" "$1" > "$MCP_GUI_TEST_LAUNCH"\n', {mode: 0o700});
    const chat = await startChat("claude-code", launch);
    const peer = await startChat("codex", peerLaunch);
    const dir = join(home, "Library", "Application Support", "mcp-1c");
    let startupGeneration;
    if (!fresh) {
      startupGeneration = (await readFile(join(dir, "configure.lock"))).subarray(1).toString("hex");
      expect(await readdir(dir)).not.toContain("configure-instance.json");
      expect((await peer.rpc("tools/list", {})).tools.some(entry => entry.name === "environment_passport")).toBe(true);
      expect(await readdir(dir)).not.toContain("configure-instance.json");
    }
    const [response, peerResponse] = await Promise.all([chat.tool("open_1c_settings"), peer.tool("open_1c_settings")]);
    expect(response.isError).toBeFalsy();
    expect(peerResponse.isError).toBeFalsy();
    expect(response.content[0].text).toContain("передан системному браузеру");
    expect(response.content[0].text).not.toContain(home);
    const launcher = (await readFile(launch, "utf8")).trim();
    openedPages.push(page);
    await openEditor(page, launcher, chat.app);
    await expect(page).toHaveTitle("Настройки MCP-1C");
    if (fresh) await checkMenuBoundary(page, 800);
    await expect(page.getByText("Открыто из чата Claude Code.")).toBeVisible();
    const peerPage = await page.context().newPage();
    openedPages.push(peerPage);
    await openEditor(peerPage, (await readFile(peerLaunch, "utf8")).trim(), peer.app);
    await expect(peerPage.getByText("Открыто из чата Codex.")).toBeVisible();
    expect(new URL(peerPage.url()).origin).toBe(new URL(page.url()).origin);
    for (const opened of [page, peerPage]) {
      const address = new URL(opened.url());
      await expect(opened.locator("#sections a")).toHaveText([
        "Подключение к 1С", "Выгрузка", "Обработка 1С (EPF)", "Клиенты", "Служба MCP",
      ]);
      await expect(opened.locator("#sections a[aria-current]")).toHaveAttribute("href", "/chat/connection");
      expect.soft(address.pathname === "/chat/connection" && address.hash === "", "chat view uses a clean path").toBe(true);
    }
    expect(peerPage.url() === page.url()).toBe(true);
    const chatHeaders = await settingsContextHeaders(page);
    const peerHeaders = await settingsContextHeaders(peerPage);
    expect(Boolean(chatHeaders["X-MCP-Settings-Tab"]) && Boolean(peerHeaders["X-MCP-Settings-Tab"])).toBe(true);
    expect(chatHeaders["X-MCP-Settings-Tab"] === peerHeaders["X-MCP-Settings-Tab"]).toBe(false);
    const method = page.locator("#connection-method");
    const toggle = page.locator("#connection-method-toggle");
    await expect(method).toHaveJSProperty("open", false);
    await expect(toggle).toBeVisible();
    await expect(page.locator('#settings input[name="revision"]')).toHaveValue(fresh ? "0" : "1");
    await toggle.press("Enter");
    await expect(method).toHaveJSProperty("open", true);
    await expect(method.getByRole("link")).toHaveText(["Есть адрес сервиса", "Открыта настольная 1С", "Есть папка выгрузки"]);
    if (fresh) {
      for (const [index, target] of [[0,"#name"], [0,"#base"], [1,"#epf h1"], [2,"#dump h1"]]) {
        await toggle.focus();
        for (let i=0; i<=index; i++) await page.keyboard.press("Tab");
        await expect(method.getByRole("link").nth(index)).toBeFocused();
        await page.keyboard.press("Enter");
        await expect(page.locator(target)).toBeFocused();
        if (target === "#dump h1") {
          expect(new URL(page.url()).pathname).toBe("/chat/dump");
          await expect(page.locator("#start, [data-choose-folder='dump-path']")).toHaveCount(0);
          await expect(page.locator("#dump-path")).toHaveAccessibleDescription(/^Вставьте полный путь к папке с выгрузкой\. В Конфигураторе/);
        }
        if (target === "#name") await page.locator(target).fill("Черновик");
        await page.goBack();
        await expect(method).toHaveJSProperty("open", true);
      }
      await expect(page.locator("#name")).toHaveValue("Черновик");
      await toggle.press("Space");
      await expect(method).toHaveJSProperty("open", false);
      const viewport = page.viewportSize();
      await page.setViewportSize({width:320, height:780});
      await page.emulateMedia({colorScheme:"dark", reducedMotion:"no-preference"});
      const settled = () => method.evaluate(node => Promise.allSettled(node.getAnimations({subtree:true}).map(a => a.finished)));
      const checkSourceTarget = async () => {
        const title = page.locator("#source-choices-title");
        await expect(title).toBeFocused();
        await settled();
        await expect(method).toHaveJSProperty("open", true);
        await expect(title).toBeInViewport({ratio:1});
        expect(await title.evaluate(node => {
          const rect = node.getBoundingClientRect();
          return node.contains(document.elementFromPoint(rect.x + rect.width/2, rect.y + rect.height/2));
        })).toBe(true);
      };
      await settled();
      await page.locator("#name").focus();
      await page.goto(new URL("/chat/connection#source-choices-title", page.url()).href);
      try {
        await checkSourceTarget();
        await method.getByRole("link").first().press("Enter");
        await expect(page.locator("#base")).toBeFocused();
        await toggle.press("Space");
        await settled();
        await page.goBack();
        await checkSourceTarget();
        await expect(page.locator('#settings input[name="revision"]')).toHaveValue("0");
      } finally {
        await page.goBack();
        await page.setViewportSize(viewport);
      }
      expect((await settingsContextHeaders(page))["X-MCP-Settings-Tab"] === chatHeaders["X-MCP-Settings-Tab"]).toBe(true);
      await openSection(page, "service");
      await confirmServiceStop(page);
      await expect(page.locator("#mcp-ready")).toHaveText("Служба завершена");
      return;
    }
    await toggle.press("Space");
    await expect(page.getByLabel("Название подключения")).toHaveValue("Прежнее учебное подключение");
    const detachedPage = await page.context().newPage();
    openedPages.push(detachedPage);
    await detachedPage.goto(page.url());
    await expect(detachedPage.locator("#chat-entry-error")).toBeVisible();
    await expect(detachedPage.locator("#settings")).toHaveCount(0);
    const absent = new URL("overview", page.url());
    expect((await page.request.get(absent.href)).status()).toBe(404);
    expect((await page.request.get(absent.href, {headers: {"X-MCP-Settings-Tab": "AAAAAAAAAAAAAAAAAAAAAAAAAA"}})).status()).toBe(404);
    const cross = {...chatHeaders, "X-MCP-Settings-Tab": peerHeaders["X-MCP-Settings-Tab"]};
    expect((await page.request.post(new URL("save", page.url()).href, {headers: cross, form: {}})).status()).toBe(403);
    await detachedPage.evaluate(() => history.replaceState({settingsTab: "AAAAAAAAAAAAAAAAAAAAAAAAAA"}, ""));
    await detachedPage.reload();
    await expect(detachedPage.locator("#chat-entry-error")).toBeVisible();
    await expect(detachedPage.locator("#settings")).toHaveCount(0);
    expect(await detachedPage.evaluate(() => history.state === null)).toBe(true);
    for (const direct of ["/", "/connection", "/epf", "/overview"]) {
      const address = new URL(direct, page.url()).href;
      expect((await page.request.get(address, {headers: chatHeaders})).status()).toBe(404);
      expect((await page.request.get(address)).status()).toBe(200);
    }
    await peerPage.reload();
    await expect(peerPage.getByText("Открыто из чата Codex.")).toBeVisible();
    await checkSettingsAssets(page, request);
    await checkProductVersion(page, request);
    if (shortcutFixture) {
      const notice = "Добавление и удаление записей отключено";
      const clientForm = {client: "codex", name: "feenlace-1c"};
      const packageURL = new URL(page.url());
      const headers = await settingsContextHeaders(page);
      const peerToken = await peerPage.locator('meta[name="csrf-token"]').getAttribute("content");
      expect(peerToken === headers["X-CSRF-Token"]).toBe(false);
      const endpoint = await page.locator("#mcp-endpoint").textContent();
      for (const opened of [page, peerPage]) {
        await openSection(opened, "clients");
        await expandClient(opened.locator('[data-client="codex"]'));
        await expect(opened.getByText(notice, {exact: false})).toBeVisible();
        await expect(opened.getByRole("button", {name: /Настроить/})).toHaveCount(0);
      }
      const status = page.locator('[data-client="codex"]').getByRole("button", {name: "Проверить запись"});
      await status.focus();
      const checked = page.waitForResponse(item => item.url().endsWith("/client") && item.request().method() === "POST");
      await status.press("Enter");
      const result = await checked;
      expect(result.status()).toBe(200);
      expect((await result.json()).Registration).toMatchObject({Removable: false, Command: ""});
      for (const client of ["codex", "claude"]) {
        for (const action of ["add", "remove"]) {
          const form = {...clientForm, client, action, endpoint};
          const denied = await page.request.post(new URL("client", packageURL).href, {headers, form});
          expect(denied.status()).toBe(403);
          expect((await denied.json()).Error).toContain(notice);
          const standaloneURL = new URL("/client", packageURL);
          expect((await page.request.post(standaloneURL.href, {headers, form})).status()).toBe(404);
        }
      }
      for (const clientDir of [".codex", ".claude"]) {
        await expect(stat(join(home, clientDir))).rejects.toMatchObject({code: "ENOENT"});
      }
      const standalone = await startEditor(home);
      try {
        const standalonePage = await page.context().newPage();
        openedPages.push(standalonePage);
        await openEditor(standalonePage, standalone.launcher);
        await openSection(standalonePage, "clients");
        await expandClient(standalonePage.locator('[data-client="codex"]'));
        await expect(standalonePage.getByRole("button", {name: "Настроить Codex"})).toBeEnabled();
        await expandClient(standalonePage.locator('[data-client="claude"]'));
      await expect(standalonePage.getByRole("button", {name: "Настроить Claude Code"})).toBeEnabled();
        const standaloneURL = new URL("client", standalonePage.url());
        const standaloneToken = await standalonePage.locator('meta[name="csrf-token"]').getAttribute("content");
        expect(standaloneToken === headers["X-CSRF-Token"]).toBe(false);
        const form = {...clientForm, action: "status", endpoint};
        expect((await page.request.post(standaloneURL.href, {headers: {
          Origin: headers.Origin, "X-CSRF-Token": headers["X-CSRF-Token"],
        }, form})).status()).toBe(403);
        expect((await standalonePage.request.post(standaloneURL.href, {
          headers: {Origin: standaloneURL.origin, "X-CSRF-Token": standaloneToken}, form,
        })).status()).toBe(200);
        await page.reload();
        await expect(page.getByText(notice, {exact: false})).toBeVisible();
        const denied = await page.request.post(new URL("client", packageURL).href, {headers, form: {...clientForm, action: "add", endpoint}});
        expect(denied.status()).toBe(403);
      } finally {
        await stopEditor(standalone.app);
      }
      await openSection(page, "connection");
      await probe(page);
      await expect(page.locator("#summary")).toContainText("Связь с 1С подтверждена", {timeout: 15_000});
    }
    await expect(page.locator("#chat-source")).toContainText("использовалось подключение «Прежнее учебное подключение», версия настроек 1");
    await expect(page.locator("#use-in-marketplace")).toBeChecked();
    await page.getByLabel("Название подключения").fill("Учебная база Marketplace");
    await page.getByLabel("Подключаться без пароля").check();
    await page.locator("#use-in-marketplace").check();
    await save(page);
    await expect(page.getByText("Сохранено подключение «Учебная база Marketplace».")).toBeVisible();
    await expect(page.getByText(/Примени последние сохранённые настройки 1С и назови конфигурацию базы/)).toBeVisible();
    const peerApply = await peer.tool("apply_1c_settings");
    expect(peerApply.isError).toBeTruthy();
    expect(peerApply.content[0].text).toContain("вкладке из этого чата");
    const applied = await chat.tool("apply_1c_settings");
    expect(applied.isError).toBeFalsy();
    expect(applied.content[0].text).toContain("Применено подключение «Учебная база Marketplace», ревизия 2");
    await expect(page.locator("#chat-source")).toContainText("использовалось подключение «Прежнее учебное подключение», версия настроек 1");
    await openSection(page, "epf");
    await page.reload();
    await expect(page.locator("#epf-title")).toBeVisible();
    await openSection(page, "service");
    const address = page.locator("#mcp-endpoint");
    await expect(address).toHaveText(/^http:\/\/127\.0\.0\.1:\d+\/mcp$/);
    const endpoint = await address.textContent();
    await openSection(page, "clients");
    expect(new URL(page.url()).pathname).toBe("/chat/clients");
    await expect(page.locator("#mcp-support-unavailable a")).toHaveAttribute("href", "/chat/service");
    await page.locator(".service-instructions summary").click();
    await page.locator("#mcp-format").selectOption("zcode");
    await expect(page.locator("#mcp-entry")).toContainText(endpoint);
    await openSection(page, "service");
    if (shortcutFixture) {
      // A local Marketplace package can offer the switch, but it requires a confirmed shortcut first.
      const packageHome = join(home, ".codex", "plugins", "cache", "feenlace", asset, shortcutTag.slice(1));
      await cp(join(localCatalog, "plugins", asset), packageHome, {recursive: true});
      const packageLaunch = join(home, "package-launch-path");
      const packaged = await startChat("codex", packageLaunch, packageHome);
      expect((await packaged.tool("open_1c_settings")).isError).toBeFalsy();
      const packagePage = await page.context().newPage();
      openedPages.push(packagePage);
      await openEditor(packagePage, (await readFile(packageLaunch, "utf8")).trim(), packaged.app);
      await openSection(packagePage, "clients");
      const switchResult = packagePage.locator("#codex-switch-result");
      const switchReveal = await observePanelHeight(switchResult);
      await packagePage.locator("#codex-switch").click();
      await expect(switchResult).toContainText("Откройте созданный ярлык настроек");
      expect(await switchReveal()).toContain(true);
      await expect(stat(join(home, ".codex", "config.toml"))).rejects.toMatchObject({code: "ENOENT"});

      await mkdir(dirname(appBundle), {mode: 0o700});
      await writeFile(appBundle, "занято пользователем");
      const create = page.getByRole("button", {name: "Создать ярлык настроек"});
      const shortcutMotion = await trackActionOffset(create, ".service-summary");
      await create.click();
      await expect(page.locator("#shortcut-result")).toContainText("уже содержит ярлык");
      const createError = page.locator(".action-toast").filter({hasText: "Не удалось создать ярлык настроек."});
      await expect(createError).toBeVisible();
      await shortcutMotion();
      expect(await readFile(appBundle, "utf8")).toBe("занято пользователем");
      await rm(appBundle);
      await openSection(peerPage, "service");
      await Promise.all([create.click(), peerPage.getByRole("button", {name: "Создать ярлык настроек"}).click()]);
      for (const opened of [page, peerPage]) {
        await expect(opened.locator("#shortcut-result")).toContainText("Applications/Настройки MCP для 1С.app");
      }
      const hash = data => createHash("sha256").update(data).digest("hex");
      const installed = join(appBundle, "Contents", "MacOS", asset);
      expect(hash(await readFile(installed))).toBe(hash(await readFile(resolve(binary))));
      await expect(page.locator(".action-toast").filter({hasText: "Ярлык настроек создан."})).toBeVisible();
      await expect.soft(createError).toHaveCount(0, {timeout: 1000});
      // The product normally writes this after confirming a stock Codex transition.
      // Here only the editor opening is under test. Package lookup and the browser confirmation are real.
      await writeFile(join(dir, "shortcut-codex-source.json"), "{}", {mode: 0o600});
      const shortcutLaunch = join(home, "shortcut-address");
      const opener = spawn(installed, [], {
        env: {HOME: home, PATH: home, FEENLACE_MCP_SHORTCUT: "1", MCP_GUI_TEST_LAUNCH: shortcutLaunch}, stdio: "ignore",
      });
      expect(await once(opener, "exit")).toEqual([0, null]);
      const shortcutURL = (await readFile(shortcutLaunch, "utf8")).trim();
      const shortcutEntry = new URL(shortcutURL);
      const shortcutTab = new URLSearchParams(shortcutEntry.hash.slice(1)).get("tab");
      expect(shortcutEntry.pathname === "/chat/start" && Boolean(shortcutTab)).toBe(true);
      shortcutEntry.hash = "";
      const technicalRead = await request.get(shortcutEntry.href, {headers: {"X-MCP-Settings-Tab": shortcutTab}});
      expect(technicalRead.status()).toBe(200);
      expect((await technicalRead.text()).includes('data-confirm-opening hidden disabled')).toBe(true);
      const confirmPath = "**/shortcut-opened";
      const rejectOpening = await page.context().newPage();
      openedPages.push(rejectOpening);
      await rejectOpening.route(confirmPath, route => route.abort(), {times: 1});
      const rejected = rejectOpening.waitForEvent("requestfailed", request => request.url().endsWith("/shortcut-opened"));
      await openEditor(rejectOpening, shortcutURL);
      await rejected;
      await openSection(rejectOpening, "service");
      await expect(rejectOpening.locator("#shortcut-update")).toBeDisabled();
      await expect(rejectOpening.locator("#shortcut-update")).toBeHidden();

      const shortcutPage = await page.context().newPage();
      openedPages.push(shortcutPage);
      let releaseOpening;
      const holdOpening = new Promise(resolve => { releaseOpening = resolve; });
      await shortcutPage.route(confirmPath, async route => {
        await holdOpening;
        await route.continue();
      }, {times: 1});
      const opened = shortcutPage.waitForResponse(item => item.url().endsWith("/shortcut-opened"));
      const update = shortcutPage.locator("#shortcut-update");
      try {
        await openEditor(shortcutPage, shortcutURL);
        await openSection(shortcutPage, "service");
        await expect(update).toBeDisabled();
        await expect(update).toBeHidden();
      } finally {
        releaseOpening();
      }
      const confirmation = await opened;
      expect(confirmation.status()).toBe(200);
      expect((await confirmation.json()).ShortcutUpdateAllowed).toBe(true);
      await expect(update).toBeVisible();
      await expect(update).toBeEnabled();
      const peerURL = new URL(peerPage.url());
      const denied = await peerPage.request.post(new URL("shortcut-opened", peerURL).href, {
        headers: await settingsContextHeaders(peerPage), form: {},
      });
      expect(denied.status()).toBe(404);
      let updates = 0;
      await shortcutPage.route("**/shortcut-update", route => {
        updates++;
        return route.fulfill({status: 409, json: {Error: "Учебная проверка обработчика"}});
      });
      const updateMotion = await trackActionOffset(update, ".service-summary");
      await update.click();
      await expect(shortcutPage.locator("#shortcut-update-result")).toHaveText("Учебная проверка обработчика");
      await updateMotion();
      expect(updates).toBe(1);
      await update.evaluate(node => Promise.allSettled(node.closest(".action-panel")?.getAnimations().map(a => a.finished) ?? []));
      await expectGap(shortcutPage.locator("#service .overview"), "#shortcut-result-path", "#shortcut-update-result", 8);
      await expectGap(shortcutPage.locator("#service .overview"), "#shortcut-update-result", "#shortcut-update", 8);
    }
    // Close also waits for the inherited test pipe on fd 3.
    const exited = once(chat.app, "close");
    chat.app.stdin.end();
    await exited;
    await page.reload();
    await expect(page.locator("#service-title")).toBeVisible();
    const reloaded = new URL(page.url());
    expect(reloaded.pathname === "/chat/service" && reloaded.search === "" && reloaded.hash === "").toBe(true);
    await openSection(page, "service");
    await expect(address).toHaveText(endpoint);
    await confirmServiceStop(page);
    await expect(page.locator("#mcp-ready")).toHaveText("Служба завершена");
    await expect.poll(async () => (await readdir(dir)).includes("configure-instance.json")).toBe(false);
    const delayedContender = spawn(resolve(binary), ["configure", "--service", startupGeneration], {
      env: {HOME: home, PATH: home}, stdio: "ignore",
    });
    expect(await once(delayedContender, "exit")).toEqual([0, null]);
    expect((await peer.rpc("tools/list", {})).tools.some(entry => entry.name === "environment_passport")).toBe(true);
    expect(await readdir(dir)).not.toContain("configure-instance.json");
    expect((await peer.tool("open_1c_settings")).isError).toBeFalsy();
    await openEditor(peerPage, (await readFile(peerLaunch, "utf8")).trim());
    await openSection(peerPage, "service");
    await expect(peerPage.locator("#mcp-endpoint")).toHaveText(endpoint);
    await confirmServiceStop(peerPage);
    await expect(peerPage.locator("#mcp-ready")).toHaveText("Служба завершена");
    await expect.poll(async () => (await readdir(dir)).includes("configure-instance.json")).toBe(false);
  } finally {
    for (const opened of openedPages) {
      const url = new URL(opened.url());
      if (url.hostname !== "127.0.0.1") continue;
      const token = await opened.locator('meta[name="csrf-token"]').getAttribute("content", {timeout: 500}).catch(() => null);
      if (token) await opened.request.post(new URL("stop", url).href, {headers: {Origin: url.origin, "X-CSRF-Token": token}, form: {}, timeout: 500}).catch(() => {});
    }
    for (const app of chats) await stopEditor(app);
    await new Promise(resolve => upstream.close(resolve));
    await rm(home, {recursive: true, force: true});
  }
});

// A Codex action can use three native calls, each with a six-second deadline.
const clientActionTimeout = {timeout: 20_000};

async function prepareClientProfiles(home, cliPath) {
  const bins = join(home, "bin");
  const codex = join(home, "codex");
  const claude = join(home, "claude");
  for (const dir of [bins, codex, claude]) await mkdir(dir, {mode: 0o700});
  await writeFile(join(bins, "open"), "#!/bin/sh\nexit 1\n", {mode: 0o700});
  const env = {
    PATH: bins + ":" + cliPath, CODEX_HOME: codex, CLAUDE_CONFIG_DIR: claude,
    CODEX_DISABLE_TELEMETRY: "1", CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: "1",
    CLAUDE_CODE_SKIP_KEYCHAIN: "1", DISABLE_AUTOUPDATER: "1",
    HTTP_PROXY: "http://127.0.0.1:1", HTTPS_PROXY: "http://127.0.0.1:1", NO_PROXY: "127.0.0.1,localhost",
  };
  return {codex, claude, env};
}

test("configure Codex and Claude Code without replacing other client entries", async ({page, context, browser}, testInfo) => {
  test.setTimeout(85_000);
  const catalog = process.env.MCP_1C_TEST_CLIENT_CATALOG;
  const cliPath = process.env.MCP_1C_TEST_CLIENT_PATH;
  test.skip(process.platform !== "darwin" || !catalog || !cliPath, "Set the installed Mac CLI paths and trusted local Marketplace test catalog.");
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-client-test-"));
  let editor;
  try {
    const {codex, claude, env: vars} = await prepareClientProfiles(home, cliPath);
    const codexFile = join(codex, "config.toml");
    const claudeFile = join(claude, ".claude.json");
    await writeFile(codexFile, `[unrelated]
large = 9007199254740993
when = 2026-12-08
[mcp_servers.unrelated]
command = "/usr/bin/true"
enabled = false
`, {mode: 0o600});
    const installed = "mcp-1c-darwin-arm64@feenlace";
    for (const [client, install] of [["codex", "add"], ["claude", "install"]]) {
      for (const args of [["plugin", "marketplace", "add", catalog], ["plugin", install, installed]]) {
        execFileSync(client, args, {cwd: home, env: {...vars, HOME: home}, stdio: "ignore", timeout: 15_000});
      }
    }
    const original = await readFile(codexFile, "utf8");
    const claudeData = '{"unknown":9007199254740993,"mcpServers":{"neighbor":{"type":"stdio","command":"/usr/bin/true"}}}\n';
    await writeFile(claudeFile, claudeData, {mode: 0o600});
    // A cold Codex profile would create helpers if passive status launched its CLI.
    await rm(join(codex, "tmp"), {recursive: true, force: true});
    const layout = async () => Promise.all([codex, claude].map(async path => (await readdir(path, {recursive: true})).sort()));
    const beforeStatus = await layout();
    editor = await startEditor(home, vars);
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "clients");
    await expandClient(page.locator('[data-client="codex"]'));
    const codexForm = page.locator('[data-client="codex"]');
    const claudeForm = page.locator('[data-client="claude"]');
    await expandClient(claudeForm);
    const codexMessage = codexForm.locator("[data-registration]");
    const claudeMessage = claudeForm.locator("[data-registration]");
    const codexIssue = codexForm.locator("[data-client-notice]");
    const claudeIssue = claudeForm.locator("[data-client-notice]");
    const codexNameError = codexForm.locator("#client-codex-error");
    const name = codexForm.locator("input");
    const addCodex = codexForm.getByRole("button", {name: "Настроить Codex"});
    const addClaude = claudeForm.getByRole("button", {name: "Настроить Claude Code"});
    const support = codexForm.locator("[data-manual]");
    await expect(codexMessage).toHaveText("Записи нет");
    await expect(claudeMessage).toHaveText("Записи нет");
    expect(JSON.stringify(await layout()) === JSON.stringify(beforeStatus)).toBe(true);
    expect((await readFile(claudeFile, "utf8")) === claudeData).toBe(true);
    expect((await readFile(codexFile, "utf8")) === original).toBe(true);
    const endpoint = await page.locator("#mcp-endpoint").textContent();

    await name.fill("unrelated");
    await codexForm.getByRole("button", {name: "Проверить запись"}).click();
    await expect(codexNameError).toContainText("Имя занято");
    await support.locator("summary").click();
    await expect(support.locator("[data-manual-details]")).toContainText("Тип записи в личном config.toml");
    await expect(support.locator("pre")).toBeHidden();

    await name.fill("1c");
    await checkPending(page, "client", addCodex, codexMessage, "Добавляем запись клиента…");
    await expect(codexNameError).toContainText("Имя занято", clientActionTimeout);
    expect((await readFile(codexFile, "utf8")) === original).toBe(true);
    await name.fill("feenlace-1c");
    await chmod(codexFile, 0o640);
    await codexForm.getByRole("button", {name: "Проверить запись"}).click();
    await expect(codexMessage).toHaveText("Требуется проверка");
    await expect(codexIssue).toBeVisible();
    await expect(codexIssue).toHaveAttribute("data-tone", "warning");
    await expect(codexIssue).toContainText("Не удалось проверить настройки Codex.");
    await expect(support.locator("pre")).toBeHidden();
    await support.getByText("Ручная настройка Codex").click();
    await expect(support.locator("pre")).toBeVisible();
    await expect(codexIssue).toContainText(/config\.toml.*0600, без ACL/);
    await expect(support.locator("[data-manual-config-path]")).toHaveText(codexFile);
    await addCodex.click();
    await expect(codexMessage).toHaveText("Требуется проверка");
    await expect(codexIssue).toBeVisible();
    await expect(codexIssue).toContainText("Не удалось добавить подключение в Codex. Настройки Codex остались прежними.");
    await expect(codexIssue).toContainText(/0600.*ACL/);
    await expect(support.locator("pre")).toBeHidden();
    expect((await stat(codexFile)).mode & 0o777).toBe(0o640);
    expect((await readFile(codexFile, "utf8")) === original).toBe(true);
    await chmod(codexFile, 0o600);

    const other = await context.newPage();
    await other.goto(page.url());
    const otherCodex = other.locator('[data-client="codex"]');
    await expandClient(otherCodex);
    await expect(otherCodex.getByRole("button", {name: "Проверить запись"})).toBeEnabled();
    await Promise.all([addCodex.click(), otherCodex.getByRole("button", {name: "Проверить запись"}).click()]);
    await expect(codexMessage).toHaveText(/Запись добавлена|Требуется проверка/, clientActionTimeout);
    if ((await codexMessage.textContent()) === "Требуется проверка") {
      await expect(codexIssue).toContainText("Настройки клиента заняты");
      await expect(otherCodex.locator("[data-registration]")).not.toContainText("Проверяем");
      await addCodex.click();
    }
    await expect(codexMessage).toContainText("Запись добавлена", clientActionTimeout);
    await expect(codexForm.locator("[data-management]")).toBeVisible();
    await expect(addCodex).toBeHidden();
    await other.close();
    expect((await repeatClientRegistration(codexForm)).Message).toContain("Уже настроено");
    const installedCodex = await readFile(codexFile, "utf8");
    expect(installedCodex).toContain(endpoint);
    expect(installedCodex).toContain("large = 9007199254740993");
    expect(installedCodex).toContain("when = 2026-12-08");
    expect((await stat(codexFile)).mode & 0o777).toBe(0o600);

    const occupied = join(claude, "skills", "existing");
    await mkdir(occupied, {recursive: true});
    const foreign = join(occupied, "SKILL.md");
    await writeFile(foreign, "external user skill");
    await claudeForm.locator("input").fill("existing");
    await addClaude.click();
    await expect(claudeMessage).toContainText("Прямое MCP-подключение добавлено");
    const confirmOwnedClaude = await startClientRemoval(claudeForm);
    const heldClaudeRemoval = await holdBrowserReply(page, "client");
    try {
      await confirmOwnedClaude.click();
      await expect(claudeMessage).toHaveText("Удаляем запись клиента…");
      await expect(claudeForm.getByRole("button", {name: "Проверить запись"})).toBeDisabled();
    } finally {
      await heldClaudeRemoval.evaluate(done => done());
      await heldClaudeRemoval.dispose();
    }
    await expect(claudeMessage).toContainText("Прямая запись MCP удалена");
    expect(await readFile(foreign, "utf8")).toBe("external user skill");
    expect(await readFile(claudeFile, "utf8")).toBe(claudeData);

    await claudeForm.locator("input").fill("feenlace-1c");
    const lock = claudeFile + ".lock";
    await mkdir(lock);
    await addClaude.click();
    await expect(claudeMessage).toHaveText("Требуется проверка");
    await expect(claudeIssue).toBeVisible();
    await expect(claudeIssue).toHaveAttribute("data-tone", "warning");
    await expect(claudeIssue).toContainText("Настройки Claude Code заняты");
    expect((await stat(lock)).isDirectory()).toBe(true);
    expect(await readFile(claudeFile, "utf8")).toBe(claudeData);
    await rm(lock, {recursive: true});
    await addClaude.click();
    await expect(claudeMessage).toContainText("Прямое MCP-подключение добавлено");
    const savedClaude = await readFile(claudeFile, "utf8");
    expect(savedClaude).toContain("9007199254740993");
    expect(JSON.parse(savedClaude).mcpServers["feenlace-1c"].url).toBe(endpoint);
    expect(await readdir(occupied)).toEqual(["SKILL.md"]);
    await expect(addClaude).toBeHidden();
    expect((await repeatClientRegistration(claudeForm)).Message).toContain("Прямая пользовательская запись найдена");
    expect(await readFile(claudeFile, "utf8")).toBe(savedClaude);
    await expect(page.locator(".client .activity-note").first()).toHaveText("Подключений нет.");
    console.log(`Google Chrome ${browser.version()}`);
    for (const [theme, toggle] of [["light", false], ["dark", true]]) {
      if (toggle) await page.getByRole("button", {name: "Тёмная тема"}).click();
      await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
      for (const width of [1180, 390]) {
        await checkLayout(page, width, "clients");
        await page.mouse.move(0, 0);
        for (const row of [codexForm, claudeForm]) {
          const management = row.locator("[data-management]");
          const remove = management.getByRole("button", {name: "Удалить запись"});
          await expect(remove).toBeVisible();
          await expect(remove).toHaveClass(/button-danger/);
          expect(buttonColor(await remove.evaluate(button => getComputedStyle(button).backgroundColor))).toBe(
            theme === "light" ? "rgb(174, 46, 46)" : "rgb(255, 152, 144)");
        }
        await page.screenshot({path: testInfo.outputPath(`client-cards-${width}-${theme}.png`), fullPage: true});
      }
    }
    await page.getByRole("button", {name: "Тёмная тема"}).click();
    await page.setViewportSize({width: 1180, height: 900});
    await chmod(codexFile, 0o640);
    await (await startClientRemoval(codexForm)).click();
    await expect(codexMessage).toHaveText("Не удалось удалить");
    await expect(codexIssue).toBeVisible();
    await expect(codexIssue).toHaveAttribute("data-tone", "error");
    await expect(codexIssue).toHaveText("Не удалось удалить подключение из Codex. Настройки Codex остались прежними.");
    await expect(support).not.toContainText("Добавьте этот блок");
    expect((await stat(codexFile)).mode & 0o777).toBe(0o640);
    expect(await readFile(codexFile, "utf8")).toBe(installedCodex);
    await chmod(codexFile, 0o600);
    await codexForm.getByRole("button", {name: "Проверить запись"}).click();
    await expect(codexForm.locator("[data-management]")).toBeVisible();

    const userClaude = claudeData.trimEnd().replace('"neighbor":', `"feenlace-1c":{"type":"http","url":${JSON.stringify(endpoint)}},"neighbor":`) + "\n";
    await writeFile(claudeFile, userClaude);
    await claudeForm.getByRole("button", {name: "Проверить запись"}).click();
    await expect(claudeMessage).toContainText("Прямая пользовательская запись найдена");
    await expect(claudeForm.getByRole("button", {name: "Удалить запись"})).toBeHidden();
    expect(await readFile(claudeFile, "utf8")).toBe(userClaude);

    await claudeForm.locator("input").fill("feenlace-1c-owned");
    await addClaude.click();
    await expect(claudeMessage).toContainText("Прямое MCP-подключение добавлено");
    const replica = join(home, "linked-claude.json");
    await rename(claudeFile, replica);
    await symlink(replica, claudeFile);
    await (await startClientRemoval(claudeForm)).click();
    await expect(claudeMessage).toHaveText("Не удалось удалить");
    await expect(claudeIssue).toBeVisible();
    await expect(claudeIssue).toHaveAttribute("data-tone", "error");
    await expect(claudeIssue).toContainText("Не удалось прочитать личный файл");
    expect(await readFile(replica, "utf8")).toContain(endpoint);
    await rm(claudeFile);
    await rename(replica, claudeFile);
    await claudeForm.getByRole("button", {name: "Проверить запись"}).click();
    await (await startClientRemoval(claudeForm)).click();
    await expect(claudeMessage).toContainText("Прямая запись MCP удалена");
    expect(await readFile(claudeFile, "utf8")).toBe(userClaude);

    await (await startClientRemoval(codexForm)).click();
    await expect(codexMessage).toContainText("Пользовательская запись удалена", clientActionTimeout);
    expect((await readFile(codexFile, "utf8")) === original).toBe(true);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("bind client deletion rights to the observed physical root", async ({page}) => {
  const cliPath = process.env.MCP_1C_TEST_CLIENT_PATH;
  test.skip(process.platform !== "darwin" || !cliPath, "Set the installed Mac CLI paths.");
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-client-roots-"));
  let editor;
  try {
    const {codex, claude, env} = await prepareClientProfiles(home, cliPath);
    await writeFile(join(codex, "config.toml"), "[analytics]\nenabled = false\n", {mode: 0o600});
    editor = await startEditor(home, env);
    await openEditor(page, editor.launcher);
    await openSection(page, "clients");

    for (const {kind, root, client, relative, added, found} of [
      {
        kind: "codex", root: codex, client: "Codex", relative: "config.toml",
        added: "Запись добавлена", found: "Запись найдена.",
      },
      {
        kind: "claude", root: claude, client: "Claude Code",
        relative: ".claude.json",
        added: "Прямое MCP-подключение добавлено", found: "Прямая пользовательская запись найдена.",
      },
    ]) {
      const row = page.locator(`[data-client="${kind}"]`);
      await expandClient(row);
      const message = row.locator("[data-registration]");
      const remove = row.locator("[data-management]");
      const check = row.getByRole("button", {name: "Проверить запись"});
      await row.getByRole("button", {name: `Настроить ${client}`}).click();
      await expect(message).toContainText(added, clientActionTimeout);
      await expect(remove).toBeVisible();

      // Switch the configured path to another physical root in the same live editor.
      const saved = root + "-held";
      const other = root + "-other";
      const record = await readFile(join(root, relative));
      await mkdir(dirname(join(other, relative)), {recursive: true, mode: 0o700});
      await copyFile(join(root, relative), join(other, relative));
      await rename(root, saved);
      await symlink(other, root, "dir");
      await check.click();
      if (kind === "claude") await expect(row.locator("#client-claude-error")).toContainText("Имя уже занято");
      else await expect(message).toContainText(found);
      await expect(remove).toBeHidden();
      expect((await readFile(join(saved, relative))).equals(record)).toBe(true);
      expect((await readFile(join(other, relative))).equals(record)).toBe(true);
      await rm(root);
      await rename(saved, root);
      await check.click();
      await expect(message).toContainText(found);
      await expect(remove).toBeVisible();

      await rename(root, saved);
      await check.click();
      await expect(message).toHaveText("Записи нет");
      await expect(stat(root)).rejects.toMatchObject({code: "ENOENT"});
      await rename(saved, root);
      await check.click();
      if (kind === "claude") await expect(row.locator("#client-claude-error")).toContainText("Имя уже занято");
      else await expect(message).toContainText(found);
      await expect(remove).toBeHidden();
      expect((await readFile(join(root, relative))).equals(record)).toBe(true);
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("keep the Codex writer locked across an interrupted settings process", async ({page, context}) => {
  const cliPath = process.env.MCP_1C_TEST_CLIENT_PATH;
  test.skip(process.platform !== "darwin" || !cliPath, "Set the installed Mac CLI paths.");
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-writer-test-"));
  const editors = [];
  let writer;
  try {
    const bins = join(home, "bin");
    const codex = join(home, "codex");
    const otherHome = join(home, "another-editor");
    for (const dir of [bins, codex, otherHome]) await mkdir(dir, {mode: 0o700});
    const marker = join(home, "writer.pid");
    await writeFile(join(bins, "open"), "#!/bin/sh\nexit 1\n", {mode: 0o700});
    const shim = `#!/bin/sh
if [ "$1" = mcp ] && [ "$2" = add ] && [ "$3" = interrupted-gui ]; then
  printf '%s\n' "$$" > "$MCP_TEST_WRITER_PID"
  kill -STOP "$$"
  # The killed editor no longer reads these pipes when the child is resumed.
  exec >/dev/null 2>&1
fi
PATH="$MCP_TEST_STOCK_PATH"
exec codex "$@"
`;
    await writeFile(join(bins, "codex"), shim, {mode: 0o700});
    const vars = {
      PATH: bins + ":" + cliPath, CODEX_HOME: codex, CLAUDE_CONFIG_DIR: join(home, "claude"),
      MCP_TEST_WRITER_PID: marker, MCP_TEST_STOCK_PATH: cliPath, CODEX_DISABLE_TELEMETRY: "1",
      TELEMETRY_DISABLED: "1", HTTP_PROXY: "http://127.0.0.1:1", HTTPS_PROXY: "http://127.0.0.1:1", NO_PROXY: "127.0.0.1,localhost",
    };
    const cfg = join(codex, "config.toml");
    await writeFile(cfg, "[analytics]\nenabled = false\n", {mode: 0o600});
    const original = await startEditor(home, vars);
    editors.push(original);
    await openEditor(page, original.launcher);
    await openSection(page, "clients");
    await expandClient(page.locator('[data-client="codex"]'));
    await page.locator('[data-client="codex"] input').fill("interrupted-gui");
    await page.getByRole("button", {name: "Настроить Codex"}).click();
    await expect.poll(async () => {
      try { writer = Number((await readFile(marker, "utf8")).trim()); return writer > 0; }
      catch { return false; }
    }).toBe(true);
    const died = once(original.app, "exit");
    original.app.kill("SIGKILL");
    await died;

    const other = await startEditor(otherHome, vars);
    editors.push(other);
    const secondPage = await context.newPage();
    await openEditor(secondPage, other.launcher);
    await openSection(secondPage, "clients");
    await expandClient(secondPage.locator('[data-client="codex"]'));
    const secondForm = secondPage.locator('[data-client="codex"]');
    await secondForm.locator("input").fill("interrupted-gui");
    await secondForm.getByRole("button", {name: "Настроить Codex"}).click();
    await expect(secondForm.locator("[data-registration]")).toHaveText("Требуется проверка");
    await expect(secondForm.locator("[data-client-notice]")).toBeVisible();
    await expect(secondForm.locator("[data-client-notice]")).toContainText("заняты");
    expect((await readFile(cfg, "utf8")).includes("interrupted-gui")).toBe(false);
    process.kill(writer, "SIGCONT");

    await expect.poll(async () => (await readFile(cfg, "utf8")).includes("interrupted-gui")).toBe(true);
    const resumed = await startEditor(home, vars);
    editors.push(resumed);
    await openEditor(page, resumed.launcher);
    await openSection(page, "clients");
    await expandClient(page.locator('[data-client="codex"]'));
    const form = page.locator('[data-client="codex"]');
    await form.locator("input").fill("interrupted-gui");
    await expect.poll(async () => {
      await form.getByRole("button", {name: "Проверить запись"}).click();
      await expect(form.locator("[data-registration]")).not.toContainText("Проверяем");
      return form.locator("[data-registration]").textContent();
    }, {timeout: 10_000}).toContain("Запись найдена.");
    await expect(form.locator("[data-management]")).toHaveJSProperty("hidden", true);
    await expect(form.getByRole("button", {name: "Удалить запись"})).toBeHidden();
    writer = undefined;
  } finally {
    if (writer > 0) {
      try { process.kill(writer, "SIGKILL"); } catch (error) { if (error.code !== "ESRCH") throw error; }
    }
    for (const candidate of editors) await stopEditor(candidate.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("source choices keep drafts and reveal invalid advanced settings", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-source-choices-"));
  let editor;
  try {
    editor = await startEditor(home, {MCP_1C_BASE_URL: ""});
    await openEditor(page, editor.launcher, editor.app, true);
    const sourceCard = page.locator("#start .b-sheet");
    const choices = page.getByRole("group", {name: "Способы доступа к 1С"});
    const chooseHTTP = choices.getByRole("button", {name: /Есть адрес сервиса 1С/});
    const chooseSource = page.locator('[data-start-step="1"]');
    const name = page.getByLabel("Название подключения");
    const address = page.getByLabel("Адрес сервиса 1С");
    const advanced = page.locator("#connection-advanced");
    const summary = advanced.locator("summary");
    const timeout = page.getByLabel("Таймаут запроса к 1С, с", {exact: true});
    const maxResponse = page.getByLabel("Максимальный размер ответа 1С, МБ", {exact: true});
    const sourceActions = [];
    page.on("request", request => {
      if (request.method() === "POST" && /\/(epf|dump-action|save|probe)$/.test(new URL(request.url()).pathname)) sourceActions.push(request.url().split("/").at(-1));
    });
    await expect(choices).toBeVisible();
    await expect(page.getByRole("heading", {name: "Как подключиться к 1С?", exact: true})).toBeVisible();
    await expect(choices.getByText("Изучайте структуру и код конфигурации без подключения к базе.")).toBeVisible();
    const choicesButtons = choices.getByRole("button");
    await expect(choicesButtons).toHaveCount(3);
    await expect(advanced).not.toHaveAttribute("open", "");
    await expect(summary).toHaveText("Дополнительные настройки");
    await chooseHTTP.click();
    await expect(page.locator("#start-title")).toBeFocused();
    await expect(page.locator("#use-in-marketplace")).toBeHidden();
    await summary.click();
    await expect(page.locator("#use-in-marketplace")).toBeVisible();
    await summary.click();
    await name.fill("Учебная база");
    const longAddress = `http://127.0.0.1:1/${"длинный-путь-".repeat(30)}/hs/mcp-1c`;
    await address.fill(longAddress);
    const originalAddress = page.url();
    await chooseSource.click();
    await chooseHTTP.click();
    expect(page.url()).toBe(originalAddress);
    await chooseSource.click();
    await choices.getByRole("button", {name: /1С открыта на этом компьютере/}).click();
    await expect(page.locator("#start-title")).toBeFocused();
    await expect(page.locator("#start-title")).toHaveText("Подключение через обработку");
    await openSection(page, "epf");
    await openSection(page, "start");
    await chooseSource.click();
    await choices.getByRole("button", {name: /Есть папка с выгрузкой/}).click();
    await expect(page.locator("#start-title")).toBeFocused();
    await expect(page.locator("#start-title")).toHaveText("Выгрузка конфигурации");
    await openSection(page, "dump");
    await openSection(page, "start");
    await chooseSource.click();
    await openSection(page, "connection");
    await expect(name).toHaveValue("Учебная база");
    await expect(address).toHaveValue(longAddress);
    expect(sourceActions).toEqual([]);
    expect(await advanced.evaluate(node => Boolean(node.previousElementSibling?.querySelector(".plugin-note")))).toBe(true);

    for (const dark of [false, true]) {
      if (dark) await page.locator("#theme").click();
      for (const [width, height] of [[390, 844], [1366, 768]]) {
        await page.setViewportSize({width, height});
        await openSection(page, "start");
        expect(await page.locator(".workspace").evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
        expect(await sourceCard.evaluate(node => getComputedStyle(node).backgroundColor !== getComputedStyle(node.closest(".workspace")).backgroundColor)).toBe(true);
        expect(await choices.evaluate(node => [...node.querySelectorAll("button")].every(choice => {
          const box = choice.getBoundingClientRect();
          return box.width > 0 && box.left >= 0 && box.right <= innerWidth;
        }))).toBe(true);
        await openSection(page, "connection");
        await page.locator("#no-password").focus();
        await page.keyboard.press("Tab");
        await expect(page.locator("#use-in-marketplace")).toBeFocused();
        await page.keyboard.press("Tab");
        await expect(summary).toBeFocused();
        await expect(summary).toHaveCSS("outline-style", "solid");
        const layout = () => summary.evaluate(node => {
          const workspace = node.closest(".workspace");
          const anchors = [...document.querySelectorAll("#no-password, #use-in-marketplace, .plugin-note"), node];
          return {scrollTop: workspace.scrollTop, boxes: anchors.map(anchor => {
            const {left, top, bottom} = anchor.getBoundingClientRect();
            return {left, top, bottom};
          })};
        });
        const closed = await layout();
        expect(Math.abs(closed.boxes[0].left - closed.boxes[3].left)).toBeLessThanOrEqual(1);
        expect(closed.boxes[3].top).toBeGreaterThan(closed.boxes[2].bottom);
        await page.keyboard.press("Enter");
        await expect(advanced).toHaveJSProperty("open", true);
        expect(await layout()).toEqual(closed);
        if (width === 1366) {
          const timeoutHelp = advanced.locator('[aria-controls="timeout-help"]');
          const sizeHelp = advanced.locator('[aria-controls="max-response-help"]');
          for (const control of [timeoutHelp, timeout, sizeHelp, maxResponse]) {
            await page.keyboard.press("Tab");
            await expect(control).toBeFocused();
          }
          for (const control of [sizeHelp, timeout, timeoutHelp, summary]) {
            await page.keyboard.press("Shift+Tab");
            await expect(control).toBeFocused();
          }
          await page.keyboard.press("Tab");
          await expect(timeoutHelp).toBeFocused();
          await page.keyboard.press("Tab");
          await expect(timeout).toBeFocused();
          await page.keyboard.press("Shift+Tab");
          await page.keyboard.press("Shift+Tab");
          await page.locator(".workspace").evaluate((node, scrollTop) => { node.scrollTop = scrollTop; }, closed.scrollTop);
        }
        await page.keyboard.press("Space");
        await expect(advanced).toHaveJSProperty("open", false);
        expect(await layout()).toEqual(closed);
      }
      await openSection(page, "start");
      await page.locator("#start-title").focus();
      await page.keyboard.press("Tab");
      await expect(choicesButtons.first()).toBeFocused();
      await expect(choicesButtons.first()).toHaveCSS("outline-style", "solid");
      await page.mouse.move(0, 0);
      await expect(choices.locator("button:hover")).toHaveCount(0);
      const resting = await choicesButtons.first().evaluate(node => getComputedStyle(node).backgroundColor);
      await choicesButtons.first().hover();
      await expect(choicesButtons.first()).not.toHaveCSS("background-color", resting);
      await page.mouse.move(0, 0);
      await openSection(page, "connection");
    }

    const editableAddress = "http://127.0.0.1:1/site/../hs/mcp-1c";
    await address.fill(editableAddress);
    const rejectedAddress = page.waitForResponse(response => response.url().endsWith("/save"));
    await save(page);
    expect((await rejectedAddress).status()).toBe(400);
    await expect(address).toBeFocused();
    await expect(address).toHaveValue(editableAddress);
    await address.fill("http://fixture:synthetic@127.0.0.1:1/hs/mcp-1c");
    await save(page);
    await expect(address).toHaveValue("");
    await address.fill("http://127.0.0.1:1/hs/mcp-1c");
    await summary.click();
    await timeout.fill("0");
    await summary.click();
    await save(page);
    await expect(advanced).toHaveJSProperty("open", true);
    await expect(timeout).toBeFocused();
    await expect(timeout).toHaveAccessibleDescription("Укажите целое число секунд, минимум 1");
    await timeout.fill("9223372036854775807");
    await summary.click();
    const rejected = page.waitForResponse(response => response.url().endsWith("/save"));
    await save(page);
    expect((await rejected).status()).toBe(400);
    await expect(advanced).toHaveJSProperty("open", true);
    await expect(timeout).toBeFocused();
    await timeout.fill("17");
    await maxResponse.fill("8");
    await page.getByRole("switch", {name: "Подключаться без пароля"}).check();
    await save(page);
    await expect(page.locator("#status")).toContainText("Настройки подключения сохранены. Связь с 1С не проверена.");
    await stopEditor(editor.app);
    editor = await startEditor(home, {MCP_1C_BASE_URL: ""});
    await openEditor(page, editor.launcher, editor.app);
    await expect(choices).toBeHidden();
    await openSection(page, "start");
    await expect(page.locator("#start-title")).toHaveText("Подключение по адресу");
    await chooseSource.click();
    await expect(choices).toBeVisible();
    await openSection(page, "connection");
    await expect(name).toHaveValue("Учебная база");
    await expect(timeout).toHaveValue("17");
    await expect(maxResponse).toHaveValue("8");
    const formAction = /\/(probe|save)$/;
    await page.route(formAction, route => route.fulfill({json: {Status: {Tone: "warning", Summary: "Учебная проверка"}}}), {times: 1});
    const entered = page.waitForResponse(response => formAction.test(response.url()));
    await address.press("Enter");
    expect(new URL((await entered).url()).pathname).toMatch(/\/probe$/);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("settings panels start closed and retain the user's choice across navigation", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-panels-"));
  const editor = await startEditor(home);
  try {
    await openEditor(page, editor.launcher);
    await expect(page.locator("details[open]")).toHaveCount(0);
    for (const [section, selector] of [["clients",'[data-client="codex"]'], ["service","#diagnostics"]]) {
      await openSection(page, section);
      const panel = page.locator(selector);
      const toggle = panel.locator(":scope > summary");
      await expect(panel).toHaveJSProperty("open", false);
      await toggle.press("Space");
      await expect(panel).toHaveJSProperty("open", true);
      await openSection(page, "connection");
      await openSection(page, section);
      await expect(panel).toHaveJSProperty("open", true);
      await page.reload();
      await expect(panel).toHaveJSProperty("open", false);
    }
  } finally {
    await stopEditor(editor.app);
    await rm(home, {recursive:true, force:true});
  }
});

test("navigate all six sections and keep the HTTP draft and focus", async ({page, context, request}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-nav-test-"));
  const releases = "https://github.com/feenlace/mcp-1c/releases";
  let githubRequests = 0;
  context.on("request", request => {
    if (new URL(request.url()).hostname === "github.com") githubRequests++;
  });
  let editor;
  try {
    await page.emulateMedia({reducedMotion: "reduce"});
    await mkdir(join(home, ".claude"), {mode: 0o700});
    editor = await startEditor(home, {CODEX_HOME: join(home, ".codex"), CLAUDE_CONFIG_DIR: join(home, ".claude")});
    await openEditor(page, editor.launcher);
    const nav = page.locator("#sections");
    await expect(nav.getByRole("group", {name:"Работа с 1С"}).getByRole("link")).toHaveText([
      "Быстрый старт", "Подключение к 1С", "Выгрузка", "Обработка 1С (EPF)", "Клиенты",
    ]);
    await expect(nav.getByRole("group", {name:"Управление"}).getByRole("link")).toHaveText(["Служба MCP"]);
    await expect(nav.locator('a > svg[aria-hidden="true"]')).toHaveCount(6);
    await checkSettingsAssets(page, request);
    const footer = await checkProductVersion(page, request);
    const draft = page.getByLabel("Название подключения");
    const theme = page.locator("#theme");
    const sourceStatus = page.locator("#source-status");
    await draft.fill("Сохранить этот черновик");
    for (const dark of [false, true]) {
      if ((await theme.getAttribute("aria-pressed")) !== String(dark)) await theme.click();
      await expect(theme).toHaveAttribute("aria-pressed", String(dark));
      for (const width of [1180, 390]) {
        await page.setViewportSize({width, height: 900});
        for (const id of ["start", "epf", "clients", "dump", "service", "connection"]) {
          await openSection(page, id);
          expect(await page.locator(".workspace").evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
          const section = page.locator("main > section:visible");
          await expect(section).toHaveCount(1);
          await expect(footer).toBeVisible();
          const screenBox = await section.boundingBox();
          expect((await footer.boundingBox()).y).toBeGreaterThanOrEqual(screenBox.y + screenBox.height);
          await expect(theme).toHaveAttribute("aria-pressed", String(dark));
          await expect(sourceStatus).toBeHidden();
          await expect(sourceStatus).toHaveAttribute("data-tone", "");
          if (width > 860) {
            const checkRail = async () => {
              const boxes = await page.evaluate(() => {
                const box = selector => document.querySelector(selector).getBoundingClientRect();
                return {rail: box(".sidebar").toJSON(), menu: box("#sections").toJSON(),
                  workspace: box(".workspace").toJSON(), main: box("main").toJSON(),
                  screen: document.querySelector("main > section:not([hidden])").getBoundingClientRect().toJSON(),
                  footer: box(".version-footer").toJSON(), label: box(".version-footer > span").toJSON(),
                  railColor: getComputedStyle(document.querySelector(".sidebar")).backgroundColor,
                  canvasColor: getComputedStyle(document.body).backgroundColor, viewportHeight: innerHeight};
              });
              expect(boxes.rail.bottom).toBeGreaterThanOrEqual(boxes.screen.bottom);
              expect(boxes.footer.left).toBeGreaterThanOrEqual(boxes.rail.right);
              expect(Math.abs(boxes.footer.left - boxes.rail.right - 24)).toBeLessThanOrEqual(1);
              expect(boxes.label.left).toBeGreaterThanOrEqual(boxes.rail.right);
              expect(Math.abs(boxes.rail.bottom - boxes.footer.bottom)).toBeLessThanOrEqual(1);
              expect(boxes.railColor).not.toBe(boxes.canvasColor);
              expect(boxes.menu.right).toBeLessThanOrEqual(boxes.footer.left);
              expect(boxes.menu.top).toBeGreaterThanOrEqual(0);
              expect(boxes.footer.bottom).toBeLessThanOrEqual(boxes.viewportHeight + 1);
            };
            await page.locator(".workspace").evaluate(node => { node.scrollTop = node.scrollHeight; });
            await checkRail();
            if (id === "epf") {
              expect(await page.locator(".workspace").evaluate(node => node.scrollHeight <= node.clientHeight + 1)).toBe(true);
              if (!dark) await page.screenshot({path: testInfo.outputPath("workspace-short-light.png"), fullPage: true});
            }
            if (id === "clients") {
              const activity = page.locator(".service-instructions");
              const collapsedHeight = (await section.boundingBox()).height;
              await activity.locator("summary").click();
              await expect(activity).toHaveAttribute("open", "");
              await expect.poll(async () => (await section.boundingBox()).height).toBeGreaterThan(collapsedHeight);
              const expandedHeight = (await section.boundingBox()).height;
              expect(expandedHeight).toBeGreaterThan(collapsedHeight);
              await expect(activity.locator("#mcp-endpoint")).toBeVisible();
              await page.setViewportSize({width, height: 360});
              expect(await page.locator(".workspace").evaluate(node => node.scrollHeight - node.clientHeight)).toBeGreaterThan(0);
              await expect(activity.locator("summary")).toBeInViewport({ratio: 1});
              await page.locator(".workspace").evaluate(node => { node.scrollTop = node.scrollHeight; });
              expect(await page.locator(".workspace").evaluate(node => node.scrollTop)).toBeGreaterThan(0);
              await checkRail();
              if (dark) await page.screenshot({path: testInfo.outputPath("workspace-long-dark.png"), fullPage: true});
              await page.setViewportSize({width, height: 900});
              await activity.locator("summary").click();
              await expect(activity).not.toHaveAttribute("open", "");
              await expect.poll(async () => (await section.boundingBox()).height).toBeLessThan(expandedHeight);
              await page.locator(".workspace").evaluate(node => { node.scrollTop = node.scrollHeight; });
              await checkRail();
            }
          } else {
            const sidebar = page.locator(".sidebar");
            await expect(sidebar).toBeHidden();
            const mobile = await page.evaluate(() => {
              const box = selector => document.querySelector(selector).getBoundingClientRect();
              return {main: box("main").toJSON(), footer: box(".version-footer").toJSON(), width: document.documentElement.clientWidth};
            });
            expect(Math.abs(mobile.footer.left - mobile.main.left - 16)).toBeLessThanOrEqual(1);
            expect(mobile.footer.right).toBeLessThanOrEqual(mobile.width);
            await page.locator("#menu").click();
            await expect(sidebar).toBeVisible();
            const boxes = await page.evaluate(() => {
              const box = selector => document.querySelector(selector).getBoundingClientRect();
              return {header: box(".topbar").toJSON(), sidebar: box(".sidebar").toJSON(), main: box("main").toJSON()};
            });
            expect(boxes.sidebar.top).toBeGreaterThanOrEqual(boxes.header.bottom);
            expect(boxes.sidebar.bottom).toBeLessThanOrEqual(900);
            await page.keyboard.press("Escape");
            await expect(sidebar).toBeHidden();
          }
        }
      }
    }
    const menu = page.getByRole("button", {name: "Меню"});
    await menu.focus();
    await page.keyboard.press("Enter");
    await expect(menu).toHaveAttribute("aria-expanded", "true");
    await page.keyboard.press("Tab");
    await expect(theme).toBeFocused();
    for (const id of ["start", "connection", "dump", "epf"]) {
      await page.keyboard.press("Tab");
      await expect(page.locator(`#sections a[href="/${id}"]`)).toBeFocused();
    }
    await page.keyboard.press("Escape");
    await expect(menu).toBeFocused();
    await expect(menu).toHaveAttribute("aria-expanded", "false");
    await page.keyboard.press("Enter");
    await page.locator('#sections a[href="/epf"]').focus();
    await page.keyboard.press("Enter");
    await expect(page.locator("#epf-title")).toBeFocused();
    await expect(menu).toHaveAttribute("aria-expanded", "false");
    await openSection(page, "service");
    await page.goBack();
    await expect(page.locator("#epf-title")).toBeFocused();
    await page.goForward();
    await expect(page.locator("#service-title")).toBeFocused();
    await openSection(page, "connection");
    await expect(draft).toHaveValue("Сохранить этот черновик");
    await expect(page.locator("#draft-state")).toBeVisible();

    const releaseLink = footer.getByRole("link", {name: "Релизы на GitHub"});
    await expect(releaseLink).toHaveAttribute("href", releases);
    await expect(releaseLink).toHaveAttribute("target", "_blank");
    await expect(releaseLink).toHaveAttribute("rel", "noopener noreferrer");
    await context.route(releases, route => route.fulfill({body: "Локальный ответ теста"}), {times: 1});
    expect(githubRequests).toBe(0);
    const installationTransition = await page.evaluateHandle(() => {
      const state = {observed: false};
      function onSectionChange(event) {
        if (event.detail.section.id !== "connection" || event.detail.target?.id !== "extension-install-title" ||
            location.pathname !== "/connection" || location.hash !== "#extension-install-title") return;
        state.observed = true;
        removeEventListener("settings-section-change", onSectionChange);
      }
      addEventListener("settings-section-change", onSectionChange);
      return state;
    });
    const footerLayout = () => page.evaluate(() => {
      const workspace = document.querySelector(".workspace");
      const footer = workspace.querySelector(".version-footer");
      const release = footer.querySelector("a");
      const bounds = node => {
        const {left, top, right, bottom} = node.getBoundingClientRect();
        return {left, top, right, bottom};
      };
      const left = workspace.getBoundingClientRect().left + workspace.clientLeft;
      const top = workspace.getBoundingClientRect().top + workspace.clientTop;
      return {
        active: document.activeElement === release ? "release-link" : document.activeElement?.id || document.activeElement?.tagName,
        version: bounds(footer.querySelector("span")), release: bounds(release),
        workspace: {left, top, right: left + workspace.clientWidth, bottom: top + workspace.clientHeight},
        scrollTop: workspace.scrollTop, maxScroll: workspace.scrollHeight - workspace.clientHeight,
      };
    });
    let stage = "installation section transition";
    let beforeTab;
    let afterTab;
    try {
      await page.goto(new URL("#extension-install-title", page.url()).href);
      await expect.poll(() => installationTransition.evaluate(state => ({
        observed: state.observed, active: document.activeElement?.id,
      })), {timeout: 5000}).toEqual({observed: true, active: "extension-install-title"});
      stage = "extension check before Tab";
      const extensionCheck = page.locator("#extension-check");
      await expect(extensionCheck).toBeEnabled();
      await extensionCheck.focus();
      beforeTab = await footerLayout();
      expect(beforeTab.active).toBe("extension-check");
      stage = "footer after Tab";
      await page.keyboard.press("Tab");
      afterTab = await footerLayout();
      await expect(releaseLink).toBeFocused();
      await expect(footer.locator("code")).toBeInViewport({ratio: 1});
      await expect(releaseLink).toBeInViewport({ratio: 1});
      const beforeEnter = await footerLayout();
      const {active, version, release, workspace} = beforeEnter;
      expect(active).toBe("release-link");
      for (const row of [version, release]) {
        expect(row.left).toBeGreaterThanOrEqual(workspace.left);
        expect(row.right).toBeLessThanOrEqual(workspace.right);
        expect(row.top).toBeGreaterThanOrEqual(workspace.top);
        expect(row.bottom).toBeLessThanOrEqual(workspace.bottom);
      }
      console.log("Footer keyboard layout", JSON.stringify({sectionChangeObserved: true, beforeTab, afterTab, beforeEnter}));
    } catch (error) {
      const sectionChangeObserved = await installationTransition.evaluate(state => state.observed);
      console.log("Footer keyboard layout", JSON.stringify({stage, sectionChangeObserved, beforeTab, afterTab, failure: await footerLayout()}));
      throw error;
    } finally {
      await installationTransition.dispose();
    }
    const popupOpened = page.waitForEvent("popup");
    const outgoing = context.waitForEvent("request", request => request.url() === releases);
    await page.keyboard.press("Enter");
    const popup = await popupOpened;
    expect(Boolean((await outgoing).headers().referer)).toBe(false);
    await expect(popup).toHaveURL(releases);
    expect(await popup.evaluate(() => window.opener === null)).toBe(true);
    await popup.close();
    expect(githubRequests).toBe(1);
    await expect(draft).toHaveValue("Сохранить этот черновик");

    await page.evaluate(() => {
      const original = window.fetch;
      window.fetch = async (target, options) => {
        const response = await original(target, options);
        if (target === "probe") {
          window.fetch = original;
          await new Promise(resolve => { window.releaseLateProbe = resolve; });
        }
        return response;
      };
    });
    await page.getByLabel("Адрес сервиса 1С").fill("http://127.0.0.1:1/training");
    await page.getByLabel("Подключаться без пароля").check();
    await probe(page);
    await page.waitForFunction(() => window.releaseLateProbe != null);
    await openSection(page, "epf");
    await page.evaluate(() => window.releaseLateProbe());
    await expect(page.locator("#summary")).toHaveText(/Проверка введённых настроек/);
    await expect(page.locator("#epf-title")).toBeFocused();
    await openSection(page, "connection");
    await expect(draft).toHaveValue("Сохранить этот черновик");
    await save(page);
    await expect(page.locator("#summary")).toContainText("Настройки подключения сохранены");
    await expect(sourceStatus).toHaveText("Источник — 1С по HTTP");
    await expect(sourceStatus).toHaveAttribute("data-tone", "");
    for (const width of [1180, 390]) {
      await page.setViewportSize({width, height: 900});
      await expect(sourceStatus).toBeInViewport({ratio: 1});
    }
    for (const id of ["epf", "service", "connection"]) {
      await openSection(page, id);
      await page.route("**/theme", route => route.fulfill({status: 503, json: {Error: "Учебная ошибка темы"}}), {times: 1});
      await theme.click();
      await expect(page.locator("#theme-error")).toHaveText("Учебная ошибка темы");
      await expect(page.locator("#theme-error")).toBeVisible();
    }
    for (const [hash, heading] of [["#epf", "#epf-title"], ["#clients", "#clients-title"], ["#service", "#service-title"], ["#unknown", "#start-title"], ["", "#start-title"]]) {
      const url = new URL(editor.launcher);
      url.hash = hash;
      await page.goto(url.href);
      if (["#epf", "#clients", "#service"].includes(hash)) {
        expect(new URL(page.url()).pathname).toBe("/" + hash.slice(1));
      }
      await page.reload();
      await expect(page.locator(heading)).toBeVisible();
      await expect(page.locator(heading)).not.toBeFocused();
    }
    await stopEditor(editor.app);
    for (const id of ["connection", "epf", "clients", "service"]) {
      await openSection(page, id);
      await expect(page.locator("#connection-error")).toBeVisible({timeout: 12_000});
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

async function checkMenuBoundary(page, width) {
  const original = page.viewportSize();
  const menu = page.locator("#menu");
  const panel = page.locator(".sidebar");
  await page.setViewportSize({width, height: 810});
  await expect(menu).toBeVisible();
  await expect(panel).toBeHidden();
  for (const key of ["Enter", "Escape"]) {
    const observed = await panel.evaluateHandle(panel => {
      const clips = new Set();
      const observer = new MutationObserver(() => {
        observer.disconnect();
        requestAnimationFrame(function tick() {
          if (panel.getAnimations().some(a => a.playState === "running")) {
            clips.add(getComputedStyle(panel).clipPath);
            requestAnimationFrame(tick);
          }
        });
      });
      observer.observe(panel, {attributes: true, attributeFilter: ["data-open"]});
      return clips;
    });
    await menu.press(key);
    await expect(menu).toHaveAttribute("aria-expanded", String(key === "Enter"));
    await expect(menu).toBeFocused();
    await expect.poll(() => observed.evaluate(clips => clips.size)).toBeGreaterThan(1);
    await observed.dispose();
    await expect(panel).toBeVisible({visible: key === "Enter"});
    await expect.poll(() => panel.evaluate(node => node.getAnimations().length)).toBe(0);
    const [before, after] = await menu.evaluate(async button => {
      const panel = document.querySelector(".sidebar");
      const progress = () => panel.getAnimations()[0]?.effect.getComputedTiming().progress ?? Number(panel.dataset.open === "true");
      button.click();
      await new Promise(resolve => requestAnimationFrame(resolve));
      const before = progress();
      button.click();
      return [before, progress()];
    });
    expect(after).toBeCloseTo(before, 2);
  }
  await menu.press("Enter");
  await page.setViewportSize({width: width + 1, height: 810});
  await expect(menu).toBeHidden();
  await expect(panel.locator("a[aria-current]")).toBeFocused();
  await page.setViewportSize({width, height: 810});
  await expect(panel).toBeHidden();
  await expect(menu).toBeFocused();
  await page.setViewportSize(original);
}

test("compact menu clears keyboard focus on both narrow viewports", async ({page}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-menu-focus-"));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher);
    await checkMenuBoundary(page, 860);
    for (const viewport of [{width: 390, height: 844}, {width: 760, height: 810}, {width: 360, height: 740}]) {
      await page.setViewportSize(viewport);
      for (const [section, target] of [
        ["clients", '#clients [data-client="codex"] > summary'], ["epf", "#epf-toggle"],
        ["start", "#start-choices button"], ["connection", "#name"], ["dump", "#dump-path"],
      ]) await test.step(`${section} at ${viewport.width}`, async () => {
        await openSection(page, section);
        const menu = page.locator("#menu");
        const sidebar = page.locator(".sidebar");
        const control = page.locator(target).first();
        await expect(control).toBeEnabled();
        await menu.focus();
        await page.keyboard.press("Enter");
        await expect(sidebar).toBeVisible();
        const links = sidebar.getByRole("link");
        await links.last().focus();
        await page.keyboard.press("Tab");
        const download = page.locator('#epf a:has-text("MCPConnector.epf")');
        if (section === "epf") {
          await expect(download).toBeFocused();
          await expect(menu).toHaveAttribute("aria-expanded", "false");
          await page.keyboard.press("Tab");
        }
        await expect(control).toBeFocused();
        const bounds = await control.evaluate(node => {
          const box = node.getBoundingClientRect();
          const overlay = document.querySelector(".sidebar").getBoundingClientRect();
          const hit = document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2);
          return {target: [box.top, box.bottom], overlay: [overlay.top, overlay.bottom], exposed: node.contains(hit)};
        });
        await page.screenshot({path: testInfo.outputPath(`menu-focus-${section}-${viewport.width}.png`)});
        expect(bounds.exposed, JSON.stringify(bounds)).toBe(true);
        await expect(control).toBeInViewport({ratio: 1});
        await expect(control).toHaveCSS("outline-style", "solid");
        await expect(menu).toHaveAttribute("aria-expanded", "false");
        await page.keyboard.press("Shift+Tab");
        if (section === "epf") {
          await expect(download).toBeFocused();
          await page.keyboard.press("Shift+Tab");
        }
        await expect(page.locator("#theme")).toBeFocused();
      });
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("keep the header mark and sidebar icons readable and keyboard accessible", async ({page}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-brand-test-"));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher);
    const brand = page.locator("header .brand");
    const nav = page.getByRole("navigation", {name: "Разделы настроек"});
    const theme = page.getByRole("button", {name: "Тёмная тема"});
    const menu = page.getByRole("button", {name: "Меню"});
    const links = [["Быстрый старт", "/start"], ["Подключение к 1С", "/connection"], ["Выгрузка", "/dump"], ["Обработка 1С (EPF)", "/epf"], ["Клиенты", "/clients"], ["Служба MCP", "/service"]];
    async function checkHeader() {
      await expect(page.locator('.brand')).toHaveCount(1);
      await expect(brand).toHaveText("MCP-1C");
      await expect(page.locator("header .edition")).toHaveText("Открытая");
      await expect(page.locator('svg[viewBox="0 0 32 32"]').locator("rect")).toHaveCount(3);
      expect(await page.evaluate(() => {
        const mark = document.querySelector("header .brand").getBoundingClientRect();
        const label = document.querySelector("header .edition");
        const edition = label.getBoundingClientRect();
        const range = document.createRange();
        range.selectNodeContents(label);
        const lines = [...range.getClientRects()];
        const theme = document.querySelector("#theme").getBoundingClientRect();
        return mark.right < edition.left && Math.min(mark.bottom, edition.bottom) > Math.max(mark.top, edition.top) &&
          lines.length > 0 && Math.max(...lines.map(line => line.right)) < theme.left &&
          document.documentElement.scrollWidth <= document.documentElement.clientWidth;
      })).toBe(true);
    }
    const menuRows = () => nav.getByRole("link").evaluateAll(items => items.map(item => {
      const {x, y, width, height, right, bottom} = item.getBoundingClientRect();
      const range = document.createRange();
      range.selectNodeContents(item.querySelector(".nav-label"));
      const lines = [...range.getClientRects()].filter(line => line.width > 0);
      return {row: [x, y, width, height], lines: lines.length, fullyVisible: lines.every(line =>
        line.left >= x && line.right <= right && line.top >= y && line.bottom <= bottom)};
    }));
    for (const [dark, brandColor, navColor] of [[false, "rgb(48, 71, 148)", "rgb(212, 217, 237)"], [true, "rgb(180, 193, 255)", "rgb(221, 215, 210)"]]) {
      if ((await theme.getAttribute("aria-pressed")) !== String(dark)) await theme.click();
      await expect(theme).toHaveAttribute("aria-pressed", String(dark));
      await expect(theme.locator(dark ? ".theme-sun" : ".theme-moon")).toHaveCSS("display", "inline");
      await expect(theme.locator(dark ? ".theme-moon" : ".theme-sun")).toHaveCSS("display", "none");
      for (const width of [1024, 861, 1120, 1121, 1180, 1296, 1297, 1920]) {
        await page.setViewportSize({width, height: 768});
        await openSection(page, "connection");
        const rows = await menuRows();
        const header = await page.locator(".topbar").boundingBox();
        const group = await nav.locator("#nav-work").boundingBox();
        expect(group.y).toBe(header.y + header.height + 18);
        expect(rows[0].row[1]).toBe(group.y + group.height + 8);
        const points = rows.map(({row: [x, y, width, height]}) => ({x: x + width / 2, y: y + height - 4}));
        const verifyMenu = async state => {
          const hitLinks = await page.evaluate(points => points.map(({x, y}) =>
            document.elementFromPoint(x, y)?.closest("#sections a")?.pathname), points);
          expect(hitLinks, `${width}px, ${dark ? "dark" : "light"}, ${state}`).toEqual(links.map(([, href]) => href));
          const current = await menuRows();
          expect(current.map(({row}) => row)).toEqual(rows.map(({row}) => row));
          expect(current).toHaveLength(links.length);
          for (const {row, lines, fullyVisible} of current) {
            expect(row[0]).toBe(12);
            expect(row[2]).toBe(235 - 24);
            expect(row[3]).toBe(42);
            expect(lines).toBe(1);
            expect(fullyVisible).toBe(true);
          }
        };
        for (const index of [1, 2, 3, 4, 5, 0, 1]) {
          const [name, href] = links[index];
          await page.mouse.click(points[index].x, points[index].y);
          await expect(nav.getByRole("link", {name, exact: true})).toHaveAttribute("aria-current", "page");
          await expect(page.locator(`#${href.slice(1)} h1`)).toBeFocused();
          await verifyMenu(href);
          if (width === 1024 && href === "/epf") {
            await page.screenshot({path: testInfo.outputPath(`header-nav-1024-${dark ? "dark" : "light"}.png`)});
          }
        }
        if ([1024, 1180, 1920].includes(width)) {
          const workspace = page.locator(".workspace");
          await page.mouse.move(width - 30, 450);
          await page.mouse.wheel(0, 600);
          await expect.poll(() => workspace.evaluate(scroller => scroller.scrollTop)).toBeGreaterThan(30);
          await verifyMenu("scrolled connection");
          await page.mouse.click(points[3].x, points[3].y);
          await expect(page.locator("#epf-title")).toBeFocused();
          await expect.poll(() => workspace.evaluate(scroller => scroller.scrollTop)).toBe(0);
          await verifyMenu("short EPF");
          await page.mouse.click(points[1].x, points[1].y);
          await expect(page.locator("#settings-title")).toBeFocused();
          await verifyMenu("returned to connection");
          expect(await page.locator(".topbar").boundingBox()).toEqual(header);
        }
      }
      for (const width of [1180, 860, 390, 320]) {
        await page.setViewportSize({width, height: 900});
        await checkHeader();
        await expect(brand).toHaveCSS("color", brandColor);
        if (width === 1180) await expect(menu).toBeHidden();
        else {
          await expect(nav).toBeHidden();
          await menu.focus();
          await page.keyboard.press("Enter");
          await expect(menu).toHaveAttribute("aria-expanded", "true");
          await page.keyboard.press("Tab");
          await expect(theme).toBeFocused();
          await page.keyboard.press("Tab");
          await expect(nav.getByRole("link", {name: "Быстрый старт", exact: true})).toBeFocused();
          await checkHeader();
        }
        await expect(nav.getByRole("link")).toHaveCount(links.length);
        await page.mouse.move(0, 0);
        for (const [label, href] of links) {
          const link = nav.getByRole("link", {name: label, exact: true});
          await expect(link).toHaveAttribute("href", href);
          const icon = link.locator("svg");
          await expect(icon).toBeVisible();
          await expect(icon).toHaveAttribute("aria-hidden", "true");
          await expect(icon).toHaveAttribute("focusable", "false");
          await expect(icon).toHaveCSS("stroke", (await link.getAttribute("aria-current")) ? "rgb(255, 255, 255)" : navColor);
        }
        if (width === 1180 && !dark || width === 390 && dark) {
          await page.screenshot({path: testInfo.outputPath(`header-nav-${width}-${dark ? "dark" : "light"}.png`), fullPage: true});
        }
        if (width !== 1180) {
          await page.keyboard.press("Escape");
          await expect(menu).toBeFocused();
          await expect(nav).toBeHidden();
        }
      }
    }
    for (const [, href] of links) await openSection(page, href.slice(1));
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

function codeCleared(page) {
  return page.locator("#epf-code").evaluate(node => {
    const deadline = document.getElementById("epf-deadline");
    return node.textContent === "" && deadline.textContent === "" && !deadline.hasAttribute("datetime");
  });
}

test("keeps the header, scrollbar and footer aligned across screens", async ({page, browser}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(90_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-workspace-test-"));
  let editor;
  try {
    await page.emulateMedia({colorScheme: "light", reducedMotion: "reduce"});
    editor = await startEditor(home);
    await openEditor(page, editor.launcher);
    console.log(`Google Chrome ${browser.version()}`);
    const workspace = page.locator(".workspace");
    const observed = {};
    const measurements = [];
    const measure = () => page.evaluate(() => {
      const scroller = document.querySelector(".workspace");
      const section = document.querySelector("main > section:not([hidden])");
      const aside = section.querySelector(".screen-aside, .client-aside");
      const footer = scroller.querySelector(".version-footer");
      const box = selector => document.querySelector(selector).getBoundingClientRect().toJSON();
      return {header: box(".topbar"), frame: box(".topbar-inner"), scroller: box(".workspace"), main: box("main"),
        section: section.getBoundingClientRect().toJSON(), sectionId: section.id,
        sectionPadding: parseFloat(getComputedStyle(section).paddingLeft),
        startTask: section.querySelector(".b-task")?.getBoundingClientRect().toJSON(),
        heading: section.querySelector("h1").getBoundingClientRect().toJSON(), aside: aside?.getBoundingClientRect().toJSON(),
        rail: box(".sidebar"), firstNav: box("#sections a"), footer: box(".version-footer"), label: box(".version-footer > span"),
        link: box(".version-footer > a"), clientWidth: scroller.clientWidth, scrollWidth: scroller.scrollWidth,
        clientHeight: scroller.clientHeight, scrollHeight: scroller.scrollHeight, scrollTop: scroller.scrollTop,
        overflow: getComputedStyle(scroller).overflowY, gutter: getComputedStyle(scroller).scrollbarGutter,
        footerBorder: parseFloat(getComputedStyle(footer).borderTopWidth), footerFill: getComputedStyle(footer).backgroundColor,
        workFill: getComputedStyle(scroller).backgroundColor, windowScroll: scrollY, width: innerWidth, height: innerHeight};
    });
    const aligned = (actual, expected) => expect(Math.abs(actual - expected)).toBeLessThanOrEqual(1);
    function checkShell(layout, atEnd) {
      const {width, height} = layout;
      const hasRail = width > 860;
      const columnLeft = hasRail ? layout.rail.right : layout.scroller.left;
      const columnRight = layout.scroller.left + layout.clientWidth;
      const gap = width > 660 ? 24 : 16;
      expect(layout.header.top).toBe(0);
      expect(layout.header.right).toBe(width);
      expect(layout.scroller.top).toBe(layout.header.bottom);
      expect(layout.frame.left).toBe(0);
      expect(layout.frame.right).toBe(width);
      expect(layout.scroller.left).toBe(0);
      expect(layout.scroller.right).toBe(width);
      expect(layout.scroller.bottom).toBe(height);
      expect(layout.overflow).toBe("auto");
      expect(layout.gutter).toBe("stable");
      expect(layout.scroller.width - layout.clientWidth).toBe(10);
      expect(layout.scrollWidth).toBe(layout.clientWidth);
      expect(layout.windowScroll).toBe(0);
      aligned(layout.main.left + layout.main.width / 2, (columnLeft + columnRight) / 2);
      aligned(layout.main.width, columnRight - columnLeft);
      if (layout.sectionId === "start") {
        expect(layout.heading.left).toBeGreaterThan(layout.startTask.left);
        expect(layout.heading.right).toBeLessThan(layout.startTask.right);
      } else {
        aligned(layout.section.width, Math.min(848, layout.main.width));
        aligned(layout.heading.left, layout.section.left + layout.sectionPadding);
        if (layout.aside?.width) expect(layout.aside.right).toBeLessThanOrEqual(layout.section.right - layout.sectionPadding + 1);
      }
      aligned(layout.footer.left, columnLeft + gap);
      aligned(layout.footer.right, columnRight - gap);
      aligned(layout.label.left, columnLeft + gap);
      aligned(layout.link.left, columnLeft + gap);
      expect(layout.link.top).toBeGreaterThanOrEqual(layout.label.bottom);
      expect(layout.footerBorder).toBeGreaterThan(0);
      expect(layout.footerFill).toBe("rgba(0, 0, 0, 0)");
      if (hasRail) {
        expect(layout.rail.left).toBe(0);
        expect(layout.rail.width).toBe(235);
        expect(layout.firstNav.top).toBeGreaterThanOrEqual(layout.scroller.top);
        expect(layout.firstNav.bottom).toBeLessThanOrEqual(height);
        aligned(layout.rail.bottom, layout.footer.bottom);
        aligned(layout.rail.top + layout.scrollTop, layout.header.bottom);
      } else {
        expect(layout.rail.width).toBe(0);
      }
      if (atEnd) {
        aligned(layout.scrollTop, layout.scrollHeight - layout.clientHeight);
        aligned(layout.footer.bottom, height);
      }
    }
    for (const dark of [false, true]) {
      await page.emulateMedia({colorScheme: dark ? "dark" : "light"});
      await expect(page.locator("html")).toHaveAttribute("data-theme", dark ? "dark" : "light");
      for (const [width, height, capture] of [
        [1920, 1080, true], [2560, 1440, true], [1024, 768, true], [390, 844, true],
        [1920, 900, false], [1180, 900, false], [780, 900, false], [390, 900, false], [1180, 900, false],
      ]) {
        await page.setViewportSize({width, height});
        const sections = capture ? ["start", "epf", "service", "connection", "dump", "clients"] : ["epf", "service", "connection"];
        for (const id of sections) {
          await openSection(page, id);
          await workspace.evaluate(node => { node.scrollTop = 0; });
          const start = await measure();
          checkShell(start, false);
          if (id === "epf" && width >= 1180) aligned(start.scrollHeight, start.clientHeight);
          if (capture) await page.screenshot({path: testInfo.outputPath(`workspace-${width}x${height}-${dark ? "dark" : "light"}-${id}.png`)});
          if (start.scrollHeight > start.clientHeight + 1) {
            await page.mouse.move(width - 30, 450);
            await page.mouse.wheel(0, 1200);
            await expect.poll(() => workspace.evaluate(node => node.scrollTop)).toBeGreaterThan(0);
          }
          await workspace.evaluate(node => { node.scrollTop = node.scrollHeight; });
          const layout = await measure();
          checkShell(layout, true);
          const horizontal = [layout.main.left, layout.main.width, layout.clientWidth];
          expect(horizontal).toEqual([start.main.left, start.main.width, start.clientWidth]);
          if (observed[width]) expect(horizontal).toEqual(observed[width]);
          else observed[width] = horizontal;
          measurements.push({section: id, theme: dark ? "dark" : "light", start, end: layout});
          if (width === 390 && id === "service") {
            const menu = page.locator("#menu");
            await menu.click();
            await expect(menu).toHaveAttribute("aria-expanded", "true");
            expect(await page.locator("#sections a").evaluateAll(links => links.every(link => {
              const bounds = link.getBoundingClientRect();
              return bounds.top >= document.querySelector(".topbar").getBoundingClientRect().bottom && bounds.bottom <= innerHeight;
            }))).toBe(true);
            await page.keyboard.press("Escape");
            await expect(menu).toBeFocused();
          }
        }
      }
    }
    await openSection(page, "epf");
    await openSection(page, "service");
    await page.goBack();
    await expect(page.locator("#epf-title")).toBeFocused();
    await page.goForward();
    await expect(page.locator("#service-title")).toBeFocused();

    await page.setViewportSize({width: 2321, height: 1137});
    await openSection(page, "connection");
    await page.locator("#name").fill("Учебная база");
    await page.locator("#base").fill("http://127.0.0.1:1/test/hs/mcp-1c");
    await page.locator("#no-password").check();
    await save(page);
    await expect(page.locator("#connection-history")).toBeVisible();
    await openSection(page, "epf");
    await clickSourceAction(page.locator("#epf-toggle"));
    await expect(page.locator("#epf-availability")).toHaveText("Ожидает подключения из 1С");
    await openSection(page, "connection");
    await expect(page.locator("#connection-saved [data-profile-name]")).toBeVisible();
    await workspace.evaluate(node => { node.scrollTop = 0; });
    const screenshotLayout = await measure();
    checkShell(screenshotLayout, false);
    measurements.push({section: "connection", theme: "dark", savedProfile: true, start: screenshotLayout});
    await page.screenshot({path: testInfo.outputPath("workspace-2321x1137-dark-connection-saved.png")});

    await page.setViewportSize({width: 1366, height: 768});
    await workspace.evaluate(node => { node.scrollTop = 0; });
    await expect(page.locator("#settings > .actions")).toBeInViewport({ratio: 1});
    const advanced = page.locator("#connection-advanced > summary");
    const closed = await measure();
    await advanced.focus();
    await page.keyboard.press("Enter");
    await page.keyboard.press("Tab");
    await expect(page.locator("#timeout")).toBeFocused();
    const expanded = await measure();
    expect([expanded.frame.left, expanded.frame.right, expanded.main.left, expanded.main.width, expanded.clientWidth])
      .toEqual([closed.frame.left, closed.frame.right, closed.main.left, closed.main.width, closed.clientWidth]);
    measurements.push({section: "connection", theme: "dark", details: true, closed, expanded});
    await writeFile(testInfo.outputPath("shell-layout.json"), JSON.stringify(measurements, null, 2));
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("keep controls accessible and animate client disclosures", async ({page, browser}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-controls-test-"));
  let editor;
  try {
    editor = await startEditor(home);
    await page.emulateMedia({colorScheme: "light", reducedMotion: "no-preference"});
    try {
      await openEditor(page, editor.launcher);
    } catch (error) {
      const state = await page.evaluate(() => ({protocol: location.protocol, ready: document.readyState,
        hasForm: !!document.querySelector("#settings"), hasMain: !!document.querySelector("main")})).catch(() => ({}));
      console.log("Editor startup", JSON.stringify({...state, exitCode: editor.app.exitCode, signal: editor.app.signalCode}));
      throw error;
    }
    console.log(`Google Chrome ${browser.version()}`);
    const theme = page.getByRole("button", {name: "Тёмная тема"});
    await expect(theme).toHaveAttribute("title", "Тёмная тема");
    expect((await theme.textContent()).trim()).toBe("");
    await page.emulateMedia({colorScheme: "dark"});
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await page.emulateMedia({colorScheme: "light"});
    await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
    await theme.focus();
    await expect(theme).toHaveCSS("outline-style", "solid");
    await page.keyboard.press("Space");
    await expect(theme).toHaveAttribute("aria-pressed", "true");
    const toasts = page.locator("#action-toasts .action-toast");
    expect(await toasts.count()).toBe(0);
    await page.emulateMedia({colorScheme: "light"});
    await page.reload();
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await expect(theme).toHaveAttribute("aria-pressed", "true");

    const noPassword = page.getByRole("switch", {name: "Подключаться без пароля"});
    const marketplace = page.getByRole("switch", {name: "Разрешить плагинам Codex и Claude Code использовать это подключение"});
    const password = page.getByLabel("Пароль", {exact: true});
    await expect(noPassword).toHaveAttribute("name", "no-password");
    await expect(marketplace).toHaveAttribute("name", "use-in-marketplace");
    await password.fill("учебный пароль");
    await noPassword.focus();
    await page.keyboard.press("Space");
    await expect(noPassword).toBeChecked();
    await expect(password).toHaveValue("");
    await expect(password).toBeDisabled();
    await expect(page.locator("#password-hint")).toBeHidden();
    expect(await password.evaluate(node => new FormData(node.form).has(node.name))).toBe(false);
    await page.keyboard.press("Space");
    await expect(noPassword).not.toBeChecked();
    await expect(password).toBeEnabled();
    await expect(page.locator("#password-hint")).toBeHidden();
    await password.fill("учебный пароль");
    await marketplace.check();
    await expect(marketplace).toBeChecked();
    await marketplace.uncheck();

    await page.evaluate(() => {
      const editor = document.createElement("textarea");
      editor.id = "scroll-fixture";
      editor.style.cssText = "position:fixed;left:-9999px;width:80px;height:40px";
      editor.value = Array(30).fill("Учебная строка").join("\n");
      document.body.append(editor);
    });
    for (const [dark, thumb, hovered, normalToken, hoverToken] of [
      [false, "rgb(128, 140, 167)", "rgb(84, 94, 126)", "#808ca7", "#545e7e"],
      [true, "rgb(141, 130, 121)", "rgb(194, 186, 175)", "#8d8279", "#c2baaf"],
    ]) {
      if ((await theme.getAttribute("aria-pressed")) !== String(dark)) {
        await theme.focus();
        await page.keyboard.press("Enter");
      }
      await expect(theme).toHaveAttribute("aria-pressed", String(dark));
      expect(await toasts.count()).toBe(0);
      for (const width of [1180, 390]) {
        await page.setViewportSize({width, height: 900});
        const themeBox = await theme.boundingBox();
        expect(themeBox.width).toBeGreaterThanOrEqual(40);
        expect(themeBox.height).toBeGreaterThanOrEqual(40);
        const boxes = await Promise.all([noPassword, marketplace].map(box => box.boundingBox()));
        expect(boxes.map(box => [box.width, box.height])).toEqual([[33, 20], [33, 20]]);
        const caption = await page.locator("#connection-marketplace .label-text").boundingBox();
        expect((await page.locator(".plugin-note").boundingBox()).x).toBeCloseTo(caption.x, 0);
        for (const box of [noPassword, marketplace]) await expect(box).toHaveCSS("flex-shrink", "0");
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);
        await page.mouse.move(0, 0);
        const scrollbar = await page.evaluate(() => {
          const sample = element => ({
            thumb: getComputedStyle(element, "::-webkit-scrollbar-thumb").backgroundColor,
            width: getComputedStyle(element, "::-webkit-scrollbar").width,
            standardWidth: getComputedStyle(element).scrollbarWidth,
          });
          const editor = document.querySelector("#scroll-fixture");
          editor.scrollTop = editor.scrollHeight;
          return {workspace: sample(document.querySelector(".workspace")), editor: sample(editor), moved: editor.scrollTop > 0,
            normal: getComputedStyle(document.documentElement).getPropertyValue("--scroll-thumb").trim(),
            hover: getComputedStyle(document.documentElement).getPropertyValue("--scroll-thumb-hover").trim(),
            canvas: getComputedStyle(document.body).backgroundColor, surface: getComputedStyle(document.querySelector(".card")).backgroundColor};
        });
        for (const target of [scrollbar.workspace, scrollbar.editor]) {
          expect([thumb, hovered]).toContain(target.thumb);
          expect(target.width).toBe("10px");
          expect(target.standardWidth).toBe("auto");
        }
        expect(scrollbar.normal).toBe(normalToken);
        expect(scrollbar.hover).toBe(hoverToken);
        expect(scrollbar.moved).toBe(true);
        for (const background of [scrollbar.canvas, scrollbar.surface]) {
          expect(contrast(thumb, background)).toBeGreaterThanOrEqual(3);
          expect(contrast(scrollbar.hover, background)).toBeGreaterThanOrEqual(contrast(thumb, background));
        }
        await page.screenshot({path: testInfo.outputPath(`controls-${width}-${dark ? "dark" : "light"}.png`), fullPage: true});
      }
    }

    await page.getByLabel("Название подключения").fill("Учебная база");
    await page.getByLabel("Адрес сервиса 1С").fill("http://127.0.0.1:1/1c/hs/mcp-1c");
    await noPassword.check();
    let resume;
    const held = new Promise(resolve => { resume = resolve; });
    await page.route("**/save", async route => { await held; await route.continue(); }, {times: 1});
    try {
      await save(page);
      await expect(noPassword).toBeDisabled();
      await expect(marketplace).toBeDisabled();
      await noPassword.locator("..").click({force: true});
      await expect(noPassword).toBeChecked();
    } finally {
      resume();
    }
    await expect(noPassword).toBeEnabled();

    await page.setViewportSize({width: 1180, height: 900});
    await openSection(page, "clients");
    await expandClient(page.locator('[data-client="codex"]'));
    const codex = page.locator('[data-client="codex"]');
    await codex.getByRole("button", {name: "Проверить запись"}).click();
    const manual = codex.locator("[data-manual]");
    await expect(manual).toBeVisible();
    // The check result becomes visible before its panel reaches full height.
    await codex.evaluate(row => Promise.allSettled(row.getAnimations({subtree: true}).map(a => a.finished)));
    const activity = page.locator(".service-instructions");
    // Measure the content height while the compact list overflows the viewport.
    await page.setViewportSize({width: 1180, height: 480});
    const rootLayout = () => page.evaluate(() => {
      const scroller = document.querySelector(".workspace");
      const {x, width} = document.querySelector("#clients").getBoundingClientRect();
      return {scrollable: scroller.scrollHeight > scroller.clientHeight, gutter: getComputedStyle(scroller).scrollbarGutter, x, width};
    });
    const height = await page.evaluate(() => document.querySelector(".workspace").scrollHeight + document.querySelector(".topbar").offsetHeight);
    // The top inset grows from 26 to 58 px as the viewport gets taller.
    await page.setViewportSize({width: 1180, height: height + 32});
    const collapsed = await rootLayout();
    expect(collapsed.scrollable).toBe(false);
    expect(collapsed.gutter).toBe("stable");
    await activity.locator("summary").focus();
    await page.keyboard.press("Enter");
    await expect(activity.locator("summary")).toBeFocused();
    await expect(activity.locator("summary")).toHaveCSS("outline-style", "solid");
    await expect.poll(async () => (await rootLayout()).scrollable).toBe(true);
    expect(await rootLayout()).toEqual({...collapsed, scrollable: true});
    await page.keyboard.press("Space");
    await expect.poll(rootLayout).toEqual(collapsed);
    await page.setViewportSize({width: 1180, height: 900});
    async function measure(details) {
      return details.evaluate(async node => {
        const summary = node.querySelector("summary");
        const style = getComputedStyle(node);
        const border = parseFloat(style.borderBlockStartWidth) + parseFloat(style.borderBlockEndWidth);
        const size = () => node.getBoundingClientRect().height - summary.getBoundingClientRect().height - border;
        const angle = () => {
          const matrix = new DOMMatrixReadOnly(getComputedStyle(summary, "::before").transform);
          return Math.atan2(matrix.b, matrix.a) * 180 / Math.PI;
        };
        const before = {size: size(), angle: angle()};
        summary.click();
        const started = performance.now(), samples = [];
        while (performance.now() - started < 320) {
          await new Promise(requestAnimationFrame);
          samples.push({size: size(), angle: angle()});
        }
        return {before, samples};
      });
    }
    for (const [name, details] of [["manual", manual], ["common", activity]]) {
      await expect(details).not.toHaveAttribute("open", "");
      const opening = await measure(details);
      const expanded = opening.samples.at(-1).size;
      expect(opening.before.size).toBeLessThan(1);
      expect(expanded).toBeGreaterThan(1);
      expect(opening.samples.some(({size}) => size > 1 && size < expanded - 1)).toBe(true);
      expect(opening.before.angle).toBeCloseTo(-45, 0);
      expect(opening.samples.at(-1).angle).toBeCloseTo(45, 0);
      expect(opening.samples.some(({angle}) => angle > -44 && angle < 44)).toBe(true);
      const closing = await measure(details);
      expect(closing.before.size).toBeGreaterThan(1);
      expect(closing.samples.at(-1).size).toBeLessThan(1);
      expect(closing.samples.some(({size}) => size > 1 && size < closing.before.size - 1)).toBe(true);
      expect(closing.before.angle).toBeCloseTo(45, 0);
      expect(closing.samples.at(-1).angle).toBeCloseTo(-45, 0);
      expect(closing.samples.some(({angle}) => angle > -44 && angle < 44)).toBe(true);
      const angles = result => [result.before.angle,
        result.samples.find(({angle}) => angle > -44 && angle < 44).angle,
        result.samples.at(-1).angle].map(value => Number(value.toFixed(1)));
      console.log(`chevron ${name}`, JSON.stringify({opening: angles(opening), closing: angles(closing)}));
      await details.evaluate(async node => {
        const summary = node.querySelector("summary");
        summary.click();
        await new Promise(resolve => setTimeout(resolve, 45));
        summary.click();
        await new Promise(resolve => setTimeout(resolve, 45));
        summary.click();
      });
      await expect(details).toHaveAttribute("open", "");
      await expect(details.locator(name === "manual" ? "pre" : "p:visible").first()).toBeVisible();
      await details.locator("summary").click();
      await expect(details).not.toHaveAttribute("open", "");
    }

    await page.emulateMedia({reducedMotion: "reduce"});
    for (const [name, details] of [["manual", manual], ["common", activity]]) {
      const summary = details.locator("summary");
      const chevron = () => summary.evaluate(node => {
        const style = getComputedStyle(node, "::before");
        const matrix = new DOMMatrixReadOnly(style.transform);
        return {angle: Math.atan2(matrix.b, matrix.a) * 180 / Math.PI, duration: style.transitionDuration};
      });
      await summary.focus();
      await page.keyboard.press("Enter");
      await expect(details).toHaveAttribute("open", "");
      const openedChevron = await chevron();
      expect(openedChevron.duration).toBe("0s");
      expect(openedChevron.angle).toBeCloseTo(45, 0);
      await expect(details.locator(name === "manual" ? "pre" : "p:visible").first()).toBeVisible();
      expect(await details.evaluate(node =>
        node.getBoundingClientRect().height - node.querySelector("summary").getBoundingClientRect().height)).toBeGreaterThan(2);
      await page.keyboard.press("Space");
      await expect(details).not.toHaveAttribute("open", "");
      const closedChevron = await chevron();
      expect(closedChevron.duration).toBe("0s");
      expect(closedChevron.angle).toBeCloseTo(-45, 0);
      console.log(`chevron ${name} reduced open ${openedChevron.angle.toFixed(1)} close ${closedChevron.angle.toFixed(1)} duration ${closedChevron.duration}`);
      await expect.poll(() => details.evaluate(node =>
        node.getBoundingClientRect().height - node.querySelector("summary").getBoundingClientRect().height),
      {timeout: 1000}).toBeLessThanOrEqual(2);
    }
    await page.setViewportSize({width: 1180, height: 360});
    await expect.poll(() => page.locator(".workspace").evaluate(node => node.scrollHeight - node.clientHeight)).toBeGreaterThan(0);
    await page.locator("#clients-title").focus();
    await page.keyboard.press("End");
    await expect.poll(() => page.locator(".workspace").evaluate(node => node.scrollTop)).toBeGreaterThan(0);
    await page.setViewportSize({width: 390, height: 760});
    await expect(page.locator("#source-status")).toBeInViewport({ratio: 1});
    await expect(page.locator("#menu")).toHaveAttribute("aria-expanded", "false");
    await expect.poll(() => page.locator(".topbar").evaluate(node => node.getBoundingClientRect().top)).toBe(0);
    await activity.locator("summary").focus();
    await page.keyboard.press("Tab");
    await expect(page.locator("#stdio-export > summary")).toBeFocused();
    const codexDisclosure = codex.locator(".client-toggle");
    await codexDisclosure.focus();
    await expect(codexDisclosure).toBeFocused();
    await page.keyboard.press("Tab");
    const firstClient = page.locator("#client-codex");
    await expect(firstClient).toBeFocused();
    expect(await firstClient.evaluate(node =>
      node.getBoundingClientRect().top >= document.querySelector(".topbar").getBoundingClientRect().bottom)).toBe(true);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("disclosure arrows follow the first line across service and nested settings", async ({page}, testInfo) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-disclosure-arrows-"));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.emulateMedia({reducedMotion: "reduce"});
    await page.getByLabel("Название подключения").fill("Учебное подключение");
    await page.getByLabel("Адрес сервиса 1С").fill("http://127.0.0.1:1/training/hs/mcp-1c");
    await page.getByRole("switch", {name: "Подключаться без пароля"}).check();
    await save(page);
    for (const theme of ["light", "dark"]) {
      await page.emulateMedia({colorScheme: theme});
      await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
      const clientCards = page.locator("#clients .client.disclosure");
      const common = {};
      for (const [section, selector, name, width] of [
        ["connection", "#connection-advanced > summary", "common", 1440],
        ["service", "#saved-settings .profile-parameters > summary", "service", 1440],
        ["service", "#diagnostics-title", "journal", 1440],
        ["service", "#diagnostics-technical > summary", "technical", 320],
        ["dump", "#project-designer-options > summary", "nested", 320],
        ["clients", '#clients [data-client="codex"] > summary', "client-codex", 1180],
        ["clients", '#clients [data-client="claude"] > summary', "client-claude", 390],
      ]) {
        await page.setViewportSize({width, height: 900});
        await openSection(page, section);
        if (name === "technical") await page.locator("#diagnostics-title").click();
        if (name === "nested" && await page.locator("#project-options").getAttribute("open") === null) {
          await page.locator("#project-options > summary").click();
        }
        const summary = page.locator(selector);
        const client = name.startsWith("client-");
        let closedHeader;
        await summary.focus();
        if (await summary.locator("..").getAttribute("open") !== null) await page.keyboard.press("Space");
        if (client) {
          await page.keyboard.press("Tab");
          await page.keyboard.press("Shift+Tab");
        }
        for (const state of ["closed", "open"]) {
          if (state === "open") await page.keyboard.press("Enter");
          await expect(summary).toBeFocused();
          if (client) await expect(summary).toHaveCSS("outline-style", "solid");
          const header = await summary.evaluate(node => {
            const card = node.parentElement;
            const label = node.getBoundingClientRect();
            const frame = card.getBoundingClientRect();
            const border = getComputedStyle(card);
            const style = getComputedStyle(node);
            return {
              appearance: [style.fontSize, style.fontWeight, style.padding, style.gap, style.color, style.backgroundColor,
                border.borderWidth, getComputedStyle(node, "::before").marginBlockStart],
              geometry: [label.top - frame.top, label.left - frame.left, frame.right - label.right, label.height],
              closedEdge: frame.bottom - label.bottom,
              borderEnd: parseFloat(border.borderBlockEndWidth),
              divider: getComputedStyle(node).boxShadow,
              line: border.borderBlockEndColor + " 0px 1px 0px 0px",
            };
          });
          if (name === "common") common[state] = header.appearance;
          if (section === "service") expect.soft(header.appearance, `${name} ${theme} ${state}`).toEqual(common[state]);
          expect.soft(header.divider, `${name} ${theme} ${state} divider`).toBe(client && state === "open" ? header.line : "none");
          if (client && state === "closed") {
            closedHeader = header.geometry;
            expect(header.closedEdge).toBeCloseTo(header.borderEnd);
          } else if (client) {
            expect(header.geometry).toEqual(closedHeader);
          }
          const png = await summary.screenshot({path: testInfo.outputPath(name + "-" + theme + "-" + state + ".png"), scale: "css"});
          const placement = await summary.evaluate(async (label, bytes) => {
            const image = await createImageBitmap(new Blob([Uint8Array.from(bytes)], {type: "image/png"}));
            const canvas = new OffscreenCanvas(image.width, image.height).getContext("2d");
            canvas.drawImage(image, 0, 0);
            const pixels = canvas.getImageData(0, 0, image.width, image.height).data;
            const range = document.createRange();
            range.selectNodeContents(label.querySelector(".client-name") || label);
            const lines = range.getClientRects(), line = lines[0], box = label.getBoundingClientRect();
            const style = getComputedStyle(label), ink = style.color.match(/\d+/g).map(Number);
            const start = Math.ceil(line.left - box.left);
            const arrowInk = getComputedStyle(label, "::before").color.match(/\d+/g).map(Number);
            const center = (left, right, color) => {
              const rows = [];
              for (let y = Math.floor(line.top - box.top); y < Math.ceil(line.bottom - box.top); y++) {
                for (let x = left; x < right; x++) {
                  const i = 4 * (y * image.width + x);
                  if (color.reduce((distance, channel, c) => distance + Math.abs(channel - pixels[i + c]), 0) <= 135) {
                    rows.push(y);
                    break;
                  }
                }
              }
              return (rows[0] + rows.at(-1)) / 2;
            };
            const arrow = center(Math.max(0, parseFloat(style.paddingLeft) - 2), start - 2, arrowInk);
            const text = center(start, Math.ceil(line.right - box.left), ink);
            return {offset: arrow - text, wrapped: lines.length > 1, open: label.parentElement.open};
          }, [...png]);
          expect(placement.open).toBe(state === "open");
          expect(placement.wrapped).toBe(name === "nested");
          expect.soft(Math.abs(placement.offset), name + " " + theme + " " + state).toBeLessThanOrEqual(1.5);
        }
        await page.keyboard.press("Space");
        await expect(summary.locator("..")).not.toHaveAttribute("open", "");
      }
      await page.setViewportSize({width: theme === "light" ? 1180 : 390, height: 900});
      for (const card of await clientCards.all()) await expandClient(card);
      await expect(page.locator("#clients .client.disclosure[open]")).toHaveCount(2);
      for (const card of await clientCards.all()) {
        const color = await card.evaluate(node => getComputedStyle(node).borderBlockEndColor);
        const summary = card.locator(":scope > summary");
        expect.soft(await summary.evaluate(node => getComputedStyle(node).boxShadow),
          `${theme} divider with both clients open`).toBe(color + " 0px 1px 0px 0px");
      }
      await page.locator(".workspace").evaluate(node => { node.scrollTop = 0; });
      await page.mouse.move(0, 0);
      await page.screenshot({path: testInfo.outputPath(`client-dividers-${theme === "light" ? "1180-light" : "390-dark"}.png`)});
      for (const summary of await page.locator("#clients .client-toggle").all()) await summary.click();
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

async function expectSelectChevron(control, open, animated) {
  const direction = open ? -1 : 1;
  await expect.poll(() => control.evaluate(node => {
    const css = getComputedStyle(node, node.matches("select") ? "::picker-icon" : "::after");
    const matrix = new DOMMatrixReadOnly(css.transform === "none" ? undefined : css.transform);
    return [css.content, css.borderRightStyle, css.borderBottomStyle, Math.round(matrix.a * 10),
      Math.round(matrix.b * 10), css.transitionDuration];
  })).toEqual(['""', "solid", "solid", 7, direction * 7, animated ? "0.2s" : "0s"]);
}

async function expectStableDumpChoice(select, confirm) {
  const frames = await select.evaluateHandle(node => {
    const panel = document.getElementById(`${node.id}-choices`);
    const http = node.querySelector('option[value="http"]');
    const row = panel ? panel.children[http.index] : http;
    function measure() {
      const style = panel ? getComputedStyle(panel) : getComputedStyle(node, "::picker(select)");
      return {opacity: Number(style.opacity), menu: parseFloat(style.height), row: row.getBoundingClientRect().height};
    }
    const frames = {open: measure()};
    node.addEventListener("change", () => requestAnimationFrame(() => { frames.closing = measure(); }), {once: true});
    return frames;
  });
  await confirm();
  await expect(select).toHaveValue("http");
  await select.page().waitForFunction(samples => samples.closing, frames);
  const {open, closing} = await frames.jsonValue();
  await frames.dispose();
  expect(closing.opacity).toBeGreaterThan(0);
  expect(Math.abs(closing.row - open.row)).toBeLessThan(1);
  expect(Math.abs(closing.menu - open.menu)).toBeLessThan(1);
}

test("select menus open gently and generated stdio stays readable", async ({page}, testInfo) => {
  test.setTimeout(75_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-select-stdio-"));
  const fixture = createServer((request, response) => response.writeHead(503).end());
  let editor;
  try {
    fixture.listen(0, "127.0.0.1");
    await once(fixture, "listening");
    await writeFile(join(home, ".claude.json"), "{}\n", {mode: 0o600});
    editor = await startEditor(home, {CLAUDE_CONFIG_DIR: "", MCP_1C_BASE_URL: "", MCP_1C_CACHE_DIR: join(home, "cache")});
    await openEditor(page, editor.launcher, editor.app);
    await page.locator("#name").fill("Учебное подключение");
    await page.locator("#base").fill(`http://127.0.0.1:${fixture.address().port}/fixture/hs/mcp`);
    await page.locator("#user").fill("fixture");
    await page.locator("#password").fill("synthetic-password");
    await page.getByRole("button", {name: "Только сохранить", exact: true}).click();
    await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
    const theme = page.locator("#theme");
    await page.emulateMedia({reducedMotion: "no-preference"});
    for (const dark of [false, true]) {
      if ((await theme.getAttribute("aria-pressed")) !== String(dark)) await theme.click();
      for (const [width, height] of [[1920, 1080], [2560, 1440], [390, 844]]) {
        await page.setViewportSize({width, height});
        await openSection(page, "dump");
        const select = page.locator("#dump-mode");
        const original = await select.inputValue();
        const originalWidth = (await select.boundingBox()).width;
        await expectSelectChevron(select, false, true);
        await select.evaluate(node => {
          window.pickerSamples = [];
          function sample() {
            if (node.matches(":open")) {
              const style = getComputedStyle(node, "::picker(select)");
              const {a, b} = new DOMMatrixReadOnly(getComputedStyle(node, "::picker-icon").transform);
              window.pickerSamples.push({opacity: Number(style.opacity), width: parseFloat(style.width), turning: Math.abs(a - Math.SQRT1_2) < .001 && Math.abs(b) < .5});
            }
            window.pickerFrame = requestAnimationFrame(sample);
          }
          window.pickerFrame = requestAnimationFrame(sample);
        });
        await select.click();
        await expect(page.locator("#dump-mode:open")).toBeVisible();
        await page.waitForFunction(() => window.pickerSamples.some(sample => sample.opacity > 0 && sample.opacity < .95));
        await page.waitForFunction(() => window.pickerSamples.some(sample => sample.opacity === 1));
        await expectSelectChevron(select, true, true);
        const bounds = await select.evaluate(node => {
          cancelAnimationFrame(window.pickerFrame);
          const widths = window.pickerSamples.map(sample => sample.width);
          return {widths, turned: window.pickerSamples.some(sample => sample.turning), options: [...node.options].map(option => {
            const box = option.getBoundingClientRect();
            return {left: box.left, right: box.right, top: box.top, bottom: box.bottom};
          }), viewport: {width: innerWidth, height: innerHeight}};
        });
        expect(bounds.turned).toBe(true);
        expect(Math.max(...bounds.widths) - Math.min(...bounds.widths)).toBeLessThan(1);
        const field = await select.boundingBox();
        const above = field.y - bounds.options.at(-1).bottom;
        const below = bounds.options[0].top - field.y - field.height;
        // The menu has a 1px border and 4px of padding before the first item.
        expect(Math.abs(Math.max(above, below) - 5 - 4)).toBeLessThanOrEqual(1);
        expect(field.width).toBeLessThanOrEqual(288);
        expect(field.height).toBe(width === 390 ? 44 : 40);
        expect(Math.abs((await select.boundingBox()).width - originalWidth)).toBeLessThan(1);
        for (const box of bounds.options) {
          expect(box.left).toBeGreaterThanOrEqual(0);
          expect(box.right).toBeLessThanOrEqual(bounds.viewport.width);
          expect(box.top).toBeGreaterThanOrEqual(0);
          expect(box.bottom).toBeLessThanOrEqual(bounds.viewport.height);
        }
        if ((width === 1920 && !dark) || (width === 390 && dark))
          await page.screenshot({path: testInfo.outputPath(`select-${width}-${dark ? "dark" : "light"}.png`)});
        await select.evaluate(node => {
          window.closingSamples = [];
          window.closingTurn = false;
          function sample() {
            if (!node.matches(":open")) {
              const {a, b} = new DOMMatrixReadOnly(getComputedStyle(node, "::picker-icon").transform);
              window.closingTurn ||= Math.abs(a - Math.SQRT1_2) < .001 && Math.abs(b) < .5;
              window.closingSamples.push(Number(getComputedStyle(node, "::picker(select)").opacity));
            }
            if (!window.closingSamples.includes(0)) requestAnimationFrame(sample);
          }
          requestAnimationFrame(sample);
        });
        await page.keyboard.press("Escape");
        await page.waitForFunction(() => window.closingSamples.includes(0));
        expect(await page.evaluate(() => window.closingSamples.some(n => n > 0 && n < 1))).toBe(true);
        expect(await page.evaluate(() => window.closingTurn)).toBe(true);
        await expectSelectChevron(select, false, true);
        await expect(select).toBeFocused();
        await expect(select).toHaveValue(original);
      }
    }

    const select = page.locator("#dump-mode");
    await select.focus();
    await page.keyboard.press("ArrowDown");
    await expect(page.locator("#dump-mode:open")).toBeVisible();
    await page.keyboard.press("ArrowDown");
    await expect(page.locator("#dump-mode option:focus")).toHaveText("Выгрузка и подключение по HTTP");
    await expect(page.locator("#dump-mode option:focus")).toHaveCSS("outline-style", "solid");
    await expect(page.locator("#dump-mode option:checked")).toHaveText("Только выгрузка");
    await page.keyboard.press("Escape");
    await expect(select).toBeFocused();
    await expect(select).toHaveValue("offline");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowDown");
    await expectSelectChevron(select, true, true);
    await expectStableDumpChoice(select, () => page.keyboard.press("Enter"));
    await page.emulateMedia({reducedMotion: "reduce"});
    await select.click();
    await expect(page.locator("#dump-mode:open")).toBeVisible();
    expect(await select.evaluate(node => {
      const style = getComputedStyle(node, "::picker(select)");
      return [style.opacity, style.transitionDuration];
    })).toEqual(["1", "0s"]);
    await expectSelectChevron(select, true, false);
    await page.keyboard.press("Escape");
    await expectSelectChevron(select, false, false);
    await expect(select).toBeFocused();
    await expect(select).toHaveValue("http");
    await page.emulateMedia({forcedColors: "active"});
    await expect(select).toHaveCSS("appearance", "auto");
    await page.emulateMedia({forcedColors: "none"});

    await openSection(page, "clients");
    await page.locator("#stdio-export summary").click();
    await expect(page.locator("#stdio-name")).toBeEnabled();
    await page.getByLabel("Формат записи stdio", {exact: true}).selectOption("claude");
    await page.getByRole("button", {name: "Подготовить запись stdio"}).click();
    const output = page.getByLabel("Готовая запись");
    await expect(output).toBeVisible();
    await expect(output).toHaveAttribute("readonly", "");
    for (const [width, height] of [[1920, 1080], [390, 844]]) {
      await page.setViewportSize({width, height});
      const sizes = await output.evaluate(node => {
        const box = node.getBoundingClientRect();
        const parent = node.parentElement.getBoundingClientRect();
        const style = getComputedStyle(node);
        return {width: box.width, parentWidth: parent.width, height: box.height,
          visibleRows: (node.clientHeight - parseFloat(style.paddingTop) - parseFloat(style.paddingBottom)) / parseFloat(style.lineHeight),
          resize: style.resize, clientWidth: node.clientWidth, scrollWidth: node.scrollWidth};
      });
      expect(Math.abs(sizes.width - sizes.parentWidth)).toBeLessThan(1);
      expect(sizes.height).toBeGreaterThanOrEqual(200);
      expect(await page.locator(".workspace").evaluate(node => node.scrollWidth)).toBeLessThanOrEqual(width);
      expect(sizes.visibleRows).toBeGreaterThanOrEqual(9);
      expect(sizes.resize).toBe("vertical");
      await output.scrollIntoViewIfNeeded();
      await expect(page.getByRole("button", {name: "Скопировать запись stdio"})).toBeInViewport();
      await page.screenshot({path: testInfo.outputPath(`stdio-${width}.png`)});
      await expectCaptionHits(page, "#stdio-config");
    }
    const value = await output.inputValue();
    const parsed = JSON.parse(value);
    expect(value).toBe(JSON.stringify(parsed, null, 2));
    expect(parsed.mcpServers["1c-stdio"].args.slice(0, 3)).toEqual(["--stdio", "--no-mcp-env", "--profile"]);
    await output.focus();
    await page.keyboard.press(process.platform === "darwin" ? "Meta+A" : "Control+A");
    expect(await output.evaluate(node => [node.selectionStart, node.selectionEnd])).toEqual([0, value.length]);
    await page.keyboard.type("x");
    await expect(output).toHaveValue(value);
    await page.evaluate(() => {
      Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
        writeText: async text => { window.copiedStdio = text; },
      }});
    });
    await page.getByRole("button", {name: "Скопировать запись stdio"}).click();
    const copied = await page.evaluate(() => window.copiedStdio);
    expect(copied).toBe(value);
    expect(JSON.parse(copied)).toEqual(parsed);
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
      writeText: async () => { throw new Error("test clipboard denied"); },
    }}));
    await page.getByRole("button", {name: "Скопировать запись stdio"}).click();
    await expect(page.locator("#stdio-copy-status")).toHaveText("Скопируйте запись stdio с клавиатуры.");
    expect(await output.evaluate(node => [node.selectionStart, node.selectionEnd])).toEqual([0, value.length]);
    await page.setViewportSize({width: 480, height: 844});
    const stdio = page.locator("#stdio-export");
    const summary = stdio.locator(":scope > summary");
    await output.scrollIntoViewIfNeeded();
    await output.evaluate(node => node.setSelectionRange(node.value.length - 1, node.value.length));
    const geometry = () => summary.evaluate(node => {
      const workspace = node.closest(".workspace");
      const {x, y} = node.getBoundingClientRect();
      return {x, y, top: workspace.scrollTop, max: workspace.scrollHeight - workspace.clientHeight};
    });
    for (const offset of [15, 70]) {
      await summary.scrollIntoViewIfNeeded();
      const before = await geometry();
      await page.mouse.click(before.x + offset, before.y + 13);
      await expect(stdio).not.toHaveAttribute("open", "");
      const collapsed = await geometry();
      expect(Math.abs(collapsed.y + collapsed.top - before.y - before.top)).toBeLessThanOrEqual(1);
      expect(Math.abs(collapsed.top - Math.min(before.top, collapsed.max))).toBeLessThanOrEqual(1);
      const point = [collapsed.x + offset, collapsed.y + 13];
      await page.mouse.click(...point);
      await expect(stdio).toHaveAttribute("open", "");
      expect(Math.abs((await geometry()).y - collapsed.y)).toBeLessThanOrEqual(1);
      await page.mouse.click(...point);
      await expect(stdio).not.toHaveAttribute("open", "");
      await page.mouse.click(...point);
      await expect(stdio).toHaveAttribute("open", "");
      await expect(output).toBeHidden();
    }
    await page.setViewportSize({width: 390, height: 844});
    const claude = page.locator('#clients [data-client="claude"]');
    await expandClient(claude);
    await claude.getByRole("button", {name: "Проверить запись"}).click();
    const manual = claude.locator("[data-manual]");
    await manual.locator("summary").click();
    const displayedHTTP = await manual.locator("pre").textContent();
    const direct = JSON.parse(displayedHTTP);
    const endpoint = await page.locator("#mcp-endpoint").textContent();
    expect(direct).toEqual({mcpServers: {"feenlace-1c": {type: "http", url: endpoint}}});
    expect(displayedHTTP).toBe(JSON.stringify(direct, null, 2));
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
      writeText: async text => { window.copiedManual = text; },
    }}));
    await manual.getByRole("button", {name: "Скопировать запись"}).click();
    await expectCopyNotice(page, manual.locator("[data-copy-manual-status]"), "Запись скопирована.");
    expect(await page.evaluate(() => window.copiedManual)).toBe(displayedHTTP);

    const files = await dumpFixture(home, "ClaudeMixedXML", 0);
    await openSection(page, "start");
    const start = page.locator("#start");
    await start.getByRole("button", {name: /Есть папка с выгрузкой/}).click();
    await start.locator("#dump-path").fill(files);
    await start.locator("#dump-mode").selectOption("http");
    await clickSourceAction(start.getByRole("button", {name: "Подключить выгрузку", exact: true}));
    await start.getByRole("button", {name: "Выбрать приложение"}).click();
    await expect(start.locator("#start-source-label")).toHaveText("Выгрузка и «Учебное подключение»");
    await expect(start.locator("#start-source-state")).toHaveText("Связь с 1С по HTTP не проверена");
  } finally {
    if (editor) await stopEditor(editor.app);
    if (fixture.listening) await new Promise(resolve => fixture.close(resolve));
    await rm(home, {recursive: true, force: true});
  }
});

test("field captions activate their rendered text but leave blanks inert", async ({page}) => {
  test.setTimeout(60_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-caption-hits-"));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.emulateMedia({reducedMotion: "reduce"});
    const verify = selector => expectCaptionHits(page, selector);
    for (const [width, colorScheme] of [[1180, "light"], [390, "dark"]]) {
      await page.setViewportSize({width, height: 900});
      await page.emulateMedia({colorScheme});
      await openSection(page, "connection");
      for (const field of ["#name", "#extension-base-type", "#extension-folder", "#extension-user",
        "#extension-password", "#use-in-marketplace"]) await verify(field);
      const options = page.locator("#extension-options");
      if (!(await options.evaluate(node => node.open))) await options.locator(":scope > summary").click();
      await verify("#extension-format-version");
      const advanced = page.locator("#connection-advanced");
      if (!(await advanced.evaluate(node => node.open))) await advanced.locator(":scope > summary").click();
      await verify("#max-response");
      await openSection(page, "dump");
      await verify("#dump-path");
      await verify("#dump-mode");
      const dump = page.locator("#dump-advanced");
      if (!(await dump.evaluate(node => node.open))) await dump.locator(":scope > summary").click();
      await verify("#dump-deep-scan");
      await openSection(page, "epf");
      const epf = page.locator("#epf-expert");
      if (!(await epf.evaluate(node => node.open))) await epf.locator(":scope > summary").click();
      await verify("#epf-mode");
      await page.locator("#epf-mode").selectOption("file");
      await verify("#epf-web-origin");
      await openSection(page, "clients");
      await expandClient(page.locator('[data-client="codex"]'));
      await verify("#client-codex");
      const stdio = page.locator("#stdio-export");
      if (!(await stdio.evaluate(node => node.open))) await stdio.locator(":scope > summary").click();
      await verify("#stdio-source");
      await verify("#stdio-client");
      await page.locator("#stdio-source").selectOption("epf");
      await verify("#stdio-epf-origin");
      await openSection(page, "service");
      if (!await page.locator("#diagnostics").evaluate(node => node.open)) await page.locator("#diagnostics-title").click();
      await verify("#diagnostics-debug");
    }

    await openSection(page, "start");
    const start = page.locator("#start");
    const choices = start.locator("#start-choices");
    for (const [source, selector, disclosure] of [
      ["http", "#extension-base-type", "#start-install"],
      ["dump", "#dump-path", ""],
      ["epf", "#epf-mode", "#epf-expert"],
    ]) {
      await choices.locator(`[data-start-source="${source}"]`).click();
      if (disclosure) {
        const fold = start.locator(disclosure);
        if (!(await fold.evaluate(node => node.open))) await fold.locator(":scope > summary").click();
      }
      await expect(start.locator(selector)).toHaveCount(1);
      await verify(selector);
      await start.locator('[data-start-step="1"]').click();
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("mobile notices reserve a row above the active workspace", async ({page}, testInfo) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-toast-workspace-"));
  let editor;
  try {
    editor = await startEditor(home);
    await page.setViewportSize({width: 390, height: 844});
    await page.emulateMedia({colorScheme: "dark", reducedMotion: "reduce"});
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "start");
    const start = page.locator("#start");
    await start.locator('[data-start-source="http"]').click();
    const install = start.locator("#start-install > summary");
    await install.scrollIntoViewIfNeeded();
    await install.focus();
    const push = (key, message) => page.evaluate(async ({key, message}) => {
      const {notifyAction} = await import(new URL("ui.js", location.href));
      notifyAction("error", message, {key});
    }, {key, message});
    const toast = page.locator("#action-toasts");
    const counter = toast.locator("#toast-queue-count");
    const rows = toast.locator(".action-toast");
    const surfaces = () => page.evaluate(() => {
      const color = selector => getComputedStyle(document.querySelector(selector)).backgroundColor;
      return {body: color("body"), header: color(".topbar-inner"), workspace: color(".workspace"),
        host: color("#action-toasts"), list: color("#toast-list")};
    });
    const originalDark = await surfaces();
    const checkDarkBackdrop = async () => {
      expect.soft(await surfaces(), "a dark mobile toast row continues the header surface")
        .toEqual({...originalDark, body: originalDark.header});
    };
    const bounds = () => page.evaluate(() => {
      const toast = document.querySelector("#action-toasts").getBoundingClientRect();
      const workspace = document.querySelector(".workspace");
      const dimensions = workspace.getBoundingClientRect();
      const focus = document.activeElement.getBoundingClientRect();
      return {bottom: toast.bottom, top: dimensions.top, scroll: workspace.scrollTop,
        exposed: workspace.contains(document.activeElement) &&
          document.activeElement.contains(document.elementFromPoint(focus.left + 5, (focus.top + focus.bottom) / 2))};
    });
    const check = async () => {
      const {bottom, top, exposed} = await bounds();
      expect.soft(top - bottom, "toast and workspace separation").toBeGreaterThanOrEqual(8);
      expect.soft(exposed, "active action receives pointer hits").toBe(true);
      await expect(install).toBeFocused();
    };
    // Let the programmatic scroll reach the workspace before measuring the first user action.
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    const installTop = () => install.evaluate(node => node.getBoundingClientRect().top);
    const initialTop = await installTop();
    await push("same", "Первая проверка.");
    await expect.poll(async () => Math.abs(await installTop() - initialTop)).toBeLessThanOrEqual(1);
    await check();
    await checkDarkBackdrop();
    const before = await bounds();
    await push("same", "Вторая проверка.");
    await expect(rows).toHaveCount(1);
    expect(await bounds()).toEqual(before);
    for (let entry = 1; entry <= 5; entry++) await push(`pending-${entry}`, `Проверка ${entry}. Не удалось открыть выбранную папку.`);
    await expect(counter).toHaveText("2 из 6");
    await check();
    await counter.press("Enter");
    await expect(counter).toHaveText("Свернуть");
    await expect(counter).toBeFocused();
    await expect(rows).toHaveCount(6);
    await expect(rows.first()).toContainText("Проверка 5.");
    expect((await bounds()).top - (await bounds()).bottom).toBeGreaterThanOrEqual(8);
    await checkDarkBackdrop();
    await page.screenshot({path: testInfo.outputPath("mobile-toast-workspace-open.png")});
    await counter.press("Space");
    await expect(counter).toHaveText("2 из 6");
    await expect(counter).toBeFocused();
    await checkDarkBackdrop();
    const menu = page.locator("#menu");
    await menu.press("Enter");
    await expect(menu).toHaveAttribute("aria-expanded", "true");
    await counter.focus();
    await expect(menu).toHaveAttribute("aria-expanded", "false");
    while (await rows.count()) await rows.first().getByRole("button").click();
    await expect(counter).toBeHidden();
    expect(await surfaces()).toEqual(originalDark);
    const [post, header] = await Promise.all([page.locator(".workspace").boundingBox(), page.locator(".topbar").boundingBox()]);
    expect(Math.abs(post.y - header.y - header.height)).toBeLessThan(1);
    const retainFocus = expect.configure({soft: true, timeout: 1000});
    const saveOnly = start.getByRole("button", {name: "Только сохранить", exact: true});
    const format = start.locator("#extension-format-version");
    for (const control of [saveOnly, install, format]) {
      if (control === format) {
        await install.click();
        await start.locator("#extension-options > summary").click();
      }
      await control.evaluate(node => {
        node.focus({preventScroll: true});
        node.scrollIntoView({block: "end", behavior: "instant"});
        node.closest(".workspace").scrollTop += 8;
      });
      const exposed = () => control.evaluate(node => {
        const bounds = node.getBoundingClientRect();
        const workspace = node.closest(".workspace").getBoundingClientRect();
        return document.activeElement === node && bounds.bottom + 5 <= workspace.bottom &&
          node.contains(document.elementFromPoint(bounds.left + 5, (bounds.top + bounds.bottom) / 2));
      });
      await expect.poll(exposed).toBe(true);
      const completion = control === saveOnly ? await control.evaluateHandle(async origin => {
        const {followAction} = await import(new URL("inputs.js", location.href));
        const finish = followAction(origin, origin, origin);
        return () => finish(document.getElementById("name"));
      }) : null;
      await push("clip-one", "Результат действия не подтверждён.");
      await retainFocus.poll(exposed, {message: "the focused control fits after one notice"}).toBe(true);
      for (let entry = 1; entry <= 5; entry++) await push(`clip-${entry}`, `Проверка ${entry}. Не удалось открыть выбранную папку.`);
      await expect(counter).toHaveText("2 из 6");
      await retainFocus.poll(exposed, {message: "the focused control fits after a compact queue"}).toBe(true);
      if (completion) {
        try {
          await completion.evaluate(finish => finish());
          await expect(start.locator("#name")).toBeFocused();
        } finally {
          await completion.dispose();
        }
      }
      while (await rows.count()) await rows.first().getByRole("button").click();
    }
    await page.clock.install();
    const name = start.locator("#name");
    await name.evaluate(node => {
      node.focus({preventScroll: true});
      node.scrollIntoView({block: "center", behavior: "instant"});
    });
    await push("scroll-down", "Проверьте выбранное подключение.");
    await expect(rows).toHaveCount(1);
    const workspace = page.locator(".workspace");
    const scrollTop = () => workspace.evaluate(node => node.scrollTop);
    const previous = await scrollTop();
    await page.mouse.move(350, 600);
    await page.mouse.wheel(0, 500);
    await expect.poll(scrollTop).toBeGreaterThan(previous + 300);
    await expect(name).toBeFocused();
    // The workspace moves with the notice row. The field must stay at the user's chosen screen position.
    const fieldTop = () => name.evaluate(node => node.getBoundingClientRect().top);
    const manuallyScrolled = await fieldTop();
    const displacement = async () => Math.abs(await fieldTop() - manuallyScrolled);
    await page.clock.fastForward(10_001);
    await expect(rows).toHaveCount(0);
    await expect.poll(displacement).toBeLessThanOrEqual(1);
    await expect(name).toBeFocused();
    await push("scroll-down-next", "Исход действия не подтверждён.");
    await expect(rows).toHaveCount(1);
    await expect.poll(displacement).toBeLessThanOrEqual(1);
    await expect(name).toBeFocused();

    const manuallyHidden = () => name.evaluate(node =>
      node.getBoundingClientRect().bottom < node.closest(".workspace").getBoundingClientRect().top);
    await expect.poll(manuallyHidden).toBe(true);
    await page.setViewportSize({width: 390, height: 640});
    await expect.poll(manuallyHidden).toBe(true);
    await expect(name).toBeFocused();
    await rows.first().getByRole("button").click();
    await expect(rows).toHaveCount(0);
    await page.setViewportSize({width: 390, height: 800});
    const inLowerViewport = (outline = 0) => saveOnly.evaluate((node, margin) => {
      const area = node.closest(".workspace").getBoundingClientRect();
      const bounds = node.getBoundingClientRect();
      return document.activeElement === node && bounds.bottom + margin <= area.bottom &&
        node.contains(document.elementFromPoint(bounds.left + 5, (bounds.top + bounds.bottom) / 2));
    }, outline);
    await focusAtWorkspaceBottom(saveOnly);
    await expect.poll(inLowerViewport).toBe(true);
    await push("after-resize", "Результат действия не подтверждён.");
    await expect(rows).toHaveCount(1);
    await expect.poll(inLowerViewport).toBe(true);

    await rows.first().getByRole("button").click();
    await expect(rows).toHaveCount(0);
    // Finish the previous notice layout before placing the action for a separate viewport change.
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    await focusAtWorkspaceBottom(saveOnly);
    await expect.poll(inLowerViewport).toBe(true);
    const tall = await workspace.boundingBox();
    const atBottom = await saveOnly.boundingBox();
    expect(atBottom.y + atBottom.height).toBeCloseTo(tall.y + tall.height - 2, 0);
    await page.setViewportSize({width: 390, height: 640});
    const short = await workspace.boundingBox();
    expect(short.y).toBeCloseTo(tall.y, 0);
    expect(tall.height - short.height).toBeCloseTo(160, 0);
    await expect(saveOnly).toBeFocused();
    await retainFocus.poll(() => inLowerViewport(5), {message: "the focused action and outline fit after viewport shrink"}).toBe(true);
    await push("after-shrink", "Результат действия не подтверждён.");
    await expect(rows).toHaveCount(1);
    await retainFocus.poll(() => inLowerViewport(5), {message: "the focused action still fits when a subsequent notice arrives"}).toBe(true);
    await rows.first().getByRole("button").click();
    await expect(rows).toHaveCount(0);

    await page.emulateMedia({colorScheme: "light", reducedMotion: "no-preference"});
    await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
    const originalLight = await surfaces();
    await push("light-backdrop", "Проверьте выбранное подключение.");
    await expect(rows).toHaveCount(1);
    expect(await surfaces()).toEqual(originalLight);
    await rows.first().getByRole("button").click();
    await expect(rows).toHaveCount(0);
    await page.locator("#theme").click();
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    expect(await surfaces()).toEqual(originalDark);
    await push("manual-dark-backdrop", "Проверьте выбранное подключение.");
    await expect(rows.first()).toHaveCSS("animation-name", "toast-enter");
    await checkDarkBackdrop();
    await rows.first().evaluate(node => Promise.all(node.getAnimations().map(animation => animation.finished)));
    await checkDarkBackdrop();
    await page.screenshot({path: testInfo.outputPath("mobile-toast-backdrop-dark-640.png")});
    const exit = await rows.first().evaluate(node => {
      node.querySelector(".toast-dismiss").click();
      return {name: getComputedStyle(node).animationName, body: getComputedStyle(document.body).backgroundColor};
    });
    expect.soft(exit).toEqual({name: "toast-exit", body: originalDark.header});
    await expect(rows).toHaveCount(0);
    expect(await surfaces()).toEqual(originalDark);

    const buttonBelow = () => saveOnly.evaluate(node =>
      node.getBoundingClientRect().top >= node.closest(".workspace").getBoundingClientRect().bottom);
    for (const key of ["Enter", "Space", "mouse"]) {
      await focusAtWorkspaceBottom(saveOnly);
      await expect.poll(inLowerViewport).toBe(true);
      await push("close-focus", "Проверьте выбранное подключение.");
      await expect.poll(inLowerViewport).toBe(true);
      const dismiss = rows.first().getByRole("button", {name: "Закрыть уведомление"});
      for (let steps = 0; steps < 20 && !await dismiss.evaluate(node => document.activeElement === node); steps++) {
        await page.keyboard.press("Shift+Tab");
      }
      await expect(dismiss).toBeFocused();
      await expect.poll(buttonBelow).toBe(true);
      const beforeClose = await scrollTop();
      await dismiss.evaluate(node => node.addEventListener("click", event => {
        window.dismissActivation = {trusted: event.isTrusted, detail: event.detail};
      }, {once: true}));
      if (key === "mouse") await dismiss.click();
      else await page.keyboard.press(key);
      await expect(rows).toHaveCount(0);
      await expect(saveOnly).toBeFocused();
      expect(await page.evaluate(() => window.dismissActivation)).toEqual({trusted: true, detail: key === "mouse" ? 1 : 0});
      if (key === "mouse") await expect.poll(scrollTop).toBeCloseTo(beforeClose, 0);
      else await retainFocus.poll(() => inLowerViewport(5), {message: key + " restores a visible trigger and outline"}).toBe(true);
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("desktop notices leave client actions and navigation reachable", async ({page}, testInfo) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-toast-client-layout-"));
  let editor;
  try {
    editor = await startEditor(home);
    await page.setViewportSize({width: 1180, height: 640});
    await page.emulateMedia({reducedMotion: "reduce", colorScheme: "dark"});
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "clients");
    const claude = page.locator('[data-client="claude"]');
    await expandClient(claude);
    await page.locator("#stdio-export > summary").click();
    const action = claude.getByRole("button", {name: "Проверить запись"});
    const workspace = page.locator(".workspace");
    const toasts = page.locator("#toast-list .action-toast");
    const enqueue = message => page.evaluate(async message => {
      const {notifyAction} = await import(new URL("ui.js", location.href));
      notifyAction("success", message, {key: message});
    }, message);
    const measure = () => action.evaluate(button => {
      const rect = button.getBoundingClientRect();
      const box = document.querySelector("#action-toasts").getBoundingClientRect();
      const scroller = button.closest(".workspace");
      const header = document.querySelector(".topbar").getBoundingClientRect();
      const menu = document.querySelector("#sections").getBoundingClientRect();
      return {y: rect.top, scroll: scroller.scrollTop, max: scroller.scrollHeight - scroller.clientHeight,
        menuY: menu.top, areaTop: scroller.getBoundingClientRect().top, headerBottom: header.bottom,
        overlap: box.width > 0 && box.height > 0 && rect.left < box.right && rect.right > box.left && rect.top < box.bottom && rect.bottom > box.top,
        hit: button.contains(document.elementFromPoint(rect.right - 4, rect.top + 4))};
    });
    const dismiss = async () => {
      while (await toasts.count()) await toasts.first().getByRole("button", {name: "Закрыть уведомление"}).click();
    };
    await workspace.evaluate(node => { node.scrollTop = 0; });
    const top = await measure();
    const backdrop = () => page.locator("body").evaluate(node => getComputedStyle(node).backgroundColor);
    const originalBackdrop = await backdrop();
    await enqueue("Запись Codex скопирована.");
    await expect(toasts).toHaveCount(1);
    await expect.poll(async () => (await measure()).areaTop).toBeGreaterThan(top.areaTop);
    expect(await measure()).toMatchObject({scroll: 0, menuY: top.menuY});
    expect(await backdrop()).toBe(originalBackdrop);
    await dismiss();
    await expect.poll(async () => (await measure()).areaTop).toBeCloseTo(top.headerBottom, 0);

    await action.evaluate(button => {
      button.focus({preventScroll: true});
      button.closest(".workspace").scrollTop += button.getBoundingClientRect().top - 210;
    });
    const before = await measure();
    expect(before.scroll).toBeGreaterThan(120);
    await enqueue("Запись Codex скопирована.");
    await expect(toasts).toHaveCount(1);
    await expect.poll(async () => (await measure()).scroll).toBeGreaterThan(before.scroll);
    await enqueue("Запись Claude Code скопирована.");
    await expect(toasts).toHaveCount(2);
    await expect.poll(async () => (await measure()).y).toBeCloseTo(before.y, 0);
    expect(await measure()).toMatchObject({menuY: before.menuY, hit: true, overlap: false});
    await expect(action).toBeFocused();
    await page.screenshot({path: testInfo.outputPath("notices-1180-dark.png")});
    await dismiss();
    await expect.poll(async () => (await measure()).scroll).toBeCloseTo(before.scroll, 0);
    await expect.poll(async () => (await measure()).y).toBeCloseTo(before.y, 0);

    await workspace.evaluate(node => { node.scrollTop = node.scrollHeight; });
    await enqueue("Запись Codex скопирована.");
    await expect(toasts).toHaveCount(1);
    await workspace.evaluate(node => { node.scrollTop = node.scrollHeight; });
    await dismiss();
    await expect.poll(async () => { const {scroll, max} = await measure(); return max - scroll; }).toBeCloseTo(0, 0);

    for (const [width, height] of [[1920, 1080], [2560, 1440]]) {
      await page.setViewportSize({width, height});
      await page.emulateMedia({colorScheme: "light", reducedMotion: "reduce"});
      const wide = await measure();
      await enqueue("Запись Codex скопирована.");
      await expect(toasts).toHaveCount(1);
      const actual = await measure();
      expect(actual).toMatchObject({menuY: wide.menuY, areaTop: wide.areaTop, overlap: false});
      expect(await toasts.first().evaluate(node => innerWidth - node.getBoundingClientRect().right)).toBeCloseTo(16, 0);
      await dismiss();
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("mobile keyboard follows the open menu past the notice queue", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-toast-menu-tab-"));
  let editor;
  try {
    editor = await startEditor(home);
    await page.setViewportSize({width: 390, height: 844});
    await page.emulateMedia({reducedMotion: "reduce"});
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "clients");
    const menu = page.locator("#menu");
    const theme = page.locator("#theme");
    const links = page.locator("#sections a");
    const rows = page.locator("#toast-list .action-toast");
    const first = links.first();
    const enqueue = message => page.evaluate(async message => {
      const {notifyAction} = await import(new URL("ui.js", location.href));
      notifyAction("error", message);
    }, message);
    for (const count of [0, 1, 3]) {
      if (count) {
        await enqueue("Результат действия не подтверждён.");
        if (count === 3) await enqueue("Проверьте выбранное подключение.");
      }
      await expect(rows).toHaveCount(Math.min(count, 2));
      await expect(page.locator("#toast-queue-count")).toHaveCount(1);
      if (count === 3) await expect(page.locator("#toast-queue-count")).toHaveText("2 из 3");
      await theme.focus();
      await page.keyboard.press("Shift+Tab");
      await expect(menu).toBeFocused();
      await page.keyboard.press("Enter");
      await expect(menu).toHaveAttribute("aria-expanded", "true");
      await page.keyboard.press("Tab");
      await expect(theme).toBeFocused();
      await page.keyboard.press("Tab");
      const target = await first.evaluate(node => {
        if (node === document.activeElement) return "menu";
        if (document.activeElement?.matches(".toast-dismiss")) return "notice";
        if (document.activeElement?.id === "toast-queue-count") return "counter";
        return "other";
      });
      expect.soft(target, `${count} notices: Tab from the theme reaches the first menu link`).toBe("menu");
      if (target !== "menu") continue;
      await page.keyboard.press("Shift+Tab");
      await expect(theme).toBeFocused();
      await expect(menu).toHaveAttribute("aria-expanded", "true");
      await page.keyboard.press("Tab");
      await expect(first).toBeFocused();
      await page.keyboard.press("Escape");
      await expect(menu).toBeFocused();
      await expect(menu).toHaveAttribute("aria-expanded", "false");
      await page.keyboard.press("Space");
      await expect(menu).toHaveAttribute("aria-expanded", "true");
      await page.keyboard.press("Tab");
      await expect(theme).toBeFocused();
      for (const link of await links.all()) {
        await page.keyboard.press("Tab");
        await expect(link).toBeFocused();
      }
      await page.keyboard.press("Tab");
      await expect(page.locator('#clients [data-client="codex"] > summary')).toBeFocused();
      await expect(menu).toHaveAttribute("aria-expanded", "false");
    }
    const pending = await holdBrowserReply(page, "theme");
    try {
      await theme.click();
      await expect(theme).toBeDisabled();
      await menu.focus();
      await page.keyboard.press("Enter");
      await expect(menu).toHaveAttribute("aria-expanded", "true");
      await page.keyboard.press("Tab");
      await expect(first).toBeFocused();
      await page.keyboard.press("Shift+Tab");
      await expect(menu).toBeFocused();
      await expect(menu).toHaveAttribute("aria-expanded", "true");
      await page.keyboard.press("Escape");
      await expect(menu).toBeFocused();
      await expect(menu).toHaveAttribute("aria-expanded", "false");
    } finally {
      await pending.evaluate(finish => finish());
      await pending.dispose();
    }
    await expect(theme).toBeEnabled();
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("Claude manual setup shows the local settings path once", async ({page}) => {
  test.skip(process.platform === "win32", "The manual fixture controls the Unix home and PATH.");
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-claude-manual-path-")));
  let editor;
  try {
    const path = join(home, ".claude.json");
    await writeFile(path, "{}\n", {mode: 0o600});
    editor = await startEditor(home, {CLAUDE_CONFIG_DIR: ""});
    await page.setViewportSize({width: 390, height: 844});
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "clients");
    const claude = page.locator('[data-client="claude"]');
    await expandClient(claude);
    await claude.getByRole("button", {name: "Проверить запись"}).click();
    const manual = claude.locator("[data-manual]");
    await manual.locator(":scope > summary").click();
    await expect(manual.locator("[data-manual-config-path]")).toHaveText(path);
    const instructions = manual.locator("[data-manual-instructions]");
    await expect(instructions).toContainText("Добавьте в этот файл подключение для всех проектов Claude Code");
    await expect(instructions).toContainText("добавьте только запись «feenlace-1c»");
    await expect(instructions).not.toContainText(path);
    await expect(manual.locator("pre")).toContainText('"mcpServers"');
    expect(await readFile(path, "utf8")).toBe("{}\n");
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("ordinary absent records and a missing dump path use short actionable copy", async ({page}, testInfo) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-ui-status-copy-"));
  let editor;
  try {
    await page.route("**/client", async route => {
      const fields = new URLSearchParams(route.request().postData());
      const claude = fields.get("client") === "claude";
      await route.fulfill({json: {Registration: {Outcome: "checked", Absent: true,
        Message: claude ? "Прямой записи в личных настройках Claude Code нет" : "Записи в пользовательских настройках нет",
        ConfigPath: join(home, claude ? "Учебные настройки Claude Code.json" : "Учебные настройки Codex.toml"),
      }}});
    });
    editor = await startEditor(home);
    await page.setViewportSize({width: 390, height: 844});
    await openEditor(page, editor.launcher, editor.app);
    await expect(page.getByRole("link", {name: "Установить расширение для HTTP-сервиса", exact: true})).toHaveCount(0);
    await expect(page.locator(".connection-actions-help summary")).toHaveText("Формат адреса и команда запуска");
    await expect(page.locator("#connection > #extension-install")).toBeVisible();
    await expect(page.locator("#extension-install > .hint [data-service-address]")).not.toHaveClass(/button/);
    await openSection(page, "clients");
    for (const client of ["codex", "claude"]) {
      const row = page.locator(`#clients [data-client="${client}"]`);
      const status = row.locator("[data-registration]");
      await expect.soft(status).toHaveText("Записи нет", {timeout: 2000});
      await expect(status).toBeVisible();
      await expandClient(row);
      const manual = row.locator("[data-manual]");
      await manual.locator(":scope > summary").click();
      const path = manual.locator("[data-manual-config-path]");
      await expect(path).toBeVisible();
      const gap = await path.evaluate(node => {
        const label = [...node.parentElement.childNodes].find(child => child !== node && child.textContent.trim());
        const text = document.createRange();
        text.selectNodeContents(label);
        return node.getBoundingClientRect().top - text.getBoundingClientRect().bottom;
      });
      expect.soft(gap, client + " manual label to path").toBeGreaterThanOrEqual(8);
    }
    const other = page.locator(".client-other");
    await expect(other.locator("[data-activity-note]")).toContainText("Подключений нет.");
    await expectGap(other, "h2", "[data-activity-note]", 8);
    await page.screenshot({path: testInfo.outputPath("mobile-absent-client-status.png")});
    await openSection(page, "dump");
    const needsHTTP = page.getByRole("link", {name: "Сохранить HTTP-подключение к базе", exact: true});
    await expectSecondaryActionLink(needsHTTP, "/connection#name");
    await needsHTTP.press("Enter");
    await expect(page.locator("#name")).toBeFocused();
    await openSection(page, "dump");
    const missing = join(home, "Папка не существует");
    await page.locator("#dump-path").fill(missing);
    await clickSourceAction(page.getByRole("button", {name: "Подключить выгрузку", exact: true}));
    const failure = page.locator("#dump-result");
    await expect(failure).toBeVisible();
    await expect.soft(failure).toContainText("Папка выгрузки не найдена. Проверьте путь или выберите существующую папку.", {timeout: 3000});
    await expect.soft(failure).not.toContainText("lstat");
    const message = await failure.textContent();
    expect.soft(message.split(missing).length - 1).toBe(1);
    await expect(failure.locator("[data-attempt-path]")).toBeVisible({timeout: 2000});
    await expect(failure.locator("[data-attempt-path]")).toHaveText(missing);
    await page.screenshot({path: testInfo.outputPath("mobile-dump-path-error.png")});
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("native database type shows a distinct open-field accent", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-base-type-accent-"));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    const field = page.locator("#extension-base-type");
    const paint = () => field.evaluate(node => {
      const css = getComputedStyle(node);
      return {color: css.borderTopColor, background: css.backgroundColor, width: node.getBoundingClientRect().width};
    });
    for (const [width, colorScheme] of [[1180, "light"], [390, "dark"]]) {
      await page.setViewportSize({width, height: 900});
      await page.emulateMedia({colorScheme});
      await field.focus();
      const closed = await paint();
      await page.keyboard.press("ArrowDown");
      await expect(page.locator("#extension-base-type:open")).toBeVisible();
      const open = await paint();
      expect.soft(open.color).not.toBe(closed.color);
      expect.soft(open.background).not.toBe(closed.background);
      expect.soft(Math.abs(open.width - closed.width)).toBeLessThan(1);
      await page.keyboard.press("ArrowDown");
      await page.keyboard.press("Tab");
      await expect(page.locator("#extension-base-type:open")).toHaveCount(0);
      await expect(field).toHaveValue("file");
    }
    await page.setViewportSize({width: 390, height: 800});
    await focusAtWorkspaceBottom(field);
    await page.keyboard.press("ArrowDown");
    await expect(page.locator("#extension-base-type:open")).toBeVisible();
    await page.setViewportSize({width: 390, height: 640});
    await expect.poll(() => field.evaluate(node => {
      const area = node.closest(".workspace").getBoundingClientRect();
      const bounds = node.getBoundingClientRect();
      return node.contains(document.activeElement) && node.matches(":open") && bounds.bottom + 5 <= area.bottom &&
        Array.from(node.options).every(option => {
          const box = option.getBoundingClientRect();
          return box.height > 0 && box.top >= area.top && box.bottom <= area.bottom;
        });
    }), {message: "the focused native select and its picker fit after viewport shrink"}).toBe(true);
    await page.keyboard.press("Escape");
    await expect(page.locator("#extension-base-type:open")).toHaveCount(0);
    await expect(field).toBeFocused();
    await expect(field).toHaveValue("file");
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("fallback database type changes only on confirmation and keeps the original value", async ({page}, testInfo) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-select-fallback-"));
  let editor;
  try {
    await page.addInitScript(() => {
      const supports = CSS.supports.bind(CSS);
      CSS.supports = (...args) => args[0] !== "appearance: base-select" && supports(...args);
    });
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.setViewportSize({width: 390, height: 900});
    const field = page.locator("#extension-base-type");
    const control = page.getByRole("combobox", {name: "Тип базы", exact: true});
    const menu = page.getByRole("listbox");
    await control.click();
    await expect(menu).toBeVisible({timeout: 2000});
    await expect(field).toBeHidden();
    await expect(control).toHaveAttribute("aria-expanded", "true");
    await control.click();
    await expect(control).toHaveAttribute("aria-expanded", "false");
    await expect(menu).toBeHidden();
    await control.click();
    await expect(menu).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(control).toBeFocused();
    const user = page.locator("#extension-user"), password = page.locator("#extension-password");
    await user.fill("FixtureUser");
    await password.fill("FixturePassword");
    await field.evaluate(select => {
      window.choiceEvents = [];
      for (const type of ["input", "change"]) select.addEventListener(type, () => window.choiceEvents.push(type));
    });
    const writes = [];
    page.on("request", item => {
      if (item.method() === "POST" && /\/(extension-check|extension-install|save)$/.test(new URL(item.url()).pathname)) {
        writes.push({path: new URL(item.url()).pathname, fields: new URLSearchParams(item.postData())});
      }
    });
    const confirmation = "fixture-confirmation-token";
    await page.route("**/extension-check", async route => {
      const fields = new URLSearchParams(route.request().postData());
      await route.fulfill({json: fields.has("invalidate") ? {} : {ExtensionPreview: {
        Address: "Учебная база", PlatformVersion: "8.3.27.2130", BundledVersion: "0.4.10",
        Summary: "Имя расширения свободно.", Confirmation: confirmation, ConfirmLabel: "Установить в эту базу",
      }}});
    });
    const active = () => control.getAttribute("aria-activedescendant");
    const openFromLabel = async () => {
      await page.locator("label .label-text").filter({hasText: /^Тип базы$/}).click();
      await expect(menu).toBeVisible();
      await expect(control).toBeFocused();
    };
    await openFromLabel();
    await expect(menu.getByRole("option", {selected: true})).toHaveCount(1);
    const initiallyActive = await active();
    await page.keyboard.press("End");
    expect(await active()).not.toBe(initiallyActive);
    await page.keyboard.press("Tab");
    await expect(menu).toBeHidden();
    await expect(control).not.toBeFocused();
    await expect(field).toHaveValue("file");
    await openFromLabel();
    await page.keyboard.press("End");
    await page.keyboard.press("Escape");
    await expect(user).toHaveValue("FixtureUser");
    await expect(password).toHaveValue("FixturePassword");
    expect(await page.evaluate(() => window.choiceEvents)).toEqual([]);
    await openFromLabel();
    await page.keyboard.press("End");
    await page.keyboard.press("Enter");
    await expect(field).toHaveValue("server");
    await expect(control).toBeFocused();
    await expect(menu).toBeHidden();
    await expect(user).toHaveValue("");
    await expect(password).toHaveValue("");
    expect(await page.evaluate(() => window.choiceEvents)).toEqual(["input", "change"]);
    expect(writes).toEqual([]);
    await openFromLabel();
    await page.keyboard.press("Home");
    await page.keyboard.press("Enter");
    await expect(field).toHaveValue("file");
    await page.locator("#extension-folder").fill("/tmp/Учебная база");
    await user.fill("FixtureUser");
    await password.fill("FixturePassword");
    await page.getByRole("button", {name: "Проверить базу перед установкой", exact: true}).click();
    const install = page.getByRole("button", {name: "Установить в эту базу", exact: true});
    await expect(install).toBeVisible();
    expect(writes).toHaveLength(1);
    const tab = writes[0].fields.get("tab");
    expect(Boolean(tab)).toBe(true);
    await field.evaluate(() => { window.choiceEvents = []; });
    await openFromLabel();
    await page.keyboard.press("Enter");
    await expect(install).toBeVisible();
    await openFromLabel();
    await page.keyboard.press("End");
    await page.keyboard.press("Escape");
    await expect(install).toBeVisible();
    await expect(user).toHaveValue("FixtureUser");
    await expect(password).toHaveValue("FixturePassword");
    expect(await page.evaluate(() => window.choiceEvents)).toEqual([]);
    expect(writes).toHaveLength(1);
    await openFromLabel();
    await page.keyboard.press("End");
    await page.keyboard.press("Enter");
    await expect(field).toHaveValue("server");
    await expect(install).toBeHidden();
    await expect(user).toHaveValue("");
    await expect(password).toHaveValue("");
    await expect.poll(() => writes.length).toBe(2);
    expect(writes[1].path).toMatch(/\/extension-check$/);
    expect([...writes[1].fields.keys()].sort()).toEqual(["invalidate", "tab"]);
    expect(writes[1].fields.get("invalidate") === confirmation).toBe(true);
    expect(writes[1].fields.get("tab") === tab).toBe(true);
    await openFromLabel();
    await page.screenshot({path: testInfo.outputPath("base-type-fallback-open.png")});
    await page.emulateMedia({forcedColors: "active"});
    await expect(menu).toBeHidden();
    await expect(field).toBeVisible();
    await expect(field).toHaveValue("server");
    await page.emulateMedia({forcedColors: "none"});
    await expect(field).toBeHidden();
    await expect(control).toBeVisible();
    expect(await page.evaluate(() => window.choiceEvents)).toEqual(["input", "change"]);
    await page.emulateMedia({reducedMotion: "reduce"});
    // The test clock advances timers, but not the browser's scroll, resize or layout delivery.
    const rendered = () => control.evaluate(node => new Promise(resolve => {
      new ResizeObserver((_, observer) => {
        observer.disconnect();
        resolve();
      }).observe(node.closest(".workspace"));
    }));
    await page.clock.install();
    await page.evaluate(async () => {
      const {notifyAction} = await import(new URL("ui.js", location.href));
      notifyAction("error", "Проверьте выбранное подключение.");
    });
    const row = page.locator("#toast-list .action-toast");
    await expect(row).toHaveCount(1);
    await rendered();
    await control.evaluate(node => node.scrollIntoView({block: "center", behavior: "instant"}));
    await openFromLabel();
    await page.keyboard.press("Home");
    const option = await active();
    expect(option).toBe(await menu.getByRole("option").first().getAttribute("id"));
    const placement = () => control.evaluate(node => {
      const area = node.closest(".workspace");
      const field = node.getBoundingClientRect();
      const menu = document.getElementById(node.getAttribute("aria-controls")).getBoundingClientRect();
      return {fieldTop: field.top, areaTop: area.getBoundingClientRect().top, scroll: area.scrollTop,
        gap: menu.top >= field.bottom ? menu.top - field.bottom : field.top - menu.bottom};
    });
    const before = await placement();
    expect(before.gap).toBeCloseTo(4, 0);
    await page.clock.fastForward(10_001);
    await expect(row).toHaveCount(0);
    await rendered();
    await expect(menu).toBeVisible();
    await expect(control).toBeFocused();
    await expect(control).toHaveAttribute("aria-expanded", "true");
    await expect.poll(async () => (await placement()).gap).toBeCloseTo(4, 0);
    const after = await placement();
    const shift = before.areaTop - after.areaTop;
    expect(shift).toBeGreaterThan(30);
    expect(Math.abs(before.scroll - after.scroll - shift)).toBeLessThanOrEqual(1);
    expect(Math.abs(after.fieldTop - before.fieldTop)).toBeLessThanOrEqual(1);
    expect(after.gap).toBeCloseTo(4, 0);
    expect(await active()).toBe(option);
    await expect(field).toHaveValue("server");
    expect(await page.evaluate(() => window.choiceEvents)).toEqual(["input", "change"]);
    expect(writes).toHaveLength(2);

    await page.keyboard.press("Escape");
    await page.setViewportSize({width: 390, height: 800});
    await rendered();
    await focusAtWorkspaceBottom(control);
    await page.keyboard.press("ArrowDown");
    await expect(menu).toBeVisible();
    await page.setViewportSize({width: 390, height: 640});
    await expect(menu).toBeHidden();
    await expect(control).toBeFocused();
    await expect.poll(() => control.evaluate(node => {
      const area = node.closest(".workspace").getBoundingClientRect();
      return node.getBoundingClientRect().bottom + 5 <= area.bottom;
    }), {message: "the focused fallback select fits after its picker closes on shrink"}).toBe(true);
    await expect(field).toHaveValue("server");
    expect(await page.evaluate(() => window.choiceEvents)).toEqual(["input", "change"]);
    expect(writes).toHaveLength(2);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("fallback select menus share styling and keep the form values in every section", async ({page}, testInfo) => {
  test.setTimeout(75_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-select-menu-matrix-"));
  const selects = [
    ["connection", "extension-base-type"],
    ["dump", "dump-mode"],
    ["epf", "epf-mode"],
    ["service", "diagnostics-verbosity"],
    ["clients", "mcp-format", "stdio-client", "stdio-source", "stdio-project", "stdio-verbosity"],
  ];
  let editor;
  try {
    await page.addInitScript(() => {
      const supports = CSS.supports.bind(CSS);
      CSS.supports = (...args) => args[0] !== "appearance: base-select" && supports(...args);
    });
    editor = await startEditor(home, {MCP_1C_BASE_URL: "", MCP_1C_CACHE_DIR: join(home, "cache")});
    await openEditor(page, editor.launcher, editor.app);
    const trigger = id => page.locator(`[data-select-trigger="${id}"]`);
    const panel = page.getByRole("listbox");
    const paint = control => control.evaluate(node => {
      const css = getComputedStyle(node);
      return {color: css.borderTopColor, background: css.backgroundColor, width: node.getBoundingClientRect().width};
    });
    const check = async (id, variant, keyboard) => {
      const original = page.locator(`#${id}`);
      const control = trigger(id);
      await expect(original).toBeHidden();
      await expect(control).toBeEnabled();
      await control.scrollIntoViewIfNeeded();
      if (page.viewportSize().width <= 660) expect((await control.boundingBox()).height).toBeGreaterThanOrEqual(44);
      const before = await original.inputValue();
      await control.focus();
      const focused = await paint(control);
      const animated = id === "dump-mode" && variant === "1920-light";
      if (animated) {
        await page.emulateMedia({reducedMotion: "no-preference"});
        await control.evaluate(node => {
          const menu = document.getElementById(node.getAttribute("aria-controls"));
          window.fades = {opening: false, closing: false, fold: false, unfold: false};
          function sample() {
            if (menu.matches(":popover-open")) {
              const opacity = Number(getComputedStyle(menu).opacity);
              if (opacity > 0 && opacity < 1) window.fades[menu.inert ? "closing" : "opening"] = true;
              const {a, b} = new DOMMatrixReadOnly(getComputedStyle(node, "::after").transform);
              if (Math.abs(a - Math.SQRT1_2) < .001 && Math.abs(b) < .5) window.fades[menu.inert ? "unfold" : "fold"] = true;
            }
            window.menuFrame = requestAnimationFrame(sample);
          }
          sample();
        });
      }
      await expectSelectChevron(control, false, animated);
      if (keyboard) await page.keyboard.press("ArrowDown");
      else await control.click();
      await expect(control).toHaveAttribute("aria-expanded", "true");
      await expect(panel).toBeVisible();
      await expect(page.locator(".select-panel:popover-open")).toHaveCount(1);
      await expectSelectChevron(control, true, animated);
      const open = await paint(control);
      expect(open.color, `${variant} ${id} border`).not.toBe(focused.color);
      expect(open.background, `${variant} ${id} background`).not.toBe(focused.background);
      expect(Math.abs(open.width - focused.width)).toBeLessThan(1);
      const geometry = await panel.evaluate(menu => {
        const css = getComputedStyle(menu);
        const box = menu.getBoundingClientRect();
        const field = menu.previousElementSibling.getBoundingClientRect();
        const option = menu.querySelector('[aria-selected="true"]');
        return {padding: css.padding, radius: css.borderRadius, height: box.height,
          difference: Math.abs(box.width - field.width),
          inViewport: box.top >= 0 && box.bottom <= innerHeight && box.left >= 0 && box.right <= innerWidth,
          clear: box.bottom <= field.top || box.top >= field.bottom,
          optionHeight: option.getBoundingClientRect().height, optionPadding: getComputedStyle(option).padding};
      });
      expect(geometry).toMatchObject({padding: "4px", radius: "10px", optionPadding: "7px 8px", clear: true, inViewport: true});
      expect(geometry.optionHeight).toBeGreaterThanOrEqual(34);
      expect(geometry.height).toBeLessThanOrEqual(240);
      expect(geometry.difference).toBeLessThan(1);
      const activeId = await control.getAttribute("aria-activedescendant");
      await expect(panel.getByRole("option", {name: await original.locator("option:checked").textContent(), exact: true})).toHaveAttribute("aria-selected", "true");
      await expect(panel.locator(`[id="${activeId}"]`)).toHaveAttribute("data-active", "");
      if (id === "stdio-project") await expect(panel.locator('[aria-disabled="true"]')).toHaveCount(2);
      await page.screenshot({path: testInfo.outputPath(`fallback-${id}-${variant}.png`)});
      await page.keyboard.press("Escape");
      await expect(panel).toBeHidden();
      await expect(control).toBeFocused();
      await expect(control).toHaveAttribute("aria-expanded", "false");
      await expect(control).not.toHaveAttribute("aria-activedescendant", /.+/);
      await expectSelectChevron(control, false, animated);
      expect(await paint(control)).toEqual(focused);
      await expect(original).toHaveValue(before);
      if (animated) {
        expect(await page.evaluate(() => {
          cancelAnimationFrame(window.menuFrame);
          return window.fades;
        })).toEqual({opening: true, closing: true, fold: true, unfold: true});
        await control.click();
        await expectSelectChevron(control, true, true);
        await expectStableDumpChoice(original, () => panel.getByRole("option", {name: "Выгрузка и подключение по HTTP"}).click());
        await expect(panel).toBeHidden();
        await expect(control).toBeFocused();
        await page.emulateMedia({reducedMotion: "reduce"});
      }
    };
    for (const [width, height, theme] of [[1920, 1080, "light"], [390, 844, "dark"]]) {
      await page.setViewportSize({width, height});
      await page.emulateMedia({colorScheme: theme, reducedMotion: "reduce"});
      const variant = `${width}-${theme}`;
      for (const [section, ...ids] of selects) {
        await openSection(page, section);
        const disclosures = [
          section === "epf" && "#epf-expert",
          section === "service" && "#diagnostics",
          section === "clients" && ".service-instructions",
          section === "clients" && "#stdio-export",
        ];
        for (const disclosure of disclosures.filter(Boolean)) {
          const fold = page.locator(disclosure);
          if (!(await fold.evaluate(node => node.open))) await fold.locator(":scope > summary").click();
        }
        for (const id of ids) await check(id, variant, width === 390);
      }
    }

    await openSection(page, "start");
    const start = page.locator("#start");
    const source = start.locator("#start-choices");
    const wizardChoices = [
      [/Есть адрес сервиса 1С/, "extension-base-type", "#start-install"],
      [/Есть папка с выгрузкой/, "dump-mode", ""],
      [/1С открыта на этом компьютере/, "epf-mode", "#epf-expert"],
    ];
    for (const [label, id, disclosure] of wizardChoices) {
      await source.getByRole("button", {name: label}).click();
      if (disclosure) {
        const fold = start.locator(disclosure);
        if (!(await fold.evaluate(node => node.open))) await fold.locator(":scope > summary").click();
      }
      await expect(start.locator(`#${id}`)).toHaveCount(1);
      await expect(page.locator(`#${id}`)).toHaveCount(1);
      await check(id, "wizard-390-dark", true);
      await trigger(id).click();
      await expect(panel).toBeVisible();
      await page.keyboard.press("Escape");
      await start.locator('[data-start-step="1"]').click();
      await expect(panel).toBeHidden();
      await expect(trigger(id)).toBeHidden();
    }

    const readMode = () => page.locator("#epf-options").evaluate(form => ({
      value: new FormData(form).get("mode"), count: new FormData(form).getAll("mode").length,
    }));
    await openSection(page, "epf");
    const epf = trigger("epf-mode");
    const original = page.locator("#epf-mode");
    await epf.click();
    await panel.getByRole("option", {name: "Фиксированный порт и код в файле"}).click();
    await expect(page.locator("#epf-listen-port")).toBeVisible();
    expect(await readMode()).toEqual({value: "file", count: 1});
    await original.evaluate(select => {
      window.resetChoiceEvents = 0;
      select.addEventListener("change", () => window.resetChoiceEvents++);
      select.form.reset();
    });
    await expect(epf).toContainText("Автоматический порт и код в окне");
    expect(await readMode()).toEqual({value: "automatic", count: 1});
    expect(await page.evaluate(() => window.resetChoiceEvents)).toBe(0);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("native select menus and checkboxes keep keyboard actions in their forms", async ({page}, testInfo) => {
  test.setTimeout(75_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-native-controls-"));
  const opened = selector => page.locator(`${selector}:open`);
  const openMenu = async (selector, keyboard = false) => {
    const control = page.locator(selector);
    await expect(control).toBeVisible();
    await expect(control).toBeEnabled();
    const paint = () => control.evaluate(node => {
      const css = getComputedStyle(node);
      return {border: css.borderTopColor, background: css.backgroundColor};
    });
    const closed = await paint();
    if (keyboard) {
      await control.focus();
      await expect(control).toBeFocused();
      await page.keyboard.press("ArrowDown");
    } else await control.click();
    await expect(opened(selector)).toBeVisible();
    await expect(control).toHaveCSS("appearance", "base-select");
    const open = await paint();
    expect(open.border).not.toBe(closed.border);
    expect(open.background).not.toBe(closed.background);
  };
  const closeMenu = async selector => {
    await page.keyboard.press("Escape");
    await expect(opened(selector)).toHaveCount(0);
    await expect(page.locator(selector)).toBeFocused();
  };
  let editor;
  try {
    editor = await startEditor(home, {MCP_1C_BASE_URL: "", MCP_1C_CACHE_DIR: join(home, "cache")});
    await openEditor(page, editor.launcher, editor.app);
    const theme = page.locator("#theme");
    for (const dark of [false, true]) {
      if ((await theme.getAttribute("aria-pressed")) !== String(dark)) await theme.click();
      await expect(theme).toHaveAttribute("aria-pressed", String(dark));
      for (const [width, height] of [[1920, 1080], [2560, 1440]]) {
        await page.setViewportSize({width, height});
        await openSection(page, "service");
        if (!await page.locator("#diagnostics").evaluate(node => node.open)) await page.locator("#diagnostics-title").click();
        await openMenu("#diagnostics-verbosity");
        await page.keyboard.press("ArrowDown");
        const focusedOption = page.locator("#diagnostics-verbosity option:focus");
        await expect(focusedOption).toHaveText("Подробные");
        await expect(focusedOption).toHaveCSS("outline-style", "solid");
        await expect(page.locator("#diagnostics-verbosity option:checked")).toHaveText("Обычные");
        await page.screenshot({path: testInfo.outputPath(`journal-select-${width}x${height}-${dark ? "dark" : "light"}.png`)});
        await closeMenu("#diagnostics-verbosity");
        await openSection(page, "epf");
        const expert = page.locator("#epf-expert");
        if (await expert.getAttribute("open") === null) await expert.locator("summary").click();
        await expect(expert).toHaveAttribute("open", "");
        await expect(expert.locator("#epf-options")).toHaveCSS("padding-top", "24px");
        await openMenu("#epf-mode", true);
        await page.screenshot({path: testInfo.outputPath(`epf-select-${width}x${height}-${dark ? "dark" : "light"}.png`)});
        await closeMenu("#epf-mode");
      }

      await page.setViewportSize({width: 390, height: 900});
      const selects = [
        ["connection", "#extension-base-type"],
        ["dump", "#dump-mode"],
        ["epf", "#epf-mode"],
        ["service", "#diagnostics-verbosity"],
        ["clients", "#mcp-format", "#stdio-client", "#stdio-source", "#stdio-project", "#stdio-verbosity"],
      ];
      for (const [section, ...selectors] of selects) {
        await openSection(page, section);
        if (section === "clients" && await page.locator(".service-instructions").getAttribute("open") === null) {
          await page.locator(".service-instructions summary").click();
        }
        if (section === "clients" && await page.locator("#stdio-export").getAttribute("open") === null) {
          await page.locator("#stdio-export summary").click();
        }
        for (const selector of selectors) {
          const control = page.locator(selector);
          const current = await control.inputValue();
          await openMenu(selector, true);
          const popup = await control.evaluate(node => {
            const picker = getComputedStyle(node, "::picker(select)");
            const option = node.options[0].getBoundingClientRect();
            const style = getComputedStyle(node.options[0]);
            return {padding: picker.padding, radius: picker.borderRadius, optionPadding: style.padding, left: option.left, right: option.right, width: innerWidth};
          });
          expect(popup).toMatchObject({padding: "4px", radius: "10px", optionPadding: "7px 8px"});
          expect(popup.left).toBeGreaterThanOrEqual(0);
          expect(popup.right).toBeLessThanOrEqual(popup.width);
          await page.screenshot({path: testInfo.outputPath(`open-${selector.slice(1)}-390-${dark ? "dark" : "light"}.png`)});
          await closeMenu(selector);
          await expect(control).toHaveValue(current);
        }
      }
    }

    await page.setViewportSize({width: 390, height: 900});
    await openSection(page, "connection");
    const type = page.locator("#extension-base-type");
    const name = page.locator("#extension-user");
    const password = page.locator("#extension-password");
    await expect(type).toHaveValue("file");
    await name.fill("FixtureUser");
    await password.fill("FixturePassword");
    await type.evaluate(select => {
      window.baseTypeEvents = [];
      for (const event of ["input", "change"]) select.addEventListener(event, () => window.baseTypeEvents.push(event));
    });
    const submissions = [];
    page.on("request", request => {
      if (request.method() === "POST" && /\/(extension-check|extension-install|save)$/.test(new URL(request.url()).pathname)) submissions.push(request);
    });
    await openMenu("#extension-base-type");
    await page.keyboard.press("Enter");
    await expect(opened("#extension-base-type")).toHaveCount(0);
    await expect(type).toHaveValue("file");
    await expect(name).toHaveValue("FixtureUser");
    await expect(password).toHaveValue("FixturePassword");
    expect(await page.evaluate(() => window.baseTypeEvents)).toEqual([]);
    await openMenu("#extension-base-type", true);
    await closeMenu("#extension-base-type");
    await expect(name).toHaveValue("FixtureUser");
    await expect(password).toHaveValue("FixturePassword");
    expect(await page.evaluate(() => window.baseTypeEvents)).toEqual([]);
    await openMenu("#extension-base-type", true);
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("Enter");
    await expect(type).toHaveValue("server");
    expect(await page.evaluate(() => window.baseTypeEvents)).toEqual(["input", "change"]);
    await expect(name).toHaveValue("");
    await expect(password).toHaveValue("");
    expect(submissions).toEqual([]);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);

    const checkboxes = page.locator('label.checkbox > input[type="checkbox"], label.toggle > input[type="checkbox"]');
    await expect(checkboxes).toHaveCount(9);
    expect(await checkboxes.evaluateAll(inputs => inputs.every(input => input.labels[0]?.querySelector("span")))).toBe(true);
    for (const input of await checkboxes.all()) await expect(input).toHaveRole("switch");
    const firstLineAlignment = control => control.evaluate(input => {
      const text = input.labels[0].querySelector("span");
      const textBox = text.getBoundingClientRect();
      const inputBox = input.getBoundingClientRect();
      const lineHeight = parseFloat(getComputedStyle(text).lineHeight);
      return {lines: Math.round(textBox.height / lineHeight),
        offset: Math.abs(inputBox.top + inputBox.height / 2 - textBox.top - lineHeight / 2)};
    });
    const single = await firstLineAlignment(page.locator("#no-password"));
    expect(single.lines).toBe(1);
    expect(single.offset).toBeLessThan(1);
    const multiline = await firstLineAlignment(page.locator("#use-in-marketplace"));
    expect(multiline.lines).toBeGreaterThan(1);
    expect(multiline.offset).toBeLessThan(1);
    await expect(page.locator("#project-shared-build")).toBeDisabled();
    await openSection(page, "service");
    if (!await page.locator("#diagnostics").evaluate(node => node.open)) await page.locator("#diagnostics-title").click();
    const debug = page.locator("#diagnostics-debug");
    await expect(debug).toHaveRole("switch");
    await expect(debug).toHaveAccessibleName("Подробный файловый журнал");
    expect((await firstLineAlignment(debug)).offset).toBeLessThan(1);
    await debug.focus();
    await page.keyboard.press("Space");
    await expect(debug).toBeChecked();
    await expect(debug).toBeFocused();
    const saved = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/diagnostics-options"));
    await page.getByRole("button", {name: "Применить настройки журнала"}).click();
    expect((await saved).ok()).toBe(true);
    await page.reload();
    await expect(page.locator("#diagnostics")).toHaveJSProperty("open", false);
    await page.locator("#diagnostics-title").press("Enter");
    await expect(debug).toBeChecked();
    await page.getByText("Подробный файловый журнал", {exact: true}).click();
    await expect(debug).not.toBeChecked();

    await openSection(page, "dump");
    await openMenu("#dump-mode");
    await closeMenu("#dump-mode");
    await openSection(page, "clients");
    await page.locator("#stdio-export summary").click();
    for (const selector of ["#stdio-client", "#stdio-source", "#stdio-project", "#stdio-verbosity"]) {
      const current = await page.locator(selector).inputValue();
      await openMenu(selector);
      await closeMenu(selector);
      await expect(page.locator(selector)).toHaveValue(current);
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("keep standalone settings surfaces inset and aligned", async ({page}, testInfo) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-surfaces-test-"));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.emulateMedia({reducedMotion: "reduce"});
    const theme = page.locator("#theme");
    const instruction = page.locator(".connection-actions-help details");
    const install = page.locator("#extension-install");
    const geometry = locator => locator.evaluate(node => {
      const box = node.getBoundingClientRect();
      const style = getComputedStyle(node);
      return {left: box.left, right: box.right, inset: parseFloat(style.paddingInlineStart),
        background: style.backgroundColor};
    });
    const expectSurface = async (selector, color, inset) => {
      const disclosure = page.locator(selector);
      await expect(disclosure).toBeVisible();
      await expect.soft(disclosure, selector).toHaveCSS("background-color", color);
      if (inset !== undefined) {
        const summary = disclosure.locator(":scope > summary");
        await summary.click();
        const body = disclosure.locator(":scope > :not(summary):visible");
        await expect(body).toBeVisible();
        expect.soft((await geometry(body)).inset, selector).toBe(inset);
        await summary.click();
      }
    };
    const numberInputs = page.locator("input.form-input[type=number]");
    await expect(numberInputs).toHaveCount(9);
    for (const input of await numberInputs.all()) await expect.soft(input).toHaveCSS("appearance", "textfield");
    const capture = async (id, variant) => {
      await expect(page.locator(`#sections a[href="/${id}"]`)).toHaveAttribute("aria-current", "page");
      await expect(page.locator(`#${id}`)).toBeVisible();
      await page.screenshot({path: testInfo.outputPath(`${id}-${variant}.png`), fullPage: true});
    };
    for (const dark of [false, true]) {
      if ((await theme.getAttribute("aria-pressed")) !== String(dark)) await theme.click();
      await expect(theme).toHaveAttribute("aria-pressed", String(dark));
      for (const width of [1180, 390]) {
        await page.setViewportSize({width, height: 900});
        const variant = `${width}-${dark ? "dark" : "light"}`;

        await openSection(page, "connection");
        await instruction.locator("summary").focus();
        await page.keyboard.press("Enter");
        await expect(instruction).toHaveAttribute("open", "");
        const inset = await instruction.evaluate(node => {
          const box = node.getBoundingClientRect(), content = node.querySelector("p").getBoundingClientRect();
          return {left: content.left - box.left, bottom: box.bottom - node.querySelector("code").getBoundingClientRect().bottom};
        });
        expect.soft(inset.left, `${variant} instruction left`).toBeGreaterThanOrEqual(12);
        expect.soft(inset.bottom, `${variant} instruction bottom`).toBeGreaterThanOrEqual(12);
        const connection = await geometry(page.locator("#connection > .a-work"));
        expect.soft(await geometry(instruction), variant).toMatchObject({left: connection.left, right: connection.right});
        const installer = await geometry(install);
        expect.soft(installer, `${variant} extension installation`).toEqual(connection);
        await expectSurface("#connection-advanced", connection.background);
        await expectSurface(".connection-actions-help details", connection.background);
        const commonSummary = page.locator("#connection-advanced > summary");
        const summaryPaint = await commonSummary.evaluate(node => ({
          color: getComputedStyle(node).color, background: getComputedStyle(node).backgroundColor,
          inset: parseFloat(getComputedStyle(node).paddingInlineStart),
        }));
        await capture("connection", variant);
        await page.keyboard.press("Space");
        await expect(instruction).not.toHaveAttribute("open", "");
        if (width === 390) {
          await commonSummary.click();
          const limit = page.locator("#timeout");
          const original = await limit.inputValue();
          await limit.fill("2");
          await limit.press("ArrowUp");
          await expect(limit).toHaveValue("3");
          await limit.press("ArrowDown");
          await expect(limit).toHaveValue("2");
          await limit.fill("0");
          expect(await limit.evaluate(node => node.validity.rangeUnderflow)).toBe(true);
          await limit.fill("1.5");
          expect(await limit.evaluate(node => node.validity.stepMismatch)).toBe(true);
          await limit.fill(original);
          await commonSummary.click();
        }

        await openSection(page, "dump");
        expect.soft(await geometry(page.locator(".dump-status-card")), `${variant} dump facts`).toEqual(connection);
        expect.soft(await page.locator("#dump-path-help").textContent()).toContain("В Конфигураторе откройте меню «Конфигурация» и выберите «Выгрузить конфигурацию в файлы».");
        const cache = page.locator("#dump-advanced");
        await expectSurface("#dump-advanced", connection.background);
        await expectSurface("#project-options", connection.background, connection.inset);
        await cache.locator(":scope > summary").click();
        expect.soft((await geometry(cache.locator(".dump-advanced"))).inset, variant).toBe(connection.inset);
        await expectGap(cache, '#diagnostics-cache-dump button[type="submit"]', 'label[for="dump-deep-scan"]', 14);
        await capture("dump", variant);
        await cache.locator(":scope > summary").click();

        for (const [id, selector] of [["epf", ".epf-card"], ["clients", ".client-panel"]]) {
          await openSection(page, id);
          expect.soft((await geometry(page.locator(selector))).background, `${variant} ${id} group`).toBe("rgba(0, 0, 0, 0)");
          if (id === "clients") {
            for (const card of await page.locator("#clients .client.disclosure").all()) {
              const surface = await geometry(card);
              const header = await geometry(card.locator(":scope > summary"));
              expect.soft(surface.background).toBe(connection.background);
              expect.soft(surface.inset).toBe(0);
              expect.soft(header.background).toBe(surface.background);
              expect.soft(Math.abs(header.left - surface.left)).toBeLessThanOrEqual(1);
              const alignment = await card.locator(":scope > summary").evaluate(node => {
                const bounds = node.getBoundingClientRect();
                const name = node.querySelector(".client-name").getBoundingClientRect();
                const status = node.querySelector("[data-registration]").getBoundingClientRect();
                const arrow = getComputedStyle(node, "::before");
                const style = getComputedStyle(node);
                const wrapped = status.top >= name.bottom;
                const contentTop = bounds.top + parseFloat(style.borderBlockStartWidth) + parseFloat(style.paddingBlockStart);
                const nameCenter = name.top + name.height / 2;
                const firstRowCenter = wrapped ? (contentTop + status.top - parseFloat(style.rowGap)) / 2
                  : bounds.top + bounds.height / 2;
                return {axisDifference: Math.abs(nameCenter - firstRowCenter), wrapped,
                  statusAxisDifference: Math.abs(nameCenter - status.top - status.height / 2),
                  statusRightGap: Math.abs(bounds.right - parseFloat(style.borderInlineEndWidth) -
                    parseFloat(style.paddingInlineEnd) - status.right),
                  markerAlign: arrow.alignSelf, markerMargin: arrow.marginBlockStart,
                  headerInset: parseFloat(style.paddingInlineStart)};
              });
              expect.soft(alignment.axisDifference).toBeLessThanOrEqual(1.5);
              if (width === 1180) expect.soft(alignment.wrapped).toBe(false);
              if (!alignment.wrapped) {
                expect.soft(alignment.statusAxisDifference).toBeLessThanOrEqual(1.5);
                expect.soft(alignment.statusRightGap).toBeLessThanOrEqual(1.5);
              }
              expect.soft(alignment.markerAlign).toBe("center");
              expect.soft(alignment.markerMargin).toBe("0px");
              expect.soft(alignment.headerInset).toBe(summaryPaint.inset);
              const body = card.locator(".client-content");
              expect.soft((await geometry(body)).inset).toBe(connection.inset);
              await expandClient(card);
              const manual = card.locator("[data-manual]");
              if (!(await manual.isVisible())) await card.getByRole("button", {name: "Проверить запись"}).click();
              await expect(manual).toBeVisible();
              await expectClientActivitySurface(card, "Подключений нет.");
              await expect.soft(manual).toHaveCSS("background-color", connection.background);
              const manualSummary = manual.locator(":scope > summary");
              await expect.soft(manualSummary).toHaveCSS("background-color", summaryPaint.background);
              await expect.soft(manualSummary).toHaveCSS("color", summaryPaint.color);
            }
            await expectClientActivitySurface(page.locator("#clients .client-other"), "Подключений нет.");
            expect.soft(await geometry(page.locator("#clients .client-aside"))).toMatchObject({
              background: connection.background, inset: connection.inset,
            });
            await expectSurface("#clients .service-instructions", connection.background, connection.inset);
            await expectSurface("#stdio-export", connection.background, connection.inset);
          } else {
            await expectSurface("#epf-expert", connection.background, connection.inset);
            expect.soft(await geometry(page.locator("#epf .epf-instructions")), variant).toEqual(connection);
            await expectEPFStartMarker(page.locator("#epf .epf-instructions"), testInfo.outputPath(`epf-number-${variant}.png`));
          }
          await capture(id, variant);
        }
      }
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("field help supports keyboard, touch and selecting text without closing or submitting", async ({browser}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-field-help-"));
  const context = await browser.newContext({hasTouch: true});
  let editor;
  try {
    editor = await startEditor(home);
    const page = await context.newPage();
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "epf");
    await page.locator("#epf-expert > summary").click();
    await page.locator("#epf-mode").selectOption("file");
    const button = page.getByRole("button", {name: "Пояснение к полю «Origin веб-клиента 1С»"});
    const tip = page.locator("#epf-web-origin-help");
    await expect(button).toHaveAttribute("aria-controls", "epf-web-origin-help");
    await expect(button).toHaveAttribute("type", "button");
    await expect(page.locator(".help-trigger")).toHaveCount(11);
    for (const id of ["timeout", "max-response", "epf-max-response", "stdio-epf-timeout", "stdio-epf-response", "diagnostics-verbosity"]) {
      await expect(page.locator('.help-trigger[aria-controls="' + id + '-help"]')).toHaveCount(1);
      await expect(page.locator("#" + id + "-help")).not.toBeEmpty();
    }
    const toggle = async (key, opening, reduced = false) => {
      await button.evaluate(button => {
        const tip = document.getElementById(button.getAttribute("aria-controls"));
        window.helpFrames = new Promise(resolve => button.addEventListener("click", () => {
          const frames = [];
          function sample() {
            frames.push(tip.matches(":popover-open") ? Number(getComputedStyle(tip).opacity) : 0);
            if (tip.getAnimations().some(a => a.playState === "running")) requestAnimationFrame(sample);
            else resolve(frames);
          }
          sample();
        }, {once: true}));
      });
      await button.press(key);
      const frames = await page.evaluate(() => window.helpFrames);
      if (reduced) expect(frames).toEqual([Number(opening)]);
      else expect(frames.some(value => value > 0 && value < 1)).toBe(true);
      await expect(tip).toBeVisible({visible: opening});
    };
    await page.evaluate(() => {
      document.addEventListener("copy", event => {
        event.preventDefault();
        window.copiedFieldHelp = getSelection().toString();
      });
    });
    for (const width of [1180, 320]) {
      await page.setViewportSize({width, height: 680});
      if (width === 320) await page.getByRole("button", {name: "Тёмная тема"}).click();
      if (width === 320) await button.tap();
      else await button.click();
      await expect(tip).toBeVisible();
      await expect(button).toHaveCSS("outline-style", "none");
      await page.keyboard.press("Escape");
      await expect(tip).toBeHidden();
      await expect(button).toBeFocused();
      await expect(button).toHaveCSS("outline-style", "solid");
      await page.evaluate(() => { window.copiedFieldHelp = ""; });
      await button.tap();
      await expect(tip).toBeVisible();
      await expect(button).toHaveAttribute("aria-expanded", "true");
      const {x, y, end, selected} = await tip.evaluate(element => {
        const range = document.createRange();
        range.setStart(element.firstChild, 0);
        range.setEnd(element.firstChild, 12);
        const box = range.getBoundingClientRect();
        return {x: box.left, y: box.top + box.height / 2, end: box.right, selected: range.toString()};
      });
      await page.mouse.move(x, y);
      await page.mouse.down();
      await page.mouse.move(end, y, {steps: 10});
      await page.mouse.up();
      await expect(tip).toBeVisible();
      expect(await page.evaluate(() => getSelection().toString())).toBe(selected);
      await page.keyboard.press("ControlOrMeta+c");
      expect(await page.evaluate(() => window.copiedFieldHelp)).toBe(selected);
      await expect(tip).toBeVisible();
      await page.keyboard.press("Escape");
      await expect(tip).toBeHidden();
      await expect(button).toBeFocused();
      await toggle("Space", true);
      await toggle("Enter", false);
      await page.emulateMedia({reducedMotion: "reduce"});
      await toggle("Enter", true, true);
      await toggle("Space", false, true);
      await page.emulateMedia({reducedMotion: "no-preference"});
      await button.click();
      await button.click();
      await expect(tip).toBeHidden();
      await button.click();
      await expect(tip).toBeVisible();
      await page.locator("#epf-web-origin").click();
      await expect(tip).toBeHidden();
      await expect(button).toHaveAttribute("aria-expanded", "false");
    }
  } finally {
    await context.close();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("space EPF and service groups in real local states", async ({page}, testInfo) => {
  test.skip(process.platform !== "darwin", "The local SQLite fixture uses macOS paths.");
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-spacing-test-"));
  let editor, lock;
  try {
    await mkdir(join(home, ".claude"), {mode: 0o700});
    editor = await startEditor(home, {CODEX_HOME: join(home, ".codex"), CLAUDE_CONFIG_DIR: join(home, ".claude")});
    await openEditor(page, editor.launcher);
    const theme = page.locator("#theme");
    const setTheme = async dark => {
      if ((await theme.getAttribute("aria-pressed")) !== String(dark)) await theme.click();
      await expect(theme).toHaveAttribute("aria-pressed", String(dark));
    };
    const instruction = page.locator(".connection-actions-help details.disclosure");
    await expect(instruction).toHaveCount(1);
    expect(await instruction.evaluate(node => ({
      connectionAside: !!node.closest(".connection-help"), form: !!node.closest("form"),
    }))).toEqual({connectionAside: true, form: false});
    await expect(instruction.locator("p")).toHaveCount(2);
    await expect(instruction.locator("code")).toHaveText("mcp-1c --profile default");
    const instructionSummary = instruction.locator("summary");
    const alignment = summary => summary.evaluate(node => {
      const range = document.createRange();
      range.selectNodeContents(node);
      const box = node.getBoundingClientRect(), text = range.getBoundingClientRect();
      const before = getComputedStyle(node, "::before"), matrix = new DOMMatrixReadOnly(before.transform);
      return {align: getComputedStyle(node).alignItems, shrink: before.flexShrink,
        center: Math.abs((box.top + box.bottom - text.top - text.bottom) / 2),
        shift: matrix.f, lines: range.getClientRects().length};
    });
    const sampleChevron = () => instruction.evaluate(async node => {
      const summary = node.querySelector("summary"), samples = [], started = performance.now();
      while (performance.now() - started < 300) {
        await new Promise(requestAnimationFrame);
        const matrix = new DOMMatrixReadOnly(getComputedStyle(summary, "::before").transform);
        samples.push(Math.atan2(matrix.b, matrix.a) * 180 / Math.PI);
      }
      return samples;
    });
    for (const dark of [false, true]) {
      await setTheme(dark);
      for (const width of [1180, 390]) {
        await page.setViewportSize({width, height: 900});
        await expect(instruction).not.toHaveAttribute("open", "");
        await instructionSummary.focus();
        await page.keyboard.press("Enter");
        await expect(instruction).toHaveAttribute("open", "");
        await expect(instructionSummary).toHaveCSS("outline-style", "solid");
        const opening = await sampleChevron();
        expect(opening.some(angle => angle > -44 && angle < 44)).toBe(true);
        expect(opening.at(-1)).toBeCloseTo(45, 0);
        const placement = await alignment(instructionSummary);
        expect(placement.align).toBe("center");
        expect(placement.shrink).toBe("0");
        expect(placement.center).toBeLessThan(2);
        expect(placement.shift).toBeCloseTo(-2, 0);
        console.log(`connection ${width} ${dark ? "dark" : "light"}`, JSON.stringify(placement));
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);
        await page.screenshot({path: testInfo.outputPath(`connection-${width}-${dark ? "dark" : "light"}.png`), fullPage: true});
        await page.keyboard.press("Space");
        await expect(instruction).not.toHaveAttribute("open", "");
        const closing = await sampleChevron();
        expect(closing.some(angle => angle > -44 && angle < 44)).toBe(true);
        expect(closing.at(-1)).toBeCloseTo(-45, 0);
      }
    }
    await page.emulateMedia({reducedMotion: "reduce"});
    await instructionSummary.focus();
    await page.keyboard.press("Enter");
    await expect(instruction).toHaveAttribute("open", "");
    expect(await instructionSummary.evaluate(node => getComputedStyle(node, "::before").transitionDuration)).toBe("0s");
    await page.keyboard.press("Space");
    await expect(instruction).not.toHaveAttribute("open", "");
    await page.emulateMedia({reducedMotion: "no-preference"});
    const savedProfile = page.locator("#saved-settings");
    const appliedProfile = page.locator("#applied-settings");
    await expect(savedProfile.locator("[data-profile-note]")).toHaveText("Подключение не настроено");
    await expect(page.locator("#applied-group")).toBeHidden();
    const profileName = `Учебная база · ${"длинное-название-".repeat(4)}`;
    const profileURL = `http://127.0.0.1:1/${"long-path-segment-".repeat(4)}/hs/mcp-1c`;
    await page.getByLabel("Название подключения").fill(profileName);
    await page.getByLabel("Адрес сервиса 1С").fill(profileURL);
    await page.getByRole("switch", {name: "Подключаться без пароля"}).check();
    await save(page);
    await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
    await openSection(page, "service");
    await expect(page.locator("#saved-label")).toHaveText("Сохранённое подключение применено");
    await expect(appliedProfile).toBeHidden();
    await expect(savedProfile.locator("[data-profile-name]")).toHaveText(profileName);
    await expect(savedProfile.locator("[data-profile-base]")).toHaveText(profileURL);
    await expect(savedProfile.locator("details dd")).toHaveText(["300 с", "128 МБ", "1"]);
    await openSection(page, "clients");
    await expandClient(page.locator('[data-client="codex"]'));
    const forms = page.locator(".registration");
    await expect(forms).toHaveCount(2);
    await expandClient(page.locator('[data-client="claude"]'));
    for (const form of await forms.all()) await expect(form.locator("[data-manual]")).toBeVisible();
    for (const dark of [false, true]) {
      await setTheme(dark);
      for (const width of [1180, 390]) {
        await page.setViewportSize({width, height: 900});
        await openSection(page, "service");
        const serviceLayout = await page.evaluate(() => {
          const box = element => element.getBoundingClientRect();
          const gap = (above, below) => box(below).top - box(above).bottom;
          const sections = [...document.querySelectorAll("#service .service-section:not([hidden])")];
          const pairs = sections.map(section => {
            const label = section.querySelector("h2"), value = label.nextElementSibling;
            return {tags: [label.tagName, value.tagName], vertical: gap(label, value), horizontal: box(value).left - box(label).right,
              left: Math.abs(box(label).left - box(value).left),
              labelSize: getComputedStyle(label).fontSize, valueSize: getComputedStyle(value).fontSize,
              labelColor: getComputedStyle(label).color, valueColor: getComputedStyle(value).color};
          });
          const profile = document.querySelector("#saved-settings");
          const profileRows = [...profile.querySelector(".profile-summary").children];
          const profileFits = profileRows.every((row, i) => row.scrollWidth <= row.clientWidth + 1 &&
            box(row).left >= box(profile).left && box(row).right <= box(profile).right &&
            (i === 0 || gap(profileRows[i - 1], row) >= 4));
          const stop = document.querySelector("#stop"), hint = document.querySelector("#stop-hint");
          const bounds = box(document.querySelector(".service-layout"));
          return {pairs, profileFits, beforeStop: gap(sections.at(-1), stop), hintGap: Math.max(gap(hint, stop), box(stop).left - box(hint).right),
            stopLeft: Math.abs(box(stop).left - box(hint).left), width: bounds.width, left: bounds.left};
        });
        await expect(page.locator("#service")).toBeVisible();
        await page.screenshot({path: testInfo.outputPath(`service-${width}-${dark ? "dark" : "light"}.png`), fullPage: true});
        await openSection(page, "clients");
        const clients = await page.locator(".client-panel").evaluate(clientLayout);
        const layout = {...serviceLayout, ...clients};
        expect(layout.overflow).toBe(false);
        expect(layout.adjacent && layout.separated && layout.fits).toBe(true);
        expect(layout.profileFits).toBe(true);
        expect(Math.abs(serviceLayout.left - clients.left)).toBeLessThan(1);
        expect(Math.abs(serviceLayout.width - clients.width)).toBeLessThan(1);
        for (const [label, value, minimum] of layout.gaps) expect(value, label).toBeGreaterThanOrEqual(minimum - 1);
        expect(layout.pairs.length).toBeGreaterThanOrEqual(2);
        for (const pair of layout.pairs) {
          expect(pair.tags).toEqual(["H2", "DIV"]);
          if (width >= 800) expect(pair.horizontal).toBeGreaterThanOrEqual(12);
          else {
            expect(pair.vertical).toBeGreaterThanOrEqual(2);
            expect(pair.left).toBeLessThanOrEqual(1);
          }
          expect(parseFloat(pair.labelSize)).toBeLessThan(parseFloat(pair.valueSize));
          expect(pair.labelColor).not.toBe(pair.valueColor);
        }
        expect(layout.beforeStop).toBeGreaterThanOrEqual(10);
        expect(layout.hintGap).toBeGreaterThanOrEqual(6);
        if (width < 800) expect(layout.stopLeft).toBeLessThanOrEqual(1);
        console.log(`service ${width} ${dark ? "dark" : "light"}`, JSON.stringify(layout));
        await expect(page.locator("#clients")).toBeVisible();
        await page.screenshot({path: testInfo.outputPath(`clients-${width}-${dark ? "dark" : "light"}.png`), fullPage: true});
      }
    }
    const other = page.locator(".client").last().locator(".client-activity");
    const mcpURL = await page.locator("#mcp-endpoint").textContent();
    const headers = {Accept: "application/json, text/event-stream"};
    const initialized = await page.request.post(mcpURL, {headers, data: {
      jsonrpc: "2.0", id: 1, method: "initialize", params: {
        protocolVersion: "2025-11-25", capabilities: {}, clientInfo: {name: "playwright", version: "1"},
      },
    }});
    expect(initialized.status()).toBe(200);
    const session = initialized.headers()["mcp-session-id"];
    expect(Boolean(session)).toBe(true);
    const sessionHeaders = {...headers, "Mcp-Session-Id": session, "Mcp-Protocol-Version": "2025-11-25"};
    expect((await page.request.post(mcpURL, {headers: sessionHeaders,
      data: {jsonrpc: "2.0", method: "notifications/initialized"}})).status()).toBe(202);
    await expect(other.locator("[data-session]")).toHaveText("1");
    await expect(other.locator("dl > dt")).toHaveText([
      "Подключения", "Активные запросы и потоки", "Последнее обращение", "Последняя успешная проверка конфигурации",
    ]);
    await expect(other.locator("summary")).toBeVisible();
    await expect(other).toHaveJSProperty("open", false);
    await other.locator("summary").press("Space");
    await expect(other).toHaveAttribute("open", "");
    await page.screenshot({path: testInfo.outputPath("client-active-390-dark.png"), fullPage: true});
    expect((await page.request.delete(mcpURL, {headers: sessionHeaders})).status()).toBe(204);
    await expect(page.locator(".client-other [data-activity-note]")).toContainText("Подключений нет.");
    await expect(other.locator("summary")).toBeVisible();
    const wrapped = await alignment(other.locator("summary"));
    expect(wrapped.align).toBe("center");
    expect(wrapped.shrink).toBe("0");
    expect(wrapped.center).toBeLessThan(2);
    expect(wrapped.lines).toBe(1);
    const clientSummary = forms.first().locator("[data-manual] summary");
    await clientSummary.click();
    await expect.poll(async () => (await alignment(clientSummary)).shift).toBeCloseTo(-2, 0);
    const clientPlacement = await alignment(clientSummary);
    expect(clientPlacement.align).toBe("center");
    expect(clientPlacement.shrink).toBe("0");
    expect(clientPlacement.center).toBeLessThan(2);
    console.log("client chevrons", JSON.stringify({wrapped, open: clientPlacement}));
    await page.screenshot({path: testInfo.outputPath("client-chevron-390-dark.png"), fullPage: true});

    await openSection(page, "epf");
    const toggle = page.locator("#epf-toggle");
    const error = page.locator("#epf-error"), availability = page.locator("#epf-availability");
    await expect(toggle).toBeEnabled();
    await expect(page.getByRole("button", {name: "Включить EPF", exact: true})).toHaveCount(1);
    await expect(toggle).toHaveAttribute("data-enabled", "false");
    await expect(page.locator(".epf-instructions ol #epf-toggle")).toBeVisible();
    await expect(availability).toHaveAttribute("role", "status");
    await expect(page.locator("#epf-scope")).toContainText("Данные базы будут недоступны до сопряжения");
    expect(await toggle.evaluate(node => {
      const hint = document.getElementById(node.getAttribute("aria-describedby"));
      return hint.id === "epf-scope" && hint.getBoundingClientRect().top - node.getBoundingClientRect().bottom >= 9;
    })).toBe(true);
    await expect(page.locator("#epf-state")).toHaveCount(0);
    await expect(error).toBeHidden();
    await expect(availability).toBeHidden();
    await expectEPFStartMarker(page.locator("#epf .epf-instructions"));
    await toggle.focus();
    await expect(toggle).toBeFocused();
    await page.screenshot({path: testInfo.outputPath("epf-action-off-390-dark.png"), fullPage: true});
    await page.keyboard.press("Space");
    const switchSource = page.getByRole("dialog", {name: "Переключиться на обработку 1С?"});
    if (await switchSource.isVisible()) await switchSource.getByRole("button", {name: "Продолжить"}).click();
    await expect(page.getByRole("button", {name: "Выключить EPF", exact: true})).toHaveCount(1);
    await expect(availability).toHaveText("Ожидает подключения из 1С");
    await expect(toggle).toBeEnabled();
    await expect(page.locator(".epf-instructions ol #epf-toggle")).toHaveCount(0);
    await expect(page.locator("#epf-management #epf-toggle")).toBeVisible();
    await expect(availability).toBeFocused();
    const order = await availability.evaluate(node => {
      const list = node.closest("ol");
      return [...list.children].filter(item => item.getClientRects().length).map(item => [
        item.classList.contains("epf-state") ? "state" : item.querySelector("a") ? "download" : item.hasAttribute("data-epf-ready") ? "port" : "code",
        getComputedStyle(item).display,
      ]);
    });
    expect(order).toEqual([["download", "list-item"], ["state", "block"], ["port", "list-item"], ["code", "list-item"]]);
    await page.keyboard.press("Tab");
    await expect(page.locator("#epf-code-button")).toBeFocused();
    await expect(page.locator("#epf-port-row")).toBeVisible();
    await expect(page.locator("#epf-code")).toBeEmpty();
    await page.screenshot({path: testInfo.outputPath("epf-action-on-390-dark.png"), fullPage: true});
    await page.route("**/epf-code", route => route.abort(), {times: 1});
    const expertMotion = await trackActionOffset(page.locator("#epf-expert"), ".epf-card");
    const codeMotion = await trackActionOffset(availability, ".epf-instructions");
    await page.locator("#epf-code-button").click();
    await expect(error).toContainText("Действие с EPF не подтверждено");
    await codeMotion();
    await expertMotion();
    const database = join(home, "Library", "Application Support", "mcp-1c", "profile.sqlite3");
    lock = spawn("/usr/bin/sqlite3", [database], {stdio: ["pipe", "pipe", "ignore"]});
    const lines = createInterface({input: lock.stdout})[Symbol.asyncIterator]();
    lock.stdin.write("BEGIN IMMEDIATE;\nSELECT 'READY';\n");
    expect((await lines.next()).value).toBe("READY");
    const reveals = await observePanelHeight(error);
    await clickSourceAction(toggle);
    await expect(toggle).toBeDisabled();
    await page.locator("#menu").focus();
    await expect(page.locator("#menu")).toBeFocused();
    await expect(error).toHaveText("Настройки заняты другим окном. Повторите действие", {timeout: 12_000});
    expect.soft(await reveals()).toContain(true);
    await expect(page.locator('.action-toast[data-kind="error"]').filter({hasText: "Не удалось изменить состояние EPF."})).toHaveCount(0);
    await expect(toggle).toHaveText("Выключить EPF");
    await expect(toggle).toHaveAttribute("data-enabled", "true");
    await expect(availability).toHaveText("Ожидает подключения из 1С");
    await expect(page.locator("#menu")).toBeFocused();
    const ended = once(lock, "exit");
    lock.stdin.end("ROLLBACK;\n.quit\n");
    expect((await ended)[0]).toBe(0);
    lock = undefined;
    for (const dark of [false, true]) {
      await setTheme(dark);
      for (const width of [1180, 390]) {
        await page.setViewportSize({width, height: 900});
        const layout = await page.evaluate(() => {
          const get = selector => document.querySelector(selector);
          const box = selector => get(selector).getBoundingClientRect();
          const gap = (above, below) => box(below).top - box(above).bottom;
          const items = [...document.querySelectorAll(".epf-instructions li")].filter(item => item.getClientRects().length);
          const hint = document.querySelector("#epf-code-button + .hint");
          const copy = document.createRange();
          copy.selectNode(get("#epf-code-button").previousSibling);
          return {gaps: [["toggle-error", gap("#epf-toggle", "#epf-error"), 8],
            ["code-step-management", gap("li[data-epf-window-code]", "#epf-management"), 20],
            ["status-port-step", gap("#epf-availability", "li[data-epf-ready]"), 12],
            ["port-code-step", gap("#epf-port-row", "li[data-epf-window-code]"), 12],
            ["code-step-action", box("#epf-code-button").top - copy.getBoundingClientRect().bottom, 6],
            ["action-hint", hint.getBoundingClientRect().top - box("#epf-code-button").bottom, 10],
            ...items.slice(1).map((item, index) => [`step-${index}`, item.getBoundingClientRect().top - items[index].getBoundingClientRect().bottom, 12])],
            overflow: document.documentElement.scrollWidth > document.documentElement.clientWidth};
        });
        expect(layout.overflow).toBe(false);
        for (const [label, value, minimum] of layout.gaps) expect(value, label).toBeGreaterThanOrEqual(minimum - 1);
        console.log(`epf ${width} ${dark ? "dark" : "light"}`, JSON.stringify(layout));
        await page.screenshot({path: testInfo.outputPath(`epf-${width}-${dark ? "dark" : "light"}.png`), fullPage: true});
      }
    }
    await clickSourceAction(toggle);
    await expect(toggle).toHaveText("Включить EPF");
    await expect(toggle).toHaveAttribute("data-enabled", "false");
    await expect(error).toBeHidden();
    await expect(availability).toBeHidden();
    await stopEditor(editor.app);
    editor = undefined;
    await expect(toggle).toHaveText("Состояние EPF неизвестно", {timeout: 10_000});
    await expect(toggle).toBeDisabled();
  } finally {
    if (lock && lock.exitCode === null && lock.signalCode === null) {
      const ended = once(lock, "exit");
      lock.stdin.end("ROLLBACK;\n.quit\n");
      await ended;
    }
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("switch EPF in two tabs and display only a current one-time code", async ({page, context, request}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-epf-web-test-"));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher);
    const initialAddress = await page.locator("#mcp-endpoint").textContent();
    await page.clock.install();
    await openSection(page, "epf");
    const other = await context.newPage();
    await other.goto(page.url());
    const toggle = tab => tab.locator("#epf-toggle");
    const issue = tab => tab.locator("#epf-code-button");
    const codeNode = tab => tab.locator("#epf-code");
    const panel = page.locator("#epf-code-row");
    const copy = panel.getByRole("button", {name: "Скопировать код", exact: true});
    const copyStatus = panel.getByRole("status", {includeHidden: true});
    await page.evaluate(() => {
      const receipt = {calls: 0, same: false, mode: "ok"};
      window.epfCopyReceipt = receipt;
      Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
        writeText(value) {
          receipt.calls++;
          receipt.same = value === document.getElementById("epf-code").textContent;
          if (receipt.mode === "reject") return Promise.reject(new Error("clipboard unavailable"));
          if (receipt.mode === "hold") return new Promise(resolve => { receipt.finish = resolve; });
          return Promise.resolve();
        },
      }});
    });
    await expect(toggle(page)).toHaveText("Включить EPF");
    await expect(page.locator("#epf-port-row")).toBeHidden();
    await expect(issue(page)).toBeDisabled();
    await expect(issue(page)).toBeHidden();
    await expect(copy).toBeHidden();
    const csrf = await page.locator('meta[name="csrf-token"]').getAttribute("content");
    const origin = new URL(page.url()).origin;
    const command = new URL("epf", page.url()).href;
    const codeUrl = new URL("epf-code", page.url()).href;
    const ownerHeaders = {Origin: origin, "X-CSRF-Token": csrf};
    // The direct owner action requires its own context even without a cookie.
    expect((await request.post(command, {headers: ownerHeaders})).status()).toBe(400);
    expect((await request.post(new URL("/AAAAAAAAAAAAAAAAAAAAAAAAAA/epf", command).href, {headers: ownerHeaders, form: {enabled: "true"}})).status()).toBe(404);
    for (const headers of [{Origin: origin}, {Origin: "http://127.0.0.1:1", "X-CSRF-Token": csrf}]) {
      expect((await page.request.post(command, {headers, form: {enabled: "true"}})).status()).toBe(403);
      expect((await page.request.post(codeUrl, {headers, form: {}})).status()).toBe(403);
      expect((await page.request.post(new URL("save", page.url()).href, {headers, form: {}})).status()).toBe(403);
    }
    await Promise.all([toggle(page).click(), toggle(other).click()]);
    await expect(toggle(page)).toHaveText("Выключить EPF");
    await expect(page.locator("#epf-availability")).toHaveText("Ожидает подключения из 1С");
    await expect(page.locator("#source-status")).toHaveText("EPF ожидает подключения");
    await expect(page.locator("#source-status")).toHaveAttribute("data-tone", "");
    await openSection(other, "connection");
    const epfLink = other.locator("#connection-source-link");
    await expectSecondaryActionLink(epfLink, "/epf");
    await epfLink.click();
    await expect(other.locator("#epf-title")).toBeFocused();
    await openSection(other, "dump");
    await expect(other.locator("#dump-source-actions")).toBeHidden();
    await openSection(other, "epf");
    await expect(other.locator("#epf-port")).not.toBeEmpty();
    const port = await page.locator("#epf-port").textContent();
    expect(/^\d+$/.test(port) && Number(port) !== Number(new URL(initialAddress).port)).toBe(true);
    expect(await other.locator("#epf-port").textContent() === port).toBe(true);
    expect(await page.locator("#epf-port").evaluate(port => port.matches("input, textarea, select") || port.isContentEditable)).toBe(false);
    const reply = page.waitForResponse(response => response.url() === codeUrl);
    await Promise.all([issue(page).click(), issue(other).click()]);
    await expect.poll(() => page.locator("#epf-code-row").isVisible()).toBe(true);
    await expect.poll(() => other.locator("#epf-code-row").isVisible()).toBe(true);
    await expect(copy).toBeEnabled();
    const response = await reply;
    expect(response.headers()["cache-control"]).toBe("no-store");
    const {PairingCode: issued} = await response.json();
    expect(/^[a-f0-9]{64}$/.test(issued.Value)).toBe(true);
    expect(await codeNode(page).textContent() === issued.Value && await codeNode(other).textContent() === issued.Value).toBe(true);
    await expect(copy.locator('svg[aria-hidden="true"]')).toHaveCount(1);
    const deadline = page.locator("#epf-deadline");
    await expect(deadline).toHaveAttribute("datetime", issued.ExpiresAt);
    const localExpiry = await page.evaluate(expires => new Date(expires).toLocaleTimeString("ru-RU"), issued.ExpiresAt);
    await expect(deadline).toHaveText(localExpiry);
    expect(Date.parse(issued.ExpiresAt) - Date.now()).toBeGreaterThan(270_000);
    for (const dark of [false, true]) {
      if ((await page.locator("#theme").getAttribute("aria-pressed")) !== String(dark)) await page.locator("#theme").click();
      for (const [width, height] of [[2560, 1440], [1920, 1080], [1180, 900], [390, 844], [320, 568]]) {
        await page.setViewportSize({width, height});
        expect(await panel.evaluate(panel => {
          const box = panel.getBoundingClientRect();
          const code = panel.querySelector("#epf-code").getBoundingClientRect();
          const button = panel.querySelector("#epf-copy-code").getBoundingClientRect();
          return document.documentElement.scrollWidth <= document.documentElement.clientWidth &&
            code.width > 0 && code.left >= box.left && code.right <= box.right &&
            button.left > code.right && button.right <= box.right && button.width >= 40 &&
            button.width === button.height && Math.abs(button.top + button.height / 2 - code.top - code.height / 2) <= 1;
        })).toBe(true);
        if ((width === 320 && dark) || (width === 1920 && !dark)) {
          // A screenshot stylesheet is blocked by the settings page. Keep the text out of the evidence.
          await codeNode(page).evaluate(el => { el.style.color = "transparent"; el.style.backgroundColor = "var(--hairline)"; });
          await expect(codeNode(page)).toHaveCSS("color", "rgba(0, 0, 0, 0)");
          await panel.screenshot({path: testInfo.outputPath("epf-copy-" + width + ".png")});
          await codeNode(page).evaluate(el => { el.style.color = ""; el.style.backgroundColor = ""; });
        }
      }
    }
    expect(await page.evaluate(() => window.epfCopyReceipt.calls)).toBe(0);
    await issue(page).focus();
    await page.keyboard.press("Tab");
    await expect(copy).toBeFocused();
    await expect(copy).toHaveCSS("outline-style", "solid");
    await expect(copy.locator(".action-tip")).toBeInViewport({ratio:1});
    expect(await copy.evaluate(el => {
      const tip = el.querySelector(".action-tip").getBoundingClientRect();
      const code = document.querySelector("#epf-code").getBoundingClientRect();
      return tip.bottom <= code.top || tip.top >= code.bottom || tip.left >= code.right || tip.right <= code.left;
    })).toBe(true);
    await page.keyboard.press("Escape");
    await expect(copy.locator(".action-tip")).toBeHidden();
    await expect(copy).toBeFocused();
    await page.keyboard.press("Enter");
    await expectCopyNotice(page, copyStatus, "Код скопирован");
    expect(await page.evaluate(() => ({calls: window.epfCopyReceipt.calls, same: window.epfCopyReceipt.same})))
      .toEqual({calls: 1, same: true});
    await page.evaluate(() => { window.epfCopyReceipt.mode = "reject"; });
    await copy.click();
    await expect(copyStatus).toHaveText("Скопируйте код вручную.");
    expect(await page.locator(".action-toast").filter({hasText: "Код скопирован"}).count()).toBe(0);
    expect(await page.evaluate(() => getSelection().toString() === document.getElementById("epf-code").textContent)).toBe(true);
    await page.evaluate(() => { window.epfCopyReceipt.mode = "ok"; });
    await copy.click();
    await expectCopyNotice(page, copyStatus, "Код скопирован");
    expect(await page.evaluate(() => ({calls: window.epfCopyReceipt.calls, same: window.epfCopyReceipt.same})))
      .toEqual({calls: 3, same: true});
    for (const endpoint of [page.url().split("#")[0], new URL("overview", page.url()).href]) {
      const body = await (await page.request.get(endpoint)).text();
      expect(!body.includes(issued.Value)).toBe(true);
    }
    const native = (path, method, token, body, requestOrigin) => fetch(`http://127.0.0.1:${port}${path}`, {
      method,
      headers: {Authorization: `Bearer ${token}`, "Content-Type": "application/json", ...(requestOrigin && {Origin: requestOrigin})},
      body: body && JSON.stringify(body),
    });
    const identity = {protocol: 1, identity: "chrome-synthetic-native"};
    expect((await native("/pair", "POST", issued.Value, identity, origin)).status).toBeGreaterThanOrEqual(400);
    await page.evaluate(() => { window.epfCopyReceipt.mode = "hold"; });
    await copy.click();
    expect(await page.evaluate(() => typeof window.epfCopyReceipt.finish === "function")).toBe(true);
    const pairing = await Promise.all([native("/pair", "POST", issued.Value, identity), native("/pair", "POST", issued.Value, identity)]);
    expect(pairing.map(response => response.status).sort()).toEqual([200, 401]);
    const {session} = await pairing.find(response => response.ok).json();
    await expect(page.locator("#epf-availability")).toHaveText("Обработка сопряжена");
    await expect(page.locator("#source-status")).toHaveText("EPF подключён к базе 1С");
    await expect(page.locator("#source-status")).toHaveAttribute("data-tone", "");
    await expect.poll(() => page.locator("#epf-code-row").isVisible()).toBe(false);
    await expect.poll(() => codeCleared(page)).toBe(true);
    await expect.poll(() => other.locator("#epf-code-row").isVisible()).toBe(false);
    await page.evaluate(async () => { await window.epfCopyReceipt.finish(); });
    await expect(copy).toBeHidden();
    await expect(copyStatus).toBeEmpty();
    await expect(page.locator('.action-toast[data-kind="success"]').filter({hasText: "Код скопирован"})).toHaveCount(0);
    expect(await codeCleared(page)).toBe(true);
    await expect(issue(page)).toBeDisabled();
    const pairedView = await (await page.request.get(new URL("overview", page.url()).href)).text();
    expect(!pairedView.includes(session) && !pairedView.includes(issued.Value)).toBe(true);
    await openSection(page, "start");
    await page.locator('#start [data-start-source="epf"]').click();
    await page.locator("#start #epf-first-query [data-start-app]").click();
    await expect(page.locator("#start .client-toggle")).toHaveCount(2);
    await openSection(page, "clients");
    await expect(page.locator("#clients .client-toggle")).toHaveCount(2);
    await openSection(page, "start");
    await expect(page.locator("#start .client-toggle")).toHaveCount(2);
    await openSection(page, "epf");
    await openSection(other, "dump");
    const mixedDump = await dumpFixture(home, "Синтетическая выгрузка EPF", 0);
    await other.locator("#dump-path").fill(mixedDump);
    await other.locator("#dump-mode").selectOption("epf");
    await clickSourceAction(other.getByRole("button", {name: "Подключить выгрузку", exact: true}));
    await expect(other.locator("#dump-active")).toHaveText(mixedDump);
    await expect(other.locator("#dump-source-status")).toContainText("EPF подключён к базе 1С");
    await expect(other.locator("#dump-needs-epf")).toBeHidden();
    expect((await native("/session", "DELETE", session)).status).toBe(204);
    const reconnect = other.getByRole("link", {name: "Подключить обработку", exact: true});
    await expectSecondaryActionLink(reconnect, "/epf");
    const remove = "Отключить выгрузку и оставить EPF";
    await clickSourceAction(other.getByRole("button", {name: remove, exact: true}), remove);
    await expect(other.locator("#dump-active")).toHaveText("Выгрузка не подключена");
    await openSection(other, "epf");
    await expect(issue(page)).toBeEnabled();
    await issue(page).click();
    await expect.poll(() => page.locator("#epf-code-row").isVisible()).toBe(true);
    expect(await codeNode(page).textContent() !== issued.Value).toBe(true);
    const expiry = Date.parse(await deadline.getAttribute("datetime"));
    await page.clock.setSystemTime(expiry + 1_000);
    await page.evaluate(() => document.getElementById("epf-copy-code").click());
    expect(await page.evaluate(() => window.epfCopyReceipt.calls)).toBe(4);
    await expect.poll(() => codeCleared(page)).toBe(true);
    await expect(page.locator("#epf-code-row")).toBeHidden();
    await page.clock.setSystemTime(Date.now());
    await issue(page).click();
    await expect(panel).toBeVisible();
    const remaining = Date.parse(await deadline.getAttribute("datetime")) - await page.evaluate(() => Date.now());
    await page.clock.fastForward(remaining + 1_000);
    await expect.poll(() => codeCleared(page)).toBe(true);
    await expect(panel).toBeHidden();
    await page.clock.setSystemTime(Date.now());
    await issue(page).click();
    await expect(panel).toBeVisible();
    await openSection(page, "service");
    await expect.poll(() => codeCleared(page)).toBe(true);
    await openSection(page, "epf");
    await expect(copy).toBeHidden();
    await clickSourceAction(toggle(page));
    await expect(toggle(page)).toHaveText("Включить EPF");
    await expect.poll(() => codeCleared(page)).toBe(true);
    await expect(page.locator("#epf-port-row")).toBeHidden();
    await expect(toggle(other)).toHaveText("Включить EPF");
    expect(await page.locator("#mcp-endpoint").textContent() === initialAddress).toBe(true);
    await other.close();
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("first installation remains separate from the HTTP form", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-install-ui-"));
  let editor;
  const checks = [];
  const fileFields = ["base-type", "db-password", "db-user", "folder", "intent", "platform", "platform-version", "strip-default-roles", "tab"];
  let releaseFirstCheck;
  const firstCheckHeld = new Promise(resolve => { releaseFirstCheck = resolve; });
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.emulateMedia({reducedMotion: "no-preference"});
    const extensionAccents = await observeResultAccents(page, "#extension-target");
    await page.route("**/extension-check", async route => {
      const fields = Object.fromEntries(new URLSearchParams(route.request().postData()));
      if (fields.invalidate) {
        await route.fulfill({json: {}});
        return;
      }
      checks.push(fields);
      const confirmation = `confirmation-${checks.length}`;
      if (fields.folder === "relative") {
        await route.fulfill({json: {ExtensionPreview: {CheckFailed: true, FieldErrors: {folder: "Укажите полный путь к папке файловой базы 1С."}}}});
        return;
      }
      if (fields.platform === "relative-designer") {
        await route.fulfill({json: {ExtensionPreview: {CheckFailed: true, FieldErrors: {platform: "Укажите полный путь к Конфигуратору."}}}});
        return;
      }
      if (fields.folder === "/tmp/first") await firstCheckHeld;
      await route.fulfill({json: {ExtensionPreview: {
        Address: fields.folder, PlatformPath: fields.platform, PlatformVersion: "8.3.27.2130", BundledVersion: "0.4.10",
        Summary: "Имя расширения свободно.", Confirmation: confirmation, ConfirmLabel: "Установить в эту базу",
        RoleImpact: fields["strip-default-roles"] ? "Выдайте обычным пользователям доступ через профиль групп доступа." : "",
      }}});
    });
    let installs = 0;
    let terminal;
    let terminalReads = 0;
    const installed = {Revision: 2, StartRevision: 1, Address: "/tmp/second", Action: "Первая установка", Summary: "Расширение применено.", Applied: true};
    await page.route("**/overview", async route => {
      const response = await route.fetch();
      const data = await response.json();
      if (terminal) {
        data.ExtensionOperation = terminal;
        terminalReads++;
      }
      await route.fulfill({response, json: data});
    });
    const installationPassword = " учебный пароль ! ";
    await page.route("**/extension-install", async route => {
      installs++;
      const fields = Object.fromEntries(new URLSearchParams(route.request().postData()));
      expect(Object.keys(fields).sort()).toEqual([...fileFields, "confirmation"].sort());
      expect(fields["db-user"]).toBe("FixtureAdmin");
      expect(fields["db-password"] === installationPassword).toBe(true);
      expect(fields["strip-default-roles"]).toBe("on");
      expect(fields.platform).toBe(designerPath);
      const revision = 2 * installs - 1;
      await route.fulfill({status: 202, json: {Started: true, ExtensionOperation: {
        Revision: revision, StartRevision: revision, Address: fields.folder, Action: "Первая установка", Summary: "Проверяем базу перед установкой.", Running: true,
      }}});
    });

    await page.setViewportSize({width: 390, height: 900});
    const card = page.getByRole("region", {name: "Установка расширения 1С", exact: true});
    await page.locator("#extension-install-title").scrollIntoViewIfNeeded();
    await expect(page.locator("#extension-install-title")).toBeInViewport();
    await expect(page.locator("#connection > #extension-install")).toBeVisible();
    expect(await card.evaluate(element => element.closest("form") === null)).toBe(true);
    const folder = card.getByRole("textbox", {name: "Папка базы 1С", exact: true});
    const user = card.getByLabel("Пользователь 1С для установки");
    const password = card.getByLabel("Пароль для установки");
    const check = card.getByRole("button", {name: "Проверить базу перед установкой", exact: true});
    const install = card.getByRole("button", {name: "Установить в эту базу", exact: true});
    await expect(folder).toHaveValue("");
    await expect(user).toHaveValue("");
    await expect(password).toHaveValue("");
    await expect(password).toHaveAttribute("type", "password");
    await page.getByLabel("Логин", {exact: true}).fill("http-only-user");
    await folder.press("Enter");
    await expect(install).toBeHidden();
    expect(checks).toEqual([]);
    expect(installs).toBe(0);
    await folder.fill("relative");
    await check.focus();
    await check.press("Enter");
    await expect(folder).toBeFocused();
    await expect(folder).toHaveAttribute("aria-invalid", "true");
    await expect(folder).toHaveAttribute("aria-describedby", /extension-folder-error/);
    await expect(page.locator("#extension-folder-error")).toHaveText("Укажите полный путь к папке файловой базы 1С.");
    await expect(page.locator('.action-toast[data-kind="error"]').filter({hasText: "Не удалось проверить расширение."})).toHaveCount(0);
    expect(await extensionAccents()).toEqual([]);
    await user.fill("FixtureReader");
    await folder.fill("/tmp/first");
    await expect(page.locator("#extension-folder-error")).toBeHidden();
    await check.click();
    await expect.poll(() => checks.length).toBe(2);
    await folder.fill("/tmp/second");
    await check.click();
    await expect(page.locator("#extension-target-address")).toHaveText("/tmp/second");
    await expect.poll(extensionAccents).toEqual([160]);
    const oldResponse = page.waitForResponse(response => response.url().endsWith("/extension-check") &&
      response.request().postData().includes("%2Ftmp%2Ffirst"));
    releaseFirstCheck();
    await oldResponse;
    expect(await extensionAccents()).toEqual([160]);
    for (const fields of checks) expect(Object.keys(fields).sort()).toEqual(fileFields);
    expect(checks.map(fields => fields["db-user"])).toEqual(["", "FixtureReader", "FixtureReader"]);
    await expect(page.locator("#extension-target-address")).toHaveText("/tmp/second");
    const designerPath = "/tmp/Установка 1С/1cv8";
    await page.emulateMedia({reducedMotion: "reduce"});
    await card.getByText("Параметры установки", {exact: true}).click();
    const platform = card.getByRole("textbox", {name: "Конфигуратор", exact: true});
    await expect(platform).toHaveValue("");
    await platform.fill("relative-designer");
    await expect(install).toBeHidden();
    await check.click();
    await expect(platform).toHaveAttribute("aria-invalid", "true");
    await expect(page.locator("#extension-platform-choice-error")).toHaveText("Укажите полный путь к Конфигуратору.");
    await platform.fill(designerPath);
    await expect(page.locator("#extension-platform-choice-error")).toBeHidden();
    await user.fill("FixtureAdmin");
    await expect(install).toBeHidden();
    await check.click();
    await expect(install).toBeVisible();
    expect(checks.at(-1)["db-user"]).toBe("FixtureAdmin");
    expect(checks.at(-1).platform).toBe(designerPath);
    await expect(card.locator("#extension-platform")).toContainText(designerPath);
    expect(await extensionAccents()).toEqual([160]);
    await password.fill(installationPassword);
    await card.getByLabel("Объявить MCP_ОсновнаяРоль основной ролью при первой установке").uncheck();
    await card.getByText("Параметры установки", {exact: true}).click();
    await expect(install).toBeHidden();
    await check.click();
    await expect(install).toBeVisible();
    expect(checks.at(-1)["db-password"] === installationPassword).toBe(true);
    expect(checks.at(-1)["strip-default-roles"]).toBe("on");
    await expect(card.locator("#extension-role-impact")).toContainText("доступ через профиль групп доступа");
    await checkLayout(page, 390);
    await install.focus();
    await expect(install).toBeFocused();
    await folder.press("Enter");
    expect(installs).toBe(0);
    await page.emulateMedia({reducedMotion: "reduce"});
    const toast = page.locator(".action-toast");
    const closeToast = page.getByRole("button", {name: "Закрыть уведомление"}).first();
    while (await closeToast.isVisible()) await closeToast.click();
    await page.evaluate(() => {
      window.toastTerminalAnnouncements = 0;
      const region = document.querySelector('#action-toasts [data-announcement="polite"]');
      new MutationObserver(() => {
        if (region.textContent === "Расширение установлено.") window.toastTerminalAnnouncements++;
      }).observe(region, {childList: true});
    });
    await install.click();
    await expect(page.locator("#extension-announcement")).toHaveText("Началась установка расширения.");
    await expect(toast.filter({hasText: "Началась установка расширения."})).toHaveCount(0);
    await page.getByRole("button", {name: "Меню"}).click();
    await page.getByRole("link", {name: "Выгрузка", exact: true}).click();
    const lostOverview = page.waitForEvent("requestfailed", request => request.url().endsWith("/overview"));
    await page.route("**/overview", route => route.abort(), {times: 1});
    await lostOverview;
    await expect(page.locator('.action-toast[data-kind="warning"]').filter({hasText: "Результат неизвестен. Проверьте состояние расширения в базе."})).toBeVisible();
    terminal = installed;
    await expect.poll(() => terminalReads, {timeout: 15_000}).toBeGreaterThan(0);
    const installedToast = toast.filter({hasText: "Расширение установлено."});
    await expect(installedToast).toBeVisible();
    await expect(installedToast).not.toContainText(installed.Address);
    await expect(page.locator('#action-toasts [data-announcement="polite"]')).toHaveText("Расширение установлено.");
    await expect(page.locator("#extension-announcement")).toHaveText("Началась установка расширения.");
    await page.getByRole("button", {name: "Меню"}).click();
    await page.getByRole("link", {name: "Подключение к 1С", exact: true}).click();
    await expect.poll(() => terminalReads).toBeGreaterThanOrEqual(2);
    expect(await page.evaluate(() => window.toastTerminalAnnouncements)).toBe(1);
    await expect(card.locator("#extension-receipt-address")).toHaveText("/tmp/second");
    await expect(card.locator("#extension-receipt-action")).toHaveText("Первая установка");
    await expect(user).toHaveValue("");
    await expect(password).toHaveValue("");
    expect(installs).toBe(1);
    await expect(page.getByLabel("Логин", {exact: true})).toHaveValue("http-only-user");
    const address = page.getByLabel("Адрес сервиса 1С", {exact: true});
    await address.fill("http://127.0.0.1:19899/hs/mcp-1c");
    const serviceAddress = page.locator("#extension-receipt-next a");
    await expectSecondaryActionLink(serviceAddress, "/connection#base");
    await serviceAddress.press("Enter");
    await expect(address).toBeFocused();
    await expect(address).toHaveValue("http://127.0.0.1:19899/hs/mcp-1c");
    await expect(page.locator("#extension-folder-hint")).toHaveText("Выберите папку с файлом 1Cv8.1CD или укажите её полный путь.");
    await page.getByText("Установка в Конфигураторе", {exact: true}).click();
    await expect(page.locator("#extension-install")).not.toContainText("SHA-256 файла");
    const [version] = await page.locator(".version-footer code").allTextContents();
    const releasePath = /^v[0-9]+\.[0-9]+\.[0-9]+$/.test(version) ? `download/${version}` : "latest/download";
    const downloads = `https://github.com/feenlace/mcp-1c/releases/${releasePath}`;
    await expect(page.getByRole("link", {name: "MCP_HTTPService.cfe"})).toHaveAttribute("href",
      `${downloads}/MCP_HTTPService.cfe`);
    await card.locator("details [data-service-address]").click();
    await expect(address).toBeFocused();
    await expect(address).toHaveValue("http://127.0.0.1:19899/hs/mcp-1c");
    expect(await address.evaluate(node => {
      const bounds = node.getBoundingClientRect();
      return bounds.top >= document.querySelector(".topbar").getBoundingClientRect().bottom && bounds.bottom <= innerHeight;
    })).toBe(true);

    await openSection(page, "epf");
    const epf = page.locator("#epf");
    await expect(epf.getByRole("link", {name: "MCPConnector.epf"})).toHaveAttribute("href",
      `${downloads}/MCPConnector.epf`);
    await expect(page.locator("#epf-scope")).toContainText("Данные базы будут недоступны до сопряжения");
    await expect(epf.locator("li[data-epf-ready]").first()).toBeHidden();
    await clickSourceAction(epf.getByRole("button", {name: "Включить EPF"}));
    await expect(page.locator("#epf-scope")).toBeHidden();
    await expect(epf.getByRole("button", {name: "Выключить EPF"})).toBeEnabled();
    await expect(epf.locator("li[data-epf-ready]").first()).toBeVisible();
    await openSection(page, "connection");
    await expect(folder).toBeVisible();
    await expect(check).toBeEnabled();
    await openSection(page, "start");
    await page.getByRole("button", {name: /Есть адрес сервиса 1С/}).click();
    const setupInstall = page.locator("#start-install > summary");
    await setupInstall.click();
    await expect(card).toBeVisible();
    while (await closeToast.isVisible()) await closeToast.click();
    await user.fill("FixtureAdmin");
    await password.fill(installationPassword);
    await check.click();
    await install.click();
    await expect(page.locator("#extension-announcement")).toHaveText("Началась установка расширения.");
    await expect(toast.filter({hasText: "Началась установка расширения."})).toHaveCount(0);
    await setupInstall.click();
    await expect(card).toBeHidden();
    terminal = {...installed, Revision: 4, StartRevision: 3, Applied: false,
      Summary: "Загрузка и применение уже запускались. Результат применения требует проверки."};
    const inconclusive = "Ошибка при работе с расширением. Подробности — в разделе «Установка расширения 1С».";
    const inconclusiveToast = page.locator('.action-toast[data-kind="error"]').filter({hasText: inconclusive});
    await expect(inconclusiveToast).toBeVisible();
    await expect(inconclusiveToast).toHaveCount(1);
    await expect(page.locator("#extension-announcement")).toHaveText("Началась установка расширения.");
    await setupInstall.click();
    await expect(page.locator("#extension-receipt")).toHaveAttribute("data-tone", "error");
    await expect(page.locator("#extension-receipt-summary")).toHaveText(terminal.Summary);
    expect(installs).toBe(2);

    await openSection(page, "service");
    await page.locator(".workspace").evaluate(node => { node.scrollTop = node.scrollHeight; });
    await expect.poll(() => page.locator(".workspace").evaluate(node => node.scrollTop)).toBeGreaterThan(0);
    const menu = page.locator("#menu");
    const box = await menu.boundingBox();
    await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
    await expect(menu).toHaveAttribute("aria-expanded", "true");
    expect(await page.evaluate(() => {
      const header = document.querySelector(".topbar").getBoundingClientRect();
      return [...document.querySelectorAll("#sections a")].every(link => {
        const bounds = link.getBoundingClientRect();
        return bounds.top >= header.bottom - 1 && bounds.bottom <= innerHeight;
      });
    })).toBe(true);
    await page.keyboard.press("Escape");
    await expect(menu).toBeFocused();
  } finally {
    releaseFirstCheck();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("server installation checks separate target, credentials and expert actions", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-server-install-ui-"));
  const passwordMarker = " учебный пароль ! ";
  const operations = [];
  let editor, version = "0.4.12";
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    const card = page.getByRole("region", {name: "Установка расширения 1С", exact: true});
    const baseType = card.getByLabel("Тип базы", {exact: true});
    const folder = card.locator("#extension-folder");
    const server = card.getByLabel("Сервер 1С", {exact: true});
    const ref = card.getByLabel("Имя базы на сервере");
    const user = card.getByLabel("Пользователь 1С для установки");
    const password = card.getByLabel("Пароль для установки");
    const check = card.getByRole("button", {name: "Проверить базу перед установкой", exact: true});
    const confirmation = card.locator("#extension-confirmation");
    await expect(baseType).toHaveValue("file");
    await expect(server).toBeHidden();
    await folder.fill("/tmp/previous-file");
    await user.fill("previous operator");
    await password.fill(passwordMarker);
    await folder.focus();
    await page.keyboard.press("Shift+Tab");
    await expect(baseType).toBeFocused();
    expect(await baseType.evaluate(node => node.matches(":focus-visible") && getComputedStyle(node).outlineStyle === "solid")).toBe(true);
    await baseType.selectOption("server");
    await expect(baseType).toHaveValue("server");
    await expect(folder).toBeDisabled();
    await expect(folder).toBeHidden();
    await expect(user).toHaveValue("");
    await expect(password).toHaveValue("");
    await page.keyboard.press("Tab");
    await expect(server).toBeFocused();
    await server.fill("https://invalid.example/hs");
    await ref.fill("Учебная База");
    await check.focus();
    await check.press("Enter");
    await expect(server).toBeFocused();
    await expect(server).toHaveAttribute("aria-describedby", /extension-server-error/);
    await expect(confirmation).toBeHidden();
    await server.fill("Test_Server:25441");
    await card.getByText("Параметры установки", {exact: true}).click();
    const platform = card.getByRole("textbox", {name: "Конфигуратор", exact: true});
    const detectedPlatform = card.locator("#extension-detected-platform");
    let detected = "";
    if (await detectedPlatform.count()) {
      detected = await detectedPlatform.getAttribute("data-path");
      await detectedPlatform.click();
    }
    await expect(platform).toHaveValue(detected);
    await card.getByLabel("Версия для формата XML", {exact: true}).fill("8.3.14");
    for (const colorScheme of ["light", "dark"]) {
      await page.emulateMedia({colorScheme});
      await expect(page.locator("html")).toHaveAttribute("data-theme", colorScheme);
      for (const [width, height] of [[390, 844], [1920, 1080], [2560, 1440]]) {
        await checkLayout(page, width, "connection", height);
        expect(await page.evaluate(() => [innerWidth, innerHeight])).toEqual([width, height]);
        expect(await baseType.evaluate(node => {
          const field = document.querySelector("#extension-server");
          const selectStyle = getComputedStyle(node);
          const inputStyle = getComputedStyle(field);
          return selectStyle.height === inputStyle.height && selectStyle.color === inputStyle.color && selectStyle.borderColor === inputStyle.borderColor;
        })).toBe(true);
      }
    }
    await page.setViewportSize({width: 390, height: 844});
    await card.getByText("Параметры установки", {exact: true}).click();

    await page.route("**/extension-check", async route => {
      const fields = Object.fromEntries(new URLSearchParams(route.request().postData()));
      if (fields.invalidate) {
        await route.fulfill({json: {}});
        return;
      }
      expect(fields["base-type"]).toBe("server");
      expect(fields).not.toHaveProperty("folder");
      expect(fields["platform-version"]).toBe("8.3.14");
      expect(fields.platform).toBe(detected);
      const common = {Address: `${fields.server}/${fields.ref}`, PlatformVersion: "8.3.27.2130", BundledVersion: "0.4.13",
        InstalledVersion: version, InstalledRole: "Объявлена"};
      const ExtensionPreview = fields.intent === "update"
        ? {...common, Summary: "Расширение будет обновлено с 0.4.12 до 0.4.13. Настройка основной роли не изменится.", Confirmation: "update-token", ConfirmLabel: "Обновить в этой базе", TargetRole: "Объявлена"}
        : fields.intent === "role"
          ? {...common, Summary: "Будет снято объявление основной роли", Confirmation: "role-token", ConfirmLabel: "Снять объявление основной роли",
            TargetRole: "Не объявлена", RoleImpact: "Обычные пользователи потеряют доступ, если получали его только через основную роль."}
          : version === "0.4.12"
            ? {...common, Summary: "Установлена версия 0.4.12", NextIntent: "update", NextLabel: "Проверить обновление до 0.4.13"}
            : {...common, Summary: "Установлена версия 0.4.13", NextIntent: "role", NextLabel: "Проверить снятие объявления основной роли", NextStripRole: true};
      if (fields.intent === "update" || fields.intent === "role") {
        await expect(card.locator("#extension-preview")).toContainText("Проверяем выбранную базу");
        await card.evaluate(node => Promise.allSettled(node.getAnimations({subtree: true}).map(a => a.finished)));
      }
      await route.fulfill({json: {ExtensionPreview}});
    });
    await page.route("**/extension-install", async route => {
      const fields = Object.fromEntries(new URLSearchParams(route.request().postData()));
      expect(fields["db-user"] === "FixtureAdmin" && fields["db-password"] === passwordMarker).toBe(true);
      expect(fields).not.toHaveProperty("folder");
      operations.push([fields.intent, fields.confirmation, fields["strip-default-roles"]]);
      version = "0.4.13";
      await route.fulfill({status: 202, json: {ExtensionOperation: {
        Revision: operations.length, Address: `${fields.server}/${fields.ref}`, Applied: true,
        Action: fields.intent === "update" ? "Обновление расширения" : "Снятие объявления основной роли",
        Summary: fields.intent === "update" ? "Расширение обновлено." : "Объявление основной роли изменено.",
      }}});
    });

    await user.fill("FixtureAdmin");
    await password.fill(passwordMarker);
    await check.click();
    await expect(card.locator("#extension-installed-version")).toHaveText("0.4.12");
    await expect(confirmation).toBeHidden();
    const checkUpdate = card.getByRole("button", {name: "Проверить обновление до 0.4.13"});
    const updateClip = await observeFocusClip(card.locator("#extension-confirm"));
    await checkUpdate.click();
    const update = card.getByRole("button", {name: "Обновить в этой базе"});
    await expect(update).toBeFocused();
    await expect(card.locator("#extension-version")).toHaveText("0.4.13");
    await expect(card.locator("#extension-summary")).toContainText("Настройка основной роли не изменится.");
    await expect(card.locator("#extension-installed-role-value")).toHaveText("Объявлена");
    await expect(card.locator("#extension-target-role-value")).toHaveText("Объявлена");
    expect.soft(await updateClip()).toBe(0);
    await expect(update).toBeInViewport({ratio: 1});
    await expect(update).toBeVisible();
    await server.fill("Test_Server:25442");
    await expect(update).toBeHidden();
    await check.click();
    await checkUpdate.click();
    await expect(card.locator("#extension-target-address")).toHaveText("Test_Server:25442/Учебная База");
    await update.click();
    await expect(card.locator("#extension-receipt-summary")).toContainText("Расширение обновлено.");
    await expect(card.locator("#extension-receipt-action")).toHaveText("Обновление расширения");
    await expect(password).toHaveValue("");

    await user.fill("FixtureAdmin");
    await password.fill(passwordMarker);
    await check.click();
    await expect(checkUpdate).toBeHidden();
    const roleClip = await observeFocusClip(card.locator("#extension-confirm"));
    await card.getByRole("button", {name: "Проверить снятие объявления основной роли"}).press("Enter");
    await expect(card.locator("#extension-confirm")).toBeFocused();
    expect(await roleClip()).toBe(0);
    await expect(card.locator("#extension-confirm")).toBeInViewport({ratio: 1});
    await expect(card.locator("#extension-installed-role-value")).toHaveText("Объявлена");
    await expect(card.locator("#extension-target-role-value")).toHaveText("Не объявлена");
    await expect(card.locator("#extension-role-impact")).toContainText("потеряют доступ");
    await card.getByRole("button", {name: "Снять объявление основной роли", exact: true}).click();
    await expect(card.locator("#extension-receipt-summary")).toContainText("Объявление основной роли изменено.");
    await expect(card.locator("#extension-receipt-action")).toHaveText("Снятие объявления основной роли");
    await expect(user).toHaveValue("");
    await expect(password).toHaveValue("");
    expect(operations).toEqual([["update", "update-token", ""], ["role", "role-token", "on"]]);
    expect((await card.textContent()).includes(passwordMarker)).toBe(false);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("native first installation gives both tabs one owner receipt", async ({page, context}) => {
  const fixture = process.env.MCP_1C_TEST_INSTALL_FIXTURE;
  test.skip(process.platform !== "darwin" || process.arch !== "arm64" || !fixture,
    "Needs a closed disposable macOS 1C 8.3.27.2130 FILE fixture with the target name absent.");
  test.setTimeout(10 * 60_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-install-native-"));
  const [baseA, baseB] = [join(home, "ib-a"), join(home, "ib-b")];
  let editor, keepEvidence = false;
  try {
    for (const base of [baseA, baseB]) {
      await mkdir(base);
      await copyFile(join(fixture, "1Cv8.1CD"), join(base, "1Cv8.1CD"));
    }
    const selectedA = await realpath(baseA);
    const selectedB = await realpath(baseB);
    editor = await startEditor(home);
    await openEditor(page, editor.launcher);
    const other = await context.newPage();
    await other.goto(page.url());
    const install = tab => tab.getByRole("button", {name: "Установить в эту базу", exact: true});
    const preview = async (tab, folder) => {
      await tab.getByRole("textbox", {name: "Папка базы 1С", exact: true}).fill(folder);
      await tab.getByRole("button", {name: "Проверить базу перед установкой", exact: true}).click();
      await expect(tab.locator("#extension-summary")).toContainText("Имя расширения свободно.", {timeout: 115_000});
      await expect(install(tab)).toBeVisible();
    };
    await preview(page, selectedA);
    await preview(other, selectedB);
    const requestA = page.waitForRequest(request => request.method() === "POST" && request.url().endsWith("/extension-install"));
    await install(page).click();
    const responseA = await (await requestA).response();
    expect(responseA.status()).toBe(202);
    const started = (await responseA.json()).ExtensionOperation;
    expect(started.Running).toBe(true);
    expect(started.Address === selectedA).toBe(true);

    const requestB = other.waitForRequest(request => request.method() === "POST" && request.url().endsWith("/extension-install"));
    await install(other).click();
    const attemptedB = await requestB;
    const responseB = await attemptedB.response();
    expect(responseB.status()).toBe(202);
    const during = (await responseB.json()).ExtensionOperation;
    expect(during.Running).toBe(true);
    expect(during.Address === selectedA).toBe(true);
    await expect.poll(async () => await page.locator("#extension-receipt-address").textContent() === selectedA).toBe(true);
    await expect.poll(async () => await other.locator("#extension-receipt-address").textContent() === selectedA).toBe(true);
    await expect(page.locator("#extension-receipt-summary")).toContainText("Расширение применено.", {timeout: 300_000});
    await other.reload();
    await expect.poll(async () => await other.locator("#extension-receipt-address").textContent() === selectedA).toBe(true);
    await expect(other.locator("#extension-receipt-summary")).toHaveText(await page.locator("#extension-receipt-summary").textContent());

    const replay = await other.request.post(new URL("extension-install", other.url()).href, {
      form: Object.fromEntries(new URLSearchParams(attemptedB.postData())),
      headers: {Origin: new URL(other.url()).origin, "X-CSRF-Token": await other.locator('meta[name="csrf-token"]').getAttribute("content")},
    });
    expect(replay.status()).toBe(409);
    await preview(other, selectedB);

    await copyFile(join(baseB, "1Cv8.1CD"), join(baseB, "replacement.1CD"));
    await rename(join(baseB, "replacement.1CD"), join(baseB, "1Cv8.1CD"));
    await install(other).click();
    await expect(other.locator("#extension-receipt-summary")).toContainText("файл 1Cv8.1CD или Конфигуратор изменились");
    await preview(other, selectedB);
    await other.close();
  } catch (failure) {
    keepEvidence = Boolean(editor);
    if (keepEvidence) {
      await writeFile(join(home, "fixture-receipt.json"), JSON.stringify({baseA, baseB}) + "\n", {mode: 0o600});
      test.info().annotations.push({type: "retained fixture", description: basename(home)});
    }
    throw failure;
  } finally {
    if (editor) await stopEditor(editor.app);
    if (!keepEvidence) await rm(home, {recursive: true, force: true});
  }
});

test("native update from 0.4.12 preserves an undeclared default role after reader refusal", async ({page}) => {
  const fixture = process.env.MCP_1C_TEST_UPDATE_FIXTURE;
  test.skip(process.platform !== "darwin" || process.arch !== "arm64" || !fixture,
    "Needs a closed disposable macOS 1C 8.3.27.2130 FILE with 0.4.12, no default role and the two synthetic users.");
  test.setTimeout(13 * 60_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-update-native-"));
  const base = join(home, "ib");
  let editor, keepEvidence = false;
  try {
    await mkdir(base);
    await copyFile(join(fixture, "1Cv8.1CD"), join(base, "1Cv8.1CD"));
    const selected = await realpath(base);
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    const card = page.getByRole("region", {name: "Установка расширения 1С", exact: true});
    const user = card.getByLabel("Пользователь 1С для установки");
    const check = card.getByRole("button", {name: "Проверить базу перед установкой"});
    const checkUpdate = card.getByRole("button", {name: "Проверить обновление до 0.4.13"});
    const preview = {timeout: 115_000};
    let writes = 0;
    page.on("request", request => {
      if (request.method() === "POST" && request.url().endsWith("/extension-install")) writes++;
    });

    await card.getByRole("textbox", {name: "Папка базы 1С", exact: true}).fill(selected);
    await user.fill("FixtureReader");
    await check.click();
    await expect(card.locator("#extension-summary")).toContainText("недостаточно прав", preview);
    await expect(card.locator("#extension-confirm")).toBeHidden();
    await expect(card.locator("#extension-next-check")).toBeHidden();

    await user.fill("FixtureAdmin");
    await check.click();
    await expect(checkUpdate).toBeVisible(preview);
    await expect(card.locator("#extension-installed-version")).toHaveText("0.4.12");
    await expect(card.locator("#extension-confirm")).toBeHidden();
    await checkUpdate.click();
    const update = card.getByRole("button", {name: "Обновить в этой базе", exact: true});
    await expect(update).toBeVisible(preview);
    expect(await card.locator("#extension-target-address").textContent() === selected).toBe(true);
    await expect(card.locator("#extension-summary")).toHaveText("Расширение будет обновлено с 0.4.12 до 0.4.13. Настройка основной роли не изменится.");
    await expect(card.locator("#extension-installed-role-value")).toHaveText("Не объявлена");
    await expect(card.locator("#extension-target-role-value")).toHaveText("Не объявлена");
    expect(writes).toBe(0);
    await update.click();
    await expect(card.locator("#extension-receipt-summary")).toContainText("Расширение обновлено.", {timeout: 300_000});
    expect(await card.locator("#extension-receipt-address").textContent() === selected).toBe(true);

    await user.fill("FixtureAdmin");
    await check.click();
    await expect(card.getByRole("button", {name: "Проверить восстановление объявления основной роли"})).toBeVisible(preview);
    await expect(card.locator("#extension-installed-version")).toHaveText("0.4.13");
    await expect(card.locator("#extension-installed-role-value")).toHaveText("Не объявлена");
    await expect(checkUpdate).toBeHidden();
    await expect(card.locator("#extension-confirm")).toBeHidden();
    expect(writes).toBe(1);
  } catch (failure) {
    keepEvidence = Boolean(editor);
    if (keepEvidence) test.info().annotations.push({type: "retained fixture", description: basename(home)});
    throw failure;
  } finally {
    if (editor) await stopEditor(editor.app);
    if (!keepEvidence) await rm(home, {recursive: true, force: true});
  }
});

test("client cards and settings shell stay spacious and usable on desktop and narrow screens", async ({page, browser}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(120_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-1c-client-layout-"));
  let editor;
  try {
    await page.emulateMedia({reducedMotion: "reduce"});
    await mkdir(join(home, ".claude"), {mode: 0o700});
    editor = await startEditor(home, {CODEX_HOME: join(home, ".codex"), CLAUDE_CONFIG_DIR: join(home, ".claude")});
    await openEditor(page, editor.launcher, editor.app);
    expect(await page.locator("#sections a").evaluateAll(links => links.map(link => link.getAttribute("href"))))
      .toEqual(["/start", "/connection", "/dump", "/epf", "/clients", "/service"]);
    await expect(page.locator("#dump-first-query a")).toHaveAttribute("href", "/clients");
    await expect(page.locator("#epf-recovery a")).toHaveAttribute("href", "/service");
    await expect(page.locator("#service h1")).toHaveCount(1);
    await expect(page.locator("#service .client-panel")).toHaveCount(0);
    await expect(page.locator("#clients .overview")).toHaveCount(0);
    await expect(page.locator("#clients h1")).toHaveCount(1);
    await page.getByLabel("Название подключения").fill("Учебная база");
    await page.getByLabel("Адрес сервиса 1С").fill("http://127.0.0.1:1/hs/mcp-1c");
    await page.getByRole("switch", {name: "Подключаться без пароля"}).check();
    await save(page);
    await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
    await openSection(page, "service");
    await expect(page.locator("#mcp-ready")).toHaveText("Готова принимать подключения");
    await openSection(page, "clients");
    await expandClient(page.locator('[data-client="codex"]'));
    const forms = page.locator(".registration");
    await expect(forms).toHaveCount(2);
    await expandClient(page.locator('[data-client="claude"]'));
    for (const form of await forms.all()) {
      await form.getByRole("button", {name: "Проверить запись"}).click();
      await expect(form.locator("[data-manual]")).toBeVisible();
    }
    console.log(`Google Chrome ${browser.version()}`);
    let scrolled = false;
    for (const dark of [false, true]) {
      const theme = page.locator("#theme");
      if ((await theme.getAttribute("aria-pressed")) !== String(dark)) await theme.click();
      await expect(page.locator("html")).toHaveAttribute("data-theme", dark ? "dark" : "light");
      for (const [width, height] of [[1920, 1080], [2560, 1440], [1180, 900], [390, 900], [320, 900]]) {
        await page.setViewportSize({width, height});
        for (const id of ["connection", "epf", "service", "clients"]) {
          await openSection(page, id);
          if (id === "clients") await expect(page.locator(".client-panel")).toBeVisible();
          else await expect(page.locator(".client-panel")).toBeHidden();
          if (id === "service") {
            await expect(page.locator(".overview")).toBeVisible();
            await expect(page.locator(".service-layout > .card.overview")).toHaveCount(1);
            await expect(page.locator(".service-layout > .service-settings > details#diagnostics > summary")).toBeVisible();
          }
          const layout = await page.evaluate(() => {
            const scroller = document.querySelector(".workspace"), header = document.querySelector(".topbar");
            const footer = document.querySelector(".version-footer"), rail = document.querySelector(".sidebar");
            scroller.scrollTop = scroller.scrollHeight;
            const box = node => node.getBoundingClientRect();
            return {viewport: [innerWidth, innerHeight], header: box(header).toJSON(), scroller: box(scroller).toJSON(),
              footer: box(footer).toJSON(), rail: box(rail).toJSON(), clientWidth: scroller.clientWidth,
              scrollWidth: scroller.scrollWidth, pageScroll: scrollY, overflow: getComputedStyle(scroller).overflowY};
          });
          expect(layout.viewport).toEqual([width, height]);
          expect(layout.header.top).toBe(0);
          expect(layout.header.right).toBe(width);
          expect(layout.scroller.top).toBe(layout.header.bottom);
          expect(layout.scroller.bottom).toBe(height);
          expect(layout.overflow).toBe("auto");
          expect(layout.scrollWidth).toBe(layout.clientWidth);
          expect(layout.pageScroll).toBe(0);
          const gutter = width > 660 ? 24 : 16;
          expect(Math.abs(layout.footer.left - (width > 860 ? layout.rail.right : layout.scroller.left) - gutter)).toBeLessThanOrEqual(1);
          expect(Math.abs(layout.footer.right - layout.scroller.left - layout.clientWidth + gutter)).toBeLessThanOrEqual(1);
          expect(layout.footer.bottom).toBeLessThanOrEqual(height + 1);
        }
        const layout = await page.locator(".client-panel").evaluate(clientLayout);
        expect(layout.overflow).toBe(false);
        expect(layout.adjacent && layout.separated && layout.fits).toBe(true);
        for (const [label, value, minimum] of layout.gaps) expect(value, label).toBeGreaterThanOrEqual(minimum - 1);
        console.log(`client layout ${width}x${height} ${dark ? "dark" : "light"}`, JSON.stringify(layout));
        const workspace = page.locator(".workspace");
        await workspace.evaluate(node => { node.scrollTop = 0; });
        if (await workspace.evaluate(node => node.scrollHeight > node.clientHeight)) {
          await page.mouse.move(width - 30, Math.round(height / 2));
          await page.mouse.wheel(0, 800);
          await expect.poll(() => workspace.evaluate(node => node.scrollTop)).toBeGreaterThan(0);
          scrolled = true;
        }
        const summary = forms.first().locator("[data-manual] summary");
        await forms.first().getByRole("button", {name: "Проверить запись"}).focus();
        await page.keyboard.press("Tab");
        await expect(summary).toBeFocused();
        await expect(summary).toHaveCSS("outline-style", "solid");
        await page.keyboard.press("Enter");
        await expect(forms.first().locator("[data-manual]")).toHaveAttribute("open", "");
        await expect(forms.first().locator("[data-manual] pre")).toBeVisible();
        await page.keyboard.press("Space");
        await expect(forms.first().locator("[data-manual]")).not.toHaveAttribute("open", "");
        if (width >= 1920) {
          await workspace.evaluate(node => { node.scrollTop = 0; });
          await page.screenshot({path: testInfo.outputPath(`shell-${width}x${height}-${dark ? "dark" : "light"}.png`)});
          await page.locator(".client-panel").screenshot({path: testInfo.outputPath(`clients-${width}x${height}-${dark ? "dark" : "light"}.png`)});
        }
      }
    }
    expect(scrolled).toBe(true);
    const other = page.locator(".client").last().locator(".client-activity");
    const mcpURL = await page.locator("#mcp-endpoint").textContent();
    const headers = {Accept: "application/json, text/event-stream"};
    const initialized = await page.request.post(mcpURL, {headers, data: {
      jsonrpc: "2.0", id: 1, method: "initialize", params: {
        protocolVersion: "2025-11-25", capabilities: {}, clientInfo: {name: "playwright", version: "1"},
      },
    }});
    expect(initialized.status()).toBe(200);
    const session = initialized.headers()["mcp-session-id"];
    expect(Boolean(session)).toBe(true);
    const sessionHeaders = {...headers, "Mcp-Session-Id": session, "Mcp-Protocol-Version": "2025-11-25"};
    expect((await page.request.post(mcpURL, {headers: sessionHeaders,
      data: {jsonrpc: "2.0", method: "notifications/initialized"}})).status()).toBe(202);
    await expect(other.locator("[data-session]")).toHaveText("1");
    const disclosure = other.locator("summary");
    await expect(disclosure).toBeVisible();
    await disclosure.focus();
    await expect(other.locator("[data-session]")).toBeHidden();
    await page.keyboard.press("Space");
    await expect(other.locator("[data-session]")).toBeVisible();
    expect(await other.evaluate(node => node.scrollWidth <= node.clientWidth + 1)).toBe(true);
    expect((await page.request.delete(mcpURL, {headers: sessionHeaders})).status()).toBe(204);
    await expect(page.locator(".client-other [data-activity-note]")).toContainText("Подключений нет.");
    await expect(other.locator("[data-session]")).toBeVisible();
    await expect(other.locator("summary")).toBeVisible();
    await expect(other).toHaveAttribute("open", "");
    await expect(other.locator("[data-session]")).toHaveText("0");
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

async function localMCP(endpoint, client = "dump-fixture", request) {
  let session;
  let id = 0;
  async function send(method, params, notification = false) {
    const headers = {"content-type": "application/json", accept: "application/json, text/event-stream"};
    if (session) {
      headers["mcp-session-id"] = session;
      headers["mcp-protocol-version"] = "2025-11-25";
    }
    const data = {
      jsonrpc: "2.0", method, params, ...(notification ? {} : {id: ++id}),
    };
    const response = request ? await request.post(endpoint, {headers, data, maxRedirects: 0})
      : await fetch(endpoint, {method: "POST", headers, body: JSON.stringify(data)});
    expect(request ? response.ok() : response.ok).toBe(true);
    session ??= request ? response.headers()["mcp-session-id"] : response.headers.get("mcp-session-id");
    if (notification) return;
    const body = await response.text();
    const row = body.split("\n").find(line => line.startsWith("data: "));
    const message = JSON.parse(row ? row.slice(6) : body);
    expect(message.error).toBeUndefined();
    return message.result;
  }
  await send("initialize", {protocolVersion: "2025-11-25", capabilities: {}, clientInfo: {name: client, version: "1"}});
  await send("notifications/initialized", {}, true);
  return {
    tools: () => send("tools/list", {}),
    close: async () => {
      const headers = {
        "mcp-session-id": session, "mcp-protocol-version": "2025-11-25",
      };
      const response = request ? await request.delete(endpoint, {headers, maxRedirects: 0})
        : await fetch(endpoint, {method: "DELETE", headers});
      expect(request ? response.ok() : response.ok).toBe(true);
    },
    call: async (name, args = {}) => {
      const result = await send("tools/call", {name, arguments: args});
      return {error: result.isError ?? false, text: result.content.map(part => part.text || "").join("\n")};
    },
  };
}

async function dumpFixture(parent, name, modules = 1, marker = "маркерВыгрузки") {
  const root = join(parent, name);
  await mkdir(root, {recursive: true});
  await writeFile(join(root, "Configuration.xml"), `<MetaDataObject><Configuration><Properties><Name>${name}</Name></Properties></Configuration></MetaDataObject>`);
  const form = join(root, "Catalogs", "Goods", "Forms", "Item", "Ext");
  await mkdir(form, {recursive: true});
  await writeFile(join(form, "Form.xml"), '<Form><ChildItems><InputField name="Quantity" id="1"/></ChildItems>');
  const subsystems = join(root, "Subsystems");
  await mkdir(subsystems);
  await writeFile(join(subsystems, "Warehouse.xml"), '<MetaDataObject><Subsystem><Properties><Name>Warehouse</Name></Properties></Subsystem></MetaDataObject>');
  const contents = `Процедура Проверить()\n// ${marker}\n` + "Значение = ПолучитьКоличествоДокументов(Параметры, Владелец);\n".repeat(modules > 1 ? 180 : 1) + "КонецПроцедуры\n";
  for (let start = 0; start < modules; start += 48) {
    await Promise.all(Array.from({length: Math.min(48, modules - start)}, async (_, i) => {
      const path = join(root, "CommonModules", `Code${start+i}`, "Ext");
      await mkdir(path, {recursive: true});
      await writeFile(join(path, "Module.bsl"), contents);
    }));
  }
  return root;
}

test("dump path whitespace and field errors stay tied to the submitted input", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(60_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-input-dump-"));
  let editor;
  try {
    const source = await dumpFixture(home, "Учебная папка");
    const trailing = await dumpFixture(home, "Папка с пробелом ");
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "dump");
    const input = page.locator("#dump-path");
    const apply = page.locator('#dump-form button[value="apply"]');
    const sourceStatus = page.locator("#dump-source-status");
    await page.locator("#dump-mode").selectOption("http");
    await expect(page.locator("#dump-path-help")).not.toContainText("проверьте пробелы");
    await input.fill(`  ${source}`);
    const revision = page.locator('#dump-form input[name="revision"]');
    const before = await revision.inputValue();
    const heldApply = await holdBrowserReply(page, "dump-action");
    const sent = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/dump-action"));
    try {
      await input.press("Enter");
      const response = await sent;
      expect(response.ok()).toBe(true);
      expect(new URLSearchParams(response.request().postData()).get("path")).toBe(source);
      await expect(input).toHaveValue(source);
      await input.fill(trailing);
      await expect(apply).toBeDisabled();
    } finally {
      await heldApply.evaluate(done => done());
      await heldApply.dispose();
    }
    await expect(page.locator("#dump-active")).toHaveText(source);
    await expect(apply).toBeEnabled();
    await expect(input).toHaveValue(trailing);
    await expect(revision).not.toHaveValue(before);
    await expect(sourceStatus).toHaveText("Подключение по HTTP не настроено. Выгрузка доступна.");
    await expect(page.locator("#source-status-label")).toHaveText("Источник — Выгрузка");
    await expect(page.locator("#source-status-label")).toBeVisible();
    await input.fill(source);
    await expect(page.locator("#dump-mode-help")).toHaveText("Структура и код читаются из файлов. Настройте HTTP-подключение, чтобы читать данные базы.");

    await input.fill("relative");
    await clickSourceAction(apply);
    await expect(page.locator("#dump-path-error")).toBeVisible();
    await expect(input).toHaveAttribute("aria-invalid", "true");
    await expect(input).toHaveAttribute("aria-describedby", /dump-path-error/);
    await expect(input).toBeFocused();
    for (const dark of [false, true]) {
      if (dark) await page.locator("#theme").click();
      for (const width of [390, 1180]) {
        await page.setViewportSize({width, height: 900});
        const layout = await page.evaluate(() => {
          const row = document.querySelector("#dump-path").closest(".folder-field").getBoundingClientRect();
          const error = document.querySelector("#dump-path-error").getBoundingClientRect();
          const workspace = document.querySelector(".workspace");
          return {gap: error.top - row.bottom, overflow: workspace.scrollWidth > workspace.clientWidth};
        });
        expect(layout.gap).toBeGreaterThanOrEqual(5);
        expect(layout.overflow).toBe(false);
      }
    }
    const advanced = page.locator("#dump-advanced");
    await advanced.locator("summary").click();
    await page.locator("#dump-deep-scan").fill("0");
    await advanced.locator("summary").click();
    await clickSourceAction(apply);
    await expect(advanced).toHaveJSProperty("open", true);
    await expect(page.locator("#dump-deep-scan-error")).toBeVisible();
    await expect(page.locator("#dump-deep-scan")).toBeFocused();
    await page.locator("#dump-deep-scan").fill("64");

    await page.setViewportSize({width: 360, height: 740});
    await page.emulateMedia({reducedMotion: "reduce"});
    const shellPosition = () => page.evaluate(() => {
      const workspace = document.querySelector(".workspace").getBoundingClientRect();
      return {window: window.scrollY, body: document.body.scrollTop,
        headerGap: workspace.top - document.querySelector(".topbar").getBoundingClientRect().bottom,
        bottomGap: innerHeight - workspace.bottom};
    });
    const fixedShell = {window: 0, body: 0, headerGap: 0, bottomGap: 0};
    const placeActionAtBottom = () => apply.evaluate(button => {
      const workspace = button.closest(".workspace");
      workspace.scrollTop += button.getBoundingClientRect().bottom - innerHeight + 8;
      return button.getBoundingClientRect().bottom;
    });
    const outcome = page.locator("#dump-result");
    await input.fill(source + " ");
    expect(await placeActionAtBottom()).toBeGreaterThan(710);
    await clickSourceAction(apply);
    await expect(outcome).toHaveClass(/error/);
    await expect(outcome).toBeInViewport({ratio: 0.9});
    expect(await shellPosition()).toEqual(fixedShell);
    await expect(page.locator("#dump-active")).toHaveText(source);
    await expect(input).toHaveValue(source + " ");
    await page.route("**/choose-folder", route => route.fulfill({status: 200, json: {FolderChoice: {Outcome: "selected", Path: trailing}}}));
    await page.locator('[data-choose-folder="dump-path"]').click();
    await expect(input).toHaveValue(trailing);
    let releaseIndex;
    const indexHeld = new Promise(resolve => { releaseIndex = resolve; });
    await page.route("**/dump-action", async route => {
      await indexHeld;
      await route.continue();
    }, {times: 1});
    try {
      expect(await placeActionAtBottom()).toBeGreaterThan(710);
      await clickSourceAction(apply);
      await expect(page.locator("#dump-progress-box")).toBeInViewport({ratio: 0.9});
      await expect(apply).toBeDisabled();
      expect(await shellPosition()).toEqual(fixedShell);
    } finally {
      releaseIndex();
    }
    await expect(page.locator("#dump-active")).toHaveText(trailing);
    await expect(input).toHaveValue(trailing);
    await expect(outcome).toContainText("Индекс готов.");
    await expect(outcome).toBeInViewport({ratio: 0.9});
    expect(await shellPosition()).toEqual(fixedShell);

    await openSection(page, "service");
    const stopped = waitForChild(editor.app);
    await confirmServiceStop(page);
    await expect(page.locator("#source-status-label")).toHaveText("Служба MCP завершена");
    expect(await stopped).toEqual({code: 0, signal: null});
    await openSection(page, "dump");
    await expect(page.locator("#dump-source")).toHaveText("Служба остановлена");
    await expect(sourceStatus).toBeHidden();
    await expect(apply).toBeDisabled();
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("field feedback preserves help and only opens the current action's disclosure", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-feedback-"));
  const editor = await startEditor(home);
  try {
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "service");
    const cache = page.locator("#dump-cache");
    await expect(cache).toHaveAttribute("aria-describedby", "dump-cache-help");
    await expect(page.locator("#dump-cache-help")).not.toBeEmpty();
    const result = await page.evaluate(async () => {
      const {showFieldError, focusFieldError} = await import("/inputs.js");
      const field = document.getElementById("dump-cache");
      const panel = field.closest("details");
      const origin = document.getElementById("stop");
      const summary = panel.querySelector("summary");
      panel.open = false;
      showFieldError(field, "Укажите путь");
      summary.focus();
      focusFieldError(field, origin);
      const stayed = !panel.open && document.activeElement === summary;
      summary.blur();
      focusFieldError(field, panel.querySelector("button"));
      const closed = !panel.open && document.activeElement === document.body;
      origin.focus();
      focusFieldError(field, origin);
      return {stayed, closed, revealed: panel.open && !panel.classList.contains("instant-reveal") && !field.closest("[inert]")};
    });
    expect(result).toEqual({stayed: true, closed: true, revealed: true});
    await expect(cache).toBeFocused();
    await expect(cache).toHaveAttribute("aria-invalid", "true");
    await expect(cache).toHaveAttribute("aria-describedby", "dump-cache-help dump-cache-error");
    await expect(page.locator("#dump-cache-error")).toBeVisible();
    await cache.fill("local");
    await expect(page.locator("#dump-cache-error")).toBeHidden();
    await expect(cache).not.toHaveAttribute("aria-invalid");
    await expect(cache).toHaveAttribute("aria-describedby", "dump-cache-help");
    await openSection(page, "dump");
    await expect(page.locator("#dump-cache-directory")).toHaveAttribute("aria-describedby", "dump-cache-directory-help");
    await expect(page.locator("#dump-cache-directory-help")).not.toBeEmpty();
  } finally {
    await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("client, EPF, project and cache errors identify the affected control", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(60_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-input-fields-"));
  const bins = join(home, "bin"), codex = join(home, "codex");
  let editor;
  try {
    const gap = async (upper, lower) => {
      const a = await page.locator(upper).boundingBox(), b = await page.locator(lower).boundingBox();
      expect(b.y - (a.y + a.height)).toBeGreaterThanOrEqual(5);
    };
    await mkdir(bins, {mode: 0o700});
    await mkdir(codex, {mode: 0o700});
    await writeFile(join(bins, "open"), "#!/bin/sh\nexit 1\n", {mode: 0o700});
    await writeFile(join(bins, "codex"), `#!/bin/sh\nprintf '%s' '{"name":"taken","enabled":true,"transport":{"type":"stdio","command":"/usr/bin/true"}}'\n`, {mode: 0o700});
    await writeFile(join(codex, "config.toml"), '[mcp_servers.taken]\ncommand = "/usr/bin/true"\n', {mode: 0o600});
    editor = await startEditor(home, {PATH: bins, CODEX_HOME: codex});
    await openEditor(page, editor.launcher, editor.app);

    await page.locator("#name").fill("  Учебная база  ");
    await page.locator("#base").fill("  http://127.0.0.1:9/hs/mcp  ");
    await page.locator("#user").fill(" пользователь ");
    await page.locator("#password").fill(" пароль ");
    const saved = page.waitForRequest(request => request.method() === "POST" && request.url().endsWith("/save"));
    await save(page);
    const savedFields = new URLSearchParams((await saved).postData());
    expect(savedFields.get("name")).toBe("Учебная база");
    expect(savedFields.get("base")).toBe("http://127.0.0.1:9/hs/mcp");
    expect(savedFields.get("user")).toBe(" пользователь ");
    expect(savedFields.get("password")).toBe(" пароль ");
    await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
    await expect(page.locator('#action-toasts [data-announcement="polite"]')).toBeEmpty();
    await expect(page.locator("#summary")).toContainText("Настройки подключения сохранены");

    await openSection(page, "epf");
    await page.locator("#epf-expert > summary").click();
    await page.locator("#epf-mode").selectOption("file");
    await page.locator("#epf-listen-port").fill("12045");
    await page.locator("#epf-code-file").fill("relative");
    await page.locator("#epf-options-apply").click();
    await expect(page.locator("#epf-code-file-error")).toBeVisible();
    await expect(page.locator("#epf-code-file")).toBeFocused();
    await gap("#epf-code-file", "#epf-code-file-error");
    await page.locator("#epf-code-file").fill(`  ${join(home, "код ")}`);
    await page.locator("#epf-web-origin").fill("  https://example.test/not-an-origin  ");
    await page.locator("#epf-options-apply").click();
    await expect(page.locator("#epf-web-origin-error")).toBeVisible();
    await expect(page.locator("#epf-web-origin")).toBeFocused();
    await gap("#epf-web-origin", "#epf-web-origin-error");
    await expect(page.locator("#epf-code-file")).toHaveValue(join(home, "код "));
    await expect(page.locator("#epf-error")).toBeHidden();

    await openSection(page, "dump");
    await expect(page.locator("#dump #dump-content > .a-options > #project-options")).toHaveCount(1);
    await page.locator("#project-options > summary").click();
    await page.locator("#project-root").fill("relative");
    await page.getByRole("button", {name: "Сохранить параметры проекта"}).click();
    await expect(page.locator("#project-root-error")).toBeVisible();
    await expect(page.locator("#project-root")).toBeFocused();
    await gap("#project-root", "#project-root-error");
    await page.locator("#project-root").fill(home);
    await page.locator("#project-designer-options > summary").click();
    await gap("#project-designer-options .project-body > .hint:first-child", "#project-platform-label-field");
    const designer = page.locator("#project-designer-options");
    await designer.evaluate(node => Promise.allSettled(node.getAnimations({subtree: true}).map(a => a.finished)));
    const nativeError = page.locator("#project-native-error");
    const clipped = await observeFocusClip(nativeError);
    await page.locator("#project-file-db").fill("relative");
    await page.getByRole("button", {name: "Сохранить параметры проекта"}).press("Enter");
    await expect(nativeError).toBeFocused();
    expect(await clipped()).toBe(0);
    await expect(nativeError).toBeInViewport({ratio: 1});
    await page.locator("#project-file-db").fill("relative-again");
    await page.locator("#project-designer-options > summary").click();
    await page.getByRole("button", {name: "Сохранить параметры проекта"}).click();
    await expect(page.locator("#project-designer-options")).toHaveJSProperty("open", true);
    await expect(page.locator("#project-native-error")).toBeVisible();
    await page.locator("#project-file-db").fill("");
    const savedProject = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/project-options"));
    await page.getByRole("button", {name: "Сохранить параметры проекта"}).click();
    const projectResponse = await savedProject;
    expect(projectResponse.ok()).toBe(true);
    const {Project} = await projectResponse.json();
    expect(Project.Saved.Root).toBe(home);
    expect(Project.Pending).toBe(false);
    await expect(page.locator('#project-settings input[name="revision"]')).toHaveValue(String(Project.Saved.Revision));
    await expect(page.locator("#project-status")).toBeHidden();
    await page.locator("#project-manifest").fill("missing.xml");
    await page.getByRole("button", {name: "Проверить исходники"}).click();
    await expect(page.locator("#project-manifest-error")).toBeVisible();
    await gap("#project-manifest", "#project-manifest-error");

    await openSection(page, "service");
    await page.locator("#diagnostics-title").click();
    await page.locator("#dump-cache").fill("relative");
    await page.getByRole("button", {name: "Применить папку кеша"}).click();
    await expect(page.locator("#dump-cache-error")).toBeVisible();
    await expect(page.locator("#dump-cache")).toHaveValue("relative");
    await expect(page.locator("#dump-cache")).toBeFocused();
    await gap("#dump-cache", "#dump-cache-error");

    await openSection(page, "clients");
    await expandClient(page.locator('[data-client="codex"]'));
    const name = page.locator("#client-codex");
    await name.fill("");
    await name.pressSequentially("a b");
    await expect(name).toHaveValue("a b");
    await name.fill("  taken  ");
    const clientRequest = page.waitForRequest(request => request.method() === "POST" && request.url().endsWith("/client"));
    await name.press("Enter");
    await expect(name).toHaveValue("taken");
    expect(new URLSearchParams((await clientRequest).postData()).get("name")).toBe("taken");
    await expect(page.locator("#client-codex-error")).toContainText("Имя занято");
    await expect(page.locator('[data-client="codex"] [data-registration]')).toBeHidden();
    await expect(name).toHaveAttribute("aria-invalid", "true");
    await expect(name).toBeFocused();
    await gap("#client-codex", "#client-codex-error");
    await name.fill("  taken  ");
    const clickedRequest = page.waitForRequest(request => request.method() === "POST" && request.url().endsWith("/client"));
    await page.locator('[data-client="codex"]').getByRole("button", {name: "Проверить запись"}).click();
    expect(new URLSearchParams((await clickedRequest).postData()).get("name")).toBe("taken");
    await expect(page.locator("#client-codex-error")).toContainText("Имя занято");

    await page.locator("#stdio-export > summary").click();
    await expect(page.locator("#stdio-name")).toBeEnabled();
    await page.locator("#stdio-name").fill("  one  ");
    await page.locator("#stdio-source").selectOption("epf");
    await page.locator("#stdio-epf-port").fill("12045");
    await page.locator("#stdio-epf-file").fill(join(home, "код-stdio"));
    await page.locator("#stdio-epf-name").fill("a".repeat(65));
    await page.getByRole("button", {name: "Подготовить запись stdio"}).click();
    await expect(page.locator("#stdio-epf-name")).toHaveValue("a".repeat(65));
    await expect(page.locator("#stdio-epf-name-error")).toBeVisible();
    await page.locator("#stdio-epf-name").fill("two words");
    await page.getByRole("button", {name: "Подготовить запись stdio"}).click();
    await expect(page.locator("#stdio-epf-name-error")).toBeVisible();
    await expect(page.locator("#stdio-epf-name")).toHaveAttribute("aria-describedby", /stdio-epf-name-error/);
    await expect(page.locator("#stdio-epf-name")).toBeFocused();
    await page.locator("#stdio-epf-name").fill("separate");
    await page.locator("#stdio-epf-file").fill("relative");
    await page.getByRole("button", {name: "Подготовить запись stdio"}).click();
    await expect(page.locator("#stdio-epf-file-error")).toBeVisible();
    await expect(page.locator("#stdio-epf-file")).toBeFocused();
    await expect(page.locator("#stdio-name")).toHaveValue("one");
    await gap("#stdio-epf-file", "#stdio-epf-file-error");
    await page.locator("#stdio-source").selectOption("offline");
    await page.getByRole("button", {name: "Подготовить запись stdio"}).click();
    await expect(page.locator("#stdio-error")).toBeVisible();
    await page.locator("#stdio-error").evaluate(node =>
      Promise.allSettled(node.parentElement.getAnimations().map(a => a.finished)));
    await gap("#stdio-error", '#stdio-form button[type="submit"]');
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("a delayed field refusal does not steal focus after navigation", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-input-late-"));
  let editor, release;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "dump");
    await page.locator("#dump-path").fill("relative");
    release = await holdBrowserReply(page, "dump-action");
    const response = page.waitForResponse(reply => reply.request().method() === "POST" && reply.url().endsWith("/dump-action"));
    await clickSourceAction(page.locator('#dump-form button[value="apply"]'));
    expect((await response).status()).toBe(400);
    await openSection(page, "clients");
    await release.evaluate(done => done());
    await expect(page.locator("#clients-title")).toBeFocused();
    await openSection(page, "dump");
    await expect(page.locator("#dump-path-error")).toBeVisible();
  } finally {
    if (release) {
      await release.evaluate(done => done()).catch(() => {});
      await release.dispose();
    }
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

function firstChatUpstream(isHealthy = () => true, version = "0.4.10") {
  return createServer((request, response) => {
    response.setHeader("content-type", "application/json");
    if (!isHealthy()) {
      response.writeHead(503).end("{}");
      return;
    }
    response.end(JSON.stringify({name: "УчебнаяКонфигурация", version}));
  });
}

test("primary links retain text contrast in both themes", async ({page}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(60_000);
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-primary-contrast-")));
  const upstream = firstChatUpstream();
  let editor;
  try {
    await page.emulateMedia({reducedMotion: "reduce"});
    await page.setViewportSize({width: 1366, height: 768});
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    const measure = async (label, link) => {
      await expect(link).toBeVisible();
      await expect(link).toHaveClass(/button-primary/);
      for (const theme of ["light", "dark"]) {
        await page.emulateMedia({colorScheme: theme});
        await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
        const check = async state => {
          const {color, backgroundColor} = await link.evaluate(node => {
            const styles = getComputedStyle(node);
            return {color: styles.color, backgroundColor: styles.backgroundColor};
          });
          const ratio = contrast(color, buttonColor(backgroundColor));
          console.log(`contrast ${label} ${theme} ${state}: ${ratio.toFixed(3)}`);
          expect.soft(ratio, `${label} ${theme} ${state}`).toBeGreaterThanOrEqual(4.5);
        };
        await page.mouse.move(1, 1);
        await check("normal");
        await link.hover();
        await expect.poll(() => link.evaluate(node => node.matches(":hover"))).toBe(true);
        await check("hover");
        await page.mouse.move(1, 1);
        await link.focus();
        await page.keyboard.press("Tab");
        await page.keyboard.press("Shift+Tab");
        await expect(link).toBeFocused();
        await expect(link).toHaveCSS("outline-style", "solid");
        await check("focus");
        await page.screenshot({path: testInfo.outputPath(`${label}-${theme}.png`)});
      }
    };
    await openSection(page, "dump");
    const source = await dumpFixture(home, "Учебная выгрузка");
    await page.locator("#dump-path").fill(source);
    await page.locator("#dump-mode").selectOption("offline");
    await clickSourceAction(page.locator('#dump-form button[value="apply"]'));
    await expect(page.locator("#dump-active")).toHaveText(source);
    await expect(page.locator("#dump-result")).toContainText("Индекс готов");
    await measure("dump-clients", page.locator("#dump-first-query a"));
    await openSection(page, "service");
    await page.locator("#diagnostics-title").click();
    await measure("journal", page.locator("#diagnostics-open"));

    upstream.listen(0, "127.0.0.1");
    await once(upstream, "listening");
    await openSection(page, "connection");
    await page.locator("#name").fill("Учебная база");
    await page.locator("#base").fill(`http://127.0.0.1:${upstream.address().port}/test/hs/mcp`);
    await page.locator("#no-password").check();
    await save(page);
    await expect(page.locator("#summary")).toContainText("Настройки подключения сохранены");
    await page.locator("#connection-source-link").click();
    await expect(page.locator("#dump-title")).toBeFocused();
    await clickSourceAction(page.getByRole("button", {name: "Использовать только базу", exact: true}));
    await expect(page.locator("#dump [data-return-result]")).toHaveAttribute("data-tone", "success");
    await openSection(page, "connection");
    await probe(page);
    await expect(page.locator("#clients-after-check a")).toBeVisible({timeout: 12_000});
    await measure("http-clients", page.locator("#clients-after-check a"));
  } finally {
    if (editor) await stopEditor(editor.app);
    upstream.close();
    await rm(home, {recursive: true, force: true});
  }
});

test("a disconnected probe replaces the wait with one animated, accessible error", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-probe-error-"));
  let editor, release;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.locator("#name").fill("Учебная база");
    await page.locator("#base").fill("http://127.0.0.1:9/hs/mcp");
    await page.locator("#no-password").check();
    const held = new Promise(resolve => { release = resolve; });
    await page.route("**/probe", async route => { await held; await route.abort(); });
    const check = page.locator('#settings button[value="probe"]'), error = page.locator("#error");
    await check.click();
    await expect(page.locator("#summary")).toHaveText("Проверяем подключение…");
    const values = await error.evaluateHandle(async el => {
      const box = el.closest("#connection-response"), body = box.firstElementChild;
      await Promise.all(box.getAnimations({subtree: true}).map(a => a.finished));
      const frames = [];
      const observer = new MutationObserver(() => {
        if (el.hidden) return;
        observer.disconnect();
        const sample = () => {
          frames.push(Number(getComputedStyle(body).opacity));
          if (body.getAnimations().length) requestAnimationFrame(sample);
        };
        sample();
      });
      observer.observe(el, {attributeFilter: ["hidden"]});
      return frames;
    });
    release();
    await expect(error).toContainText("Проверка 1С не завершилась");
    await expect(page.locator("#summary")).toBeHidden();
    await expect(check).toBeFocused();
    await expect.poll(() => values.evaluate(frames => frames.at(-1))).toBe(1);
    expect((await values.jsonValue()).some(v => v > 0 && v < 1)).toBe(true);
    await page.keyboard.press("Tab");
    await expect(page.locator('#settings button[value="save"]')).toBeFocused();
  } finally {
    release?.();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("connection feedback keeps the result, next step and keyboard focus together", async ({page}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-visible-feedback-"));
  let healthy = true;
  const upstream = firstChatUpstream(() => healthy, "0.4.8");
  let editor, release;
  try {
    upstream.listen(0, "127.0.0.1");
    await once(upstream, "listening");
    await page.setViewportSize({width: 390, height: 844});
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await expect(page.locator("#source-status")).toBeHidden();
    const request = page.locator('#settings button[value="probe"]');
    const address = page.locator("#base");
    const summary = page.locator("#summary");
    const next = page.locator("#clients-after-check a");
    const workspace = page.locator(".workspace");
    const heading = page.locator("#settings-title");
    const empty = page.locator(".action-toast");
    await page.locator("#name").fill("Учебная база");
    const validAddress = `http://127.0.0.1:${upstream.address().port}/test/hs/mcp`;
    await address.fill(validAddress);
    await page.locator("#no-password").check();
    await save(page);
    await expect(summary).toContainText("Настройки подключения сохранены");
    await expect(empty).toHaveCount(0);

    const check = async () => {
      await request.focus();
      const lower = await request.evaluate(node => {
        const scroller = node.closest(".workspace");
        scroller.scrollTop += node.getBoundingClientRect().bottom - (innerHeight - 22);
        return node.getBoundingClientRect().bottom;
      });
      expect(lower).toBeGreaterThan(780);
      release = await holdBrowserReply(page, "probe");
      const receipt = page.waitForResponse(item => item.request().method() === "POST" && item.url().endsWith("/probe"));
      await page.keyboard.press("Enter");
      await expect(summary).toHaveText("Проверяем подключение…");
      await expect(summary).toBeInViewport({ratio: 1});
      await expect(request).toBeInViewport({ratio: 1});
      expect((await receipt).status()).toBe(200);
    };
    const deliver = async () => {
      await release.evaluate(done => done());
      await release.dispose();
      release = undefined;
    };
    const reveals = await observePanelHeight(page.locator("#clients-after-check"));
    await check();
    await deliver();
    await expect(summary).toContainText("Связь с 1С подтверждена");
    await expect(page.locator("#version")).toContainText("Расширение 0.4.8 устарело. Можно продолжить");
    await expect(page.locator("#version")).toContainText("0.4.10");
    await expect(page.locator("#version")).toBeInViewport({ratio: 1});
    await expect(summary).toBeInViewport({ratio: 1});
    await expect(next).toBeInViewport({ratio: 1});
    await expect(next).toHaveClass(/button-primary/);
    await expect(page.locator('#settings button[value="save-probe"]')).not.toHaveClass(/button-primary/);
    expect.soft(await reveals()).toContain(true);
    await expect(request).toBeInViewport({ratio: 1});
    await expect(request).toBeFocused();
    await expect(empty).toHaveCount(0);
    await page.screenshot({path: testInfo.outputPath("connection-result-390.png")});
    await page.keyboard.press("Tab");
    await expect(page.locator('#settings button[value="save"]')).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(next).toBeFocused();

    healthy = false;
    await check();
    await deliver();
    await expect(page.locator("#status")).toHaveAttribute("data-tone", "error");
    await expect(summary).toBeInViewport({ratio: 1});
    await expect(request).toBeFocused();
    await expect(next).toBeHidden();
    await expect(empty).toHaveCount(0);
    await page.keyboard.press("Tab");
    await expect(page.locator('#settings button[value="save"]')).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(page.locator(".connection-actions-help summary")).toBeFocused();

    await check();
    await openSection(page, "clients");
    await deliver();
    await expect(page.locator("#clients-title")).toBeFocused();
    await expect(empty).toHaveCount(1);
    await expect(empty).toHaveAttribute("data-kind", "error");
    await empty.getByRole("button").click();
    await expect(empty).toHaveCount(0);
    await openSection(page, "connection");
    await expect(heading).toBeFocused();

    await check();
    await workspace.hover({position: {x: 150, y: 120}});
    await page.mouse.wheel(0, -1800);
    await expect.poll(() => workspace.evaluate(node => node.scrollTop)).toBe(0);
    await deliver();
    await expect(page.locator("#status")).toHaveAttribute("data-tone", "error");
    await expect(request).not.toBeFocused();
    expect(await workspace.evaluate(node => node.scrollTop)).toBe(0);

    await page.setViewportSize({width: 360, height: 740});
    await page.locator('#extension-install > .hint [data-service-address]').click();
    await expect(address).toBeFocused();
    for (const selector of ['label[for="base"]', "#base", "#base-hint"]) {
      await expect(page.locator(selector)).toBeInViewport({ratio: 1});
    }
    await page.setViewportSize({width: 1024, height: 768});
    await address.fill("ошибка адреса");
    await request.click();
    await expect(address).toBeFocused();
    await expect(address).toHaveAttribute("aria-describedby", /base-error/);
    await expect(page.locator("#base-error")).toBeInViewport({ratio: 1});
    await expect(page.locator("#base-error")).toContainText("полный адрес сервиса");
    await expect(page.locator("#source-status")).toHaveText("Сейчас используется сохранённый HTTP-профиль");
    await expect(page.locator("#source-status")).toHaveAttribute("data-tone", "");
    await expect(page.locator('#settings button[value="save-probe"]')).toHaveClass(/button-primary/);
    await expect(empty).toHaveCount(0);
    await page.screenshot({path: testInfo.outputPath("connection-field-error-1024.png")});
    await address.fill(validAddress);
    await expect(page.locator("#base-error")).toBeHidden();
    await expect(address).toHaveAttribute("aria-describedby", "base-hint");
  } finally {
    if (release) {
      await release.evaluate(done => done()).catch(() => {});
      await release.dispose();
    }
    upstream.close();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("client feedback states the cause and groups repeated offscreen results by entry", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-client-feedback-"));
  let editor;
  try {
    await page.emulateMedia({reducedMotion: "reduce"});
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "clients");
    await expandClient(page.locator('[data-client="codex"]'));
    const codex = page.locator('[data-client="codex"]');
    const claude = page.locator('[data-client="claude"]');
    await page.setViewportSize({width: 1024, height: 768});
    const name = codex.locator('#client-codex');
    const nameError = codex.locator('#client-codex-error');
    const status = codex.locator("[data-registration]");
    const toggle = codex.locator(".client-toggle");
    const notice = page.locator("#field-announcement");
    await name.fill("");
    await name.press("Enter");
    const validation = "Укажите имя из строчных латинских букв, цифр, дефиса или подчёркивания";
    await expect(nameError).toHaveText(validation);
    await expect(nameError).toBeVisible();
    await expect(status).toBeHidden();
    await expect(notice).toHaveText(validation);
    await toggle.click();
    await expect(status).toBeVisible();
    await expect(status).toHaveText("Проверьте имя");
    await expect(status).toHaveAttribute("aria-live", "off");
    await expect(nameError).toBeHidden();
    await toggle.click();
    await expect(nameError).toBeVisible();
    await expect(status).toBeHidden();
    await name.fill("feenlace-1c");
    const codexReason = "Редактор не нашёл команду codex в PATH.";
    const toast = page.locator(".action-toast");
    const codexToast = toast.filter({hasText: codexReason});
    const check = client => client.getByRole("button", {name: "Проверить запись"});
    for (const button of [codex.getByRole("button", {name: "Настроить Codex"}), check(codex)]) {
      const finished = page.waitForResponse(reply => reply.request().method() === "POST" && reply.url().endsWith("/client"));
      await button.click();
      expect((await finished).ok()).toBe(true);
      await expect(button).toBeFocused();
      await expect.soft(codex.locator("[data-registration]")).not.toContainText(codexReason);
      const explanation = codex.locator("[data-client-notice]");
      await expect(explanation).toBeVisible();
      await expect(explanation).toContainText(codexReason);
      await expect(explanation).toHaveAttribute("data-tone", /^(warning|error)$/);
      expect(await explanation.getAttribute("aria-live")).toBeNull();
      await expect(codex.locator("[data-manual]")).toBeVisible();
      await expect(toast).toHaveCount(0);
    }
    const offscreen = async button => {
      const release = await holdBrowserReply(page, "client");
      try {
        await button.click();
        await openSection(page, "service");
      } finally {
        await release.evaluate(done => done());
        await release.dispose();
      }
      await expect(page.locator("#service-title")).toBeFocused();
    };
    await offscreen(check(codex));
    await expect(codexToast).toHaveCount(1);
    await openSection(page, "clients");
    await offscreen(check(codex));
    await expect(codexToast).toHaveCount(1);
    await openSection(page, "clients");
    await expandClient(claude);
    await offscreen(check(claude));
    await expect(toast).toHaveCount(2);
    await expect(toast.filter({hasText: "Claude Code"})).toHaveCount(1);
    await expect(codexToast).toHaveCount(1);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("client errors arriving after Stop preserve the stopped state", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-client-late-stop-"));
  let editor, release, holdCodex = false;
  const held = new Promise(resolve => { release = resolve; });
  try {
    await page.route("**/client", async route => {
      const fields = new URLSearchParams(route.request().postData());
      if (fields.get("action") !== "status" || (fields.get("client") === "codex" && !holdCodex)) {
        await route.continue();
        return;
      }
      await held;
      await route.fulfill({status: 200, contentType: "application/json", body: "{"});
    });
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "clients");
    await expandClient(page.locator('[data-client="codex"]'));
    const codex = page.locator('[data-client="codex"]');
    const claude = page.locator('[data-client="claude"]');
    const working = row => row.locator("form.registration");
    const heading = row => row.locator("[data-registration]");
    const explanation = row => row.locator("[data-client-notice]");
    await expect(working(claude)).toHaveAttribute("data-working", "true");
    const check = codex.getByRole("button", {name: "Проверить запись"});
    await expect(check).toBeEnabled();
    holdCodex = true;
    await check.click();
    await expect(working(codex)).toHaveAttribute("data-working", "true");
    await openSection(page, "service");
    await confirmServiceStop(page);
    await expect(page.locator("#stop-result")).toContainText("Служба остановлена");
    await openSection(page, "clients");
    await expandClient(claude);
    for (const row of [codex, claude]) {
      await expect(heading(row)).toHaveText("Служба завершена");
      await expect(explanation(row)).toHaveText("Проверьте запись после запуска службы.");
    }
    release();
    for (const row of [codex, claude]) {
      await expect(working(row)).toHaveAttribute("data-working", "false");
      await expect(heading(row)).toHaveText("Служба завершена");
      await expect(explanation(row)).toHaveText("Проверьте запись после запуска службы.");
      await expectClientActivitySurface(row, "Активность недоступна.", "warning");
    }
    await expectClientActivitySurface(page.locator("#clients .client-other"), "Активность недоступна.", "warning");
    const error = page.locator(".action-toast").filter({hasText: "Не удалось прочитать ответ."});
    await expect(error).toHaveCount(1);
    await expect(check).toBeDisabled();
  } finally {
    release();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("client management confirms removal and Enter checks without creating a record", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-client-confirmation-")));
  const bins = join(home, "bin"), claude = join(home, "isolated-claude");
  let editor;
  try {
    await mkdir(bins, {mode: 0o700});
    await mkdir(claude, {mode: 0o700});
    await writeFile(join(bins, "claude"), "#!/bin/sh\nexit 9\n", {mode: 0o700});
    const config = join(claude, ".claude.json");
    await writeFile(config, '{"neighbor":9007199254740993}\n', {mode: 0o600});
    const original = await readFile(config, "utf8");
    editor = await startEditor(home, {PATH: bins, CLAUDE_CONFIG_DIR: claude});
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "clients");
    const client = page.locator('[data-client="claude"]');
    await expandClient(client);
    const input = client.locator('[name="name"]');
    await input.fill("fixture-confirm");
    const mutations = [];
    page.on("request", request => {
      if (request.method() === "POST" && request.url().endsWith("/client")) {
        mutations.push(new URLSearchParams(request.postData()).get("action"));
      }
    });
    const passive = page.waitForResponse(item => item.request().method() === "POST" && item.url().endsWith("/client"));
    await input.press("Enter");
    expect((await passive).status()).toBe(200);
    expect(mutations).toEqual(["status"]);
    expect(await readFile(config, "utf8")).toBe(original);
    const add = client.getByRole("button", {name: "Настроить Claude Code"});
    await expect.soft(client.locator("#client-claude-write-hint")).toHaveCount(0, {timeout: 1000});
    for (const width of [1180, 390]) {
      await page.setViewportSize({width, height: 900});
      await expect(add).toBeVisible();
      expect.soft(await add.getAttribute("aria-describedby")).toBeNull();
      await expect(input).toHaveAttribute("aria-describedby", "client-claude-help");
    }
    await add.click();
    await expect(client.locator("[data-registration]")).toContainText("Прямое MCP-подключение добавлено");
    const withRecord = await readFile(config, "utf8");
    expect(JSON.parse(withRecord).mcpServers["fixture-confirm"].type).toBe("http");
    const remove = client.getByRole("button", {name: "Удалить запись", exact: true});
    await expect(add).toBeHidden();
    await expect(remove).toBeVisible();
    expect(await remove.getAttribute("aria-describedby")).toBeNull();
    const dialog = client.locator("dialog");
    const transitions = await dialog.evaluateHandle(node => {
      const modes = [];
      node.addEventListener("transitionrun", event => {
        if (event.target === node && event.propertyName === "translate" && !event.pseudoElement) {
          modes.push([node.matches(":modal"), getComputedStyle(node).opacity, getComputedStyle(node.firstElementChild).visibility]);
        }
      });
      return modes;
    });
    await remove.click();
    const confirmation = client.getByRole("dialog", {name: "Удалить запись Claude Code"});
    await expect(confirmation).toBeVisible();
    await expect(confirmation).toContainText("fixture-confirm");
    await expect(dialog).toHaveCSS("translate", "none");
    await page.keyboard.press("Escape");
    await expect(confirmation).toBeHidden();
    await expect(remove).toBeFocused();
    await expect(dialog).toBeHidden();
    expect(await transitions.jsonValue()).toEqual([[true, "1", "visible"], [false, "1", "hidden"]]);
    expect(mutations).toEqual(["status", "add"]);
    expect(await readFile(config, "utf8")).toBe(withRecord);
    await remove.click();
    const reduced = await dialog.evaluateHandle(node => {
      const state = {};
      matchMedia("(prefers-reduced-motion: reduce)").addEventListener("change", () => {
        state.closed = !node.open && !node.getClientRects().length;
      }, {once: true});
      return state;
    });
    await confirmation.getByRole("button", {name: "Отмена"}).click();
    await page.emulateMedia({reducedMotion: "reduce"});
    await expect.poll(() => reduced.jsonValue()).toEqual({closed: true});
    await expect(remove).toBeFocused();
    await page.emulateMedia({reducedMotion: "no-preference"});
    expect(mutations).toEqual(["status", "add"]);
    await remove.click();
    await confirmation.getByRole("button", {name: "Удалить", exact: true}).click();
    await expect(client.locator("[data-registration]")).toContainText("Прямая запись MCP удалена");
    expect(mutations).toEqual(["status", "add", "remove"]);
    const withoutRecord = await readFile(config, "utf8");
    expect(withoutRecord).toContain('"neighbor":9007199254740993');
    expect(JSON.parse(withoutRecord).mcpServers).toEqual({});
    await expect(client.getByRole("button", {name: "Проверить запись"})).toBeFocused();
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("clients distinguish a session, configuration reading and a passport by source", async ({page}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-client-passport-"));
  let upstreamHealthy = true;
  const upstream = firstChatUpstream(() => upstreamHealthy);
  let editor, codex, claude, other;
  try {
    upstream.listen(0, "127.0.0.1");
    await once(upstream, "listening");
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.locator("#name").fill("Учебная база клиентов");
    await page.locator("#base").fill(`http://127.0.0.1:${upstream.address().port}/test/hs/mcp`);
    await page.locator("#no-password").check();
    await save(page);
    await expect(page.locator("#summary")).toContainText("Настройки подключения сохранены");
    await openSection(page, "clients");
    await expandClient(page.locator('[data-client="codex"]'));
    const endpoint = await page.locator("#client-list").getAttribute("data-endpoint");
    const codexRow = page.locator('[data-client="codex"]');
    const claudeRow = page.locator('[data-client="claude"]');
    const otherRow = page.locator(".client-other");
    const passport = row => row.locator("[data-passport]");
    const activity = row => row.locator("[data-activity-note]");
    const unconfirmed = "Пока не было";
    codex = await localMCP(endpoint, "codex", page.request);
    claude = await localMCP(endpoint, "claude-code", page.request);
    await expect(codexRow.locator("[data-session]")).toHaveText("1");
    await expect(claudeRow.locator("[data-session]")).toHaveText("1");
    await expect(codexRow.locator("[data-seen]")).not.toHaveText("—");
    await expect(passport(codexRow)).toHaveText(unconfirmed);
    await expect(passport(claudeRow)).toHaveText(unconfirmed);
    await expect(activity(claudeRow)).toHaveText("Подключений: 1. Успешных проверок конфигурации пока нет.");
    const configuration = await codex.call("get_configuration_info");
    expect(configuration.error).toBe(false);
    expect(configuration.text).toContain("УчебнаяКонфигурация");
    await expect(page.locator("#client-source-current")).toHaveText("Связь с 1С по HTTP не проверена");
    await expect(passport(codexRow)).toHaveText(unconfirmed);
    await expect(activity(codexRow)).toHaveText("Подключений: 1. Успешных проверок конфигурации пока нет.");
    await openSection(page, "connection");
    upstreamHealthy = false;
    const failure = page.waitForResponse(item => item.request().method() === "POST" && item.url().endsWith("/probe"), {timeout: 11_000});
    await probe(page);
    expect((await (await failure).json()).Status?.Tone).toBe("error");
    const checkSecond = Math.floor(Date.now() / 1000);
    await openSection(page, "clients");
    await expect(page.locator("#client-source-current")).toHaveText("Проверка связи с 1С по HTTP не прошла");
    await expect.poll(() => Math.floor(Date.now() / 1000)).toBeGreaterThan(checkSecond);
    upstreamHealthy = true;
    const fromCodex = await codex.call("environment_passport");
    expect(fromCodex.error).toBe(false);
    expect(fromCodex.text).toContain("УчебнаяКонфигурация");
    await expect(passport(codexRow)).toHaveText(/^\d{2}\.\d{2}\.\d{4} \d{2}:\d{2}:\d{2}$/);
    const lastPassport = await passport(codexRow).textContent();
    await expect(page.locator("#client-source-current")).toHaveText("Чтение из 1С по HTTP подтверждено");
    await expect(passport(claudeRow)).toHaveText(unconfirmed);
    const lastCheck = page.locator("#client-source-check");
    await expect(lastCheck).toBeVisible();
    await expect(lastCheck.getByText("Последняя проверка HTTP", {exact: true})).toBeVisible({timeout: 2000});
    await expect(lastCheck.locator("[data-check-result]")).toContainText("Не удалось");
    await expect(lastCheck.locator("[data-check-timing]")).toBeVisible();
    await expect(lastCheck.locator("[data-check-timing]")).toHaveText(/^\d{2}\.\d{2}\.\d{4}.*мс$/);
    await expectGap(lastCheck, "[data-check-result]", "[data-check-timing]", 0);
    await expect(activity(otherRow)).toHaveText("Подключений нет.");
    await expect(activity(codexRow)).toHaveText(`Подключений: 1. Сведения о конфигурации получены ${lastPassport}.`);
    await codex.close();
    codex = undefined;
    await expect(activity(codexRow)).toHaveText("Подключений нет.");
    await codexRow.locator(".client-activity summary").click();
    await expect(codexRow.locator("[data-session]")).toHaveText("0");
    await expect(passport(codexRow)).toHaveText(lastPassport);
    await expect(codexRow).not.toContainText(/паспорт/i);
    await expect(codexRow.locator("[data-seen]")).toBeVisible();

    other = await localMCP(endpoint, "layout-fixture", page.request);
    const fromOther = await other.call("environment_passport");
    expect(fromOther.error).toBe(false);
    expect(fromOther.text).toContain("УчебнаяКонфигурация");
    await expect(passport(otherRow)).toHaveText(/^\d{2}\.\d{2}\.\d{4} \d{2}:\d{2}:\d{2}$/);
    await expandClient(claudeRow);
    const claudeActivity = claudeRow.locator(".client-activity");
    await expect(claudeActivity).toHaveJSProperty("open", false);
    await claudeActivity.locator("summary").press("Enter");
    await expect(claudeActivity.locator("[data-session]")).toBeVisible();
    const otherDetails = otherRow.locator(".client-activity");
    if (!await otherDetails.evaluate(node => node.open)) await otherDetails.locator("summary").click();
    await expect(otherRow.locator("[data-session]")).toHaveText("1");
    await expectClientActivitySurface(codexRow, "Подключений нет.");
    for (const row of [claudeRow, otherRow]) await expectClientActivitySurface(row, "Подключений: 1.");
    const pair = (node, selector) => {
      const description = node.querySelector(selector);
      const label = description.previousElementSibling.getBoundingClientRect();
      const value = description.getBoundingClientRect();
      return {offset: value.top - label.top, gap: value.top - label.bottom, alignment: value.left - label.left};
    };
    for (const [width, theme] of [[1920, "light"], [2560, "dark"]]) {
      await page.setViewportSize({width, height: 900});
      await page.emulateMedia({colorScheme: theme, reducedMotion: "reduce"});
      await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
      await expect(otherDetails).toHaveJSProperty("open", true);
      for (const field of ["[data-seen]", "[data-passport]"]) {
        await expect(otherRow.locator(field)).toBeVisible();
        const narrow = await otherRow.evaluate(pair, field);
        expect.soft(narrow.gap, `${theme} ${field} below label`).toBeGreaterThanOrEqual(0);
        expect.soft(narrow.alignment, `${theme} ${field} aligned with label`).toBeCloseTo(0, 0);
        for (const row of [codexRow, claudeRow]) {
          await expect(row.locator(field)).toBeVisible();
          const wide = await row.evaluate(pair, field);
          expect(wide.offset).toBeCloseTo(0, 0);
          expect(wide.alignment).toBeGreaterThan(0);
        }
      }
      await page.screenshot({path: testInfo.outputPath(`other-client-activity-${theme}.png`)});
    }

    await openSection(page, "epf");
    await clickSourceAction(page.getByRole("button", {name: "Включить EPF"}));
    await expect(page.getByRole("button", {name: "Выключить EPF"})).toBeVisible();
    await openSection(page, "clients");
    await expect(passport(codexRow)).toHaveText(unconfirmed);
    await expect(activity(codexRow)).toHaveText("Подключений нет.");
    await expect(page.locator("#client-source-current")).toHaveText("EPF ожидает подключения");
  } finally {
    if (other) await other.close().catch(() => {});
    if (claude) await claude.close().catch(() => {});
    if (codex) await codex.close().catch(() => {});
    if (editor) await stopEditor(editor.app);
    if (upstream.listening) await new Promise(resolve => upstream.close(resolve));
    await rm(home, {recursive: true, force: true});
  }
});

test("standalone first chat follows the saved check, selected client, and active source", async ({page}, testInfo) => {
  test.skip(process.platform === "win32", "This scenario uses Unix shell fixtures for the clients and browser launcher.");
  test.setTimeout(60_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-first-chat-"));
  const bins = join(home, "bin"), codex = join(home, "codex"), claude = join(home, "claude");
  const marker = join(home, "client-was-run");
  let upstreamHealthy = true;
  const upstream = firstChatUpstream(() => upstreamHealthy);
  let editor;
  try {
    for (const dir of [bins, codex, claude]) await mkdir(dir, {mode: 0o700});
    for (const client of ["codex", "claude"]) {
      await writeFile(join(bins, client), `#!/bin/sh\n: > '${marker}'\nexit 1\n`, {mode: 0o700});
    }
    await writeFile(join(bins, "open"), "#!/bin/sh\nexit 1\n", {mode: 0o700});
    upstream.listen(0, "127.0.0.1");
    await once(upstream, "listening");
    const source = await dumpFixture(home, "OfflineFirstChat");
    editor = await startEditor(home, {PATH: bins, CODEX_HOME: codex, CLAUDE_CONFIG_DIR: claude});
    await openEditor(page, editor.launcher, editor.app);
    await page.emulateMedia({reducedMotion: "no-preference"});
    const connectionAccents = await observeResultAccents(page, "#clients-after-check a");
    const endpoint = await page.locator("#client-list").getAttribute("data-endpoint");
    const codexConfig = `[mcp_servers.feenlace-1c]\nurl = "${endpoint}"\n`;
    await writeFile(join(codex, "config.toml"), codexConfig, {mode: 0o600});
    const plugin = join(claude, "skills", "feenlace-1c", ".claude-plugin");
    await mkdir(plugin, {recursive: true, mode: 0o700});
    const pluginFile = join(plugin, "plugin.json");
    const previousPlugin = JSON.stringify({name: "feenlace-1c", mcpServers: {gui: {type: "http", url: endpoint}}}) + "\n";
    await writeFile(pluginFile, previousPlugin, {mode: 0o600});

    await openSection(page, "clients");
    await expandClient(page.locator('[data-client="codex"]'));
    const codexForm = page.locator('[data-client="codex"]');
    const claudeForm = page.locator('[data-client="claude"]');
    await codexForm.getByRole("button", {name: "Проверить запись"}).click();
    await codexForm.getByRole("link", {name: "Выбрать источник"}).click();
    await expect(page.locator("#source-choices-title")).toBeFocused();
    const startChoices = page.getByRole("group", {name: "Способы доступа к 1С"});
    await expect(startChoices.getByRole("button")).toHaveCount(3);
    await startChoices.getByRole("button", {name: /Есть адрес сервиса 1С/}).click();
    await openSection(page, "connection");
    await page.locator("#name").fill("Учебная база");
    await page.locator("#base").fill(`http://127.0.0.1:${upstream.address().port}/test/hs/mcp`);
    await page.locator("#no-password").check();
    await probe(page);
    await expect(page.locator("#save-before-clients")).toBeVisible();
    await expect(page.locator("#clients-after-check")).toBeHidden();
    expect(await connectionAccents()).toEqual([]);
    await save(page);
    await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
    upstreamHealthy = false;
    const failedProbe = page.waitForResponse(item => item.request().method() === "POST" && item.url().endsWith("/probe"), {timeout: 11_000});
    await probe(page);
    const failed = await failedProbe;
    expect(failed.status()).toBe(200);
    expect((await failed.json()).Status?.Tone).toBe("error");
    await expect(page.getByRole("button", {name: "Проверить без сохранения"})).toBeEnabled();
    await expect(page.locator("#summary")).toHaveText(/^Проверка сохранённого подключения\./);
    await expect(page.locator("#clients-after-check")).toBeHidden();
    expect(await connectionAccents()).toEqual([]);
    upstreamHealthy = true;
    await probe(page);
    await expect(page.locator("#clients-after-check")).toBeVisible();
    await expect.poll(connectionAccents).toEqual([150]);
    await probe(page);
    await expect(page.locator("#clients-after-check")).toBeVisible();
    expect(await connectionAccents()).toEqual([150]);
    await page.locator("#clients-after-check a").click();
    await expect(page.locator("#clients h1")).toBeFocused();
    await expect(claudeForm.locator(".client-toggle")).toHaveAttribute("aria-expanded", "false");
    await expect(claudeForm.locator("[data-registration]")).toHaveText("Записи нет");
    await expandClient(claudeForm);
    await claudeForm.getByRole("button", {name: "Проверить запись"}).click();
    await expect(claudeForm.locator("[data-client-notice]")).toContainText("Прежний плагин");
    await expect(claudeForm.locator("[data-first-prompt]")).toBeHidden();
    const direct = join(claude, ".claude.json");
    const directData = JSON.stringify({mcpServers: {"feenlace-1c": {type: "http", url: endpoint}}}) + "\n";
    await writeFile(direct, directData, {mode: 0o600});
    const question = "Через «feenlace-1c» проверь подключение к 1С с помощью environment_passport. Назови конфигурацию и её версию, если она указана.";
    for (const [form, client] of [[codexForm, "Codex"], [claudeForm, "Claude Code"]]) {
      const panel = form.locator("[data-first-guide]");
      const guide = await observePanelHeight(panel);
      const held = await holdBrowserReply(page, "client");
      try {
        await form.getByRole("button", {name: "Проверить запись"}).click();
        await expect(panel.locator("[data-first-prompt]")).toBeHidden();
        await panel.evaluate(node => Promise.allSettled(node.parentElement.getAnimations().map(a => a.finished)));
      } finally {
        await held.evaluate(release => release());
        await held.dispose();
      }
      await expect(form.locator("[data-first-chat]")).toContainText(`новый чат в ${client}`);
      await expect(form.locator("[data-first-prompt]")).toHaveText(question);
      expect.soft(await guide(), client).toContain(true);
      await expect(form.getByRole("button", {name: "Удалить запись"})).toBeHidden();
    }
    await expect(codexForm.locator("[data-first-chat]")).toContainText("отдельном профиле");
    await expect(claudeForm.locator("[data-first-chat]")).not.toContainText("отдельном профиле");
    await expect(page.locator("#client-source-profile")).toContainText("Учебная база");
    const check = page.locator("#client-source-check");
    await expect(check.getByText("Последняя проверка HTTP", {exact: true})).toBeVisible();
    await expect(check.locator("[data-check-result]")).toHaveText("Проверка базы прошла");
    await expect(check.locator("[data-check-timing]")).toHaveText(/^\d{2}\.\d{2}\.\d{4} \d{2}:\d{2}/);
    await claudeForm.locator(".client-toggle").click();
    await expect(claudeForm.locator("[data-registration]")).toContainText("Прямая пользовательская запись найдена");
    for (const [width, height] of [[2560, 1440], [1366, 768], [390, 844], [320, 844]]) {
      await page.setViewportSize({width, height});
      for (const theme of ["light", "dark"]) {
        await page.emulateMedia({colorScheme: theme});
        await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
        await page.locator(".workspace").evaluate(node => { node.scrollTop = 0; });
        expect(await page.locator(".workspace").evaluate(node => node.scrollWidth === node.clientWidth)).toBe(true);
        await page.screenshot({path: testInfo.outputPath(`clients-${width}x${height}-${theme}.png`)});
      }
    }
    await page.setViewportSize({width: 1366, height: 768});
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
      writeText: async text => { window.copiedQuestion = text; },
    }}));
    const copy = codexForm.getByRole("button", {name: "Скопировать вопрос"});
    await copy.click();
    await expectCopyNotice(page, codexForm.locator("[data-copy-prompt-status]"), "Вопрос скопирован.");
    expect(await page.evaluate(() => window.copiedQuestion)).toBe(question);
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {value: undefined, configurable: true}));
    await copy.click();
    await expect(codexForm.locator("[data-copy-prompt-status]")).toContainText("Скопируйте вопрос с клавиатуры");
    expect(await page.evaluate(() => getSelection().toString())).toBe(question);
    await expect(page.locator('.client [data-passport]').first()).toHaveText("Пока не было");
    await codexForm.locator('[name="name"]').fill("another-name");
    await expect(codexForm.locator("[data-first-chat]")).toBeHidden();
    await codexForm.locator('[name="name"]').fill("feenlace-1c");
    await codexForm.getByRole("button", {name: "Проверить запись"}).click();
    await expect(codexForm.locator("[data-first-prompt]")).toContainText("проверь подключение к 1С с помощью environment_passport");

    await openSection(page, "connection");
    await page.locator("#name").fill("Черновик");
    await openSection(page, "clients");
    await expectSecondaryActionLink(codexForm.getByRole("link", {name: "К настройкам подключения", exact: true}), "/connection");
    await expect(codexForm.locator("[data-first-chat]")).not.toContainText("новый чат");
    await openSection(page, "connection");
    await page.locator("#name").fill("Учебная база");
    await openSection(page, "epf");
    await clickSourceAction(page.getByRole("button", {name: "Включить EPF"}));
    await expect(page.locator("#epf-port")).not.toBeEmpty();
    await openSection(page, "clients");
    await expectSecondaryActionLink(codexForm.getByRole("link", {name: "Открыть EPF", exact: true}), "/epf");
    await expect(codexForm.locator("[data-first-chat]")).not.toContainText("новый чат");

    await openSection(page, "dump");
    await page.locator("#dump-path").fill(source);
    await page.locator("#dump-mode").selectOption("offline");
    await clickSourceAction(page.getByRole("button", {name: "Подключить выгрузку"}));
    await expect(page.locator("#dump-active")).toHaveText(source);
    const dumpNext = page.locator("#dump-first-query a");
    const applyDump = page.locator('#dump button[value="apply"]');
    await expect(dumpNext).toHaveClass(/button-primary/);
    await expect(applyDump).not.toHaveClass(/button-primary/);
    await page.locator("#dump-mode").selectOption("http");
    await expect(applyDump).toHaveClass(/button-primary/);
    await expect(dumpNext).not.toHaveClass(/button-primary/);
    await openSection(page, "clients");
    await expect(codexForm.locator("[data-first-prompt]")).toContainText("модуль по имени");
    await expect(codexForm.locator("[data-first-prompt]")).not.toContainText("проверь подключение к 1С с помощью environment_passport");
    await openSection(page, "epf");
    await expect(page.locator("#epf-toggle")).toBeDisabled();
    await expect(page.locator("#epf-dump-route")).toBeVisible();
    await page.locator("#epf-dump-route a").click();
    await expect(page.locator("#dump-title")).toBeFocused();
    const useSavedHTTP = page.getByRole("button", {name: "Использовать только базу", exact: true});
    await expect(useSavedHTTP).toHaveClass(/button-secondary/);
    await expect(useSavedHTTP).toHaveAccessibleDescription(/сохранённое подключение «Учебная база».*Файлы останутся/);
    await expect(page.locator("#dump-remove-note")).toBeVisible();
    await clickSourceAction(useSavedHTTP);
    await expect(page.locator("#dump-active")).toHaveText("Выгрузка не подключена");
    await expect(page.locator("#dump-remove-note")).toBeHidden();
    await page.locator("#dump-mode").selectOption("http");
    await expect(page.locator("#dump-mode-help")).toContainText("После подключения");
    await expect(page.locator("#dump-mode-help")).not.toContainText("читаются из файлов");
    await openSection(page, "clients");
    await expect(codexForm.locator("[data-first-prompt]")).toHaveText(question);
    expect(await readFile(pluginFile, "utf8")).toBe(previousPlugin);
    expect(await readFile(direct, "utf8")).toBe(directData);
    expect(await readFile(join(codex, "config.toml"), "utf8")).toBe(codexConfig);
    await expect(stat(marker)).rejects.toMatchObject({code: "ENOENT"});
  } finally {
    if (editor) await stopEditor(editor.app);
    if (upstream.listening) await new Promise(resolve => upstream.close(resolve));
    await rm(home, {recursive: true, force: true});
  }
});

test("service card separates the saved connection, its check and its technical settings", async ({page}, testInfo) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-service-card-"));
  let healthy = true;
  const upstream = firstChatUpstream(() => healthy);
  let editor;
  try {
    upstream.listen(0, "127.0.0.1");
    await once(upstream, "listening");
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "service");
    const card = page.locator("#service");
    await expect(card.locator(".service-layout > .card > h2")).toHaveText(["Настройки службы"]);
    await expect(card.locator(".service-layout > .card:last-child #stop")).toBeVisible();
    const address = card.locator("#service-url"), copy = card.getByRole("button", {name: "Скопировать адрес"});
    await expect(card.locator("#stop svg, .service-settings > details > summary svg")).toHaveCount(0);
    await expect(card.locator("#service-address .epf-code-line > code.displayed-value + #service-copy.action-icon")).toBeVisible();
    await expect(card.locator("#mcp-ready")).toHaveCSS("background-color", "rgba(0, 0, 0, 0)");
    await expect(address).toHaveText(await page.locator("#client-list").getAttribute("data-endpoint"));
    await expect(address).toHaveText(/^http:\/\/127\.0\.0\.1:\d+\/mcp$/);
    const tip = copy.locator(".action-tip");
    await expect(tip).toHaveAttribute("aria-hidden", "true");
    for (const reducedMotion of ["no-preference", "reduce"]) {
      await page.emulateMedia({reducedMotion});
      await card.locator("h1").focus();
      for (const key of ["Tab", "Escape"]) {
        const opening = key === "Tab";
        const capture = await tip.evaluateHandle((tip, opening) => {
          const frames = [];
          const sample = () => {
            frames.push(tip.matches(":popover-open") ? Number(getComputedStyle(tip).opacity) : 0);
            if (tip.getAnimations().some(a => a.playState === "running")) requestAnimationFrame(sample);
          };
          if (opening) tip.parentElement.addEventListener("focus", sample, {once: true});
          else document.addEventListener("keydown", sample, {capture: true, once: true});
          return frames;
        }, opening);
        await page.keyboard.press(key);
        await expect(copy).toBeFocused();
        await expect(tip).toBeVisible({visible: opening});
        await tip.evaluate(node => Promise.all(node.getAnimations().map(a => a.finished)));
        const frames = await capture.jsonValue();
        await capture.dispose();
        if (reducedMotion === "reduce") expect(frames).toEqual([Number(opening)]);
        else expect(frames.some(value => value > 0 && value < 1)).toBe(true);
        if (opening && reducedMotion !== "reduce") {
          const [before, after] = await tip.evaluate(async tip => {
            document.querySelector("#service-title").focus();
            await new Promise(resolve => requestAnimationFrame(resolve));
            const before = getComputedStyle(tip).opacity;
            tip.parentElement.focus();
            return [before, getComputedStyle(tip).opacity];
          });
          expect(after).toBe(before);
        }
      }
    }
    await page.emulateMedia({reducedMotion: "no-preference"});
    await page.evaluate(() => {
      Object.defineProperty(navigator, "clipboard", {value: {writeText: async text => {
        if (!window.allowCopy) throw new Error("blocked");
        window.copiedURL = text;
      }}});
    });
    await copy.press("Space");
    await expect(card.locator("#service-copy-status")).toBeVisible();
    expect(await page.evaluate(() => getSelection().toString())).toBe(await address.textContent());
    await page.evaluate(() => window.allowCopy = true);
    await copy.press("Enter");
    await expect(card.locator("#service-copy-status")).toBeHidden();
    expect(await page.evaluate(() => window.copiedURL)).toBe(await address.textContent());
    const profile = card.locator("#saved-settings");
    const check = card.locator("#last-probe");
    await expect(profile.locator("[data-profile-note]")).toHaveText("Подключение не настроено");
    await expect(card.locator("#applied-label")).toBeHidden();
    await expect(check).toBeHidden();
    await card.screenshot({path: testInfo.outputPath("service-empty.png")});
    await openSection(page, "connection");
    const name = "Учебная база · DEMO";
    const base = `http://127.0.0.1:${upstream.address().port}/test/hs/mcp`;
    await page.locator("#name").fill(name);
    await page.locator("#base").fill(base);
    await page.locator("#no-password").check();
    await save(page);
    await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
    await openSection(page, "service");
    await expect(check).toContainText("Не проверено");
    await openSection(page, "connection");
    await probe(page);
    await expect(page.locator("#summary")).toContainText("УчебнаяКонфигурация", {timeout: 15_000});
    await page.locator("#name").fill("Несохранённое название");
    await openSection(page, "service");
    await expect(profile.locator("[data-profile-name]")).toHaveText(name);
    await expect(profile.locator("[data-profile-base]")).toHaveText(base);
    await expect(check.locator("[data-check-result]")).toHaveText("Связь с 1С подтверждена");
    await expect(check.locator("[data-check-name]")).toHaveText("УчебнаяКонфигурация");
    await expect(check.locator("[data-check-version]")).toHaveText("Расширение 0.4.10. Для просмотра деталей схемы отчёта обновите HTTP-обработчик до версии 0.4.11.");
    await expect(check.locator("[data-check-timing]")).toContainText(/\d{2}\.\d{2}\.\d{4}.+\d+ мс/);
    const parameters = profile.locator("details");
    await page.keyboard.press("Tab");
    await expect(copy).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(parameters.locator("summary")).toBeFocused();
    await expect(parameters.locator("summary")).toHaveCSS("outline-style", "solid");
    await page.keyboard.press("Enter");
    await expect(parameters).toHaveAttribute("open", "");
    await expect(parameters.getByText("300 с", {exact: true})).toBeVisible();
    await expect(parameters.getByText("128 МБ", {exact: true})).toBeVisible();
    await expect(parameters.locator("[data-profile-revision]")).toHaveText("1");
    await expect(check).not.toContainText(/ревизи/i);
    await page.keyboard.press("Space");
    await expect(parameters).not.toHaveAttribute("open", "");
    await page.route("**/overview", route => route.abort(), {times: 1});
    await expect(card.locator("#mcp-ready")).toHaveText("Состояние недоступно");
    await expect(address).toBeEmpty();
    await expect(copy).toBeHidden();
    await expect(page.locator("#service-title")).toBeFocused();
    await expect(card.locator("#mcp-ready")).toHaveText("Готова принимать подключения");
    await expect(page.locator("#service-title")).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(copy).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(parameters.locator("summary")).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(card.locator("#diagnostics-title")).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(card.locator("#stop")).toBeFocused();
    await expect(card.locator("#stop")).toHaveAccessibleDescription(/Клиенты.+отключатся/);
    await page.reload();
    await expect(check.locator("[data-check-name]")).toHaveText("УчебнаяКонфигурация");
    for (const dark of [false, true]) {
      const theme = page.locator("#theme");
      if ((await theme.getAttribute("aria-pressed")) !== String(dark)) await theme.click();
      await expect(theme).toHaveAttribute("aria-pressed", String(dark));
      await page.mouse.move(0, 0);
      await expect(page.locator(".action-toast")).toHaveCount(0, {timeout: 12_000});
      for (const [width, height] of [[1920, 1080], [2560, 1440], [390, 844]]) {
        await page.setViewportSize({width, height});
        await expect(card.locator("#mcp-ready")).toBeVisible();
        expect(await card.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
        await card.screenshot({path: testInfo.outputPath(`service-${width}-${dark ? "dark" : "light"}.png`)});
      }
    }
    healthy = false;
    await openSection(page, "connection");
    const refusedCheck = page.waitForResponse(item => item.request().method() === "POST" && item.url().endsWith("/probe"));
    await probe(page);
    const refused = await refusedCheck;
    expect(refused.status()).toBe(200);
    expect((await refused.json()).Status.Tone).toBe("error");
    await expect(page.locator("#status")).toHaveAttribute("data-tone", "error");
    await openSection(page, "service");
    await expect(check.locator("[data-check-result]")).toContainText("Не удалось");
    await expect(check.locator("[data-check-name]")).toBeHidden();
    await expect(card.locator("#mcp-ready")).toHaveText("Готова принимать подключения");
    await expect(page.locator(".action-toast")).toHaveCount(0, {timeout: 12_000});
    await card.screenshot({path: testInfo.outputPath("service-failed.png")});
    await openSection(page, "epf");
    await clickSourceAction(page.getByRole("button", {name: "Включить EPF", exact: true}));
    await expect(page.locator("#source-status-label")).toHaveText("EPF ожидает подключения");
    await openSection(page, "service");
    await expect(card.locator("#saved-label")).toHaveText("Сохранённое подключение через расширение");
    await expect(card.locator("#applied-group")).toBeHidden();
    await expect(check.locator("[data-check-result]")).toContainText("Не удалось");
    await expect(card.locator("#service-source-label")).toHaveText("Обработка 1С (EPF)");
    await expect(card.locator("#service-source-state")).toHaveText("EPF ожидает подключения");
    await expect(card.locator("#last-probe-label")).toHaveText("Предыдущая проверка HTTP");
    await expect(check.locator("[data-check-result]")).toHaveAttribute("data-tone", "");
    await openSection(page, "dump");
    const folder = await dumpFixture(home, "ServiceCardOffline", 1);
    await page.getByRole("textbox", {name: "Папка выгрузки", exact: true}).fill(folder);
    await page.getByLabel("Источник данных", {exact: true}).selectOption("offline");
    await clickSourceAction(page.getByRole("button", {name: "Подключить выгрузку", exact: true}));
    await expect(page.locator("#dump-active")).toHaveText(folder);
    await openSection(page, "service");
    await expect(page.locator("#source-status-label")).toHaveText("Только выгрузка");
    await expect(card.locator("#applied-group")).toBeHidden();
    await expect(profile.locator("[data-profile-name]")).toHaveText(name);
    await expect(check.locator("[data-check-result]")).toContainText("Не удалось");
    await expect(card.locator("#last-probe-label")).toHaveText("Предыдущая проверка HTTP");
    const html = await page.request.get(page.url().split("#")[0]);
    const initialMarkup = await html.text();
    expect(initialMarkup).toContain('id="last-probe-label">Предыдущая проверка HTTP');
    expect(initialMarkup).not.toContain('data-check-result data-tone="error"');
  } finally {
    upstream.close();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("a verified saved connection offers first chat without motion when reduced", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-first-chat-reduced-"));
  const upstream = firstChatUpstream();
  let editor;
  try {
    upstream.listen(0, "127.0.0.1");
    await once(upstream, "listening");
    editor = await startEditor(home);
    await page.emulateMedia({reducedMotion: "reduce"});
    await openEditor(page, editor.launcher, editor.app);
    const connectionAccents = await observeResultAccents(page, "#clients-after-check a");
    await page.locator("#name").fill("Учебная база");
    await page.locator("#base").fill(`http://127.0.0.1:${upstream.address().port}/test/hs/mcp`);
    await page.locator("#no-password").check();
    await save(page);
    await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
    const revision = Number(await page.locator('#settings input[name="revision"]').inputValue());
    expect(revision).toBeGreaterThan(0);
    const action = page.getByRole("link", {name: "Перейти к клиентам"});
    await expect(action).toBeHidden();
    const reducedProbe = page.waitForResponse(item => item.request().method() === "POST" && item.url().endsWith("/probe"), {timeout: 11_000});
    await probe(page);
    const checked = await reducedProbe;
    expect(checked.status()).toBe(200);
    const state = await checked.json();
    expect(state.Status?.Tone).toBe("success");
    expect(state.SavedCheck).toBe(true);
    expect(state.Overview?.CheckRevision).toBe(revision);
    await expect(action).toBeVisible();
    expect(await connectionAccents()).toEqual([]);
    await page.setViewportSize({width: 2166, height: 1109});
    const layout = await page.locator("#status").evaluate(status => {
      const workspace = status.closest(".workspace");
      workspace.scrollTop = 0;
      status.scrollIntoView({block: "center", behavior: "instant"});
      const header = document.querySelector(".topbar").getBoundingClientRect();
      const bounds = workspace.getBoundingClientRect();
      const firstLink = document.querySelector("#sections a").getBoundingClientRect();
      const sidebar = document.querySelector(".sidebar").getBoundingClientRect();
      return {documentAtTop: scrollY === 0 && document.body.scrollTop === 0,
        headerFixed: header.top === 0 && header.right === innerWidth,
        workspaceFillsWindow: bounds.top === header.bottom && bounds.bottom === innerHeight,
        sidebarVisible: firstLink.top >= header.bottom && sidebar.bottom >= innerHeight,
        scrolledInside: workspace.scrollTop > 0};
    });
    expect(layout).toEqual({documentAtTop: true, headerFixed: true, workspaceFillsWindow: true,
      sidebarVisible: true, scrolledInside: true});
    await expect(action).toHaveCSS("text-decoration-line", "none");
    await action.hover();
    await expect(action).toHaveCSS("text-decoration-line", "none");
    await page.keyboard.press("Tab");
    await expect(page.locator('#settings button[value="save"]')).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(action).toBeFocused();
    await expect(action).toHaveCSS("outline-style", "solid");
    await expect(action).toHaveCSS("text-decoration-line", "none");
    await action.press("Enter");
    await expect(page.locator("#clients h1")).toBeFocused();
    await page.goBack();
    await expect(action).toHaveCSS("text-decoration-line", "none");
    await expect(page.getByRole("link", {name: "Релизы на GitHub"})).toHaveCSS("text-decoration-line", "underline");
  } finally {
    if (editor) await stopEditor(editor.app);
    if (upstream.listening) await new Promise(resolve => upstream.close(resolve));
    await rm(home, {recursive: true, force: true});
  }
});

function waitForChild(child) {
  return new Promise((resolve, reject) => {
    child.once("error", reject);
    child.once("exit", (code, signal) => resolve({code, signal}));
  });
}

async function stdioDumpCall(home, args, tool, parameters, {command = binary, env = {}} = {}) {
  const child = spawn(resolve(command), args, {
    env: {...process.env, HOME: home, XDG_CONFIG_HOME: home, MCP_1C_BASE_URL: "", ...env},
    stdio: ["pipe", "pipe", "ignore"],
  });
  const result = waitForChild(child);
  const stdout = createInterface({input: child.stdout});
  const lines = stdout[Symbol.asyncIterator]();
  async function send(method, params, id) {
    child.stdin.write(JSON.stringify({jsonrpc: "2.0", method, params, ...(id ? {id} : {})}) + "\n");
    if (!id) return;
    while (true) {
      const {value, done} = await lines.next();
      if (done) break;
      const message = JSON.parse(value);
      if (message.id !== id) continue;
      expect(message.error).toBeUndefined();
      return message.result;
    }
    throw new Error("stdio closed before replying");
  }
  try {
    await send("initialize", {protocolVersion: "2025-11-25", capabilities: {}, clientInfo: {name: "dump-stdio-fixture", version: "1"}}, 1);
    await send("notifications/initialized", {});
    return await send("tools/call", {name: tool, arguments: parameters}, 2);
  } finally {
    child.stdin.end();
    stdout.close();
    expect((await result).code).toBe(0);
  }
}

test("owner copies runnable stdio entries for HTTP, an offline dump, and separate EPF", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(60_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-stdio-export-"));
  const ownerHome = join(home, "Владелец MCP");
  const clientHome = join(home, "Отдельный клиент");
  const secret = "synthetic-export-secret";
  let good = 0;
  let conflicting = 0;
  const live = createServer((request, response) => {
    const authorized = request.headers.authorization === "Basic " + Buffer.from(`fixture:${secret}`).toString("base64");
    if (!authorized) { response.writeHead(401).end(); return; }
    good++;
    response.setHeader("content-type", "application/json");
    response.end(JSON.stringify({name: "ExportedHTTPFixture", version: "0.4.10"}));
  });
  const wrong = createServer((request, response) => { conflicting++; response.writeHead(500).end(); });
  const sparePort = createServer();
  let editor;
  try {
    for (const listener of [live, wrong, sparePort]) listener.listen(0, "127.0.0.1");
    await Promise.all([live, wrong, sparePort].map(listener => once(listener, "listening")));
    const port = sparePort.address().port;
    await new Promise(resolve => sparePort.close(resolve));
    await Promise.all([ownerHome, clientHome].map(path => mkdir(path, {mode: 0o700})));
    const chosenCache = join(home, "Общий кеш");
    const inheritedCache = join(home, "inherited-cache");
    await mkdir(inheritedCache);
    const journalNames = ["server.log", "stderr.log"];
    for (const file of journalNames) await writeFile(join(inheritedCache, file), "unchanged inherited file");
    const inherited = {MCP_1C_BASE_URL: `http://127.0.0.1:${wrong.address().port}/wrong/hs/mcp`, MCP_1C_USER: "wrong-user",
      MCP_1C_PASSWORD: "wrong-password", MCP_1C_CACHE_DIR: inheritedCache, MCP_1C_REQUEST_TIMEOUT: "20", MCP_1C_MAX_RESPONSE_SIZE: "2", MCP_1C_NO_TTY: "1"};
    editor = await startEditor(ownerHome, {MCP_1C_BASE_URL: "", MCP_1C_CACHE_DIR: inheritedCache});
    await openEditor(page, editor.launcher, editor.app);
    await page.locator("#name").fill("Учебное HTTP для экспорта");
    const publication = `http://127.0.0.1:${live.address().port}/fixture/hs/mcp`;
    await page.locator("#base").fill(publication);
    await page.locator("#user").fill("fixture");
    await page.locator("#password").fill(secret);
    await page.getByRole("button", {name: "Только сохранить", exact: true}).click();
    await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
    const menu = name => page.getByRole("link", {name, exact: true}).click();
    await menu("Клиенты");
    await page.getByText("Подключение отдельного клиента по stdio", {exact: true}).click();
    await expect(page.locator("#stdio-cache-path")).toHaveText(inheritedCache);
    await expect(page.locator("#stdio-export")).toContainText("Файлы клиента не изменятся");
    await expect(page.locator("#stdio-destination")).toHaveText("Личный файл config.toml Codex.");
    await expect(page.locator("[data-stdio-profile-name]")).toHaveText("Сохранённое подключение «Учебное HTTP для экспорта»");
    await expect(page.locator("[data-stdio-profile-base]")).toHaveText(publication);
    await expect(page.locator("#stdio-profile-help")).toContainText("Учебное HTTP для экспорта");
    await expect(page.locator("#stdio-profile-help")).toContainText(publication);
    await menu("Служба MCP");
    await page.locator("#diagnostics-title").click();
    await page.getByRole("textbox", {name: "Общая папка кеша", exact: true}).fill(chosenCache);
    await page.getByRole("button", {name: "Применить папку кеша"}).click();
    await expect(page.locator('.action-toast[data-kind="success"]').filter({hasText: "Папка кеша применена."}).last()).toBeVisible();
    await menu("Клиенты");
    await expect(page.locator("#stdio-cache-path")).toHaveText(chosenCache);
    const submit = page.getByRole("button", {name: "Подготовить запись stdio"});
    const client = page.locator('[data-client="codex"]');
    await expandClient(client);
    const clientName = client.locator('[name="name"]');
    await clientName.fill("");
    await client.getByRole("button", {name: "Проверить запись"}).click();
    await expect(clientName).toBeFocused();
    const invalidClient = page.locator('.action-toast[data-kind="error"]').filter({hasText: "Проверьте имя записи клиента."});
    await expect(invalidClient).toHaveCount(0);
    await expect(clientName).toHaveAttribute("aria-describedby", /client-codex-error/);
    await clientName.fill("feenlace-1c");
    const stdioName = page.getByLabel("Имя сервера stdio");
    await stdioName.fill("");
    await page.locator("#stdio-source").selectOption("epf");
    await submit.click();
    await expect(stdioName).toBeFocused();
    const invalidStdio = page.locator('.action-toast[data-kind="error"]').filter({hasText: "Проверьте поля записи stdio."});
    await expect(invalidStdio).toHaveCount(1);
    await expect(page.locator("#stdio-result")).toBeHidden();
    await invalidStdio.getByRole("button", {name: "Закрыть уведомление"}).click();
    await page.locator("#stdio-source").selectOption("http");
    const entry = async () => {
      await submit.click();
      await expect(page.locator("#stdio-result")).toBeVisible();
      const config = await page.getByLabel("Готовая запись").inputValue();
      expect(config.includes(secret)).toBe(false);
      const payload = JSON.parse(config);
      expect(config).toBe(JSON.stringify(payload, null, 2));
      const {mcpServers} = payload;
      expect(mcpServers["fixture-stdio"]).not.toHaveProperty("env");
      return mcpServers["fixture-stdio"];
    };
    const call = (selected, tool, args) => stdioDumpCall(clientHome, selected.args, tool, args, {command: selected.command, env: inherited});
    await stdioName.fill("fixture-stdio");
    await page.getByLabel("Формат записи stdio", {exact: true}).selectOption("claude");
    await expect(page.locator("#stdio-destination")).toHaveText("Проектный файл .mcp.json Claude Code.");
    await page.getByLabel("Подробный файловый журнал этого процесса").check();
    await page.getByLabel("Сообщения отдельного процесса").selectOption("verbose");
    const http = await entry();
    await expect(page.locator('.action-toast[data-kind="success"]').filter({hasText: "Запись stdio подготовлена."})).toBeVisible();
    expect(await realpath(http.command)).toBe(await realpath(resolve(binary)));
    const profileDir = process.platform === "darwin" ? join(ownerHome, "Library", "Application Support", "mcp-1c") : join(ownerHome, "mcp-1c");
    expect(http.args).toEqual(["--stdio", "--no-mcp-env", "--profile", profileDir, "--cache-dir", chosenCache, "--debug", "--verbose"]);
    await page.evaluate(() => {
      Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
        writeText: async text => { window.copiedStdio = text; },
      }});
    });
    await page.getByRole("button", {name: "Скопировать запись stdio"}).click();
    await expectCopyNotice(page, page.locator("#stdio-copy-status"), "Запись stdio скопирована.");
    expect(await page.evaluate(() => window.copiedStdio)).toBe(await page.getByLabel("Готовая запись").inputValue());
    const httpResult = await call(http, "get_configuration_info", {});
    expect(httpResult.content[0].text, `authorized upstream requests: ${good}`).toContain("ExportedHTTPFixture");
    expect(good).toBeGreaterThan(0);
    expect((await stat(join(chosenCache, "server.log"))).size).toBeGreaterThan(0);

    const lateEntry = await holdBrowserReply(page, "stdio-export");
    const revisionTab = await page.context().newPage();
    try {
      const submitted = page.waitForResponse(item => item.request().method() === "POST" && item.url().endsWith("/stdio-export"));
      await submit.click();
      expect((await submitted).status()).toBe(200);
      await revisionTab.goto(new URL("/connection", page.url()).href);
      await revisionTab.locator("#name").fill("Учебное HTTP после правки");
      await save(revisionTab);
      await expect(revisionTab.locator("#summary")).toContainText("Настройки подключения сохранены");
      await page.bringToFront();
      await expect(page.locator("[data-stdio-profile-name]")).toHaveText("Сохранённое подключение «Учебное HTTP после правки»");
    } finally {
      await lateEntry.evaluate(done => done());
      await lateEntry.dispose();
      await revisionTab.close();
    }
    await expect(submit).toBeEnabled();
    await expect(page.locator("#stdio-result")).toBeHidden();
    await expect(page.getByLabel("Готовая запись")).toHaveValue("");

    const dump = await dumpFixture(home, "ExportedOfflineFixture");
    await writeFile(join(dump, "fixture.xsd"), '<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema"/>');
    await menu("Выгрузка");
    await page.getByRole("textbox", {name: "Папка выгрузки", exact: true}).fill(dump);
    await page.getByLabel("Источник данных").selectOption("offline");
    await clickSourceAction(page.getByRole("button", {name: "Подключить выгрузку"}));
    await expect(page.locator("#dump-active")).toHaveText(dump);
    await menu("Клиенты");
    await page.getByLabel("Источник отдельного клиента").selectOption("offline");
    await page.getByLabel("Подключить сохранённую выгрузку").check();
    const offline = await entry();
    expect(offline.args).toContain("--project-read-only");
    expect(offline.args).toContain("--no-mcp-env");
    await expect(page.locator("#stdio-profile-help")).toBeHidden();
    expect(offline.args).not.toContain("--profile");
    expect((await call(offline, "metadata_summary", {kind: "configuration"})).content[0].text).toContain("ExportedOfflineFixture");
    const schema = await call(offline, "register_schema", {xsd_path: "fixture.xsd", manifest_path: "schemas.json", version: "1"});
    expect(schema.isError).toBe(true);
    await expect(stat(join(dump, "schemas.json"))).rejects.toMatchObject({code: "ENOENT"});
    expect(conflicting).toBe(0);

    const source = page.getByLabel("Источник отдельного клиента");
    await source.selectOption("http");
    const httpDump = page.getByLabel("Добавить сохранённую выгрузку к HTTP-подключению");
    await expect(httpDump).toBeChecked();
    const mixedHTTP = await entry();
    expect(mixedHTTP.args).toContain("--profile");
    expect(mixedHTTP.args).toContain(dump);
    expect((await call(mixedHTTP, "get_configuration_info", {})).content[0].text).toContain("ExportedHTTPFixture");
    expect((await call(mixedHTTP, "metadata_summary", {kind: "configuration"})).content[0].text).toContain("ExportedOfflineFixture");
    await source.selectOption("offline");

    const work = join(home, "Отдельный проект");
    const designer = join(home, "Проверяемый Designer");
    const fileDB = join(home, "Учебная FILE");
    const outputRoot = join(home, "Папка результатов");
    await Promise.all([work, fileDB, outputRoot].map(path => mkdir(path)));
    await writeFile(designer, "validation fixture", {mode: 0o700});
    await writeFile(join(fileDB, "1Cv8.1CD"), "fixture marker");
    await menu("Выгрузка");
    await page.getByText("Рабочий проект и справка", {exact: true}).click();
    await page.getByRole("textbox", {name: "Папка рабочего проекта", exact: true}).fill(work);
    await page.getByText("Проверка сборки обработки или отчёта со справкой", {exact: true}).click();
    await page.getByRole("textbox", {name: "Исполняемый файл Designer", exact: true}).fill(designer);
    await page.getByRole("textbox", {name: "Файловая база 1С для проверки", exact: true}).fill(fileDB);
    await page.getByRole("textbox", {name: "Папка для готового файла EPF или ERF", exact: true}).fill(outputRoot);
    const projectRevision = page.locator('#project-settings input[name="revision"]');
    const previousRevision = await projectRevision.inputValue();
    await page.getByRole("button", {name: "Сохранить параметры проекта"}).click();
    await expect(projectRevision).not.toHaveValue(previousRevision);
    await menu("Клиенты");
    await page.getByLabel("Рабочий проект отдельного клиента").selectOption("write");
    await expectGap(page.locator("#stdio-native-option"), ".overview-settings", ".toggle", 12);
    await expect(page.locator("#stdio-native-platform")).toHaveText(designer);
    await expect(page.locator("#stdio-native-file-db")).toHaveText(fileDB);
    await expect(page.locator("#stdio-native-output")).toHaveText(outputRoot);
    const allowBuild = page.getByLabel("Разрешить сборку справки отдельному клиенту");
    await expect(allowBuild).not.toBeChecked();
    await allowBuild.check();
    const withNative = await entry();
    expect(withNative.args).toContain("--native-check-platform");
    expect(withNative.args).toContain(designer);
    expect(await readdir(outputRoot)).toEqual([]);

    await page.getByLabel("Источник отдельного клиента").selectOption("epf");
    await page.getByLabel("Рабочий проект отдельного клиента").selectOption("none");
    await page.getByLabel("Добавить сохранённую выгрузку к отдельному EPF").uncheck();
    const codeFile = join(home, "отдельный код");
    await page.getByLabel("Порт отдельного EPF").fill(String(port));
    await page.getByRole("textbox", {name: "Файл кода отдельного EPF", exact: true}).fill(codeFile);
    await page.getByLabel("Имя отдельного EPF").fill("export_fixture");
    await page.getByLabel("Origin веб-клиента отдельного EPF", {exact: true}).fill(`http://127.0.0.1:${live.address().port}`);
    await page.getByLabel("Ожидание отдельного EPF, секунды", {exact: true}).fill("2");
    await page.getByLabel("Предел ответа отдельного EPF, МБ", {exact: true}).fill("1");
    await page.getByLabel("Сообщения отдельного процесса").selectOption("default");
    await page.getByLabel("Подробный файловый журнал этого процесса").uncheck();
    const epf = await entry();
    expect(epf.args).toContain(`export_fixture=127.0.0.1:${port}`);
    expect(epf.args).toContain(`export_fixture=${codeFile}`);
    expect(epf.args).toContain(chosenCache);
    expect(epf.args).toContain("--no-mcp-env");
    expect(epf.args).not.toContain("--profile");
    await expect(stat(codeFile)).rejects.toMatchObject({code: "ENOENT"});
    expect((await call(epf, "form_patterns", {selection: "all"})).isError).toBeFalsy();
    expect((await stat(codeFile)).mode & 0o777).toBe(0o600);
    expect((await readFile(codeFile, "utf8")).startsWith("MCP-EPF-ONE-TIME-CODE/1\n")).toBe(true);
    expect((await stat(join(chosenCache, "stderr.log"))).isFile()).toBe(true);
    await page.getByLabel("Добавить сохранённую выгрузку к отдельному EPF").check();
    const mixedEPF = await entry();
    expect(mixedEPF.args).toContain(dump);
    expect(mixedEPF.args).toContain(`export_fixture=127.0.0.1:${port}`);
    expect(mixedEPF.args).not.toContain("--profile");
    expect((await call(mixedEPF, "metadata_summary", {kind: "configuration"})).content[0].text).toContain("ExportedOfflineFixture");
    for (const file of journalNames) expect(await readFile(join(inheritedCache, file), "utf8")).toBe("unchanged inherited file");

    await page.getByLabel("Формат записи stdio", {exact: true}).selectOption("codex");
    await submit.click();
    await expect(page.getByLabel("Готовая запись")).toHaveValue(/^\[mcp_servers\.fixture-stdio\]\n/);
  } finally {
    if (editor) await stopEditor(editor.app);
    for (const listener of [live, wrong, sparePort]) if (listener.listening) await new Promise(resolve => listener.close(resolve));
    await rm(home, {recursive: true, force: true});
  }
});

test("save and check writes once, retries only the check and stops after a source change", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(75_000);
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-combined-http-")));
  const credentials = "demo: пароль с пробелами ";
  const expectedAuth = "Basic " + Buffer.from(credentials).toString("base64");
  const reached = [];
  let healthy = true, version = "0.4.10";
  const upstream = createServer((request, response) => {
    reached.push(request.headers.authorization === expectedAuth);
    response.setHeader("content-type", "application/json");
    if (!healthy) response.writeHead(503).end("{}");
    else response.end(JSON.stringify({name: "УчебнаяКонфигурация", version: request.url.endsWith("/version") ? version : "1.0.0"}));
  });
  let editor, observer, release;
  try {
    upstream.listen(0, "127.0.0.1");
    await once(upstream, "listening");
    await page.setViewportSize({width: 1366, height: 768});
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await expect(page.locator("#settings-title")).toHaveText("Подключение к 1С");
    const combined = page.getByRole("button", {name: "Сохранить и проверить", exact: true});
    const summary = page.locator("#summary");
    const next = page.getByRole("link", {name: "Перейти к клиентам", exact: true});
    const address = page.locator("#base");
    await expect(combined).toBeInViewport({ratio: 1});
    await expect(page.locator('#settings button[value="probe"]')).toBeInViewport({ratio: 1});
    await expect(page.locator('#settings button[value="save"]')).toBeInViewport({ratio: 1});
    const actions = [];
    page.on("request", request => {
      const action = new URL(request.url()).pathname.split("/").at(-1);
      if (request.method() === "POST" && ["save", "probe"].includes(action)) actions.push(action);
    });
    await page.locator("#name").fill("Учебная бухгалтерия");
    await address.fill(`http://127.0.0.1:${upstream.address().port}/test/hs/mcp`);
    await page.locator("#user").fill("demo");
    await page.locator("#password").fill(" пароль с пробелами ");
    await address.press("Enter");
    await expect(summary).toContainText("Проверка введённых настроек. Связь с 1С подтверждена");
    await expect(page.locator("#version")).toContainText("схемы отчёта");
    await expect(next).toBeHidden();
    expect(actions).toEqual(["probe"]);
    await expect(page.locator('#settings input[name="revision"]')).toHaveValue("0");

    healthy = false;
    await combined.click();
    await expect(summary).toContainText("Настройки подключения сохранены. Конфигурация и версия расширения не проверены.");
    await expect(page.locator("#version")).toBeEmpty();
    await expect(page.locator("#status")).toHaveAttribute("data-tone", "error");
    await expect(page.locator("#password")).toHaveValue("");
    await expect(page.locator("#password-hint")).toBeVisible();
    await expect(next).toBeHidden();
    expect(actions).toEqual(["probe", "save", "probe"]);
    const revision = await page.locator('#settings input[name="revision"]').inputValue();
    expect(Number(revision)).toBeGreaterThan(0);
    const retry = page.getByRole("button", {name: "Повторить проверку", exact: true});
    await expect(retry).toHaveClass(/button-primary/);
    healthy = true;
    version = "0.4.11";
    await retry.click();
    await expect(page.locator("#version")).toHaveText("Расширение 0.4.11");
    await expect(next).toBeVisible();
    expect(actions).toEqual(["probe", "save", "probe", "probe"]);
    await expect(page.locator('#settings input[name="revision"]')).toHaveValue(revision);
    expect(reached.length).toBeGreaterThanOrEqual(6);
    expect(reached.every(Boolean)).toBe(true);

    release = await holdBrowserReply(page, "save");
    const saved = page.waitForResponse(item => item.request().method() === "POST" && item.url().endsWith("/save"));
    await page.locator("#name").fill("Новый сохранённый профиль");
    await combined.click();
    expect((await saved).status()).toBe(200);
    const before = reached.length;
    observer = await page.context().newPage();
    await observer.goto(page.url());
    await openSection(observer, "dump");
    await observer.locator("#dump-path").fill(home);
    await observer.locator("#dump-mode").selectOption("offline");
    await clickSourceAction(observer.locator('#dump-form button[value="apply"]'));
    await expect(page.locator("#source-status-label")).toHaveText("Только выгрузка");
    await release.evaluate(done => done());
    await release.dispose();
    release = undefined;
    await expect(summary).toContainText("Настройки подключения сохранены. Связь с 1С не проверена.");
    await expect(next).toBeHidden();
    expect(actions).toEqual(["probe", "save", "probe", "probe", "save"]);
    expect(reached.length).toBe(before);
  } finally {
    if (release) {
      await release.evaluate(done => done()).catch(() => {});
      await release.dispose();
    }
    if (observer) await observer.close();
    upstream.close();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("a verified saved HTTP profile keeps its next step after reopening", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(60_000);
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-saved-checked-")));
  let healthy = true;
  const upstream = firstChatUpstream(() => healthy);
  let editor, observer;
  try {
    upstream.listen(0, "127.0.0.1");
    await once(upstream, "listening");
    await page.setViewportSize({width: 1366, height: 768});
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.locator("#name").fill("Сохранённая база");
    await page.locator("#base").fill(`http://127.0.0.1:${upstream.address().port}/test/hs/mcp`);
    await page.locator("#no-password").check();
    await page.locator('#settings button[value="save"]').click();
    await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
    await page.locator('#settings button[value="probe"]').click();
    const next = page.locator("#clients-after-check a");
    await expect(next).toBeVisible();
    await page.reload();
    await expect(next).toBeVisible();
    const history = page.locator("#connection-history");
    const summary = page.locator("#summary");
    const status = page.locator("#status");
    await expect(history).toContainText("УчебнаяКонфигурация");
    const probe = async (tab, tone) => {
      const checked = tab.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/probe"));
      await tab.locator('#settings button[value="probe"]').click();
      const response = await checked;
      expect(response.status()).toBe(200);
      expect((await response.json()).Status.Tone).toBe(tone);
    };
    await probe(page, "success");
    await expect(status).toHaveAttribute("data-tone", "success");
    observer = await page.context().newPage();
    await openEditor(observer, editor.launcher, editor.app);
    healthy = false;
    await probe(observer, "error");
    await expect(observer.locator("#status")).toHaveAttribute("data-tone", "error");
    await expect(history.locator("[data-check-result]")).toHaveAttribute("data-tone", "error");
    await expect(history).toBeVisible();
    await expect(summary).toBeHidden();
    await expect(status).toHaveAttribute("data-tone", "");
    await expect(next).toBeHidden();
    await expect(page.locator("#name")).toHaveValue("Сохранённая база");

    healthy = true;
    await probe(page, "success");
    await expect(status).toHaveAttribute("data-tone", "success");
    await expect(next).toBeVisible();
    const shownAddress = await page.locator("#base").inputValue();
    const replacement = `${shownAddress}/second`;
    await observer.locator("#name").fill("Другая сохранённая база");
    await observer.locator("#base").fill(replacement);
    await observer.locator("#no-password").check();
    await observer.locator('#settings button[value="save"]').click();
    await expect(page.locator("#connection-applied [data-profile-base]")).toHaveText(replacement);
    await expect(page.locator("#form-revision")).toBeVisible();
    await expect(history).toBeVisible();
    await expect(history).toContainText("Не проверено");
    await expect(summary).toBeHidden();
    await expect(status).toHaveAttribute("data-tone", "");
    await expect(next).toBeHidden();
    await expect(page.locator("#base")).toHaveValue(shownAddress);
    await expect(page.locator("#name")).toHaveValue("Сохранённая база");
    await page.locator("#name").fill("Незавершённый черновик");
    await expect(next).toBeHidden();
  } finally {
    if (observer) await observer.close();
    upstream.close();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("clean dump controls wait for the newest read after a local EPF switch", async ({page, context}) => {
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-dump-epf-refresh-")));
  let editor, peer, held;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.locator("#name").fill("Учебная база");
    await page.locator("#base").fill("http://127.0.0.1:19899/test/hs/mcp");
    await page.locator("#no-password").check();
    await save(page);
    await expect(page.locator("#summary")).toContainText("Настройки подключения сохранены");

    const empty = join(home, "empty");
    await mkdir(empty);
    const source = await dumpFixture(home, "RefreshXML", 0);
    const otherSource = await dumpFixture(home, "OtherXML", 0);
    const draft = await dumpFixture(home, "DraftXML", 0);
    const path = page.locator("#dump-path");
    const mode = page.locator("#dump-mode");
    const limit = page.locator("#dump-deep-scan");
    const revision = page.locator('#dump-form input[name="revision"]');
    const apply = page.locator('#dump-form button[value="apply"]');
    const dumpRead = reply => reply.request().method() === "GET" && new URL(reply.url()).pathname === "/dump-state";
    const dumpWrite = request => request.method() === "POST" && new URL(request.url()).pathname === "/dump-action";
    const posts = [];
    page.on("request", request => { if (dumpWrite(request)) posts.push(request); });
    const changeEPF = async enabled => {
      await openSection(page, "epf");
      await clickSourceAction(page.getByRole("button", {name: enabled ? "Включить EPF" : "Выключить EPF", exact: true}));
      const toggle = page.locator("#epf-toggle");
      await expect(toggle).toHaveAttribute("data-enabled", String(enabled));
      await expect(toggle).toBeEnabled();
      await openSection(page, "service");
    };
    const releaseRead = async () => {
      await held.evaluate(release => release());
      await held.dispose();
      held = undefined;
    };

    await openSection(page, "dump");
    await path.fill(empty);
    await mode.selectOption("offline");
    await clickSourceAction(apply);
    await expect(page.locator("#dump-result")).toContainText("не найдена выгрузка");
    await page.reload();
    await clickSourceAction(page.getByRole("button", {name: "Использовать только базу", exact: true}));
    await expect(page.locator("#dump-source")).toHaveText("HTTP");
    const httpReceipt = page.locator("#dump [data-return-result]");
    await expect(httpReceipt).toHaveText("Выбрано сохранённое подключение «Учебная база».");
    const before = await revision.inputValue();
    const writes = posts.length;

    await changeEPF(true);
    held = await holdBrowserReply(page, "dump-state");
    const first = page.waitForResponse(dumpRead);
    await openSection(page, "dump");
    expect((await first).status()).toBe(200);
    for (const control of [path, mode, apply, limit, page.locator('[data-choose-folder="dump-path"]'),
      page.locator("#dump-remove"), page.locator("#dump-live-epf")]) {
      await expect(control).toBeDisabled();
    }
    await expect.soft(httpReceipt).toBeHidden({timeout: 300});
    await path.focus();
    await page.keyboard.type("ввод во время ожидания");
    await expect(path).toHaveValue("");
    await expect(revision).toHaveValue(before);
    expect(posts).toHaveLength(writes);

    await changeEPF(false);
    const offToast = page.locator(".action-toast").filter({hasText: "Подключение EPF выключено."});
    await expect(offToast).toBeVisible();
    await releaseRead();
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    await expect(revision).toHaveValue(before);
    await changeEPF(true);
    await expect.soft(offToast).toHaveCount(0, {timeout: 1000});
    await page.route("**/dump-state", route => route.abort(), {times: 1});
    const failure = page.waitForEvent("requestfailed", request => new URL(request.url()).pathname === "/dump-state");
    await openSection(page, "dump");
    await failure;
    await expect(page.locator("#dump-error")).toContainText("Не удалось уточнить настройки выгрузки");
    await expect(path).toBeDisabled();
    expect((await page.waitForResponse(dumpRead)).status()).toBe(200);
    await expect(revision).not.toHaveValue(before);
    await expect(mode).toHaveValue("epf");
    const recoveredRevision = await revision.inputValue();
    await expect(page.locator("#dump-error")).toBeHidden();
    await expect(path).toBeEnabled();
    await expect(mode).toBeEnabled();
    await expect(limit).toBeEnabled();
    await path.fill(source);
    await mode.selectOption("epf");
    const applied = page.waitForResponse(reply => dumpWrite(reply.request()));
    await clickSourceAction(apply);
    const receipt = await applied;
    expect(receipt.status()).toBe(200);
    expect(new URLSearchParams(receipt.request().postData()).get("revision") === recoveredRevision).toBe(true);
    await expect(page.locator("#dump-active")).toHaveText(source);
    await expect(page.locator("#dump-source")).toHaveText("Выгрузка и EPF");
    expect(posts).toHaveLength(writes + 1);

    peer = await context.newPage();
    await openEditor(peer, editor.launcher, editor.app);
    await openSection(peer, "dump");
    const authoredRevision = await revision.inputValue();
    await path.fill(draft);
    await page.locator("#dump-advanced > summary").click();
    await limit.fill("6");
    await peer.locator("#dump-path").fill(otherSource);
    await clickSourceAction(peer.locator('#dump-form button[value="apply"]'));
    await expect(page.locator("#dump-active")).toHaveText(otherSource);
    const expectDraft = async () => {
      await expect(path).toHaveValue(draft);
      await expect(mode).toHaveValue("epf");
      await expect(limit).toHaveValue("6");
    };
    await expectDraft();
    await expect(revision).toHaveValue(authoredRevision);
    const conflict = page.waitForResponse(reply => dumpWrite(reply.request()));
    await apply.click();
    expect((await conflict).status()).toBe(409);
    await expect(page.locator("#dump-error")).toContainText("Обновите страницу");
    await expectDraft();
    await expect(page.locator("#dump-active")).toHaveText(otherSource);
    expect((await page.waitForResponse(dumpRead)).status()).toBe(200);
    await expect.soft(revision).toHaveValue(authoredRevision, {timeout: 300});
    await expect.soft(page.locator("#dump-result")).not.toContainText("Индекс готов", {timeout: 300});
    const repeated = page.waitForResponse(reply => dumpWrite(reply.request()));
    await apply.click();
    expect.soft((await repeated).status()).toBe(409);
    await expectDraft();
    await expect(page.locator("#dump-active")).toHaveText(otherSource);
    expect(posts).toHaveLength(writes + 3);

    await page.reload();
    await expect(path).toHaveValue(otherSource);
    await path.fill(draft);
    await expect(mode).toHaveValue("epf");
    const reconciled = page.waitForResponse(reply => dumpWrite(reply.request()));
    await apply.click();
    expect((await reconciled).status()).toBe(200);
    await expect(page.locator("#dump-active")).toHaveText(draft);

    await mode.selectOption("offline");
    await clickSourceAction(apply);
    await expect(page.locator("#dump-source")).toHaveText("Только выгрузка");
    await page.reload();
    await clickSourceAction(page.getByRole("button", {name: "Использовать только базу", exact: true}));
    await expect(httpReceipt).toHaveText("Выбрано сохранённое подключение «Учебная база».");
    await expect(httpReceipt).toBeVisible();
    const draftRevision = await revision.inputValue();
    const draftMode = await mode.inputValue();
    await path.fill(source);
    const draftWrites = posts.length;
    await changeEPF(true);
    held = await holdBrowserReply(page, "dump-state");
    const draftRead = page.waitForResponse(dumpRead);
    await openSection(page, "dump");
    expect((await draftRead).status()).toBe(200);
    await expect.soft(httpReceipt).toBeHidden({timeout: 300});
    await expect(page.locator("#dump-source")).toHaveAttribute("data-source", "http");
    await expect(page.locator("#dump-source-status")).toHaveText("Уточняем состояние…");
    await expect.soft(page.locator("#dump-source")).toHaveText("Уточняем состояние…", {timeout: 300});
    await expect(path).toBeEnabled();
    await expect(path).toHaveValue(source);
    await expect(mode).toHaveValue(draftMode);
    await expect(revision).toHaveValue(draftRevision);
    await releaseRead();
    await expect(page.locator("#dump-source")).toHaveText("EPF");
    await expect(page.locator("#dump-source-status")).toHaveText("EPF ожидает подключения");
    await expect(path).toHaveValue(source);
    await expect(mode).toHaveValue(draftMode);
    await expect(revision).toHaveValue(draftRevision);
    expect(posts).toHaveLength(draftWrites);
  } finally {
    if (held) {
      await held.evaluate(release => release());
      await held.dispose();
    }
    if (peer) await peer.close();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

for (const returnFrom of ["connection", "dump"]) test(`offline rejection permits an explicit return from ${returnFrom}`, async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-offline-return-")));
  let requests = 0;
  const sourcePosts = [];
  page.on("request", request => {
    if (request.method() !== "POST" || !request.url().endsWith("/dump-action")) return;
    const body = new URLSearchParams(request.postData());
    if (body.get("action") === "use-live") sourcePosts.push([body.get("mode"), body.has("path"), body.has("saved-revision")]);
  });
  const upstream = firstChatUpstream(() => { requests++; return true; });
  let editor, session;
  try {
    upstream.listen(0, "127.0.0.1");
    await once(upstream, "listening");
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    const name = page.locator("#name");
    await name.fill("Сохранённая база");
    await page.locator("#base").fill(`http://127.0.0.1:${upstream.address().port}/test/hs/mcp`);
    await page.locator("#no-password").check();
    await page.locator('#settings button[value="save"]').click();
    await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
    await page.locator('#settings button[value="probe"]').click();
    await expect(page.locator("#clients-after-check a")).toBeVisible();
    const endpoint = await page.locator("#mcp-endpoint").textContent();
    session = await localMCP(endpoint, "offline-return", page.request);
    const before = requests;
    await openSection(page, "dump");
    await page.locator("#dump-path").fill(home);
    await page.locator("#dump-mode").selectOption("offline");
    expect((await session.call("get_configuration_info")).error).toBe(false);
    await clickSourceAction(page.locator('#dump-form button[value="apply"]'));
    await expect(page.locator("#dump-result")).toContainText("не найдена выгрузка");
    await expect(page.locator("#dump-source")).toHaveText("Только выгрузка");
    const afterSwitch = requests;
    expect(afterSwitch).toBeGreaterThan(before);
    expect((await session.call("get_configuration_info")).error).toBe(true);
    expect(requests).toBe(afterSwitch);
    await openSection(page, returnFrom);
    if (returnFrom === "connection") {
      await expect(page.locator("#summary")).not.toContainText("Связь с 1С подтверждена");
      await expect(page.locator("#connection [data-return-result]")).toHaveCount(0);
      await name.fill("Незавершённый черновик");
      const sourceLink = page.getByRole("link", {name: "Перейти к выгрузке", exact: true});
      await expect(sourceLink).toHaveAttribute("href", "/dump");
      await sourceLink.click();
      await expect(page.locator("#dump-title")).toBeFocused();
    } else {
      await page.reload();
      await expect(page.locator("#dump-active")).toContainText("Запросы к базе выключены");
    }
    const button = page.getByRole("button", {name: "Использовать только базу", exact: true});
    await expect(button).toHaveCount(1);
    await expect(button).toHaveClass(/button-secondary/);
    await expect(button).not.toHaveClass(/button-danger/);
    const description = "Запросы к базе будут использовать сохранённое подключение «Сохранённая база».";
    await expect(button).toHaveAccessibleDescription(description);
    await expect(page.locator("#dump-remove-note")).toBeVisible();
    await expect(page.locator("#dump-remove-note")).toHaveText(description);
    expect(sourcePosts).toEqual([]);
    expect(requests).toBe(afterSwitch);
    await clickSourceAction(button);
    await expect(page.locator("#dump [data-return-result]")).toHaveText("Выбрано сохранённое подключение «Сохранённая база».");
    await expect(page.locator('#dump button[value="apply"]')).toBeFocused();
    expect(sourcePosts).toEqual([["http", false, true]]);
    await expect(page.locator("#dump-source")).toHaveText("HTTP");
    expect(requests).toBe(afterSwitch);
    const passport = await session.call("get_configuration_info");
    expect({error: passport.error, requestsAfterReturn: requests - afterSwitch}).toMatchObject({error: false});
    expect(passport.text).toContain("УчебнаяКонфигурация");
    expect(requests).toBeGreaterThan(afterSwitch);
    if (returnFrom === "connection") await expect(name).toHaveValue("Незавершённый черновик");

    await openSection(page, "dump");
    await page.locator("#dump-path").fill(home);
    await page.locator("#dump-mode").selectOption("offline");
    await clickSourceAction(page.locator('#dump-form button[value="apply"]'));
    await expect(page.locator("#dump-result")).toContainText("не найдена выгрузка");
    await expect(page.locator("#dump-source")).toHaveText("Только выгрузка");
    for (const result of await page.locator("[data-return-result]").all()) await expect(result).toHaveText("");
    await session.close();
    session = undefined;
    await openSection(page, "service");
    const exited = waitForChild(editor.app);
    await confirmServiceStop(page);
    await expect(page.locator("#stop-result")).toContainText("Служба остановлена");
    expect((await exited).code).toBe(0);
    await openSection(page, "connection");
    await expect(page.locator("#connection-source-link")).toBeHidden();
    await openSection(page, "dump");
    await expect(page.locator("#dump [data-return-result]")).toBeHidden();
  } finally {
    if (session) await session.close().catch(() => {});
    upstream.close();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("dump applies offline, HTTP and unpaired EPF, then restores EPF", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(75_000);
  const home = await realpath(await mkdtemp(join(tmpdir(), "mcp-dump-routes-")));
  const editors = [];
  const requests = [];
  const live = createServer((request, response) => {
    requests.push(`${request.method} ${request.url}`);
    response.setHeader("content-type", "application/json");
    response.end(JSON.stringify({name: "КонтрольнаяБаза", configurationName: "КонтрольнаяБаза"}));
  });
  const path = page.getByRole("textbox", {name: "Папка выгрузки", exact: true});
  const mode = page.getByLabel("Источник данных", {exact: true});
  const index = page.getByRole("button", {name: "Подключить выгрузку", exact: true});
  const active = page.locator("#dump-active");
  const route = page.locator("#dump-source");
  const readiness = page.locator("#dump-source-status");
  const checked = page.locator("#dump-checked");

  async function launchSettings(address) {
    const editor = await startEditor(home, {MCP_1C_BASE_URL: address});
    editors.push(editor);
    const receipt = await openEditor(page, editor.launcher, editor.app);
    expect(receipt).toMatchObject({
      documentNavigations: 1, documentStarted: true, documentIsRoot: false, documentStatus: 200,
      entryCookie: false, chromeError: false, failureStage: null,
    });
    const direct = new URL(page.url());
    expect(direct.pathname === "/connection" && direct.search === "" && direct.hash === "").toBe(true);
    return editor;
  }

  async function connectMCP() {
    await expect(page.locator("#mcp-ready")).toHaveText("Готова принимать подключения");
    const endpoint = page.locator("#mcp-endpoint");
    await expect(endpoint).toHaveText(/^http:\/\/127\.0\.0\.1:\d+\/mcp$/);
    return localMCP(await endpoint.textContent(), "dump-fixture", page.request);
  }

  async function confirmIndex(mcp, name, marker) {
    const metadata = await mcp.call("metadata_summary", {kind: "configuration"});
    expect(metadata.error).toBe(false);
    expect(metadata.text).toContain(name);
    const code = await mcp.call("search_code", {query: marker, mode: "exact"});
    expect(code.error).toBe(false);
    expect(code.text).toContain(marker);
    expect(code.text).toContain("Code0");
  }

  async function applyDump(folder, label, status, count = "1 модуль") {
    await clickSourceAction(index);
    await expect(active).toHaveText(folder);
    await expect(route).toHaveText(label);
    if (status) {
      await expect(readiness).toBeVisible();
      await expect(readiness).toHaveText(status);
    } else {
      await expect(readiness).toBeHidden();
    }
    await expect(checked).toContainText(count);
    await expect(page.locator("#dump-checked, #dump-result").filter({hasText: count})).toHaveCount(1);
  }

  async function restartSettings(editor, address) {
    await openSection(page, "service");
    const stopped = waitForChild(editor.app);
    await confirmServiceStop(page);
    await expect(page.locator("#mcp-ready")).toHaveText("Служба завершена");
    expect(await stopped).toEqual({code: 0, signal: null});
    const restarted = await launchSettings(address);
    expect(restarted.app.pid).not.toBe(editor.app.pid);
    return restarted;
  }

  try {
    live.listen(0, "127.0.0.1");
    await once(live, "listening");
    const address = `http://127.0.0.1:${live.address().port}/test/hs/mcp`;
    const offlineMarker = "маркерАвтономнойВыгрузки";
    const httpMarker = "маркерВыгрузкиHTTP";
    const epfMarker = "маркерВыгрузкиEPF";
    const source = await dumpFixture(home, "OfflineCatalog", 1, offlineMarker);
    const httpSource = await dumpFixture(home, "RouteHTTP", 4, httpMarker);
    const epfSource = await dumpFixture(home, "RouteEPF", 5, epfMarker);
    const invalid = join(home, "WrongFolder");
    await mkdir(invalid);
    await writeFile(join(invalid, "readme.txt"), "A separate ordinary folder.");
    const cache = join(home, "cache");
    const editor = await launchSettings(address);
    await page.locator("#name").fill("Контрольная база");
    await page.locator("#base").fill(address);
    await page.locator("#no-password").check();
    await expect(page.locator("#draft-state")).toHaveText("Изменения не сохранены");
    await expect(page.locator("#summary")).toBeHidden();
    await expect(page.locator("#status .status-dot")).toHaveCount(0);
    const [saved] = await Promise.all([
      page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/save")),
      save(page),
    ]);
    expect(saved.status()).toBe(200);
    await expect(page.locator("#draft-state")).toBeHidden();
    await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
    await expect(page.locator("#source-status")).toHaveText("Источник — 1С по HTTP");
    await expect(page.locator("#service-source-state")).toHaveText("Связь с 1С по HTTP не проверена");
    await openSection(page, "epf");
    await clickSourceAction(page.getByRole("button", {name: "Включить EPF", exact: true}));
    await expect(page.locator("#epf-port")).not.toBeEmpty();
    const bridge = `http://127.0.0.1:${await page.locator("#epf-port").textContent()}/`;
    const earlierBridge = await page.request.get(bridge, {headers: {Connection: "close"}});
    await earlierBridge.dispose();

    await openSection(page, "dump");
    await path.fill(source);
    await page.getByText("Кеш и индексирование", {exact: true}).click();
    await page.locator("#dump-cache-directory").fill(cache);
    await page.locator("#diagnostics-cache-dump").getByRole("button", {name: "Применить папку кеша"}).click();
    await expect(page.locator('.action-toast[data-kind="success"]').filter({hasText: "Папка кеша применена."}).last()).toBeVisible();
    await mode.selectOption("offline");
    await expect(active).toHaveText("Выгрузка не подключена");
    await expect(route).toHaveAttribute("data-source", "epf");
    expect(requests).toEqual([]);
    await applyDump(source, "Только выгрузка");
    await openSection(page, "service");
    await page.locator("#diagnostics-title").click();
    await expect(page.locator("#diagnostics-events")).toContainText("Источник данных — Только выгрузка, выполнено");
    await openSection(page, "dump");
    await expect(page.locator("#dump-marker")).toContainText("Изменён Configuration.xml");
    await expect(page.request.get(bridge, {timeout: 5_000})).rejects.toThrow("ECONNREFUSED");
    const mcp = await connectMCP();
    expect((await mcp.tools()).tools.map(tool => tool.name)).toContain("search_code");
    await confirmIndex(mcp, "OfflineCatalog", offlineMarker);
    expect((await mcp.call("environment_passport")).text).toContain("OfflineCatalog");
    const form = await mcp.call("get_form_structure", {object_type: "Catalog", object_name: "Goods"});
    expect(form.error).toBe(false);
    expect(form.text).toContain("Quantity");
    expect(form.text).toContain("XML-выгрузка");
    expect(form.text).not.toContain("HTTP");
    expect((await mcp.call("get_object_structure", {object_type: "Subsystem", object_name: "Warehouse"})).text).toContain("Warehouse");
    expect((await mcp.call("get_object_structure", {object_type: "Catalog", object_name: "Goods"})).text).toContain("Только выгрузка");
    for (const name of ["get_metadata_tree", "get_configuration_info", "get_storage_structure", "count_records", "execute_query", "validate_query", "get_event_log"]) {
      const refused = await mcp.call(name);
      expect(refused.error).toBe(true);
      expect(refused.text).toContain("Только выгрузка");
    }
    expect((await mcp.call("reload_dump")).text).toContain("не изменилась");
    expect(requests).toEqual([]);

    await page.getByRole("textbox", {name: "Папка выгрузки", exact: true}).fill(invalid);
    await clickSourceAction(page.getByRole("button", {name: "Подключить выгрузку"}));
    await expect(page.locator("#dump-result")).toContainText("не найдена выгрузка");
    await expect(page.locator('.action-toast[data-kind="error"]').filter({hasText: "Действие с выгрузкой не выполнено."})).toHaveCount(0);
    await expect(page.getByRole("textbox", {name: "Папка выгрузки", exact: true})).toHaveValue(invalid);
    await expect(page.locator("#dump-active")).toHaveText(source);
    expect((await mcp.call("metadata_summary", {kind: "configuration"})).text).toContain("OfflineCatalog");

    const savedModule = join(home, "previous-modules");
    const modulesDir = join(source, "CommonModules");
    await rename(modulesDir, savedModule);
    try {
      await page.getByRole("textbox", {name: "Папка выгрузки", exact: true}).fill(source);
      await clickSourceAction(page.getByRole("button", {name: "Подключить выгрузку"}));
      await expect(page.locator("#dump-result")).toContainText("Прежний индекс сохранён");
      await expect(page.locator("#dump-checked")).toContainText("1 модуль");
    } finally {
      await rename(savedModule, modulesDir);
    }

    // The implicit CLI HTTP fallback is tested against an owned fixture in
    // TestCLIDumpKeepsLegacyDefaultAlongsideAutonomousStdio.
    const offlineArgs = ["--stdio", "--dump", source, "--cache-dir", cache];
    const structure = await stdioDumpCall(home, offlineArgs, "get_form_structure", {object_type: "Catalog", object_name: "Goods"});
    expect(structure.isError).toBeFalsy();
    const text = structure.content.map(part => part.text).join("\n");
    expect(text).toContain("Quantity");
    expect(text).toContain("XML-выгрузка");
    expect(text).not.toContain("HTTP");
    const query = await stdioDumpCall(home, offlineArgs, "execute_query", {query: "ВЫБРАТЬ 1"});
    expect(query.isError).toBe(true);
    expect(query.content[0].text).toContain("Только выгрузка");

    await path.fill(httpSource);
    await mode.selectOption("http");
    await expect(active).toHaveText(source);
    await expect(route).toHaveText("Только выгрузка");
    await applyDump(httpSource, "Выгрузка и HTTP", "Связь с 1С по HTTP не проверена. Выгрузка доступна.", "4 модуля");
    await confirmIndex(mcp, "RouteHTTP", httpMarker);
    expect(requests).toEqual([]);
    const configuration = await mcp.call("get_configuration_info");
    expect(configuration.error, `mixed HTTP reply, upstream requests: ${requests.length}`).toBe(false);
    expect(configuration.text).toContain("КонтрольнаяБаза");
    expect(requests).toEqual(["GET /test/hs/mcp/configuration"]);

    await openSection(page, "epf");
    await expect(page.locator("#epf-toggle")).toBeDisabled();
    await expect(page.locator("[data-epf-from-dump]")).toHaveText("выберите «Выгрузка и подключение через EPF», чтобы сохранить чтение файлов.");
    await page.locator("#epf-dump-route a").click();
    await expect(page.locator("#dump-title")).toBeFocused();
    await path.fill(epfSource);
    await mode.selectOption({label: "Выгрузка и подключение через EPF"});
    await expect(active).toHaveText(httpSource);
    await expect(route).toHaveText("Выгрузка и HTTP");
    const keepHTTP = "Отключить выгрузку и оставить HTTP";
    const disableHTTP = page.getByRole("button", {name: keepHTTP, exact: true});
    await expect(disableHTTP).toHaveClass(/button-danger/);
    await expect(disableHTTP).toHaveAccessibleDescription("");
    await expect(page.locator("#dump-remove-note")).toBeHidden();
    const alternateEPF = page.getByRole("button", {name: "Подключиться через EPF без выгрузки", exact: true});
    await expect(alternateEPF).toBeVisible();
    await expect(alternateEPF).toHaveClass(/button-secondary/);
    await expect(alternateEPF).toHaveAccessibleDescription(/подключите обработку 1С.*Файлы останутся/);
    await disableHTTP.click();
    const confirmation = page.locator("#source-confirmation");
    await expect(confirmation.locator("p")).toHaveText(/HTTP-подключение «Контрольная база».*Чтение файлов.*Выбор папки.*Файлы останутся/);
    await confirmation.getByRole("button", {name: keepHTTP, exact: true}).click();
    await expect(active).toHaveText("Выгрузка не подключена");
    await expect(route).toHaveText("HTTP");
    await expect(mode).toHaveValue("epf");
    await expect(path).toHaveValue(epfSource);
    await applyDump(epfSource, "Выгрузка и EPF", "EPF ожидает подключения. Выгрузка доступна.", "5 модулей");
    await confirmIndex(mcp, "RouteEPF", epfMarker);
    const unpaired = await mcp.call("get_configuration_info");
    expect(unpaired.error).toBe(true);
    expect(unpaired.text).toContain("EPF ожидает подключения");
    expect(requests).toHaveLength(1);
    await openSection(page, "epf");
    await expect(page.locator("#epf-availability")).toHaveText("Ожидает подключения из 1С");
    await expect(page.locator(".epf-instructions ol")).not.toContainText("Только выгрузка");
    await expect(page.locator("#epf-management a")).toHaveAttribute("href", "/dump");
    await expect(page.locator("#epf-management")).toContainText("чтобы выключить обработку и сохранить чтение файлов");
    await openSection(page, "service");
    for (const source of ["1С по HTTP", "EPF"]) {
      await expect(page.locator("#diagnostics-events")).toContainText(`Источник данных — ${source}, выполнено`);
    }
    await mcp.close();

    const restored = await restartSettings(editor, address);
    await openSection(page, "dump");
    await expect(path).toHaveValue(epfSource);
    await expect(mode).toHaveValue("epf");
    await expect(active).toHaveText(epfSource);
    await expect(route).toHaveText("Выгрузка и EPF");
    await expect(readiness).toHaveText("EPF ожидает подключения. Выгрузка доступна.");
    await expect(checked).toContainText("5 модулей");
    const reopened = await connectMCP();
    await confirmIndex(reopened, "RouteEPF", epfMarker);
    expect(requests).toHaveLength(1);
    await openSection(page, "epf");
    const pairedPort = Number(await page.locator("#epf-port").textContent());
    const identity = "dump-epf-fixture";
    const bridgeCall = (route, token, body) => fetch(`http://127.0.0.1:${pairedPort}/${route}`, {
      method: "POST", headers: {Authorization: `Bearer ${token}`, "Content-Type": "application/json"}, body: JSON.stringify(body),
    });
    await page.locator("#epf-code-button").click();
    await expect(page.locator("#epf-code-row")).toBeVisible();
    const paired = await bridgeCall("pair", await page.locator("#epf-code").textContent(), {protocol: 1, identity});
    expect(paired.status).toBe(200);
    const {session: epfSession} = await paired.json();
    await expect(page.locator("#epf-availability")).toHaveText("Обработка сопряжена");
    await openSection(page, "connection");
    await expect(page.locator("#connection-source-link")).toHaveAttribute("href", "/dump");
    await page.locator("#connection-source-link").click();
    await expect(page.locator("#dump-title")).toBeFocused();
    await path.fill(invalid);
    const keepEPF = "Отключить выгрузку и оставить EPF";
    const removeDump = page.getByRole("button", {name: keepEPF, exact: true});
    await expect(removeDump).toHaveClass(/button-danger/);
    await expect(removeDump).toHaveAccessibleDescription("");
    await expect(page.locator("#dump-remove-note")).toBeHidden();
    const removed = page.waitForRequest(request => request.method() === "POST" && request.url().endsWith("/dump-action"));
    await removeDump.click();
    await expect(confirmation.locator("p")).toHaveText(/Сопряжение с обработкой 1С сохранится.*Чтение файлов.*Файлы останутся/);
    await confirmation.getByRole("button", {name: keepEPF, exact: true}).click();
    const removal = new URLSearchParams((await removed).postData());
    expect([removal.get("action"), removal.get("mode"), removal.has("path"), removal.has("saved-revision")])
      .toEqual(["disable", "epf", false, false]);
    await expect(page.locator("#dump [data-return-result]")).toHaveText("Выгрузка отключена.");
    await expect(route).toHaveText("EPF");
    await expect(path).toHaveValue(invalid);
    expect((await bridgeCall("poll", epfSession, {identity})).status).toBe(204);
    expect(requests).toHaveLength(1);
    await openSection(page, "epf");
    await expect(page.locator("#epf-port")).toHaveText(String(pairedPort));
    await expect(page.locator("#epf-availability")).toHaveText("Обработка сопряжена");
    await expect(page.getByRole("button", {name: "Выключить EPF"})).toBeEnabled();
    await openSection(page, "dump");
    await reopened.close();

    await test.step("offline restart leaves the previously active EPF disabled", async () => {
      await path.fill(source);
      await mode.selectOption("offline");
      await applyDump(source, "Только выгрузка");
      await restartSettings(restored, address);
      await expect(page.locator("#source-status-label")).toHaveText("Только выгрузка");
      await openSection(page, "epf");
      await expect(page.locator("#epf-port-row")).toBeHidden();
      await openSection(page, "dump");
      await expect(path).toHaveValue(source);
      await expect(mode).toHaveValue("offline");
      await expect(active).toHaveText(source);
      await expect(checked).toContainText("1 модуль");
    });
    const offline = await connectMCP();
    await confirmIndex(offline, "OfflineCatalog", offlineMarker);

    const xmlOnly = await dumpFixture(home, "XMLOnly", 0);
    await path.fill(xmlOnly);
    await clickSourceAction(index);
    await expect(active).toHaveText(xmlOnly);
    await expect(checked).toContainText("0 модулей");
    expect((await offline.call("metadata_summary", {kind: "configuration"})).text).toContain("XMLOnly");
    expect(requests).toEqual(["GET /test/hs/mcp/configuration"]);
    await offline.close();
  } finally {
    for (const editor of editors.reverse()) await stopEditor(editor.app);
    live.closeAllConnections();
    if (live.listening) await new Promise(resolve => live.close(resolve));
    await rm(home, {recursive: true, force: true});
  }
});

test("dump prepares a shared cache with measured progress and one-shot force", async ({page}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(90_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-dump-progress-"));
  let editor, child, childDone, releaseOld, releaseTerminal;
  try {
    const count = 900;
    const source = await dumpFixture(home, "ProgressCatalog", count);
    const cache = join(home, "cache");
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.setViewportSize({width: 1920, height: 1080});
    await page.emulateMedia({reducedMotion: "no-preference"});
    await page.getByRole("link", {name: "Выгрузка", exact: true}).click();
    await page.getByRole("textbox", {name: "Папка выгрузки", exact: true}).fill(source);
    await page.getByText("Кеш и индексирование", {exact: true}).click();
    await page.locator("#dump-cache-directory").fill(cache);
    await page.locator("#diagnostics-cache-dump").getByRole("button", {name: "Применить папку кеша"}).click();
    await expect(page.locator('.action-toast[data-kind="success"]').filter({hasText: "Папка кеша применена."}).last()).toBeVisible();
    await page.getByRole("button", {name: "Закрыть уведомление"}).click();
    await expect(page.locator(".action-toast")).toHaveCount(0);
    await page.getByRole("link", {name: "Выгрузка", exact: true}).click();
    await page.getByLabel("Лимит глубокого обхода расширений", {exact: true}).fill("3");
    const observer = await page.context().newPage();
    await observer.goto(page.url());
    const command = await page.locator('#dump-form [name="command"]').inputValue();
    let captured;
    const oldRead = new Promise(resolve => { captured = resolve; });
    const holdOld = new Promise(resolve => { releaseOld = resolve; });
    const holdTerminal = new Promise(resolve => { releaseTerminal = resolve; });
    let oldCaptured = false;
    const delayState = async route => {
      const response = await route.fetch();
      const {Dump} = await response.json();
      if (!oldCaptured) {
        oldCaptured = true;
        expect(Dump.Operation?.ID).not.toBe(command);
        captured();
        await holdOld;
      } else if (Dump.Operation?.ID === command && !Dump.Operation.Running) {
        await holdTerminal;
      }
      await route.fulfill({response});
    };
    await page.route("**/dump-state", delayState);
    await oldRead;
    const started = page.waitForResponse(response => response.url().endsWith("/dump-action"));
    await checkPending(page, "dump-action", page.getByRole("button", {name: "Подготовить кеш"}),
      page.locator("#dump-advanced #dump-progress-label"), "Началась подготовка кеша.");
    const acknowledgement = await (await started).json();
    expect(acknowledgement.Started).toBe(true);
    expect(acknowledgement.Dump.Operation.ID).toBe(command);
    releaseOld();
    await page.waitForFunction(count => {
      const bar = document.getElementById("dump-progress");
      const label = document.getElementById("dump-progress-label").textContent;
      return bar.max === count && 0 < bar.value && bar.value < count && label.includes(`${bar.value} из ${count}`);
    }, count);
    await expect(page.locator("#dump-advanced #dump-progress-box")).toBeVisible();
    await expect(page.locator('.action-toast[data-kind="info"]').filter({hasText: "Началась подготовка кеша."})).toHaveCount(0);
    child = spawn(resolve(binary), ["--build-index", "--dump", source, "--cache-dir", cache, "--extension-deep-scan-limit", "3"], {
      env: {...process.env, HOME: home, XDG_CONFIG_HOME: home}, stdio: ["ignore", "ignore", "ignore"],
    });
    childDone = waitForChild(child);
    await page.getByRole("link", {name: "Подключение к 1С", exact: true}).click();
    await page.getByRole("button", {name: "Только сохранить", exact: true}).click();
    const invalid = page.locator('.action-toast[data-kind="error"]');
    await expect(invalid).toHaveCount(0);
    await expect(page.locator("#name")).toBeFocused();
    await expect(page.locator("#name-error")).toHaveText("Введите название подключения");
    await page.route("**/theme", route => route.fulfill({status: 503, json: {Error: "Учебная ошибка темы"}}), {times: 1});
    await page.locator("#theme").click();
    await expect(invalid).toHaveText(/Не удалось сохранить тему/);
    await expect(invalid).toHaveCount(1);
    const stack = page.locator("#action-toasts");
    const desktopRightInset = () => stack.evaluate(node => innerWidth - node.getBoundingClientRect().right);
    expect(await desktopRightInset()).toBe(16);
    releaseTerminal();
    const success = page.locator('.action-toast[data-kind="success"]').filter({hasText: "Кеш подготовлен."});
    await expect(success).toBeVisible();
    const successAt = Date.now();
    await expect.poll(async () => {
      const newest = await success.boundingBox();
      const previous = await invalid.boundingBox();
      return previous.y - newest.y - newest.height;
    }).toBeGreaterThan(0);
    await expect(success).toHaveCSS("animation-name", "toast-enter");
    await stack.screenshot({path: testInfo.outputPath("toasts-1920x1080-light.png"), animations: "disabled"});
    await page.setViewportSize({width: 2560, height: 1440});
    await page.emulateMedia({colorScheme: "dark", reducedMotion: "reduce"});
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    expect(await desktopRightInset()).toBe(16);
    await expect(success).toHaveCSS("animation-name", "none");
    await stack.screenshot({path: testInfo.outputPath("toasts-2560x1440-dark.png"), animations: "disabled"});
    await success.hover();
    await expect.poll(() => Date.now() - successAt).toBeGreaterThan(4500);
    await expect(success).toBeVisible();
    await expect(invalid).toBeVisible();
    await expect(observer.locator(".action-toast")).toHaveCount(0);
    await invalid.getByRole("button", {name: "Закрыть уведомление"}).focus();
    await page.keyboard.press("Enter");
    await expect(invalid).toHaveCount(0);
    await expect(success.getByRole("button", {name: "Закрыть уведомление"})).toBeFocused();
    await page.getByRole("link", {name: "Выгрузка", exact: true}).click();
    await page.unrouteAll({behavior: "wait"});
    await observer.close();
    await expect(page.locator("#dump-result")).toContainText(`${count} модулей`, {timeout: 30_000});
    expect((await childDone).code).toBe(0);
    await expect(page.locator("#dump-active")).toHaveText("Выгрузка не подключена");
    const operationCache = page.locator("#dump-operation-cache");
    await expect(operationCache).toContainText("-deep-3");
    await expect(page.locator("#dump-cache-path")).toBeHidden();
    const cachePath = (await operationCache.textContent()).slice("Кеш последней операции: ".length);
    const cacheVersion = () => readFile(join(cachePath, "dump.json"), "utf8").then(JSON.parse).then(info => info.mcp_1c_version);
    const version = execFileSync(resolve(binary), ["--version"], {encoding: "utf8"}).trim().slice("mcp-1c version ".length);
    expect(await cacheVersion()).toBe(version);

    let posted;
    await page.route("**/dump-action", async route => {
      posted = route.request().postData();
      expect((await route.fetch()).ok()).toBe(true);
      await route.abort();
    }, {times: 1});
    await page.getByRole("button", {name: "Перестроить индекс"}).click();
    await expect(page.locator("#dump-result")).toContainText("Индекс перестроен", {timeout: 30_000});
    const origin = new URL(page.url()).origin;
    const scope = new URL("dump-action", page.url()).href;
    const csrf = await page.locator('meta[name="csrf-token"]').getAttribute("content");
    const replay = await page.request.post(scope, {
      headers: {origin, "X-CSRF-Token": csrf, "Content-Type": "application/x-www-form-urlencoded"},
      data: posted,
    });
    expect(replay.ok()).toBe(true);
    const recovered = await replay.json();
    expect(recovered.Started).toBeFalsy();
    const receipt = recovered.Dump.Operation;
    expect(receipt.Running).toBe(false);
    expect(receipt.ID).toBe(new URLSearchParams(posted).get("command"));
    expect(receipt.Result).toBe("built");
    await clickSourceAction(page.getByRole("button", {name: "Подключить выгрузку"}));
    await expect(page.locator("#dump-active")).toHaveText(source);
    await expect(page.locator("#dump-source")).toHaveText("Только выгрузка");
    const mcp = await localMCP(await page.locator("#mcp-endpoint").textContent());
    expect((await mcp.call("search_code", {query: "маркерВыгрузки"})).text).toContain("маркерВыгрузки");
    await mcp.close();
    const currentToast = page.getByRole("button", {name: "Закрыть уведомление"}).first();
    await page.emulateMedia({reducedMotion: "reduce"});
    while (await currentToast.isVisible()) await currentToast.click();
    expect(await cacheVersion()).toBe(version);
    await page.getByRole("button", {name: "Перестроить индекс"}).click();
    const kept = page.locator("#dump-advanced #dump-result");
    await expect(kept).toBeVisible();
    await expect(kept).toContainText("Индекс не перестроен. Прежний кеш доступен для чтения.");
    await expect(page.locator('.action-toast[data-kind="warning"]').filter({hasText: "Индекс не перестроен. Прежний кеш доступен."})).toHaveCount(0);
    const other = await dumpFixture(home, "SecondaryCache", 0);
    await page.getByRole("textbox", {name: "Папка выгрузки", exact: true}).fill(other);
    await page.getByLabel("Источник данных").selectOption("http");
    await page.getByRole("button", {name: "Подготовить кеш"}).click();
    await expect(page.locator("#dump-result")).toContainText(other);
    await expect(page.locator("#dump-result")).toContainText("0 модулей");
    await expect(page.locator("#dump-active")).toHaveText(source);
    await expect(page.locator("#dump-source")).toHaveText("Только выгрузка");
    await expect(page.locator("#dump-cache-path")).toHaveText(cachePath);
    await expect(operationCache).toBeVisible();

    await page.getByRole("textbox", {name: "Папка выгрузки", exact: true}).fill(source);
    await page.locator("#dump-deep-scan").fill("4");
    await page.getByRole("button", {name: "Подготовить кеш"}).click();
    await expect(operationCache).toContainText("-deep-4", {timeout: 30_000});
    await expect(page.locator("#dump-result")).toContainText(`${count} модулей`);
    await expect(page.locator("#dump-checked")).toContainText(`${count} модулей`);
    await expect(page.locator("#dump-active")).toHaveText(source);
    await expect(page.locator("#dump-cache-path")).toHaveText(cachePath);

    for (const width of [320, 1920, 2560]) {
      await page.setViewportSize({width, height: 900});
      expect(await page.locator("#dump").evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true);
    }
    await page.locator("#theme").click();
    await expect(page.locator("#dump-title")).toBeVisible();
  } finally {
    releaseOld?.();
    releaseTerminal?.();
    if (child && child.exitCode === null && child.signalCode === null) child.kill("SIGINT");
    if (childDone) await childDone;
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("journal refresh remains fully visible after the notice stack grows", async ({page}, testInfo) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-journal-focus-"));
  let editor;
  try {
    await page.setViewportSize({width: 1180, height: 640});
    await page.emulateMedia({colorScheme: "dark", reducedMotion: "no-preference"});
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.locator("#name").fill("Учебная база");
    await page.locator("#base").fill("http://127.0.0.1:9/test/hs/mcp");
    await page.locator("#no-password").check();
    await save(page);
    await expect(page.locator("#summary")).toContainText("Настройки подключения сохранены");
    await openSection(page, "service");
    await page.locator("#diagnostics-title").click();
    await expect(page.locator("#diagnostics-events")).toContainText("Источник данных");
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {configurable: true,
      value: {async writeText() {}}}));
    const refresh = page.getByRole("button", {name: "Обновить журнал"});
    const toasts = page.locator(".action-toast");
    const success = toasts.filter({hasText: "События журнала обновлены."});
    const stack = page.locator("#action-toasts");
    const settled = () => stack.evaluate(node =>
      Promise.allSettled(node.getAnimations({subtree: true}).map(animation => animation.finished)));
    const placeRefresh = () => refresh.evaluate(node => {
      node.focus({preventScroll: true});
      node.closest(".workspace").scrollTop += node.getBoundingClientRect().top - 185;
    });
    const measure = () => refresh.evaluate(button => {
      const workspace = button.closest(".workspace");
      const view = workspace.getBoundingClientRect();
      const box = button.getBoundingClientRect();
      const x = box.left + box.width / 2;
      return {y: box.top, bottom: box.bottom, workspaceTop: view.top, scroll: workspace.scrollTop,
        topHit: button.contains(document.elementFromPoint(x, box.top + 2)),
        centerHit: button.contains(document.elementFromPoint(x, box.top + box.height / 2))};
    });
    const mouseRefresh = async () => {
      const box = await refresh.boundingBox();
      await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
    };
    const whileReading = async (activate, pending) => {
      const held = await holdBrowserReply(page, "diagnostics", '#diagnostics-refresh[aria-disabled="true"]');
      try {
        await activate();
        await expect(refresh).toHaveAttribute("aria-disabled", "true");
        await expect(refresh).toHaveJSProperty("disabled", false);
        await pending();
      } finally {
        await held.evaluate(release => release());
        await held.dispose();
      }
      await expect(success).toBeVisible();
      await expect(refresh).toBeEnabled();
      await settled();
    };
    const reads = [];
    page.on("request", request => {
      const route = new URL(request.url()).pathname;
      if (route === "/diagnostics" || route === "/service-log") reads.push(route);
    });
    // Place the anchor after the initial event list settles so locator.click does not re-scroll a moving target.
    await page.locator("#diagnostics").evaluate(node =>
      Promise.allSettled(node.getAnimations({subtree: true}).map(a => a.finished)));
    await placeRefresh();
    await page.getByRole("button", {name: "Скопировать путь", exact: true}).click();
    await expect(toasts.filter({hasText: "Путь к журналу скопирован."})).toBeVisible();
    await settled();
    const before = await measure();
    expect(before.scroll).toBeGreaterThan(60);
    expect(before.topHit && before.centerHit).toBe(true);
    const stackReveal = await observePanelHeight(stack);
    const firstRead = reads.length;
    await whileReading(mouseRefresh, async () => {
      await expect(refresh).toBeFocused();
      await mouseRefresh();
      await page.keyboard.press("Enter");
      await page.keyboard.press("Space");
      expect(reads.slice(firstRead)).toEqual(["/diagnostics"]);
    });
    const after = await measure();
    expect(await stackReveal()).toContain(true);
    console.log("journal refresh geometry", JSON.stringify({before, after}));
    await expect(refresh).toBeFocused();
    expect(after.topHit && after.centerHit).toBe(true);
    expect(after.y - after.workspaceTop).toBeGreaterThanOrEqual(5);
    await page.screenshot({path: testInfo.outputPath("journal-refresh-1180-dark.png")});

    const openJournal = page.getByRole("link", {name: "Открыть журнал", exact: true});
    await whileReading(() => refresh.press("Enter"), async () => {
      await page.keyboard.press("Tab");
      await expect(page.locator("#diagnostics-events")).toBeFocused();
      await page.keyboard.press("Tab");
      await expect(openJournal).toBeFocused();
    });
    await expect(openJournal).toBeFocused();

    await page.locator("#diagnostics-technical > summary").click();
    await expect(page.locator("#diagnostics-preview")).toContainText('"event":"service_started"');
    await placeRefresh();
    const offscreen = async () => { const result = await measure(); return result.bottom < result.workspaceTop; };
    const openReads = reads.length;
    await whileReading(() => refresh.press("Space"), async () => {
      await page.keyboard.press("Enter");
      await page.keyboard.press("Space");
      await expect.poll(() => reads.slice(openReads)).toEqual(["/diagnostics", "/service-log"]);
      await page.mouse.move(900, 350);
      await page.mouse.wheel(0, 340);
      await expect.poll(offscreen).toBe(true);
    });
    await expect(refresh).toBeFocused();
    await expect.poll(offscreen).toBe(true);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("journal path copy gives one success and preserves the manual selection through polling", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-journal-copy-"));
  let editor;
  try {
    editor = await startEditor(home, {MCP_1C_BASE_URL: "", MCP_1C_CACHE_DIR: join(home, "cache")});
    await page.setViewportSize({width: 390, height: 844});
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "service");
    await page.locator("#diagnostics-title").click();
    const copy = page.getByRole("button", {name: "Скопировать путь", exact: true});
    const path = page.locator("#diagnostics-path");
    const status = page.locator("#diagnostics-copy-status");
    const copied = page.locator('.action-toast[data-kind="success"]').filter({hasText: "Путь к журналу скопирован."});
    const selection = () => page.evaluate(() => getSelection().toString());
    await expect(path).toBeVisible();
    const currentPath = await path.textContent();
    await expect(page.locator("#diagnostics-error")).toBeHidden();
    await page.evaluate(() => {
      Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
        async writeText(value) {
          window.testJournalClipboard = value;
          if (window.denyJournalClipboard) throw new Error("denied");
        },
      }});
    });
    await copy.click();
    await expect.poll(() => page.evaluate(() => window.testJournalClipboard)).toBe(currentPath);
    await expect.soft(copied).toHaveCount(1);
    await expect.soft(status).toBeHidden();
    for (const toast of await copied.all()) await toast.getByRole("button", {name: "Закрыть уведомление"}).click();
    await expect(copied).toHaveCount(0);

    const reveals = await observePanelHeight(status);
    const held = await holdBrowserReply(page, "diagnostics");
    try {
      await page.waitForResponse(response => response.url().endsWith("/diagnostics") && response.ok());
      await page.evaluate(() => { window.denyJournalClipboard = true; });
      await copy.click();
      await expect(status).toContainText("скопируйте путь");
      await expect.poll(selection).toBe(currentPath);
      expect.soft(await reveals()).toContain(true);
    } finally {
      await held.evaluate(release => release());
      await held.dispose();
    }
    await page.waitForResponse(response => response.url().endsWith("/diagnostics") && response.ok());
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    await expect(path).toHaveText(currentPath);
    expect(await selection()).toBe(currentPath);
    await expect(copied).toHaveCount(0);
    await page.evaluate(() => { window.denyJournalClipboard = false; });
    await copy.press("Enter");
    await expect(status).toBeHidden();
    await expect(copied).toHaveCount(1);
    expect(await reveals()).toContain(false);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("journal preview stays bounded and follows the selected cache", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(60_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-journal-preview-"));
  let editor, releaseOld;
  try {
    editor = await startEditor(home, {MCP_1C_BASE_URL: "", MCP_1C_CACHE_DIR: join(home, "cache")});
    await openEditor(page, editor.launcher, editor.app);
    const selects = page.locator("select.form-input");
    expect(await selects.evaluateAll(nodes => nodes.map(node => node.id).sort())).toEqual([
      "diagnostics-verbosity", "dump-mode", "epf-mode", "extension-base-type", "mcp-format",
      "stdio-client", "stdio-project", "stdio-source", "stdio-verbosity",
    ]);
    const nativePicker = await page.evaluate(() => CSS.supports("appearance", "base-select") && CSS.supports("selector(::picker(select))"));
    const expectedSelect = nativePicker
      ? {appearance: "base-select", arrow: "none", inset: "12px"}
      : {appearance: "none", arrow: expect.stringContaining("linear-gradient"), inset: "34px"};
    for (const dark of [false, true]) {
      if (dark) await page.locator("#theme").click();
      const styles = await selects.evaluateAll(nodes => nodes.map(select => ({
        appearance: getComputedStyle(select).appearance,
        arrow: getComputedStyle(select).backgroundImage,
        inset: getComputedStyle(select).paddingRight,
      })));
      for (const style of styles) expect(style).toEqual(expectedSelect);
      await expect(page.locator("#stdio-project")).toBeDisabled();
    }
    await page.emulateMedia({forcedColors: "active"});
    expect(await page.locator("#extension-base-type").evaluate(select => [getComputedStyle(select).appearance, getComputedStyle(select).backgroundImage])).toEqual(["auto", "none"]);
    await page.emulateMedia({forcedColors: "none"});
    expect(await page.locator("#extension-install-title").evaluate(el => getComputedStyle(el).marginTop)).toBe("0px");
    await page.getByLabel("Тип базы", {exact: true}).selectOption("server");
    await expect(page.locator("#extension-server-fields")).toBeVisible();
    let logRequests = 0;
    page.on("request", request => { if (request.url().endsWith("/service-log")) logRequests++; });
    await page.getByRole("link", {name: "Служба MCP", exact: true}).click();
    await page.locator("#diagnostics-title").click();
    expect(await page.locator("#diagnostics-title").evaluate(el => getComputedStyle(el).marginTop)).toBe("0px");
    await expect(page.getByLabel("Сообщения в окне", {exact: true})).toBeEnabled();
    await expect(page.getByRole("button", {name: "Применить настройки журнала"})).toHaveClass(/button-primary/);
    await expect(page.getByRole("button", {name: "Применить папку кеша"})).toHaveClass(/button-primary/);
    await expect(page.getByRole("link", {name: "Открыть журнал"})).toHaveClass(/button-primary/);
    for (const name of ["Обновить журнал", "Скопировать путь"]) {
      await expect(page.getByRole("button", {name})).toHaveClass(/button-secondary/);
    }
    const preview = page.locator("#diagnostics-preview");
    const update = page.getByRole("button", {name: "Обновить журнал"});
    await expect(page.locator("#diagnostics-events")).toContainText("Запуск службы");
    const verbosity = page.locator("#diagnostics-verbosity");
    const applyOptions = page.getByRole("button", {name: "Применить настройки журнала"});
    const optionsRevision = page.locator('#diagnostics-options input[name="revision"]');
    const previousOptions = await optionsRevision.inputValue();
    await verbosity.selectOption("quiet");
    const heldOptions = await holdBrowserReply(page, "diagnostics-options");
    const savedOptions = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/diagnostics-options"));
    try {
      await applyOptions.click();
      expect((await savedOptions).ok()).toBe(true);
      await verbosity.selectOption("verbose");
      await expect(applyOptions).toBeDisabled();
    } finally {
      await heldOptions.evaluate(done => done());
      await heldOptions.dispose();
    }
    await expect(applyOptions).toBeEnabled();
    await expect(verbosity).toHaveValue("verbose");
    await expect(optionsRevision).not.toHaveValue(previousOptions);
    await expect(preview).toBeHidden();
    expect(logRequests).toBe(0);
    const technical = page.getByText("Технический журнал", {exact: true});
    await technical.focus();
    await page.keyboard.press("Enter");
    await expect(technical).toBeFocused();
    await expect(preview).toBeVisible();
    await expect(preview).toContainText('"event":"service_started"');
    await page.waitForResponse(response => response.url().endsWith("/diagnostics"));
    await page.waitForResponse(response => response.url().endsWith("/diagnostics"));
    expect(logRequests).toBe(1);
    await expect(page.locator("#diagnostics-path-row")).toBeVisible();
    const logPath = await page.locator("#diagnostics-path").textContent();

    await appendFile(logPath, '{"time":"2026-12-10T12:00:00Z","event":"service_started","outcome":"ok","unexpected":"<img src=x>"}\r\n');
    await expect(preview).not.toContainText('"time":"2026-12-10T12:00:00Z"');
    await update.click();
    await expect(preview).toContainText('"time":"2026-12-10T12:00:00Z"');
    await expect(preview).not.toContainText("<img");
    expect(await preview.locator("img").count()).toBe(0);

    const rows = Array.from({length: 400}, (_, i) => JSON.stringify({row: i, value: i === 399 ? "<img src=x>" : "x".repeat(80)}));
    await page.route("**/service-log", route => route.fulfill({status: 200, contentType: "text/plain", body: rows.join("\n") + "\n"}));
    await update.click();
    await expect(preview).toContainText('"row":399');
    await expect(preview).toContainText("<img src=x>");
    expect(await preview.locator("img").count()).toBe(0);
    const tail = await preview.textContent();
    expect(tail.length).toBeLessThanOrEqual(16384);
    expect(tail.endsWith("\n")).toBe(true);
    expect(tail.trimEnd().split("\n").every(line => JSON.parse(line).row >= 0)).toBe(true);
    await page.unroute("**/service-log");

    await page.route("**/service-log", route => route.fulfill({status: 200, body: ""}));
    await update.click();
    await expect(preview).toHaveText("В журнале пока нет записей.");
    await page.unroute("**/service-log");
    await page.route("**/service-log", route => route.fulfill({status: 503, body: "unavailable"}));
    await update.click();
    await expect(preview).toContainText("Не удалось прочитать журнал");
    await page.unroute("**/service-log");

    for (const changeCache of [false, true]) {
      let signalOld, completeOld;
      const oldStarted = new Promise(resolve => { signalOld = resolve; });
      const oldDone = new Promise(resolve => { completeOld = resolve; });
      let requests = 0;
      await page.route("**/service-log", async route => {
        if (++requests === 1) {
          signalOld();
          await new Promise(resolve => { releaseOld = resolve; });
          await route.fulfill({status: 200, body: "old log\n"});
          completeOld();
        } else {
          await route.fulfill({status: 200, body: "new log\n"});
        }
      });
      await update.click();
      await oldStarted;
      await expect(preview).toHaveText("Загружаем журнал…");
      if (changeCache) {
        await page.getByRole("textbox", {name: "Общая папка кеша", exact: true}).fill(join(home, "new-cache"));
        await page.getByRole("button", {name: "Применить папку кеша"}).click();
      } else {
        await update.click();
      }
      await expect(preview).toHaveText("new log\n");
      const staleResponse = page.waitForResponse(response => response.url().endsWith("/service-log"));
      releaseOld();
      await oldDone;
      await (await staleResponse).finished();
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
      await expect(preview).toHaveText("new log\n");
      await page.unroute("**/service-log");
    }

    await page.evaluate(() => {
      Object.defineProperty(navigator, "clipboard", {configurable: true, value: {writeText: () => Promise.resolve()}});
      const error = document.querySelector("#diagnostics-error");
      error.textContent = "Синтетическая ошибка применения кеша";
      error.hidden = false;
    });
    const copied = page.locator('.action-toast[data-kind="success"]').filter({hasText: "Путь к журналу скопирован."});
    await page.getByRole("button", {name: "Скопировать путь"}).click();
    await expectCopyNotice(page, page.locator("#diagnostics-copy-status"), "Путь к журналу скопирован.");
    await expect(page.locator("#diagnostics-error")).toHaveText("Синтетическая ошибка применения кеша");
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {configurable: true, value: {writeText: () => Promise.reject(new Error("denied"))}}));
    await page.getByRole("button", {name: "Скопировать путь"}).click();
    await expect(page.locator("#diagnostics-path-row")).toBeVisible();
    await expect(page.locator("#diagnostics-copy-status")).toContainText("скопируйте путь");
    await expect(page.locator("#diagnostics-error")).toHaveText("Синтетическая ошибка применения кеша");
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {configurable: true, value: {writeText: () => Promise.resolve()}}));
    await page.getByRole("button", {name: "Скопировать путь"}).click();
    await expect(page.locator("#diagnostics-path-row")).toBeVisible();
    await expectCopyNotice(page, page.locator("#diagnostics-copy-status"), "Путь к журналу скопирован.");
    await expect(page.locator("#diagnostics-error")).toHaveText("Синтетическая ошибка применения кеша");

    const oldPath = await page.locator("#diagnostics-path").textContent();
    await page.evaluate(() => {
      const pending = new Promise(resolve => { window.releaseTestClipboard = resolve; });
      Object.defineProperty(navigator, "clipboard", {configurable: true, value: {writeText: () => pending}});
    });
    await page.getByRole("button", {name: "Скопировать путь"}).click();
    await expect(page.locator("#diagnostics-error")).toBeVisible();
    await page.getByRole("textbox", {name: "Общая папка кеша", exact: true}).fill(join(home, "clipboard-next-cache"));
    await expect(page.locator("#diagnostics-error")).toBeHidden();
    await page.getByRole("button", {name: "Применить папку кеша"}).click();
    await expect.poll(() => page.locator("#diagnostics-path").textContent()).not.toBe(oldPath);
    // Leave space for a toast so an incorrect stale success cannot stay hidden in the queue.
    await page.emulateMedia({reducedMotion: "reduce"});
    const dismiss = page.getByRole("button", {name: "Закрыть уведомление"});
    while (await dismiss.count()) await dismiss.first().click();
    await page.evaluate(() => window.releaseTestClipboard());
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    await expect(copied).toHaveCount(0);
    await expect(page.locator("#diagnostics-copy-status")).toBeHidden();
    await expect(page.locator("#diagnostics-path-row")).toBeVisible();

    await page.locator("#diagnostics-title").click();
    await expect(preview).toBeHidden();
    await expect(page.locator("#diagnostics-technical")).toHaveAttribute("open", "");
    await openSection(page, "dump");
    await page.locator("#dump-advanced > summary").click();
    const cache = join(home, "hidden-journal-cache");
    await page.locator("#dump-cache-directory").fill(cache);
    await page.locator("#diagnostics-cache-dump button[type=submit]").click();
    await expect(page.locator("#diagnostics-path")).toContainText(cache);
    await openSection(page, "service");
    const beforeReopen = logRequests;
    const reopened = page.waitForResponse(response => response.url().endsWith("/service-log"));
    await page.locator("#diagnostics-title").click();
    expect((await reopened).ok()).toBe(true);
    await expect(preview).toBeVisible();
    await page.waitForResponse(response => response.url().endsWith("/diagnostics"));
    expect(logRequests - beforeReopen).toBe(1);
  } finally {
    releaseOld?.();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("toast motion releases focus and completes interrupted queue changes once", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-toast-motion-"));
  let editor;
  try {
    editor = await startEditor(home);
    await page.setViewportSize({width: 1920, height: 1080});
    await openEditor(page, editor.launcher, editor.app);
    const list = page.locator("#toast-list");
    const counter = page.locator("#toast-queue-count");
    const notify = (...keys) => page.evaluate(async keys => {
      const {notifyAction} = await import(new URL("ui.js", location.href));
      for (const key of keys) notifyAction("error", "Проверка " + key, {key});
    }, keys);
    const announcements = await page.locator('[data-announcement="assertive"]').evaluateHandle(region => {
      const log = [];
      new MutationObserver(records => {
        for (const change of records) for (const node of change.addedNodes) log.push(node.textContent);
      }).observe(region, {childList: true});
      return log;
    });
    await notify(1);
    const first = list.locator(".action-toast").filter({hasText: "Проверка 1"});
    await first.evaluate(node => Promise.all(node.getAnimations().map(a => a.finished)));
    const positions = await first.evaluateHandle(row => {
      const tops = [row.getBoundingClientRect().top];
      const observer = new MutationObserver(() => {
        observer.disconnect();
        requestAnimationFrame(function tick() {
          tops.push(row.getBoundingClientRect().top);
          if (row.getAnimations().some(a => a.playState === "running")) requestAnimationFrame(tick);
        });
      });
      observer.observe(row.parentElement, {childList: true});
      return tops;
    });
    await notify(2);
    await first.evaluate(node => Promise.all(node.getAnimations().map(a => a.finished)));
    expect(new Set(await positions.jsonValue()).size).toBeGreaterThan(2);
    await notify(3, 4, 5);
    const overlap = await list.evaluate(node => new Promise(resolve => {
      requestAnimationFrame(function tick() {
        for (const row of node.children) {
          const box = row.getBoundingClientRect();
          const hits = document.elementsFromPoint(box.left + 20, box.top + box.height / 2);
          if (hits.filter(n => n.parentElement === node).length > 1) return resolve(true);
        }
        if (node.getAnimations({subtree: true}).some(a => a.playState === "running")) requestAnimationFrame(tick);
        else resolve(false);
      });
    }));
    expect(overlap).toBe(false);
    await counter.press("Enter");
    expect(await list.evaluate(node => node.getAnimations().length)).toBe(1);
    const changeMotion = async (reducedMotion, count) => {
      const state = await list.evaluateHandle(node => {
        const snapshot = {};
        matchMedia("(prefers-reduced-motion: reduce)").addEventListener("change", () => {
          snapshot.rows = node.childElementCount;
          snapshot.effects = node.getAnimations({subtree: true}).length;
        }, {once: true});
        return snapshot;
      });
      await page.emulateMedia({reducedMotion});
      await expect.poll(() => state.jsonValue()).toEqual({rows: count, effects: 0});
    };
    await changeMotion("reduce", 5);
    expect(await announcements.jsonValue()).toEqual([1, 2, 3, 4, 5].map(key => "Проверка " + key));
    await changeMotion("no-preference", 5);
    await list.getByRole("button").first().press("Enter");
    expect(await list.evaluate(node => document.activeElement.closest(".action-toast")?.textContent)).toBe("Проверка 4");
    await changeMotion("reduce", 4);
    await expect(list.getByRole("button").first()).toBeFocused();
    await expect(counter).toHaveAttribute("aria-expanded", "true");
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("toast queue counts visible and waiting notifications across desktop and mobile", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-toast-queue-"));
  let editor;
  try {
    editor = await startEditor(home);
    await page.setViewportSize({width: 1920, height: 1080});
    const receipt = await openEditor(page, editor.launcher, editor.app);
    expect(receipt).toMatchObject({documentStatus: 200, entryCookie: false});
    await page.emulateMedia({reducedMotion: "reduce"});
    await page.clock.install({time: new Date("2026-01-01T10:00:00Z")});
    await page.clock.pauseAt(new Date("2026-01-01T10:00:01Z"));

    const stack = page.locator("#action-toasts");
    const counter = stack.locator("#toast-queue-count");
    const list = stack.locator("#toast-list");
    const rows = stack.locator(".action-toast");
    const dismiss = stack.getByRole("button", {name: "Закрыть уведомление"});
    await expect(counter).toBeHidden();
    const enqueue = messages => page.evaluate(async entries => {
      const {notifyAction} = await import(new URL("ui.js", location.href));
      for (const [key, message] of entries) notifyAction("error", message, {key});
    }, messages);

    await page.evaluate(async () => {
      const {notifyAction} = await import(new URL("ui.js", location.href));
      for (const [kind, message] of [["info", "1"], ["error", "2"], ["success", "3"], ["error", "4"],
        ["warning", "5"], ["success", "6"], ["info", "7"]]) notifyAction(kind, message);
    });
    const messages = rows.locator("span");
    await expect(dismiss.first().locator('svg[aria-hidden="true"]')).toBeVisible();
    expect(await dismiss.first().evaluate(b => {
      const box = b.getBoundingClientRect(), icon = b.querySelector("svg").getBoundingClientRect();
      return [box.width, box.height, icon.x + icon.width / 2 - box.x, icon.y + icon.height / 2 - box.y];
    })).toEqual([40, 40, 20, 20]);
    await expect(messages).toHaveText(["7", "6", "5"]);
    await expect(counter).toHaveText("3 из 7");
    await counter.click();
    await expect(messages).toHaveText(["7", "6", "5", "4", "3", "2", "1"]);
    await enqueue([["new", "8"]]);
    await expect(messages.first()).toHaveText("8");
    expect(await list.evaluate(node => node.scrollTop)).toBe(0);
    await dismiss.first().click();
    await expect(messages).toHaveText(["7", "6", "5", "4", "3", "2", "1"]);
    await counter.click();
    await expect(messages).toHaveText(["7", "6", "5"]);
    while (await dismiss.count()) await dismiss.first().click();
    await page.setViewportSize({width: 1024, height: 150});
    await expect.poll(() => stack.evaluate(node => getComputedStyle(node).getPropertyValue("--toast-budget"))).toBe("50px");
    await enqueue([["short-first", "Первое уведомление"]]);
    await expect(rows).toHaveCount(1);
    await expect(counter).toBeHidden();
    await enqueue([["short-next", "Следующее уведомление"]]);
    await expect(rows).toHaveCount(1);
    await expect(counter).toBeHidden();
    await page.setViewportSize({width: 1024, height: 216});
    await expect(counter).toHaveText("1 из 2");
    await page.setViewportSize({width: 1024, height: 150});
    await expect(counter).toBeHidden();
    await expect(rows.first()).toContainText("Следующее уведомление");
    await page.mouse.move(0, 0);
    await page.locator("#settings-title").focus();
    await page.clock.fastForward(10_001);
    await expect(rows.first()).toContainText("Первое уведомление");
    await page.clock.fastForward(10_001);
    await expect(rows).toHaveCount(0);

    await page.setViewportSize({width: 1024, height: 360});
    await expect.poll(() => stack.evaluate(node => getComputedStyle(node).getPropertyValue("--toast-budget"))).toBe("120px");
    await enqueue([["measure-first", "Первое уведомление"], ["measure-next", "Второе уведомление"], ["measure-last", "Третье уведомление"]]);
    await expect(counter).toHaveText("1 из 3");
    const replacementTimers = await page.evaluate(async () => {
      const {notifyAction} = await import(new URL("ui.js", location.href));
      const setTimeout = window.setTimeout;
      let scheduled = 0;
      window.setTimeout = (...args) => {
        if (args[1] === 10_000) scheduled++;
        return setTimeout.apply(window, args);
      };
      try {
        notifyAction("error", "Третье уведомление обновлено", {key: "measure-last"});
      } finally {
        window.setTimeout = setTimeout;
      }
      return scheduled;
    });
    expect(replacementTimers).toBe(1);
    await expect(messages).toHaveText(["Третье уведомление обновлено"]);
    await expect(counter).toHaveText("1 из 3");
    await page.clock.fastForward(10_001);
    await expect(rows).toHaveCount(2);
    await expect(messages).toHaveText(["Второе уведомление", "Первое уведомление"]);
    await expect(counter).toBeHidden();
    await page.clock.fastForward(10_001);
    await expect(rows).toHaveCount(0);

    await page.setViewportSize({width: 1920, height: 1080});
    await enqueue([
      [1, "Проверьте параметры синтетического подключения к базе, сохранённый путь и выбранный режим службы."],
      [2, "Второе уведомление"], [3, "Третье уведомление"], [4, "Четвёртое уведомление"], [5, "Пятое уведомление"],
    ]);
    await expect(rows).toHaveCount(3);
    await expect(counter).toHaveText("3 из 5");
    await expect(counter).toHaveAccessibleName("3 из 5 уведомлений. Показать очередь");
    await expect(counter).toHaveAttribute("aria-controls", "toast-list");
    await expect(counter).toHaveAttribute("aria-expanded", "false");
    expect(await counter.evaluate(node => node.closest('[aria-live], [role="alert"], [role="status"]') === null)).toBe(true);

    await page.setViewportSize({width: 320, height: 568});
    await expect.poll(() => list.evaluate(node => ({
      cards: node.childElementCount,
      heights: [...node.children].map(card => card.offsetHeight),
      budget: getComputedStyle(node).getPropertyValue("--toast-budget"),
      gap: getComputedStyle(node).rowGap,
    }))).toMatchObject({cards: 2, gap: "6px"});
    await expect(counter).toHaveText("2 из 5");
    const [frame, lastToast, indicator] = await Promise.all([stack.boundingBox(), rows.last().boundingBox(), counter.boundingBox()]);
    expect(frame.height).toBeLessThanOrEqual(568 / 3);
    expect(indicator.y).toBeGreaterThan(lastToast.y + lastToast.height);
    expect(indicator.width).toBeLessThan(frame.width);
    expect(Math.abs(indicator.x + indicator.width / 2 - frame.x - frame.width / 2)).toBeLessThan(1);
    await expect(counter).toHaveCSS("border-top-style", "solid");

    await expect(messages).toHaveText(["Пятое уведомление", "Четвёртое уведомление"]);
    await dismiss.last().focus();
    await enqueue([[1, "Первое уведомление обновлено"]]);
    await expect(messages).toHaveText(["Первое уведомление обновлено", "Четвёртое уведомление"]);
    await expect(dismiss.last()).toBeFocused();
    await enqueue([[4, "Четвёртое уведомление обновлено"]]);
    await expect(messages).toHaveText(["Четвёртое уведомление обновлено", "Первое уведомление обновлено"]);
    await expect(dismiss.first()).toBeFocused();
    await expect(counter).toHaveText("2 из 5");
    await dismiss.first().click();
    await expect(counter).toHaveText("2 из 4");
    await dismiss.first().click();
    await expect(counter).toHaveText("2 из 3");

    await page.mouse.move(0, 0);
    await page.locator("#settings-title").focus();
    await page.clock.fastForward(10_001);
    await expect(rows).toHaveCount(1);
    await expect(rows.first()).toContainText("Второе уведомление");
    await expect(counter).toBeHidden();
    await dismiss.first().click();
    await expect(rows).toHaveCount(0);

    await page.evaluate(() => {
      const live = document.querySelector('#action-toasts [data-announcement="assertive"]');
      window.toastAnnouncements = [];
      new MutationObserver(records => {
        for (const record of records) for (const node of record.addedNodes) window.toastAnnouncements.push(node.textContent);
      }).observe(live, {childList: true});
    });
    await enqueue(Array.from({length: 7}, (_, index) => [`review-${index + 1}`, `Сообщение для просмотра ${index + 1}`]));
    await expect(counter).toHaveText("2 из 7");
    await expect(messages).toHaveText(["Сообщение для просмотра 7", "Сообщение для просмотра 6"]);
    await counter.focus();
    await page.keyboard.press("Enter");
    await expect(counter).toHaveText("Свернуть");
    await expect(counter).toHaveAttribute("aria-expanded", "true");
    await expect(counter).toBeFocused();
    await expect(rows).toHaveCount(7);
    expect(await list.evaluate(node => node.scrollHeight > node.clientHeight && node.getAnimations().length === 0)).toBe(true);
    expect((await stack.boundingBox()).height).toBeLessThanOrEqual(568 / 3);
    await expect(messages.first()).toHaveText("Сообщение для просмотра 7");
    await expect(messages.last()).toHaveText("Сообщение для просмотра 1");
    const listBox = await list.boundingBox();
    const workspaceTop = await page.locator(".workspace").evaluate(node => node.scrollTop);
    await page.mouse.move(listBox.x + 30, listBox.y + 24);
    await page.mouse.wheel(0, 900);
    await expect.poll(() => list.evaluate(node => node.scrollTop > 0 &&
      node.lastElementChild.getBoundingClientRect().bottom <= node.getBoundingClientRect().bottom + 1)).toBe(true);
    expect(await page.locator(".workspace").evaluate(node => node.scrollTop)).toBe(workspaceTop);
    await expect.poll(() => page.evaluate(() => window.toastAnnouncements.filter(text => text === "Сообщение для просмотра 7").length)).toBe(1);
    const oldestBottom = () => rows.last().evaluate(node => node.getBoundingClientRect().bottom);
    const readingPosition = await oldestBottom();
    await enqueue([["review-8", "Новое уведомление во время просмотра"]]);
    await expect(rows).toHaveCount(8);
    await expect(messages.first()).toHaveText("Новое уведомление во время просмотра");
    await expect(messages.last()).toHaveText("Сообщение для просмотра 1");
    expect(Math.abs(await oldestBottom() - readingPosition)).toBeLessThanOrEqual(1);
    await counter.focus();
    await page.keyboard.press("Tab");
    await expect(dismiss.first()).toBeFocused();
    for (let i = 1; i < 8; i++) await page.keyboard.press("Tab");
    await expect(dismiss.last()).toBeFocused();
    await enqueue([["review-1", "Старое уведомление обновлено при просмотре"]]);
    await expect(rows.first()).toContainText("обновлено при просмотре");
    await expect(dismiss.first()).toBeFocused();
    expect(await list.evaluate(node => {
      const bounds = node.getBoundingClientRect();
      const focused = document.activeElement.getBoundingClientRect();
      return node.scrollTop === 0 && focused.top >= bounds.top && focused.bottom <= bounds.bottom;
    })).toBe(true);
    await page.clock.fastForward(10_001);
    await expect(rows).toHaveCount(8);
    await page.keyboard.press("Enter");
    await expect(rows).toHaveCount(7);
    await expect(dismiss.first()).toBeFocused();
    await counter.focus();
    await page.keyboard.press("Space");
    await expect(counter).toHaveAttribute("aria-expanded", "false");
    await expect(counter).toBeFocused();
    await expect(counter).toHaveText("2 из 7");
    await page.mouse.move(0, 0);
    await page.clock.fastForward(10_001);
    await expect(counter).toHaveText("2 из 5");
    expect(await page.evaluate(() => window.toastAnnouncements.filter(text => text === "Сообщение для просмотра 7").length)).toBe(1);

    while (await dismiss.count()) await dismiss.first().click();
    await enqueue(Array.from({length: 5}, (_, i) => [`tall-${i}`, `Сообщение ${i + 1}. ` +
      "Проверьте сохранённое подключение в настройках клиента. ".repeat(3)]));
    await counter.click();
    await expect(rows).toHaveCount(5);
    expect(await list.evaluate(node => node.scrollHeight > node.clientHeight * 2)).toBe(true);
    const touch = await page.context().newCDPSession(page);
    const mobileList = await list.boundingBox();
    const x = mobileList.x + 36, y = mobileList.y + mobileList.height - 16;
    await touch.send("Emulation.setTouchEmulationEnabled", {enabled: true, maxTouchPoints: 1});
    await touch.send("Input.dispatchTouchEvent", {type: "touchStart", touchPoints: [{x, y}]});
    for (const distance of [16, 36, 64, 96]) {
      await touch.send("Input.dispatchTouchEvent", {type: "touchMove", touchPoints: [{x, y: y - distance}]});
    }
    await touch.send("Input.dispatchTouchEvent", {type: "touchEnd", touchPoints: []});
    await expect.poll(() => list.evaluate(node => node.scrollTop)).toBeGreaterThan(0);
    await touch.send("Emulation.setTouchEmulationEnabled", {enabled: false});
    await touch.detach();
    await counter.click();

    while (await dismiss.count()) await dismiss.first().click();
    await page.setViewportSize({width: 1920, height: 1080});
    await page.emulateMedia({reducedMotion: "no-preference"});
    // A sized scrollbar forces the classic gutter in Chromium even on overlay-scrollbar systems.
    const classicGutter = await page.evaluate(() => {
      const css = [...document.styleSheets].find(sheet => new URL(sheet.href).pathname.endsWith("/ui.css"));
      css.insertRule("#toast-list::-webkit-scrollbar, .classic-scroll-probe::-webkit-scrollbar { width: 16px; }");
      const probe = document.createElement("div");
      probe.className = "classic-scroll-probe";
      Object.assign(probe.style, {position: "absolute", width: "64px", height: "20px", overflowY: "scroll"});
      document.body.append(probe);
      const gutter = probe.offsetWidth - probe.clientWidth;
      probe.remove();
      return gutter;
    });
    expect(classicGutter).toBe(16);
    await enqueue(Array.from({length: 8}, (_, index) => [`animated-${index + 1}`, `Уведомление с анимацией ${index + 1}`]));
    await expect(counter).toHaveText("3 из 8");
    const animationFrames = () => counter.evaluate(button => {
      const scroller = document.getElementById("toast-list");
      const sample = () => {
        const card = scroller.firstElementChild.getBoundingClientRect();
        return [scroller.clientWidth, card.left, card.right, getComputedStyle(scroller).scrollbarWidth];
      };
      const frames = [sample()];
      button.click();
      const animation = scroller.getAnimations()[0];
      if (!animation) throw new Error("Missing height animation");
      animation.pause();
      for (const t of [0, 45, 90, 135, 180]) {
        animation.currentTime = t;
        frames.push(sample());
      }
      animation.currentTime = 0;
      return frames;
    });
    const opening = await animationFrames();
    expect(opening[0][3]).toBe("none");
    expect(opening.every(frame => JSON.stringify(frame) === JSON.stringify(opening[0]))).toBe(true);
    const newAnnouncements = () => page.evaluate(() => window.toastAnnouncements.filter(
      text => ["Уведомление с анимацией 4", "Уведомление с анимацией 5"].includes(text)));
    expect(await newAnnouncements()).toEqual(["Уведомление с анимацией 4", "Уведомление с анимацией 5"]);
    await list.evaluate(node => node.getAnimations()[0].finish());
    await expect.poll(newAnnouncements).toEqual(["Уведомление с анимацией 4", "Уведомление с анимацией 5"]);
    await expect(rows).toHaveCount(8);
    await expect(counter).toHaveText("Свернуть");
    expect((await stack.boundingBox()).height).toBeLessThanOrEqual(1080 / 3);
    const fullyVisible = () => list.evaluate(node => {
      const bounds = node.getBoundingClientRect();
      return [...node.children].filter(row => {
        const box = row.getBoundingClientRect();
        return box.top >= bounds.top - 1 && box.bottom <= bounds.bottom + 1;
      }).length;
    });
    await expect.poll(fullyVisible).toBe(5);
    const desktopList = await list.boundingBox();
    await page.mouse.move(desktopList.x + 30, desktopList.y + 24);
    await page.mouse.wheel(0, 900);
    await expect.poll(() => list.evaluate(node => node.scrollTop > 0 &&
      node.lastElementChild.getBoundingClientRect().bottom <= node.getBoundingClientRect().bottom + 1)).toBe(true);
    await expect.poll(fullyVisible).toBe(5);
    const closing = await animationFrames();
    expect(closing.every(frame => JSON.stringify(frame) === JSON.stringify(opening[0]))).toBe(true);
    await list.evaluate(node => node.getAnimations()[0].finish());
    await expect(counter).toHaveText("3 из 8");
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("owner diagnostics retain two MCP clients across reconnect and service restart", async ({page, browser}, testInfo) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(60_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-service-diagnostics-"));
  const inherited = join(home, "environment-cache");
  const chosen = join(home, "operator-cache");
  const live = createServer((request, response) => {
    response.setHeader("content-type", "application/json");
    response.end(JSON.stringify({name: "DiagnosticFixture", configurationName: "DiagnosticFixture"}));
  });
  const editors = [];
  let restartContext;
  try {
    live.listen(0, "127.0.0.1");
    await once(live, "listening");
    const env = {MCP_1C_CACHE_DIR: inherited, MCP_1C_BASE_URL: ""};
    let firstLauncher, currentLogPath;
    const start = async () => {
      const editor = await startEditor(home, env);
      editors.push(editor);
      const config = process.platform === "darwin" ? join(home, "Library", "Application Support", "mcp-1c") : join(home, "mcp-1c");
      const readLocator = () => readFile(join(config, "configure-instance.json"), "utf8").then(JSON.parse, () => null);
      let startupLog;
      try {
        if (firstLauncher) {
          const locator = await readLocator();
          expect(locator?.PID === editor.app.pid).toBe(true);
          expect(editor.launcher !== firstLauncher).toBe(true);
          const reopened = await readFile(currentLogPath, "utf8");
          const stopped = reopened.indexOf('"event":"service_stopped"');
          startupLog = stopped >= 0 && reopened.lastIndexOf('"event":"service_started"') > stopped && reopened.includes('"operation":"environment_passport"');
          expect(startupLog).toBe(true);
          expect(new URL("/", locator.Endpoint).href === editor.launcher).toBe(true);
        }
        const document = await openEditor(page, editor.launcher, editor.app, Boolean(firstLauncher));
        expect(document.documentIsRoot).toBe(Boolean(firstLauncher));
      } catch (failure) {
        const locator = await readLocator();
        const address = locator ? new URL(locator.Endpoint) : null;
        let listenerStatus, kernelListen;
        if (address) {
          listenerStatus = await fetch(address.origin, {signal: AbortSignal.timeout(2000)}).then(response => response.status, () => "unreachable");
          if (process.platform === "darwin") {
            try {
              const result = execFileSync("/usr/sbin/lsof", ["-nP", "-a", "-p", String(editor.app.pid), "-iTCP:" + address.port, "-sTCP:LISTEN", "-Fpn"], {encoding: "utf8", timeout: 2000, stdio: ["ignore", "pipe", "ignore"]});
              kernelListen = result.split("\n").includes("n" + address.host);
            } catch {
              kernelListen = false;
            }
          }
        }
        console.log(JSON.stringify({diagnosticsLaunch: {
          pid: editor.app.pid, listener: address?.host || null, listenerStatus, kernelListen, startupLog,
          locatorPIDMatches: locator?.PID === editor.app.pid,
          freshLaunch: editor.launcher !== firstLauncher,
        }}));
        throw failure;
      }
      firstLauncher ??= editor.launcher;
      return editor;
    };
    const service = () => page.getByRole("link", {name: "Служба MCP", exact: true}).click();
    const setVerbosity = async value => {
      await page.getByLabel("Сообщения в окне", {exact: true}).selectOption(value);
      const saved = page.waitForResponse(response => response.url().endsWith("/diagnostics-options"));
      await page.getByRole("button", {name: "Применить настройки журнала"}).click();
      expect((await saved).ok()).toBe(true);
      await expect(page.locator("#diagnostics-options-status")).toBeHidden();
      await expect(page.getByLabel("Сообщения в окне", {exact: true})).toHaveValue(value);
    };
    const first = await start();
    await page.locator("#name").fill("Синтетическое подключение");
    await page.locator("#base").fill(`http://127.0.0.1:${live.address().port}/test/hs/mcp`);
    await page.locator("#no-password").check();
    await save(page);
    const endpoint = await page.locator("#mcp-endpoint").textContent();
    await service();
    await page.locator("#diagnostics-title").click();
    await expect(page.locator("#diagnostics-path")).toContainText(inherited);
    const initialLog = await page.locator("#diagnostics-path").textContent();
    const blocked = join(home, "occupied-cache-path");
    await writeFile(blocked, "independent fixture");
    await expect(page.locator(".action-toast")).toHaveCount(0);
    await page.setViewportSize({width: 1920, height: 1080});
    await page.getByRole("textbox", {name: "Общая папка кеша", exact: true}).fill(blocked);
    await page.getByRole("button", {name: "Применить папку кеша"}).click();
    await expect(page.locator("#diagnostics-path")).toContainText(blocked);
    await expect(page.locator("#diagnostics-issue")).toBeVisible();
    const warning = page.locator('.action-toast[data-kind="warning"]').filter({hasText: "Папка кеша сохранена. Журнал службы недоступен."});
    await expect(warning).toBeVisible();
    await expect(page.locator("#diagnostics-open")).toBeHidden();
    expect(await readFile(blocked, "utf8")).toBe("independent fixture");
    await openSection(page, "connection");
    const name = page.locator("#name");
    await name.fill("");
    await save(page);
    await expect(name).toBeFocused();
    await expect(page.locator("#name-error")).toBeVisible();
    await page.route("**/theme", route => route.fulfill({status: 503, json: {Error: "Учебная ошибка темы"}}), {times: 1});
    await page.locator("#theme").click();
    const red = page.locator('.action-toast[data-kind="error"]').filter({hasText: "Не удалось сохранить тему."});
    await expect(red).toBeVisible();
    await name.fill("Синтетическое подключение");
    const releaseSave = await holdBrowserReply(page, "save");
    try {
      await save(page);
      await openSection(page, "clients");
    } finally {
      await releaseSave.evaluate(done => done());
      await releaseSave.dispose();
    }
    const savedToast = page.locator('.action-toast[data-kind="success"]').filter({hasText: "Настройки подключения сохранены."});
    const cacheToast = page.locator('.action-toast[data-kind="success"]').filter({hasText: "Папка кеша применена."});
    const savedClose = savedToast.getByRole("button", {name: "Закрыть уведомление"});
    await expect(page.locator(".action-toast")).toHaveCount(3);
    await savedClose.focus();
    await page.setViewportSize({width: 320, height: 568});
    await expect(page.locator(".action-toast")).toHaveCount(2);
    await expect(savedClose).toBeFocused();
    await expect(red).toBeVisible();
    await expect(warning).toHaveCount(0);
    await page.keyboard.press("Enter");
    await expect(red).toBeVisible();
    await expect(warning).toBeVisible();
    const assertStackGeometry = async () => {
      const geometry = await page.evaluate(() => {
        const group = document.querySelector("#action-toasts").getBoundingClientRect();
        const header = document.querySelector(".topbar").getBoundingClientRect();
        const rows = [...document.querySelectorAll(".action-toast")].map(row => row.getBoundingClientRect());
        return {height: group.height, available: (visualViewport?.height ?? innerHeight) / 3,
          margin: group.top - header.bottom, gap: rows[1].top - rows[0].bottom};
      });
      expect(geometry.height).toBeLessThanOrEqual(geometry.available);
      expect(geometry.margin).toBeGreaterThan(0);
      expect(geometry.gap).toBeGreaterThan(0);
    };
    await assertStackGeometry();
    const stack = page.locator("#action-toasts");
    await stack.screenshot({path: testInfo.outputPath("toasts-320x568-light.png"), animations: "disabled"});
    await page.setViewportSize({width: 390, height: 844});
    await page.emulateMedia({colorScheme: "dark"});
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await assertStackGeometry();
    await stack.screenshot({path: testInfo.outputPath("toasts-390x844-dark.png"), animations: "disabled"});
    await openSection(page, "service");
    await page.getByRole("textbox", {name: "Общая папка кеша", exact: true}).fill(chosen);
    await page.getByRole("button", {name: "Применить папку кеша"}).click();
    await expect(page.locator("#diagnostics-path")).toContainText(chosen);
    await expect(cacheToast).toBeVisible();
    await expect(red).toBeVisible();
    await expect(warning).toHaveCount(0);
    await assertStackGeometry();
    await cacheToast.getByRole("button", {name: "Закрыть уведомление"}).click();
    await expect(cacheToast).toHaveCount(0);
    await expect(red).toBeVisible();
    await expect(warning).toHaveCount(0);
    await page.setViewportSize({width: 1920, height: 1080});
    const logPath = await page.locator("#diagnostics-path").textContent();
    currentLogPath = logPath;
    const inheritedAtSwitch = await readFile(initialLog, "utf8");
    expect((await stat(logPath)).mode & 0o777).toBe(0o600);
    expect((await stat(dirname(logPath))).mode & 0o777).toBe(0o700);
    await page.getByLabel("Подробный файловый журнал", {exact: true}).check();
    await setVerbosity("verbose");
    const a = await localMCP(endpoint, "codex");
    const b = await localMCP(endpoint, "claude-code");
    expect((await a.call("form_patterns", {selection: "all"})).error).toBe(false);
    expect((await b.call("bsl_syntax_help", {query: "СтрНайти"})).text).toContain("СтрНайти");
    await expect(page.locator("#diagnostics-events")).toContainText("bsl_syntax_help");
    await a.close();
    const reconnected = await localMCP(endpoint, "codex");
    expect((await reconnected.call("environment_passport")).text).toContain("DiagnosticFixture");
    const beforeQuiet = await readFile(logPath, "utf8");
    const operations = beforeQuiet.split("\n").slice(1).filter(Boolean).map(row => JSON.parse(row));
    expect(operations.filter(row => ["form_patterns", "bsl_syntax_help", "environment_passport"].includes(row.operation))
      .map(row => [row.client, row.operation])).toEqual([["codex", "form_patterns"], ["claude-code", "bsl_syntax_help"], ["codex", "environment_passport"]]);
    expect(beforeQuiet.includes("DiagnosticFixture") || beforeQuiet.includes("СтрНайти")).toBe(false);
    await setVerbosity("quiet");
    expect((await b.call("form_patterns", {selection: "all"})).error).toBe(false);
    await expect(page.locator("#diagnostics-events")).toBeHidden();
    expect((await b.call("help_add", {manifest_path: "synthetic-private.xml", expected_source_sha256: "a".repeat(64), language: "ru", content: "synthetic-message"})).error).toBe(true);
    await expect(page.locator("#diagnostics-events")).toContainText("ошибка инструмента");
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
      writeText: async value => { window.copiedLogPath = value; },
    }}));
    await page.getByRole("button", {name: "Скопировать путь"}).click();
    await expectCopyNotice(page, page.locator("#diagnostics-copy-status"), "Путь к журналу скопирован.");
    expect(await page.evaluate(() => window.copiedLogPath)).toBe(logPath);
    const openJournal = page.getByRole("link", {name: "Открыть журнал", exact: true});
    await expect(openJournal).toHaveCSS("text-decoration-line", "none");
    await expect(openJournal.locator("..").locator(".button").first()).toHaveText("Открыть журнал");
    await expect(page.getByRole("button", {name: "Обновить журнал"})).toBeVisible();
    const href = await openJournal.getAttribute("href");
    const logURL = new URL(href, page.url());
    expect(logURL.href === new URL("/service-log", page.url()).href).toBe(true);
    const direct = await fetch(logURL);
    expect(direct.status).toBe(200);
    const directLog = await direct.text();
    expect(directLog).toContain('"operation":"environment_passport"');
    expect(directLog).not.toContain("synthetic-private");
    expect((await fetch(`${endpoint}/service-log`)).status).toBe(404);
    const [window] = await Promise.all([page.waitForEvent("popup"), page.getByRole("link", {name: "Открыть журнал", exact: true}).click()]);
    await expect(window.locator("body")).toContainText('"operation":"environment_passport"');
    await expect(window.locator("body")).not.toContainText("synthetic-private");
    await window.close();
    await b.close();
    await reconnected.close();
    const exited = waitForChild(first.app);
    await confirmServiceStop(page);
    expect((await exited).code).toBe(0);
    // The restarted editor opens its own full local address in a fresh browser context.
    restartContext = await browser.newContext();
    page = await restartContext.newPage();
    const second = await start();
    expect(second.app.pid).not.toBe(first.app.pid);
    await service();
    await page.locator("#diagnostics-title").click();
    await expect(page.getByRole("textbox", {name: "Общая папка кеша", exact: true})).toHaveValue(chosen);
    await expect(page.getByLabel("Сообщения в окне", {exact: true})).toHaveValue("quiet");
    await expect(page.getByLabel("Подробный файловый журнал", {exact: true})).toBeChecked();
    await expect(page.locator("#diagnostics-path")).toHaveText(logPath);
    const reopenedLog = await page.request.get(new URL("/service-log", page.url()).href);
    expect(reopenedLog.status()).toBe(200);
    expect((await reopenedLog.text()).includes('"event":"service_stopped"')).toBe(true);
    const afterRestart = await localMCP(await page.locator("#mcp-endpoint").textContent());
    expect((await afterRestart.call("get_configuration_info")).error).toBe(false);
    await afterRestart.close();
    const persisted = await readFile(logPath, "utf8");
    expect(persisted.startsWith(beforeQuiet)).toBe(true);
    const stoppedAt = persisted.indexOf('"event":"service_stopped"');
    expect(stoppedAt).toBeGreaterThanOrEqual(0);
    expect(stoppedAt).toBeLessThan(persisted.lastIndexOf('"event":"service_started"'));
    expect(persisted.lastIndexOf('"operation":"get_configuration_info"')).toBeGreaterThan(persisted.lastIndexOf('"event":"service_started"'));
    expect(await readFile(initialLog, "utf8")).toBe(inheritedAtSwitch);

    const fullSize = 8 * 1024 * 1024;
    await appendFile(logPath, Buffer.alloc(fullSize - (await stat(logPath)).size, 10));
    expect((await stat(logPath)).size).toBe(fullSize);
    const rotating = await localMCP(await page.locator("#mcp-endpoint").textContent());
    expect((await rotating.call("form_patterns", {selection: "all"})).error).toBe(false);
    await rotating.close();
    expect((await stat(logPath + ".previous")).size).toBe(fullSize);
    await expect(page.getByRole("link", {name: "Предыдущий журнал"})).toHaveCount(0);
    const archive = await page.request.get(new URL("service-log-previous", page.url()).href);
    expect(archive.ok()).toBe(true);
    expect(await archive.text()).toContain('"operation":"get_configuration_info"');

  } finally {
    if (restartContext) await restartContext.close();
    for (const editor of editors) await stopEditor(editor.app);
    if (live.listening) await new Promise(resolve => live.close(resolve));
    await rm(home, {recursive: true, force: true});
  }
});


test("owner path picker keeps drafts and normal form actions", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-folder-picker-"));
  const chosen = join(home, 'Выбор "с пробелом"');
  await mkdir(chosen);
  let editor, releasePick, heldPick;
  const button = purpose => page.locator(`[data-choose-folder="${purpose}"]`);
  const replyTo = action => page.waitForResponse(response => response.url().endsWith(`/${action}`) && response.request().method() === "POST");
  const purposes = ["extension-folder", "dump-path", "dump-cache", "project-root", "project-file-db", "project-output"];
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.setViewportSize({width: 390, height: 844});
    await page.evaluate(() => {
      window.folderInputCounts = {};
      document.addEventListener("input", event => {
        const id = event.target.id;
        window.folderInputCounts[id] = (window.folderInputCounts[id] ?? 0) + 1;
      });
    });
    const revisions = page.locator('#dump-form [name="revision"], #diagnostics-cache [name="revision"], #project-settings [name="revision"]');
    const initialRevisions = await revisions.evaluateAll(fields => fields.map(field => field.value));
    let result = {Outcome: "selected", Path: chosen};
    const requests = [];
    await page.route("**/choose-folder", async route => {
      const request = [...new URLSearchParams(route.request().postData())];
      expect(request).toEqual([["purpose", request[0]?.[1]]]);
      requests.push(request[0][1]);
      const reply = result;
      if (heldPick) await heldPick;
      await route.fulfill({json: {FolderChoice: reply}}).catch(error => {
        if (!heldPick) throw error;
      });
    });
    const select = async purpose => {
      await expect(button(purpose)).toBeVisible();
      await button(purpose).press("Enter");
      await expect(page.locator(`#${purpose}`)).toHaveValue(result.Path);
      await expect(button(purpose)).toBeFocused();
    };
    await expect(button("extension-folder")).toHaveAccessibleName(/Выбрать папку….*Папка базы 1С/);
    await select("extension-folder");
    await page.locator("#extension-base-type").selectOption("server");
    await expect(button("extension-folder")).toBeHidden();
    await page.locator("#extension-base-type").selectOption("file");
    await openSection(page, "dump");
    await select("dump-path");
    await openSection(page, "service");
    await page.locator("#diagnostics-title").click();
    await select("dump-cache");
    await openSection(page, "dump");
    await page.locator("#project-options > summary").click();
    await page.getByLabel("Разрешить общей службе запись в проект").check();
    await select("project-root");
    await expect(page.getByLabel("Разрешить общей службе запись в проект")).not.toBeChecked();
    const designer = page.locator("#project-designer-options");
    if (await designer.getAttribute("open") === null) await designer.locator("summary").click();
    await expect(designer).toHaveAttribute("open", "");
    await select("project-file-db");
    await select("project-output");
    expect(requests).toEqual(purposes);
    expect(await page.evaluate(purposes => purposes.map(purpose => window.folderInputCounts[purpose]), purposes)).toEqual([1, 1, 1, 1, 1, 1]);
    expect(await revisions.evaluateAll(fields => fields.map(field => field.value))).toEqual(initialRevisions);

    result = {Outcome: "cancelled"};
    const cancelled = replyTo("choose-folder");
    await button("project-output").click();
    await cancelled;
    await expect(button("project-output")).not.toHaveAttribute("aria-busy", "true");
    await expect(page.locator("#project-output")).toHaveValue(chosen);
    result = {Outcome: "unavailable"};
    await button("project-output").click();
    await expect(page.locator(".action-toast").filter({hasText: "Укажите его вручную."})).toBeVisible();

    for (const purpose of ["project-file-db", "project-output"]) await page.locator(`#${purpose}`).fill("");
    const savedRoot = await dumpFixture(home, "SavedProject", 0);
    await page.locator("#project-root").fill(savedRoot);
    const grant = page.getByLabel("Разрешить общей службе запись в проект");
    await grant.check();
    const heldSave = await holdBrowserReply(page, "project-options");
    const saving = replyTo("project-options");
    await page.getByRole("button", {name: "Сохранить параметры проекта"}).click();
    expect((await saving).ok()).toBe(true);
    const draftRoot = await dumpFixture(home, "DraftProject", 0);
    try {
      for (const purpose of purposes.slice(3)) await expect(button(purpose)).toBeDisabled();
      await page.locator("#project-root").fill(draftRoot);
      await expect(page.locator('#project-settings button[type="submit"]')).toBeDisabled();
    } finally {
      await heldSave.evaluate(done => done());
      await heldSave.dispose();
    }
    await expect(page.locator("#project-status")).toBeVisible();
    await expect(page.locator("#project-root")).toHaveValue(draftRoot);
    await expect(grant).not.toBeChecked();
    await page.locator("#project-root").fill(savedRoot);
    await grant.check();
    const inputCountBefore = () => page.evaluate(() => window.folderInputCounts["project-root"]);
    const beforeReselect = await inputCountBefore();
    result = {Outcome: "selected", Path: savedRoot};
    await select("project-root");
    await expect(button("project-root")).not.toHaveAttribute("aria-busy", "true");
    await expect(grant).toBeChecked();
    expect(await inputCountBefore()).toBe(beforeReselect);
    result = {Outcome: "selected", Path: chosen};
    await select("project-root");
    await expect(grant).not.toBeChecked();
    const saved = await page.evaluate(async () => (await (await fetch("project")).json()).Project.Saved);
    expect(saved.Root).toBe(savedRoot);
    expect(saved.SharedWrite).toBe(true);
    await expect(page.locator("#project-root")).toHaveValue(chosen);

    await page.locator("#dump-advanced > summary").click();
    result = {Outcome: "selected", Path: join(home, "Запоздавший выбор")};
    heldPick = new Promise(resolve => { releasePick = resolve; });
    const pendingDumpPick = page.waitForRequest(request => request.url().endsWith("/choose-folder"));
    await button("dump-path").click();
    await pendingDumpPick;
    await page.locator("#dump-deep-scan").fill("3");
    await expect(button("dump-path")).not.toHaveAttribute("aria-busy", "true");
    releasePick();
    await expect(page.locator("#dump-path")).toHaveValue(chosen);

    await openSection(page, "connection");
    await page.locator("#extension-folder").fill("relative-target");
    heldPick = new Promise(resolve => { releasePick = resolve; });
    const pending = page.waitForRequest(request => request.url().endsWith("/choose-folder"));
    await button("extension-folder").click();
    await pending;
    const checking = page.waitForRequest(request => request.url().endsWith("/extension-check"));
    await page.getByRole("button", {name: "Проверить базу перед установкой", exact: true}).click();
    expect(new URLSearchParams((await checking).postData()).get("folder")).toBe("relative-target");
    await expect(button("extension-folder")).not.toHaveAttribute("aria-busy", "true");
    releasePick();
    await expect(page.locator("#extension-folder-error")).toBeVisible();
    await expect(page.locator("#extension-folder")).toHaveValue("relative-target");

    await page.locator("#extension-options summary").click();
    const executable = join(home, "Синтетический Конфигуратор");
    result = {Outcome: "selected", Path: executable};
    await select("extension-platform-choice");
    await openSection(page, "dump");
    await page.locator("#project-root").fill(savedRoot);
    await select("project-platform");
    result = {Outcome: "selected", Path: "Configuration.xml"};
    await select("project-manifest");
    result = {Outcome: "outside-project"};
    await button("project-manifest").click();
    await expect(page.locator("#project-manifest-error")).toContainText("внутри сохранённой папки проекта");
    await expect(page.locator("#project-manifest")).toHaveValue("Configuration.xml");

    const codeFile = join(home, "Новый файл кода EPF");
    result = {Outcome: "selected", Path: codeFile};
    await openSection(page, "epf");
    await page.locator("#epf-expert summary").click();
    await page.locator("#epf-mode").selectOption("file");
    await select("epf-code-file");
    await openSection(page, "clients");
    await page.locator("#stdio-export summary").click();
    await page.locator("#stdio-source").selectOption("epf");
    await select("stdio-epf-file");
    await expect(stat(codeFile)).rejects.toMatchObject({code: "ENOENT"});
    expect(requests.slice(-6)).toEqual([
      "extension-platform-choice", "project-platform", "project-manifest", "project-manifest", "epf-code-file", "stdio-epf-file",
    ]);
  } finally {
    releasePick?.();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("the two cache forms keep legacy EPF active on the first write", async ({page}) => {
  test.skip(process.platform !== "darwin", "The local SQLite fixture uses macOS paths.");
  const home = await mkdtemp(join(tmpdir(), "mcp-legacy-epf-cache-"));
  const database = join(home, "Library", "Application Support", "mcp-1c", "profile.sqlite3");
  const query = sql => execFileSync("/usr/bin/sqlite3", ["-readonly", database, sql], {encoding: "utf8"}).trim();
  const dumpSettings = "SELECT count(*) FROM sqlite_schema WHERE name='dump_settings' AND type='table'";
  const revisions = page.locator('#diagnostics-cache [name="revision"], #diagnostics-cache-dump [name="revision"]');
  let editor;
  try {
    editor = await startEditor(home, {MCP_1C_BASE_URL: "", MCP_1C_CACHE_DIR: join(home, "default-cache")});
    await openEditor(page, editor.launcher, editor.app);
    await openSection(page, "epf");
    await clickSourceAction(page.getByRole("button", {name: "Включить EPF", exact: true}));
    await expect(page.locator("#epf-availability")).toHaveText("Ожидает подключения из 1С");
    await stopEditor(editor.app);
    editor = await startEditor(home, {MCP_1C_BASE_URL: "", MCP_1C_CACHE_DIR: join(home, "default-cache")});
    await openEditor(page, editor.launcher, editor.app);
    expect(query(dumpSettings)).toBe("0");

    await openSection(page, "dump");
    await expect(page.locator("#dump-source")).toHaveAttribute("data-source", "epf");
    await page.locator("#dump-advanced summary").click();
    const dumpCache = page.locator("#dump-cache-directory");
    const serviceCache = page.locator("#dump-cache");
    const path = page.locator("#dump-path");
    const mode = page.locator("#dump-mode");
    const depth = page.locator("#dump-deep-scan");
    const dumpDraft = join(home, "Черновик выгрузки");
    const cache = join(home, "Общий кеш");
    await path.fill(dumpDraft);
    await mode.selectOption("offline");
    await depth.fill("7");
    await dumpCache.fill("relative");
    await dumpCache.press("Enter");
    await expect(page.locator("#dump-cache-directory-error")).toBeVisible();
    await dumpCache.fill(cache);
    await openSection(page, "service");
    await page.locator("#diagnostics-title").click();
    await expect(serviceCache).toHaveValue(cache);
    expect(await revisions.evaluateAll(fields => fields.map(field => field.value))).toEqual(["0", "0"]);
    expect(query(dumpSettings)).toBe("0");

    await openSection(page, "dump");
    const writes = [];
    page.on("request", request => {
      const action = new URL(request.url()).pathname.split("/").at(-1);
      if (request.method() === "POST" && ["diagnostics-cache", "dump-action"].includes(action)) writes.push(action);
    });
    const applied = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/diagnostics-cache"));
    await dumpCache.press("Enter");
    expect((await applied).ok()).toBe(true);
    await expect(page.locator('.action-toast[data-kind="success"]').filter({hasText: "Папка кеша применена."}).last()).toBeVisible();
    await expect(path).toHaveValue(dumpDraft);
    await expect(mode).toHaveValue("offline");
    await expect(depth).toHaveValue("7");
    await expect(page.locator("#dump-source")).toHaveAttribute("data-source", "epf");
    await expect(page.locator("#dump-source-status")).toContainText(/ожидает подключения/i);
    await openSection(page, "service");
    await expect(serviceCache).toHaveValue(cache);
    expect(await revisions.evaluateAll(fields => fields.map(field => field.value))).toEqual(["1", "1"]);
    expect(writes).toEqual(["diagnostics-cache"]);
    expect(query("SELECT mode || '|' || revision || '|' || cache_root FROM dump_settings")).toBe(`epf|1|${cache}`);
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("owner cache rebuild receipt advances the current tab's draft offscreen", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(60_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-cache-receipt-"));
  let editor, releaseReceipt;
  try {
    editor = await startEditor(home, {MCP_1C_BASE_URL: "", MCP_1C_CACHE_DIR: join(home, "initial-cache")});
    await openEditor(page, editor.launcher, editor.app);
    const service = () => page.getByRole("link", {name: "Служба MCP", exact: true}).click();
    const visibleDump = await dumpFixture(home, "CacheReceiptCatalog", 900);
    const draft = await dumpFixture(home, "CacheReceiptDraft");
    const nextCache = join(home, "next-cache");
    const followingDump = await dumpFixture(home, "FollowingDumpDraft", 0);
    const followingCache = join(home, "following-cache");
    await mkdir(followingCache);
    await page.route("**/choose-folder", route => {
      const {purpose} = Object.fromEntries(new URLSearchParams(route.request().postData()));
      const Path = {"dump-path": followingDump, "dump-cache": followingCache}[purpose];
      expect(Path).toBeTruthy();
      return route.fulfill({json: {FolderChoice: {Outcome: "selected", Path}}});
    });
    const dumpMenu = page.getByRole("link", {name: "Выгрузка", exact: true});
    await dumpMenu.click();
    await page.getByRole("textbox", {name: "Папка выгрузки", exact: true}).fill(visibleDump);
    await page.getByLabel("Источник данных").selectOption("offline");
    await clickSourceAction(page.getByRole("button", {name: "Подключить выгрузку"}));
    await expect(page.locator("#dump-active")).toHaveText(visibleDump, {timeout: 15_000});
    await page.getByRole("textbox", {name: "Папка выгрузки", exact: true}).fill(draft);
    await page.getByLabel("Источник данных").selectOption("http");
    await service();
    await page.evaluate(() => addEventListener("diagnostics-cache-applied", () => {
      window.receivedPendingCacheOffscreen = document.getElementById("service").hidden;
    }, {once: true}));
    // Let the real dump-state response report completion before delivering its
    // separate owner receipt. Only the read request is held, never the rebuild.
    let holdReceipt = false;
    const allowReceipt = new Promise(resolve => { releaseReceipt = resolve; });
    await page.route("**/diagnostics", async route => {
      if (holdReceipt) await allowReceipt;
      await route.continue();
    });
    await page.getByRole("textbox", {name: "Общая папка кеша", exact: true}).fill(nextCache);
    const sawPending = page.waitForResponse(async response => response.ok() && response.url().endsWith("/diagnostics") &&
      Boolean((await response.json()).Diagnostics.Applying?.Running));
    await page.getByRole("button", {name: "Применить папку кеша"}).click();
    const {Diagnostics: {Applying: {ID: cacheOperation}}} = await (await sawPending).json();
    await expect(page.getByRole("button", {name: "Применить папку кеша"})).toBeDisabled();
    await expect(page.locator('[data-choose-folder="dump-cache"]')).toBeDisabled();
    holdReceipt = true;
    const finished = page.waitForResponse(async response => {
      if (!response.ok() || !response.url().endsWith("/dump-state")) return false;
      const {Dump} = await response.json();
      return Dump.Operation?.ID === cacheOperation && !Dump.Busy;
    });
    await dumpMenu.click();
    await finished;
    await expect(page.locator("#dump-cache-path")).toContainText(nextCache);
    await expect(page.locator("#dump-active")).toHaveText(visibleDump);
    await expect(page.getByRole("textbox", {name: "Папка выгрузки", exact: true})).toHaveValue(draft);
    await expect(page.getByLabel("Источник данных")).toHaveValue("http");
    const index = page.getByRole("button", {name: "Подключить выгрузку"});
    await expect(index).toBeDisabled();
    await expect(page.locator('[data-choose-folder="dump-path"]')).toBeDisabled();
    const accepted = page.waitForResponse(response => response.url().endsWith("/dump-action") && response.request().method() === "POST");
    holdReceipt = false;
    releaseReceipt();
    await index.click({timeout: 15_000});
    expect((await accepted).status()).toBe(200);
    expect(await page.evaluate(() => window.receivedPendingCacheOffscreen)).toBe(true);
    await expect(page.locator("#dump-active")).toHaveText(draft);
    await expect(page.locator('[data-choose-folder="dump-path"]')).toBeEnabled();
    await expect(page.getByRole("textbox", {name: "Папка выгрузки", exact: true})).toHaveValue(draft);
    await expect(page.getByLabel("Источник данных")).toHaveValue("http");
    await page.locator('[data-choose-folder="dump-path"]').click();
    const dumpField = page.getByRole("textbox", {name: "Папка выгрузки", exact: true});
    await expect(dumpField).toHaveValue(followingDump);
    const dumpPoll = await page.waitForResponse(response => response.url().endsWith("/dump-state") && response.ok());
    expect((await dumpPoll.json()).Dump.Choice.Path).toBe(draft);
    await expect(dumpField).toHaveValue(followingDump);
    await expect(page.locator("#dump-active")).toHaveText(draft);
    await service();
    await page.locator('[data-choose-folder="dump-cache"]').click();
    const cacheField = page.getByRole("textbox", {name: "Общая папка кеша", exact: true});
    await expect(cacheField).toHaveValue(followingCache);
    const cachePoll = await page.waitForResponse(response => response.url().endsWith("/diagnostics") && response.ok());
    expect((await cachePoll.json()).Diagnostics.CacheRoot).toBe(nextCache);
    await expect(cacheField).toHaveValue(followingCache);
  } finally {
    releaseReceipt?.();
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("owner applies a fixed EPF port and pairs through its selected browser origin", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-epf-expert-"));
  const originServer = createServer((request, response) => {
    response.setHeader("content-type", "text/html; charset=utf-8");
    response.end("<!doctype html><title>Синтетический клиент EPF</title>");
  });
  const reservation = createServer();
  let editor, originPage;
  try {
    reservation.listen(0, "127.0.0.1");
    originServer.listen(0, "127.0.0.1");
    await Promise.all([once(reservation, "listening"), once(originServer, "listening")]);
    const port = reservation.address().port;
    const origin = `http://127.0.0.1:${originServer.address().port}`;
    const file = join(home, "синтетический код.epf-code");
    editor = await startEditor(home, {MCP_1C_BASE_URL: "", MCP_1C_CACHE_DIR: join(home, "cache")});
    await openEditor(page, editor.launcher, editor.app);
    await page.getByRole("link", {name: "Обработка 1С (EPF)", exact: true}).click();
    await clickSourceAction(page.getByRole("button", {name: "Включить EPF"}));
    await expect(page.locator("#epf-port")).not.toBeEmpty();
    const automatic = await page.locator("#epf-port").textContent();
    await page.getByRole("button", {name: "Получить код"}).click();
    await expect(page.locator("#epf-code-row")).toBeVisible();
    const originalCode = await page.locator("#epf-code").textContent();
    expect(/^[a-f0-9]{64}$/.test(originalCode)).toBe(true);
    await page.getByText("Дополнительные параметры EPF", {exact: true}).click();
    await page.getByLabel("Режим EPF").selectOption("file");
    await page.getByLabel("Фиксированный порт EPF").fill(String(port));
    await page.getByRole("textbox", {name: "Выделенный файл кода EPF", exact: true}).fill(file);
    await page.getByLabel("Origin веб-клиента 1С", {exact: true}).fill(`${origin}/wrong-path`);
    await clickSourceAction(page.getByRole("button", {name: "Перезапустить EPF"}));
    await expect(page.locator("#epf-web-origin-error")).toContainText("origin");
    await expect(page.locator("#epf-port")).toHaveText(automatic);
    await expect(stat(file)).rejects.toMatchObject({code: "ENOENT"});
    await new Promise(resolve => reservation.close(resolve));

    await page.getByLabel("Origin веб-клиента 1С", {exact: true}).fill(origin);
    await page.getByLabel("Имя подключения EPF").fill("chrome_fixture");
    const wait = page.getByLabel("Ожидание EPF, секунды");
    await wait.fill("2");
    await page.getByLabel("Максимальный размер ответа EPF, МБ").fill("1");
    const restart = page.getByRole("button", {name: "Перезапустить EPF"});
    const revision = page.locator('#epf-options input[name="revision"]');
    const before = await revision.inputValue();
    const heldRestart = await holdBrowserReply(page, "epf-options");
    const saved = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/epf-options"));
    try {
      await clickSourceAction(restart);
      expect((await saved).ok()).toBe(true);
      await wait.fill("22");
      await expect(restart).toBeDisabled();
    } finally {
      await heldRestart.evaluate(done => done());
      await heldRestart.dispose();
    }
    await expect(page.locator('.action-toast[data-kind="success"]').filter({hasText: "EPF перезапущен."}).last()).toBeVisible();
    await expect(restart).toBeEnabled();
    await expect(wait).toHaveValue("22");
    await expect(revision).not.toHaveValue(before);
    await expect(page.locator("#epf-port")).toHaveText(String(port));
    await expect(page.locator("#epf-code-button")).toBeHidden();
    await expect(page.locator("#epf-copy-code")).toBeHidden();
    expect(await codeCleared(page)).toBe(true);
    const envelope = await readFile(file, "utf8");
    const code = envelope.split("\n")[1];
    expect(/^[a-f0-9]{64}$/.test(code) && code !== originalCode).toBe(true);
    expect((await stat(file)).mode & 0o777).toBe(0o600);
    expect((await page.locator("body").textContent()).includes(code)).toBe(false);

    originPage = await page.context().newPage();
    await originPage.goto(origin);
    const paired = await originPage.evaluate(async ({port, code}) => {
      const response = await fetch(`http://127.0.0.1:${port}/pair`, {method: "POST",
        headers: {"content-type": "application/json", authorization: `Bearer ${code}`},
        body: JSON.stringify({protocol: 1, identity: "chrome-epf-fixture"}),
      });
      if (!response.ok) return {status: response.status};
      const value = await response.json();
      sessionStorage.setItem("synthetic-epf-session", value.session);
      return {status: response.status, paired: typeof value.session === "string", limit: value.effective_default_wait_timeout_seconds};
    }, {port, code});
    expect(paired).toEqual({status: 200, paired: true, limit: 2});
    await expect(page.locator("#epf-availability")).toHaveText("Обработка сопряжена");
    await chmod(file, 0o644);
    const stopStatus = await originPage.evaluate(async port => {
      const session = sessionStorage.getItem("synthetic-epf-session");
      sessionStorage.removeItem("synthetic-epf-session");
      const response = await fetch(`http://127.0.0.1:${port}/session`, {method: "DELETE",
        headers: {authorization: `Bearer ${session}`}});
      return response.status;
    }, port);
    expect(stopStatus).toBe(503);
    await expect(page.locator("#epf-issue")).toContainText("нет действующего кода EPF");
    await expect(page.locator("#epf-file-step")).toBeHidden();
    await expect(page.locator("#epf-port-row")).toBeHidden();
    expect((await readFile(file, "utf8")) === envelope).toBe(true);
    await chmod(file, 0o600);
    await page.locator("#epf-retry").click();
    await expect(page.locator("#epf-port")).toHaveText(String(port));
    await expect(page.locator("#epf-file-step")).toBeVisible();
    const reissued = (await readFile(file, "utf8")).split("\n")[1];
    const recoveryStatus = await originPage.evaluate(async ({port, code}) => {
      const response = await fetch(`http://127.0.0.1:${port}/pair`, {method: "POST",
        headers: {"content-type": "application/json", authorization: `Bearer ${code}`},
        body: JSON.stringify({protocol: 1, identity: "chrome-epf-recovery"}),
      });
      return response.status;
    }, {port, code: reissued});
    expect(reissued !== code && recoveryStatus === 200).toBe(true);
  } finally {
    if (originPage) await originPage.close();
    if (editor) await stopEditor(editor.app);
    if (originServer.listening) await new Promise(resolve => originServer.close(resolve));
    if (reservation.listening) await new Promise(resolve => reservation.close(resolve));
    await rm(home, {recursive: true, force: true});
  }
});

test("owner keeps the dump on EPF bind failure and cache changes do not retry EPF", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  const home = await mkdtemp(join(tmpdir(), "mcp-epf-dump-"));
  const reservation = createServer();
  const restartBlocker = createServer();
  let editor, mcp;
  try {
    reservation.listen(0, "127.0.0.1");
    restartBlocker.listen(0, "127.0.0.1");
    await Promise.all([once(reservation, "listening"), once(restartBlocker, "listening")]);
    const port = reservation.address().port;
    const codeFile = join(home, "epf-code");
    const oldDump = await dumpFixture(home, "RetainedOffline");
    const newDump = await dumpFixture(home, "CandidateWithEPF");
    editor = await startEditor(home, {MCP_1C_BASE_URL: "", MCP_1C_CACHE_DIR: join(home, "initial-cache")});
    await openEditor(page, editor.launcher, editor.app);
    const menu = name => page.getByRole("link", {name, exact: true}).click();
    const active = page.locator("#dump-active");
    const source = page.locator("#dump-source");
    const path = page.getByRole("textbox", {name: "Папка выгрузки", exact: true});
    const mode = page.getByLabel("Источник данных");
    const index = page.getByRole("button", {name: "Подключить выгрузку"});
    await menu("Обработка 1С (EPF)");
    await page.getByText("Дополнительные параметры EPF", {exact: true}).click();
    await page.getByLabel("Режим EPF").selectOption("file");
    await page.getByLabel("Фиксированный порт EPF").fill(String(port));
    await page.getByRole("textbox", {name: "Выделенный файл кода EPF", exact: true}).fill(codeFile);
    await page.getByRole("button", {name: "Сохранить параметры EPF"}).click();
    await expect(page.locator('.action-toast[data-kind="success"]').filter({hasText: "Параметры EPF сохранены."}).last()).toBeVisible();

    await menu("Выгрузка");
    await path.fill(oldDump);
    await mode.selectOption("offline");
    await clickSourceAction(index);
    await expect(active).toHaveText(oldDump);
    mcp = await localMCP(await page.locator("#mcp-endpoint").textContent(), "dump-fixture", page.request);
    await path.fill(newDump);
    await mode.selectOption("epf");
    await clickSourceAction(index);
    await expect(page.locator("#dump-result")).toContainText("Не удалось открыть выбранный порт EPF");
    await expect(active).toHaveText(oldDump);
    await expect(source).toHaveText("Только выгрузка");
    expect((await mcp.call("metadata_summary", {kind: "configuration"})).text).toContain("RetainedOffline");
    const sourceMotion = await trackActionOffset(page.locator("#dump-live-epf"), "#dump-source-actions");
    await clickSourceAction(page.getByRole("button", {name: "Подключиться через EPF без выгрузки"}));
    await expect(page.locator("#dump [data-return-result]")).toContainText("Не удалось открыть выбранный порт EPF");
    await expect(page.locator("#dump [data-return-result]")).toHaveAttribute("data-tone", "error");
    await sourceMotion();
    await expect(page.locator("#dump-result")).not.toContainText("Не удалось открыть выбранный порт EPF");
    await page.waitForResponse(response => response.url().endsWith("/dump-state") && response.ok());
    await expect(page.locator("#dump-result")).not.toContainText("Не удалось открыть выбранный порт EPF");
    await expect(active).toHaveText(oldDump);
    await expect(source).toHaveText("Только выгрузка");
    expect((await mcp.call("metadata_summary", {kind: "configuration"})).text).toContain("RetainedOffline");
    await new Promise(resolve => reservation.close(resolve));
    await clickSourceAction(index);
    await expect(active).toHaveText(newDump);
    await expect(source).toHaveText("Выгрузка и EPF");
    expect((await mcp.call("metadata_summary", {kind: "configuration"})).text).toContain("CandidateWithEPF");

    await menu("Обработка 1С (EPF)");
    await expect(page.locator("#epf-port")).toHaveText(String(port));
    const codeEnvelope = await readFile(codeFile, "utf8");
    await page.getByLabel("Фиксированный порт EPF").fill(String(restartBlocker.address().port));
    await clickSourceAction(page.getByRole("button", {name: "Перезапустить EPF"}));
    await expect(page.locator("#epf-issue")).toContainText("Сохранены предыдущие параметры");
    await menu("Служба MCP");
    // The dump just changed the shared revision. Editing immediately freezes the previous diagnostics draft.
    const sharedRevision = await page.locator('#dump-form input[name="revision"]').inputValue();
    await expect(page.locator('#diagnostics-cache input[name="revision"]')).toHaveValue(sharedRevision);
    await page.getByRole("textbox", {name: "Общая папка кеша", exact: true}).fill(join(home, "next-cache"));
    const applyCache = page.waitForResponse(r => r.url().endsWith("/diagnostics-cache") && r.request().method() === "POST");
    await page.getByRole("button", {name: "Применить папку кеша"}).click();
    expect((await applyCache).status()).toBe(200);
    await expect(page.locator('.action-toast[data-kind="success"]').filter({hasText: "Папка кеша применена."}).last()).toBeVisible();
    await menu("Обработка 1С (EPF)");
    await expect(page.locator("#epf-issue")).toContainText("Сохранены предыдущие параметры");
    await expect(page.locator("#epf-port-row")).toBeHidden();
    expect((await readFile(codeFile, "utf8")) === codeEnvelope).toBe(true);
    await page.locator("#epf-retry").click();
    await expect(page.locator("#epf-port")).toHaveText(String(port));
    expect((await readFile(codeFile, "utf8")) !== codeEnvelope).toBe(true);
  } finally {
    if (mcp) await mcp.close();
    if (editor) await stopEditor(editor.app);
    if (restartBlocker.listening) await new Promise(resolve => restartBlocker.close(resolve));
    if (reservation.listening) await new Promise(resolve => reservation.close(resolve));
    await rm(home, {recursive: true, force: true});
  }
});

test("corrected project and cache actions replace their own failure notices", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-corrected-notices-"));
  let editor;
  const toast = text => page.locator(".action-toast").filter({hasText: text});
  try {
    const manifest = "HelpProbeProcessor.xml";
    await copyFile(resolve(__dirname, "../../dump/testdata/help-native", manifest), join(home, manifest));
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.emulateMedia({reducedMotion: "reduce"});
    await openSection(page, "dump");
    await page.locator("#project-options > summary").click();
    await page.locator("#project-root").fill(home);
    await page.getByRole("button", {name: "Сохранить параметры проекта"}).click();
    const path = page.locator("#project-manifest");
    const inspect = page.getByRole("button", {name: "Проверить исходники"});
    await path.fill("missing.xml");
    await inspect.click();
    const invalidProject = toast("Не удалось проверить исходники.");
    await expect(invalidProject).toBeVisible();
    await path.fill(manifest);
    await inspect.click();
    await expect(page.locator("#project-source-digest")).toHaveText(/^[0-9a-f]{64}$/);
    await expect(toast("Исходники проверены.")).toBeVisible();
    await expect.soft(invalidProject).toHaveCount(0, {timeout: 1000});

    await openSection(page, "service");
    await page.locator("#diagnostics-title").click();
    const cache = page.locator("#dump-cache");
    const apply = page.locator("#diagnostics-cache").getByRole("button", {name: "Применить папку кеша"});
    await cache.fill("relative");
    await apply.click();
    const invalidCache = toast("Не удалось применить папку кеша.");
    await expect(invalidCache).toBeVisible();
    const pathToCache = join(home, "cache");
    await cache.fill(pathToCache);
    await apply.click();
    await expect(toast("Папка кеша применена.")).toBeVisible();
    await expect(cache).toHaveValue(pathToCache);
    await expect(invalidCache).toHaveCount(0, {timeout: 1000});
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

async function prepareStdioRecord(page) {
  await page.locator("#name").fill("Учебная база");
  await page.locator("#base").fill("http://127.0.0.1:1/test/hs/mcp");
  await page.locator("#no-password").check();
  await save(page);
  await expect(page.locator("#summary")).toContainText("Связь с 1С не проверена");
  await openSection(page, "clients");
  await page.locator("#stdio-export summary").click();
  await page.locator("#stdio-client").selectOption("claude");
  await page.getByRole("button", {name: "Подготовить запись stdio"}).click();
}

async function checkStdioCopyPosition(page, startPage, sizes) {
  const home = await mkdtemp(join(tmpdir(), "mcp-copy-position-"));
  let editor;
  try {
    editor = await startEditor(home);
    await page.emulateMedia({reducedMotion: "reduce"});
    await openEditor(page, editor.launcher, editor.app, startPage);
    if (startPage) await openSection(page, "connection");
    await prepareStdioRecord(page);
    const copy = page.locator("#stdio-copy");
    const dismiss = page.locator("#toast-list .toast-dismiss");
    await expect(copy).toBeVisible();
    while (await dismiss.count()) await dismiss.first().click();
    await page.evaluate(() => {
      window.copies = 0;
      Object.defineProperty(navigator, "clipboard", {value: {writeText: async () => { window.copies++; }}});
    });

    const action = () => copy.evaluate(async button => {
      // Measure the settled layout while the notice is still present, before its timer can hide a shift.
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const rect = button.getBoundingClientRect();
      const x = rect.x + rect.width / 2, y = rect.y + rect.height / 2;
      return {x, y, visible: rect.bottom <= innerHeight && button.contains(document.elementFromPoint(x, y))};
    });
    let count = 0;
    for (const [width, height, key, gap = 0] of sizes) {
      await page.setViewportSize({width, height});
      await copy.evaluate((button, gap) => {
        const workspace = button.closest(".workspace");
        workspace.scrollTop = workspace.scrollHeight - workspace.clientHeight - gap;
      }, gap);
      const {x, y, visible} = await action();
      expect(visible).toBe(true);
      for (let press = 1; press <= 3; press++) {
        await page.mouse.click(x, y);
        await expect.poll(() => page.evaluate(() => window.copies)).toBe(++count);
        await expect(dismiss).toHaveCount(1);
        expect(Math.abs((await action()).y - y)).toBeLessThanOrEqual(1);
        if (press === 1) continue;
        // The third press must reach the same action after the previous notice is gone.
        await dismiss.click();
        await expect(dismiss).toHaveCount(0);
        expect(Math.abs((await action()).y - y)).toBeLessThanOrEqual(1);
        await expect(copy).toBeFocused();
      }

      await page.keyboard.press("Enter");
      await expect.poll(() => page.evaluate(() => window.copies)).toBe(++count);
      for (let i = 0; i < 32 && !await dismiss.evaluate(button => button === document.activeElement); i++) {
        await page.keyboard.press("Shift+Tab");
      }
      await expect(dismiss).toBeFocused();
      expect((await action()).visible).toBe(false);
      await page.keyboard.press(key);
      await expect(dismiss).toHaveCount(0);
      await expect(copy).toBeFocused();
      expect((await action()).visible).toBe(true);
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
}

test("mobile notices preserve repeated copy clicks and return keyboard focus to the visible action", async ({page}) => {
  await checkStdioCopyPosition(page, false, [[320, 568, "Enter"], [390, 844, "Space"]]);
});

test("desktop notices preserve the next copy click near the scroll limit", async ({page}) => {
  // Closing the notice can clamp scrollTop before the workspace observer runs.
  await checkStdioCopyPosition(page, true, [[1180, 800, "Enter", 36], [944, 640, "Space", 36]]);
});

test("stdio and project SHA copy the displayed value and ignore replaced results", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-value-copy-"));
  let editor;
  try {
    const project = join(home, "Учебный проект");
    const manifest = "HelpProbeProcessor.xml";
    await mkdir(project);
    await copyFile(resolve(__dirname, "../../dump/testdata/help-native", manifest), join(project, manifest));
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    await page.emulateMedia({reducedMotion: "reduce"});
    await prepareStdioRecord(page);
    const config = page.locator("#stdio-config");
    await expect(config).toBeVisible();
    const displayed = await config.inputValue();
    await expectGap(page.locator("#stdio-result"), "#stdio-instructions", ".field", 12);
    expect(JSON.parse(displayed).mcpServers["1c-stdio"].type).toBe("stdio");

    const assertCopy = async (control, status, value, message, rejected) => {
      await page.evaluate(() => {
        window.valueCopyMode = "ok";
        Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
          async writeText(text) {
            window.valueCopy = text;
            if (window.valueCopyMode === "reject") throw new Error("denied");
            if (window.valueCopyMode === "hold") await new Promise(resolve => { window.releaseValueCopy = resolve; });
          },
        }});
      });
      await control.click();
      await expectCopyNotice(page, status, message);
      expect(await page.evaluate(() => window.valueCopy)).toBe(value);
      const reveals = await observePanelHeight(status);
      await page.evaluate(() => { window.valueCopyMode = "reject"; });
      await control.click();
      await expect(status).toContainText(rejected);
      expect(await reveals()).toEqual([]);
      await expect(page.locator('.action-toast[data-kind="success"]').filter({hasText: message})).toHaveCount(0);
      await page.evaluate(() => { window.valueCopyMode = "hold"; window.releaseValueCopy = undefined; });
      await control.click();
      await expect.poll(() => page.evaluate(() => typeof window.releaseValueCopy)).toBe("function");
    };
    const release = async (status, message) => {
      await page.evaluate(() => window.releaseValueCopy());
      await expect(status).toBeHidden();
      await expect(page.locator('.action-toast[data-kind="success"]').filter({hasText: message})).toHaveCount(0);
    };
    const stdioStatus = page.locator("#stdio-copy-status");
    const stdioMessage = "Запись stdio скопирована.";
    await assertCopy(page.locator("#stdio-copy"), stdioStatus, displayed, stdioMessage, "Скопируйте запись stdio с клавиатуры.");
    await page.locator("#stdio-name").fill("another-stdio");
    await expect(config).toBeHidden();
    await release(stdioStatus, stdioMessage);

    await openSection(page, "dump");
    await page.locator("#project-options > summary").click();
    await page.locator("#project-root").fill(project);
    await page.getByRole("button", {name: "Сохранить параметры проекта"}).click();
    const root = page.locator("#project-manifest");
    await root.fill(manifest);
    await page.getByRole("button", {name: "Проверить исходники"}).click();
    const digest = page.locator("#project-source-digest");
    await expect(digest).toHaveText(/^[0-9a-f]{64}$/);
    await expectGap(page.locator("#project-inspection-result"), ".overview-settings", "#project-copy-digest", 12);
    const shaStatus = page.locator("#project-copy-status");
    const shaMessage = "SHA-256 скопирован.";
    await assertCopy(page.locator("#project-copy-digest"), shaStatus, await digest.textContent(), shaMessage, "Скопируйте SHA-256 с клавиатуры");
    await root.fill("another.xml");
    await expect(digest).toBeHidden();
    await release(shaStatus, shaMessage);

    await page.emulateMedia({reducedMotion: "no-preference"});
    await root.fill(manifest);
    const result = page.locator("#project-inspection-result");
    const copy = page.getByRole("button", {name: "Скопировать SHA-256"});
    await expect(shaStatus).toHaveAttribute("role", "status");
    // Hold the opening halfway so Playwright can click the visible button even on a slow runner.
    await result.evaluate(node => {
      window.valueCopyMode = "reject";
      const opening = new MutationObserver(() => {
        opening.disconnect();
        const resize = node.parentElement.getAnimations().find(a => a.effect.getKeyframes()[0].height);
        resize.pause();
        resize.currentTime = resize.effect.getTiming().duration / 2;
      });
      opening.observe(node, {attributes: true, attributeFilter: ["hidden"]});
    });
    for (const early of [true, false]) {
      await page.getByRole("button", {name: "Проверить исходники"}).click();
      await expect(digest).toHaveText(/^[0-9a-f]{64}$/);
      if (early) await expect(result.locator("..")).toHaveClass(/resizing/);
      else await expect(page.locator("#project-options .resizing")).toHaveCount(0);
      const movement = await trackActionOffset(copy, "#project-inspection-result");
      await copy.click();
      if (early) await result.evaluate(node => node.parentElement.getAnimations().filter(a => a.playState === "paused").forEach(a => a.play()));
      await expect(shaStatus).toHaveText("Скопируйте SHA-256 с клавиатуры.");
      await expect(copy).toBeFocused();
      expect(await page.evaluate(() => getSelection().toString())).toBe(await digest.textContent());
      await movement();
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});

test("owner applies shared project permissions at restart and explicitly checks help", async ({page}) => {
  test.skip(process.platform === "win32", "The browser launch test uses a controlled Unix PATH.");
  test.setTimeout(155_000);
  const home = await mkdtemp(join(tmpdir(), "mcp-project-options-"));
  const apps = [];
  const sessions = [];
  const realDesigner = process.env.MCP_1C_TEST_HELP_DESIGNER;
  const realFileDB = process.env.MCP_1C_TEST_HELP_FILE_DB;
  const editorHome = process.env.MCP_1C_TEST_HELP_EDITOR_HOME || home;
  const nativeReceipt = join(home, "designer-started");
  const releaseBuild = join(home, "designer-release");
  let editor;
  let pendingBuild;
  const start = async () => {
    editor = await startEditor(editorHome, {MCP_1C_BASE_URL: "", MCP_1C_CACHE_DIR: join(home, "cache")});
    apps.push(editor.app);
    await openEditor(page, editor.launcher, editor.app);
  };
  const stop = async () => {
    await page.getByRole("link", {name: "Служба MCP", exact: true}).click();
    const exited = waitForChild(editor.app);
    await confirmServiceStop(page);
    await expect(page.locator("#mcp-ready")).toHaveText("Служба завершена");
    expect((await exited).code).toBe(0);
  };
  const projectPanel = async () => {
    await page.getByRole("link", {name: "Выгрузка", exact: true}).click();
    if (await page.locator("#project-options").getAttribute("open") === null) {
      await page.getByText("Рабочий проект и справка", {exact: true}).click();
    }
  };
  const save = async () => {
    const revision = page.locator('#project-settings input[name="revision"]');
    const previous = await revision.inputValue();
    await page.getByRole("button", {name: "Сохранить параметры проекта"}).click();
    await expect(revision).not.toHaveValue(previous);
  };
  const inspectHelp = async manifest => {
    await page.getByRole("textbox", {name: "XML-файл внешней обработки или отчёта", exact: true}).fill(manifest);
    await page.getByRole("button", {name: "Проверить исходники"}).click();
    await expect(page.locator("#project-source-digest")).toHaveText(/^[0-9a-f]{64}$/);
    return page.locator("#project-source-digest").textContent();
  };
  const connect = async name => {
    const client = await localMCP(await page.locator("#mcp-endpoint").textContent(), name, page.request);
    sessions.push(client);
    return client;
  };
  const closeSessions = async () => {
    for (const session of sessions.splice(0)) await session.close();
  };
  const hash = data => createHash("sha256").update(data).digest("hex");
  const manifest = "HelpProbeProcessor.xml";
  const register = {xsd_path: "owned.xsd", manifest_path: "schemas.json", version: "1"};
  const grid = {input_path: "owned.png", output_path: "grid.png", spacing: 16};
  let nativeSucceeded = false;
  try {
    if (editorHome !== home) {
      expect(Boolean(realDesigner && realFileDB) && process.platform === "darwin").toBe(true);
      const current = await readdir(join(editorHome, "Library", "Application Support", "mcp-1c")).catch(error => {
        if (error.code === "ENOENT") return [];
        throw error;
      });
      const known = ["configure.lock", "configure-instance.json", "profile.sqlite3", "profile.sqlite3-wal", "profile.sqlite3-shm"];
      expect(current.some(name => known.includes(name) || name.startsWith("configure-") && name.endsWith(".html")),
        "The existing macOS profile must be released before its optional licensed run").toBe(false);
    }
    const knownProject = await dumpFixture(home, "ProjectB");
    const project = join(home, "Рабочий проект B");
    await rename(knownProject, project);
    const dump = await dumpFixture(home, "DumpA");
    const platform = realDesigner || join(home, "fixture Designer");
    const fileDB = realFileDB || join(home, "Учебная FILE");
    const output = join(home, "Результаты 1С");
    await mkdir(output);
    if (!realDesigner) {
      expect(Boolean(realFileDB)).toBe(false);
      await mkdir(fileDB);
      await writeFile(join(fileDB, "1Cv8.1CD"), "synthetic validator fixture", {mode: 0o600});
      await writeFile(platform, `#!/bin/sh
: > '${nativeReceipt}'
until [ -e '${releaseBuild}' ]; do /bin/sleep 0.1; done
exit 9
`, {mode: 0o700});
    } else {
      expect(Boolean(realFileDB)).toBe(true);
    }
    for (const name of [manifest, "HelpProbeReport.xml"]) {
      await copyFile(resolve(__dirname, "../../dump/testdata/help-native", name), join(project, name));
    }
    const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGNoCrgPAAMJAbI0gDYDAAAAAElFTkSuQmCC", "base64");
    for (const root of [project, dump]) {
      await writeFile(join(root, "owned.xsd"), '<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema"/>');
      await writeFile(join(root, "owned.png"), png);
    }
    await start();
    await projectPanel();
    await expect(page.locator("#project-root-help")).toBeVisible();
    await expect(page.locator("#project-root")).toHaveAccessibleDescription(/оставьте поле пустым.*запис.*перезапустите службу/i);
    await page.getByRole("textbox", {name: "Папка рабочего проекта", exact: true}).fill(project);
    await page.getByText("Проверка сборки обработки или отчёта со справкой", {exact: true}).click();
    await page.getByRole("textbox", {name: "Исполняемый файл Designer", exact: true}).fill(platform);
    await page.getByRole("textbox", {name: "Файловая база 1С для проверки", exact: true}).fill(fileDB);
    await page.getByRole("textbox", {name: "Папка для готового файла EPF или ERF", exact: true}).fill(output);
    await save();
    await expect(page.locator("#project-active-root")).toHaveText("Запись выключена");
    const original = await readFile(join(project, manifest));
    const originalHash = hash(original);
    const firstDigest = await inspectHelp(manifest);
    expect(firstDigest).toBe(hash(`${manifest}\0${originalHash}\n`));
    await expect(page.locator("#project-source-files")).toContainText(originalHash);
    await page.evaluate(() => {
      Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
        writeText: async value => { window.projectDigestCopy = value; },
      }});
    });
    await page.getByRole("button", {name: "Скопировать SHA-256"}).click();
    await expectCopyNotice(page, page.locator("#project-copy-status"), "SHA-256 скопирован.");
    expect(await page.evaluate(() => window.projectDigestCopy)).toBe(firstDigest);
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {value: undefined, configurable: true}));
    await page.getByRole("button", {name: "Скопировать SHA-256"}).click();
    await expect(page.locator("#project-copy-status")).toContainText("Скопируйте SHA-256 с клавиатуры");
    expect(await page.evaluate(() => getSelection().toString())).toBe(firstDigest);
    const unshared = await connect("codex");
    expect((await unshared.call("register_schema", register)).error).toBe(true);
    expect((await unshared.call("image_grid", grid)).error).toBe(true);
    const help = (expected, opts = {}) => ({manifest_path: manifest, expected_source_sha256: expected,
      language: "ru", content: "Проверяемая справка", mode: "patch", ...opts});
    expect((await unshared.call("help_add", help(firstDigest))).error).toBe(true);
    await expect(stat(join(project, "schemas.json"))).rejects.toMatchObject({code: "ENOENT"});
    if (!realDesigner) await expect(stat(nativeReceipt)).rejects.toMatchObject({code: "ENOENT"});

    await page.getByLabel("Разрешить общей службе запись в проект").check();
    await save();
    await expect(page.locator("#project-pending")).toBeVisible();
    await expect(page.locator('#project-status[role="status"]')).toHaveText("Параметры сохранены. Для применения перезапустите службу.");
    await expect(page.locator('.action-toast[data-kind="warning"]').filter({hasText: "Параметры сохранены. Для применения перезапустите службу."})).toBeVisible();
    await expect(page.locator("#project-active-root")).toHaveText("Запись выключена");
    expect((await unshared.call("register_schema", register)).error).toBe(true);
    await closeSessions();
    await stop();
    await projectPanel();
    const stoppedHint = page.locator("#project-pending");
    await expect(stoppedHint).toHaveText("Сохранённые разрешения вступят в силу при следующем запуске службы.");
    await expect(stoppedHint.locator("a")).toHaveCount(0);
    await start();
    await projectPanel();
    await expect(page.locator("#project-active-root")).toHaveText(project);
    await expect(page.locator("#source-status-label")).toHaveText("Локальный проект");
    await expect(page.locator("#source-status-label")).toBeVisible();
    await expect(page.locator("#dump-source")).toHaveText("Локальный проект");
    await openSection(page, "service");
    await expect(page.locator("#service-source-label")).toHaveText("Локальный проект");
    await expect(page.locator("#service-source-state")).toBeHidden();
    await projectPanel();
    const a = await connect("codex");
    const b = await connect("claude-code");
    expect((await a.call("metadata_summary", {kind: "configuration"})).text).toContain("ProjectB");
    expect((await a.tools()).tools.some(tool => tool.name === "search_code")).toBe(false);
    expect((await a.call("execute_query", {query: "ВЫБРАТЬ 1 КАК Число"})).error).toBe(true);
    expect((await a.call("register_schema", register)).error).toBe(false);
    expect((await b.call("image_grid", grid)).error).toBe(false);
    expect((await readFile(join(project, "grid.png"))).subarray(0, 8).equals(png.subarray(0, 8))).toBe(true);
    expect((await readFile(join(project, "schemas.json"), "utf8"))).toContain("owned.xsd");
    expect((await b.call("register_schema", {...register, manifest_path: "../outside.json"})).error).toBe(true);
    expect((await a.call("help_add", help(firstDigest))).error).toBe(false);
    const reportManifest = "HelpProbeReport.xml";
    const reportDigest = await inspectHelp(reportManifest);
    const noBuild = await b.call("help_add", help(reportDigest, {manifest_path: reportManifest,
      mode: "patch_and_check", artifact_path: "refused.erf"}));
    expect(noBuild.error).toBe(true);
    expect(noBuild.text).toContain('"native_check_status": "unavailable"');
    expect(noBuild.text).toContain('"status": "patched"');
    if (!realDesigner) await expect(stat(nativeReceipt)).rejects.toMatchObject({code: "ENOENT"});

    await page.getByRole("textbox", {name: "Папка выгрузки", exact: true}).fill(dump);
    await page.getByLabel("Источник данных").selectOption("offline");
    await clickSourceAction(page.getByRole("button", {name: "Подключить выгрузку"}));
    await expect(page.locator("#dump-active")).toHaveText(dump);
    await expect(page.locator("#source-status-label")).toHaveText("Только выгрузка");
    expect((await a.call("metadata_summary", {kind: "configuration"})).text).toContain("DumpA");
    expect((await a.call("register_schema", {...register, manifest_path: "combined.json"})).error).toBe(false);
    await expect(stat(join(dump, "combined.json"))).rejects.toMatchObject({code: "ENOENT"});
    expect((await readFile(join(project, "combined.json"), "utf8"))).toContain("owned.xsd");
    await page.locator("#project-designer-options > summary").click();
    await page.getByLabel("Разрешить общей службе сборку справки").check();
    await save();
    await expect(page.locator("#project-active-build")).toHaveText("Сборка выключена");
    await closeSessions();
    await stop();
    await rename(dump, join(home, "unavailable-dump"));
    await start();
    await projectPanel();
    await expect(page.locator("#project-active-build")).toHaveText(platform);
    await expect(page.locator("#source-status-label")).toHaveText("Выгрузка недоступна");
    let activeDigest = await inspectHelp(manifest);
    await appendFile(join(project, manifest), "\n<!-- fixture update -->\n");
    const checking = await connect("codex");
    const unavailableDump = await checking.call("metadata_summary", {kind: "configuration"});
    expect(unavailableDump.error).toBe(true);
    expect(unavailableDump.text).not.toContain("ProjectB");
    const build = {overwrite: true, mode: "patch_and_check", artifact_path: "checked.epf"};
    expect((await checking.call("help_add", help(activeDigest, build))).error).toBe(true);
    expect(await readdir(output)).toEqual([]);
    if (!realDesigner) await expect(stat(nativeReceipt)).rejects.toMatchObject({code: "ENOENT"});
    activeDigest = await inspectHelp(manifest);
    const launch = checking.call("help_add", help(activeDigest, {...build, content: "Проверенная справка"}));
    if (realDesigner) {
      const verified = await launch;
      try {
        const detail = JSON.parse(verified.text.slice(verified.text.indexOf("{")));
        const safe = field => typeof field === "string" && /^[a-zA-Z0-9_]{1,80}$/.test(field) ? field : "unknown";
        console.log("native-help", JSON.stringify({patch: safe(detail.patch?.status), check: safe(detail.check?.native_check_status),
          stage: safe(detail.check?.stage), reason: safe(detail.check?.reason_code),
          code: Number.isInteger(detail.check?.native_return_code) ? detail.check.native_return_code : null}));
      } catch {
        console.log("native-help", JSON.stringify({check: "structured_result_missing"}));
      }
      nativeSucceeded = !verified.error;
      if (nativeSucceeded) {
        const bytes = await readFile(join(output, "checked.epf"));
        expect(bytes.length).toBeGreaterThan(0);
        expect(verified.text).toContain('"native_check_status": "passed"');
        expect(verified.text).toContain(hash(bytes));
        console.log("native-help-artifact", JSON.stringify({size: bytes.length, sha256: hash(bytes)}));
      }
    } else {
      pendingBuild = Promise.allSettled([launch]);
      await expect.poll(() => stat(nativeReceipt).then(() => true, () => false)).toBe(true);
      await rename(fileDB, join(home, "unavailable-file-db"));
    }
    await page.locator("#project-designer-options > summary").click();
    const sharedWrite = page.getByLabel("Разрешить общей службе запись в проект");
    const sharedBuild = page.getByLabel("Разрешить общей службе сборку справки");
    await expect(sharedBuild).toBeChecked();
    await page.getByRole("textbox", {name: "Папка для готового файла EPF или ERF", exact: true}).fill(join(home, "different-output"));
    await expect(sharedBuild).not.toBeChecked();
    await expect(sharedWrite).toBeChecked();
    await page.getByRole("textbox", {name: "Папка для готового файла EPF или ERF", exact: true}).fill(output);
    await page.getByRole("textbox", {name: "Папка рабочего проекта", exact: true}).fill(dump);
    await expect(sharedWrite).not.toBeChecked();
    await page.getByRole("textbox", {name: "Папка рабочего проекта", exact: true}).fill(project);
    await save();
    await expect(page.locator("#project-active-root")).toHaveText(project);
    if (realDesigner) {
      await closeSessions();
      await stop();
    } else {
      const draining = await connect("claude-code");
      const stopping = stop();
      const stopResponse = page.locator("#stop-result");
      await expect(stopResponse).toHaveText("Завершаем службу…");
      await expect.poll(async () => {
        const reply = await page.request.get(new URL("overview", page.url()).href);
        return reply.ok() ? (await reply.json()).Overview.Ready : "unavailable";
      }).toBe(false);
      expect((await draining.call("register_schema", {...register, manifest_path: "during-stop.json"})).error).toBe(true);
      await writeFile(releaseBuild, "continue");
      const [outcome] = await pendingBuild;
      pendingBuild = undefined;
      if (outcome.status === "rejected") throw outcome.reason;
      const finished = outcome.value;
      expect(finished.error).toBe(true);
      expect(finished.text).toContain('"native_return_code": 9');
      await stopping;
      await expect(stat(join(project, "during-stop.json"))).rejects.toMatchObject({code: "ENOENT"});
      sessions.length = 0;
    }
    await start();
    await projectPanel();
    await expect(page.locator("#project-active-root")).toHaveText("Запись выключена");
    await expect(page.locator("#project-active-build")).toHaveText("Сборка выключена");
    const revoked = await connect("codex");
    expect((await revoked.call("register_schema", {...register, manifest_path: "revoked.json"})).error).toBe(true);
    await expect(stat(join(project, "revoked.json"))).rejects.toMatchObject({code: "ENOENT"});
    await closeSessions();
    if (realDesigner) expect(nativeSucceeded, "The selected Designer must produce the requested EPF").toBe(true);
  } finally {
    if (!realDesigner) {
      await writeFile(releaseBuild, "cleanup");
      if (pendingBuild) {
        const [outcome] = await pendingBuild;
        console.log("synthetic-help cleanup", outcome.status);
      }
    }
    for (const app of apps) await stopEditor(app);
    await rm(home, {recursive: true, force: true});
  }
});

test("changing connection fields moves the next control smoothly in both directions", async ({page}) => {
  const home = await mkdtemp(join(tmpdir(), "mcp-field-motion-"));
  let editor;
  try {
    editor = await startEditor(home);
    await openEditor(page, editor.launcher, editor.app);
    for (const [section, disclosure, select, anchor] of [
      ["connection", "", "#extension-base-type", "#extension-user"],
      ["epf", "#epf-expert", "#epf-mode", "#epf-timeout"],
      ["clients", "#stdio-export", "#stdio-source", "#stdio-use-dump"],
    ]) {
      if (section !== "connection") await openSection(page, section);
      if (disclosure) {
        const panel = page.locator(disclosure);
        await panel.locator(":scope > summary").click();
        await panel.evaluate(node => Promise.allSettled(node.getAnimations({subtree: true}).map(a => a.finished)));
      }
      const field = page.locator(select);
      await expect(field).toBeEnabled();
      for (const reduced of [false, true]) {
        await page.emulateMedia({reducedMotion: reduced ? "reduce" : "no-preference"});
        for (const key of ["End", "Home"]) {
          await field.click();
          await expect(page.locator(select + ":open")).toBeVisible();
          await page.keyboard.press(key);
          const movement = await field.evaluateHandle((node, id) => {
            const next = document.querySelector(id);
            const top = () => next.getBoundingClientRect().top - node.getBoundingClientRect().top;
            const result = {frames: [top()]};
            node.addEventListener("change", () => {
              const sample = () => {
                result.frames.push(top());
                if (document.querySelector(".action-panel.resizing")) requestAnimationFrame(sample);
                else result.done = true;
              };
              requestAnimationFrame(sample);
            }, {once: true});
            return result;
          }, anchor);
          await page.keyboard.press("Enter");
          await expect.poll(() => movement.evaluate(result => result.done)).toBe(true);
          const {frames} = await movement.jsonValue();
          await movement.dispose();
          const start = frames[0], end = frames.at(-1);
          expect(Math.abs(end - start), select).toBeGreaterThan(10);
          const intermediate = frames.some(y => y > Math.min(start, end) + 1 && y < Math.max(start, end) - 1);
          expect.soft(intermediate, [select, key, reduced, frames.map(Math.round)].join(" ")).toBe(!reduced);
        }
      }
    }
  } finally {
    if (editor) await stopEditor(editor.app);
    await rm(home, {recursive: true, force: true});
  }
});
