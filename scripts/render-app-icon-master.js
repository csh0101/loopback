// 用 ego-browser/Chromium 将 AppIcon.svg 渲染为带透明边缘和阴影的 1024px PNG。
// 只写 app/Resources/AppIcon.png，不打开 Loopback，也不读取任何用户数据。
const fs = await import("node:fs/promises");
const ROOT = @@ROOT@@; // 由 render-app-icon-master.sh 注入仓库绝对路径
const existing = (await listTaskSpaces()).find(s => s.name === "loopback B app icon master");
const task = existing ? await taskSpace(existing.id) : await taskSpace("loopback B app icon master");
const page = (await task.pages())[0] ?? await task.newPage();
console.log(JSON.stringify({ taskSpaceId: task.spaceId, page: page.label }));
await page.cdp("Emulation.setDeviceMetricsOverride", { width: 1024, height: 1024, deviceScaleFactor: 1, mobile: false });
await page.cdp("Emulation.setDefaultBackgroundColorOverride", { color: { r: 0, g: 0, b: 0, a: 0 } });
await page.goto("file://" + ROOT + "/app/Resources/AppIcon.svg", { timeout: 20000 });
await page.waitForSelector("svg", { state: "visible", timeout: 10000 });
const shot = await page.cdp("Page.captureScreenshot", {
  format: "png", captureBeyondViewport: true,
  clip: { x: 0, y: 0, width: 1024, height: 1024, scale: 1 },
});
await fs.writeFile(ROOT + "/app/Resources/AppIcon.png", Buffer.from(shot.data, "base64"));
console.log("wrote app/Resources/AppIcon.png");
