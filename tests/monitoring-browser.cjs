const assert = require("node:assert/strict");
const { once } = require("node:events");
const { readFile } = require("node:fs/promises");
const { createServer } = require("node:http");
const { extname, resolve } = require("node:path");
const { chromium } = require("playwright-core");

const dist = resolve(process.argv[2] ?? "frontend/dist");
const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };
const from = "2026-12-07T10:10:00Z";
const to = "2026-12-08T10:10:00Z";
const host = { id: "host", name: "Lab host", capabilities: {}, status: "reachable", datacenterId: "lab", datacenter: "Lab",
  clusterId: "production", cluster: "Production" };
const other = { ...host, id: "other", name: "Recovery host", datacenterId: "remote", datacenter: "Remote",
  clusterId: "recovery", cluster: "Recovery" };
const standalone = { ...host, id: "standalone", name: "Standalone host", clusterId: null, cluster: null };
const resources = [
  { id: "host-metrics", hostId: host.id, kind: "host", name: host.name, status: "reachable", totalMemory: 8 * 2 ** 30 },
  { id: "vm-metrics", hostId: host.id, kind: "vm", name: "Guest 1", status: "running" },
  { id: "other-metrics", hostId: other.id, kind: "host", name: other.name, status: "reachable" },
  { id: "standalone-metrics", hostId: standalone.id, kind: "host", name: standalone.name, status: "reachable" },
];

function history(id, stale) {
  const cpu = id === "vm-metrics" ? [8, 63] : [12, 47];
  const points = [];
  for (let i = 0; i <= 288; i++) {
    if (i === 148 || i === 149) continue;
    const sample = i === 0 || i === 288 ? 0 : Math.sin(i / 11) + Math.cos(i / 3.5) * .3;
    points.push({
      at: new Date(Date.parse(from) + i * 300000).toISOString(),
      cpuPercent: i === 0 ? cpu[0] : i === 288 ? cpu[1] : 27 + sample * 7,
      ioWaitPercent: id === "vm-metrics" ? null : 2,
      memoryBytes: Math.round((2 + sample * .15) * 2 ** 30),
      diskReadBytesPerSecond: Math.round((1 + sample * .4) * 2 ** 20), diskWriteBytesPerSecond: Math.round((1 - sample * .2) * 2 ** 20),
      receiveBytesPerSecond: Math.round(1250000 + sample * 275000), sendBytesPerSecond: Math.round(250000 - sample * 100000),
    });
  }
  return {
    from, to, bucketSeconds: 300, retentionDays: 30, lastSampleAt: to, stale,
    points,
  };
}

async function check(browser, origin, language, width) {
  const t = (da, en) => language === "da" ? da : en;
  const context = await browser.newContext({ viewport: { width, height: 900 } });
  let stale = false;
  const calls = [];
  const errors = [];
  try {
    await context.addInitScript(locale => localStorage.setItem("bbhyper-language", locale), language);
    await context.route(origin + "/**", async route => {
      const { pathname, searchParams } = new URL(route.request().url());
      const reply = json => route.fulfill({ json });
      if (pathname === "/api/v1/session") return reply({ csrfToken: "fixture",
        user: { id: "reader", username: "reader", permissions: ["inventory.read", "metrics.read"] } });
      if (pathname === "/api/v1/inventory") return reply({ hosts: [host, other, standalone], resources });
      const metrics = pathname.match(/^\/api\/v1\/inventory\/([^/]+)\/metrics$/);
      if (metrics) {
        calls.push([metrics[1], searchParams.get("period")]);
        return reply(history(metrics[1], stale));
      }
      if (pathname.startsWith("/api/")) return reply([]);
      const file = pathname === "/" ? "index.html" : pathname.slice(1);
      try { return await route.fulfill({ body: await readFile(resolve(dist, file)), contentType: types[extname(file)] }); }
      catch { return route.fulfill({ status: 404 }); }
    });

    const page = await context.newPage();
    page.on("pageerror", error => errors.push(error.message));
    await page.goto(origin);
    const menu = page.getByRole("navigation", { name: t("Arbejdsområder", "Workspaces") });
    if (width < 700) await page.getByRole("button", { name: "Navigation", exact: true }).click();
    await menu.getByRole("button", { name: t("Overvågning", "Monitoring"), exact: true }).click();
    const workspace = page.locator("main");
    const stats = workspace.locator(".page-summary");
    const charts = workspace.getByRole("tabpanel", { name: t("Oversigt", "Overview") });
    const cpu = charts.getByRole("figure", { name: t("CPU-forbrug", "CPU usage") });
    await cpu.getByText("47 %", { exact: true }).waitFor();
    assert.equal(await charts.locator("canvas").count(), 4);
    assert.ok(calls.some(([resource, period]) => resource === "host-metrics" && period === "24h"));
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), true);
    if (process.env.BBHYPER_MONITORING_CAPTURE) {
      await page.screenshot({ path: resolve(process.env.BBHYPER_MONITORING_CAPTURE, `monitoring-${width}.png`), fullPage: true });
    }

    const time = workspace.getByRole("slider", { name: new RegExp("^" + t("Tidspunkt", "Time")) });
    await time.press("Home");
    await cpu.getByText("12 %", { exact: true }).waitFor();
    const overview = workspace.getByRole("tab", { name: t("Oversigt", "Overview") });
    await overview.press("End");
    assert.equal(await workspace.getByRole("tab", { name: t("Netværk", "Network"), exact: true }).getAttribute("aria-selected"), "true");
    const network = workspace.getByRole("tabpanel", { name: t("Netværk", "Network"), exact: true });
    await network.getByText("10 Mbit/s", { exact: true }).waitFor();
    assert.equal(await network.locator("canvas").count(), 1);
    await workspace.getByRole("button", { name: t("7 dage", "7 days"), exact: true }).click();
    await workspace.getByLabel(t("Virtuel maskine", "Virtual machine"), { exact: true }).selectOption("vm-metrics");
    await stats.getByText("63 %", { exact: true }).waitFor();
    assert.ok(calls.some(([resource, period]) => resource === "vm-metrics" && period === "7d"));
    assert.equal(await workspace.getByRole("button", { name: t("7 dage", "7 days"), exact: true }).getAttribute("aria-pressed"), "true");

    const saved = page.waitForEvent("download");
    await workspace.getByRole("button", { name: t("Eksportér CSV", "Export CSV"), exact: true }).click();
    const download = await saved;
    assert.equal(download.suggestedFilename(), "bbhyper-metrics-7d.csv");
    const contents = await readFile(await download.path(), "utf8");
    assert.match(contents, /^at,cpuPercent,ioWaitPercent,memoryBytes,/);
    assert.match(contents, /2026-12-08T10:10:00\.000Z,63,,2147483648,/);

    const datacenter = workspace.getByLabel("Datacenter", { exact: true });
    const cluster = workspace.getByLabel(t("Klynge", "Cluster"), { exact: true });
    const hostPicker = workspace.getByLabel(t("Vært", "Host"), { exact: true });
    const vm = workspace.getByLabel(t("Virtuel maskine", "Virtual machine"), { exact: true });
    const optionValues = control => control.locator("option").evaluateAll(options => options.map(option => option.value));
    await datacenter.selectOption("lab");
    assert.deepEqual(await optionValues(hostPicker), ["host", "standalone"]);
    assert.deepEqual(await optionValues(cluster), ["", "production"]);
    assert.equal(await vm.inputValue(), "vm-metrics");
    await cluster.selectOption("production");
    assert.deepEqual(await optionValues(hostPicker), ["host"]);

    stale = true;
    await datacenter.selectOption("remote");
    assert.deepEqual(await optionValues(cluster), ["", "recovery"]);
    assert.deepEqual(await optionValues(hostPicker), ["other"]);
    assert.equal(await hostPicker.inputValue(), "other");
    await workspace.getByText(t("Forældede målinger", "Stale measurements"), { exact: true }).waitFor();
    assert.ok(calls.some(([resource, period]) => resource === "other-metrics" && period === "7d"));
    assert.equal(await vm.isDisabled(), true);
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), true);
    assert.deepEqual(errors, []);
    console.log("BBHYPER_MONITORING_OVERVIEW_OK", language, width);
  } finally {
    await context.close();
  }
}

(async () => {
  const server = createServer((_, response) => response.writeHead(404).end());
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  const origin = "http://127.0.0.1:" + server.address().port;
  const browser = await chromium.launch({ executablePath: process.env.BBHYPER_CHROME, args: ["--no-sandbox"] });
  try {
    await Promise.all([check(browser, origin, "da", 1440), check(browser, origin, "en", 390)]);
  } finally {
    await browser.close();
    server.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
