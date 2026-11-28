import { expect, test } from "@playwright/test";

test("five formal routes open, support direct entry and refresh", async ({ page }) => {
  await page.goto("/");
  const routes = [
    ["/experiments", "故障实验"],
    ["/load-tests", "全链路压测"],
    ["/simulation", "仿真造数"],
    ["/traffic-recording", "流量录制"],
    ["/environments", "项目环境"],
  ];
  const nav = page.getByRole("navigation", { name: "主导航" });
  await expect(nav.getByRole("link")).toHaveCount(5);
  for (const [path, label] of routes) {
    await nav.getByRole("link", { name: label }).click();
    await expect(page.getByRole("heading", { name: label })).toBeVisible();
    await page.goto(path);
    await page.reload();
    await expect(page.getByRole("heading", { name: label })).toBeVisible();
  }
});

test("an unvisited business route is loaded on navigation", async ({ page }) => {
  const fetched = [];
  page.on("request", request => fetched.push(new URL(request.url()).pathname));
  await page.goto("/experiments");
  await expect(page.getByRole("heading", { name: "故障实验" })).toBeVisible();
  expect(fetched.some(path => path.includes("TrafficRecording-"))).toBe(false);
  await page.getByRole("link", { name: "流量录制" }).click();
  await expect(page.getByRole("heading", { name: "流量录制" })).toBeVisible();
  expect(fetched.some(path => path.includes("TrafficRecording-"))).toBe(true);
});

test("an unknown route shows the not-found view", async ({ page }) => {
  await page.goto("/unregistered-page");
  await expect(page.getByRole("heading", { name: "找不到页面" })).toBeVisible();
});
