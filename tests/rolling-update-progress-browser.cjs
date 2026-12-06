const assert = require("node:assert/strict");
const { readFile } = require("node:fs/promises");
const { extname, resolve } = require("node:path");
const { chromium } = require("playwright-core");

const origin = "http://127.0.0.1:19092";
const dist = resolve(process.argv[2] ?? "frontend/dist");
const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };
const clusterId = "8e8fdff4-5893-4502-84eb-dc101db958b3";
const hostNames = ["Setup host", "Blocked host", "Waiting host"];
const hosts = hostNames.map((name, index) => ({ id: "host-" + index, name, status: "reachable", clusterId,
  cluster: "Fixture cluster", capabilities: {} }));
const checks = [{ id: "guests", code: "evacuation_guest_blocked", affected: ["Fixture Linux VM"] },
  { id: "backup", code: "unknown_fixture_code" }];
const version = "0.1.0-dev.143";
const manifestId = "a".repeat(64);
const jobTime = "2026-12-06T21:16:00Z";
const job = { id: "dfc3776f-6f86-464e-86a3-b92c6e05c504", kind: "update.cluster", status: "failed",
  createdAt: jobTime, events: [], errorCode: "rolling_update_preflight_blocked",
  request: { plan: { clusterId, cluster: "Fixture cluster", hosts: hosts.map(({ id, name }) => ({ id, name, targetVersion: version })) } },
  result: { hosts: [{ id: hosts[0].id, phase: "completed" }, { id: hosts[1].id, phase: "evacuation", checks }] } };
const child = { id: "7edba881-b496-4170-9d76-5ebfc02f83f0", kind: "host.evacuate", status: "failed", hostId: hosts[1].id,
  createdAt: jobTime, events: [], request: { vms: [] } };
job.result.hosts[1].evacuationJobId = child.id;

async function exercise(browser, language, width) {
  const t = (da, en) => language === "da" ? da : en;
  const context = await browser.newContext({ viewport: { width, height: 900 } });
  try {
    await context.addInitScript(locale => localStorage.setItem("bbhyper-language", locale), language);
    await context.route(origin + "/**", async route => {
      const request = route.request();
      const url = new URL(request.url());
      const reply = json => route.fulfill({ json });
      if (url.pathname === "/api/v1/session") return reply({ csrfToken: "fixture", user: { username: "fixture",
        permissions: ["inventory.read", "tasks.read", "updates.manage", "vms.migrate.live"] } });
      if (url.pathname === "/api/v1/inventory") return reply({ hosts, resources: [] });
      if (url.pathname === "/api/v1/jobs") return reply([job, child]);
      if (url.pathname === "/api/v1/jobs/" + job.id) return reply(job);
      if (url.pathname === "/api/v1/jobs/" + child.id) return reply(child);
      if (url.pathname === "/api/v1/jobs/running-count") return reply({ running: 0 });
      if (url.pathname === "/api/v1/updates") return reply({ installedVersion: "0.1.0-dev.142", ready: true, distributionReady: true,
        downloads: [{ id: "download", status: "completed", createdAt: jobTime, request: { channel: "development", manifestId },
          result: { manifest: { version } } }], distributions: [], plans: [], rollingJobs: [job] });
      if (url.pathname === "/api/v1/updates/rolling-preflight") {
        assert.equal(url.searchParams.get("clusterId"), clusterId);
        assert.equal(url.searchParams.get("manifestId"), manifestId);
        return reply({ clusterId, channel: "development", manifestId, ready: false, order: [],
          hosts: hosts.map(({ id, name }, index) => ({ id, name, alreadyCurrent: index === 0, checks: index === 1 ? checks : [] })) });
      }
      if (url.pathname.startsWith("/api/")) return reply({});
      const file = url.pathname === "/" ? "index.html" : url.pathname.slice(1);
      try { return await route.fulfill({ body: await readFile(resolve(dist, file)), contentType: types[extname(file)] }); }
      catch { return route.fulfill({ status: 404 }); }
    });

    const page = await context.newPage();
    page.setDefaultTimeout(15_000);
    const errors = [];
    page.on("pageerror", error => errors.push(error.message));
    await page.goto(origin);
    await page.getByRole("navigation", { name: t("Arbejdsområder", "Workspaces") })
      .getByRole("button", { name: t("Opdateringer", "Updates"), exact: true }).click();
    const progress = page.getByRole("region", { name: t("Opdateringsforløb", "Update progress"), exact: true });
    const message = t("En aktiv gæst har intet bekræftet flyttemål.", "An active workload has no verified destination.");
    const blocker = progress.locator(".rolling-update-host-progress").filter({ hasText: hosts[1].name });
    const waiting = progress.locator(".rolling-update-host-progress").filter({ hasText: hosts[2].name });
    await blocker.getByText(message, { exact: true }).waitFor();
    await blocker.getByText("Fixture Linux VM", { exact: true }).waitFor();
    await blocker.getByText("unknown_fixture_code", { exact: true }).waitFor();
    await waiting.getByText(t("Afventer", "Waiting"), { exact: true }).waitFor();
    await progress.getByText(t("1 / 3 værter klar", "1 / 3 hosts ready"), { exact: true }).waitFor();

    const check = page.getByRole("button", { name: t("Kontrollér opdateringsklarhed", "Check update readiness") });
    assert.equal(await check.isEnabled(), true);
    const [report] = await Promise.all([
      page.waitForResponse(response => new URL(response.url()).pathname === "/api/v1/updates/rolling-preflight"),
      check.click(),
    ]);
    assert.equal(report.ok(), true);
    const preflight = page.locator("details").filter({ hasText: hosts[1].name });
    await preflight.getByText(message).waitFor();
    await preflight.getByText("Fixture Linux VM", { exact: true }).waitFor();
    assert.equal(await preflight.evaluate(element => element.open), true);

    await progress.getByRole("button", { name: t("Se opgave", "View task") }).press("Enter");
    const history = page.getByRole("complementary", { name: t("Opgavens forløb", "Job history") });
    await history.getByText(message, { exact: true }).waitFor();
    await history.getByRole("button", { name: t("Se evakuering", "View evacuation") }).press("Enter");
    await history.getByRole("heading", { name: hosts[1].name, exact: true }).waitFor();
    await page.getByRole("button", { name: t("Tilbage til klyngeopdatering", "Back to cluster update") }).press("Enter");
    await history.getByText(message, { exact: true }).waitFor();
    await page.getByRole("button", { name: t("Tilbage til opdateringer", "Back to updates") }).press("Enter");
    await preflight.getByText(message).waitFor();
    assert.equal(await progress.evaluate(element => element.scrollWidth <= element.clientWidth + 1), true);
    assert.deepEqual(errors, []);
    console.log(`BBHYPER_ROLLING_UPDATE_PROGRESS_BROWSER_OK ${language} ${width}px`);
  } finally {
    await context.close();
  }
}

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.BBHYPER_CHROME, args: ["--no-sandbox"] });
  try { await Promise.all([exercise(browser, "da", 1440), exercise(browser, "en", 390)]); }
  finally { await browser.close(); }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
