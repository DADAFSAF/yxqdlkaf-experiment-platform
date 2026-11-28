import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "./browser-tests",
  use: { baseURL: "http://127.0.0.1:4187", channel: process.env.PLAYWRIGHT_CHANNEL },
  webServer: {
    command: "corepack yarn build && corepack yarn preview --host 127.0.0.1 --port 4187 --strictPort",
    url: "http://127.0.0.1:4187",
    reuseExistingServer: false,
  },
});
