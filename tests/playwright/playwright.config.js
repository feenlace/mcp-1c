const {defineConfig} = require("@playwright/test");

process.env.PLAYWRIGHT_NO_COPY_PROMPT = "1";

module.exports = defineConfig({
  testDir: ".",
  testMatch: "configure.spec.js",
  workers: 1,
  timeout: 45_000,
  expect: {timeout: 5_000},
  use: {
    browserName: "chromium",
    channel: "chrome",
    launchOptions: {ignoreDefaultArgs: ["--hide-scrollbars"]},
    colorScheme: "light",
    trace: "off",
    screenshot: "off",
    video: "off",
  },
});
