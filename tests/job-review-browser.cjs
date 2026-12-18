const assert = require("node:assert/strict");
const { chromium } = require("playwright-core");
const { resolve } = require("node:path");

const origin = "http://127.0.0.1:19092";
const dist = resolve(process.argv[2] ?? "frontend/dist");

async function exercise(browser, canAck) {
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  page.setDefaultTimeout(5000);
  const permissions = ["inventory.read", "tasks.read", "notifications.read"];
  if (canAck) permissions.push("notifications.ack");
  const errors = [];
  const posts = [];
  const now = new Date().toISOString();
  const jobs = ["failed", "recovery_required", "recovery_required"].map((status, i) => ({
    kind: "host.restart", id: "job-" + i, status, request: {}, attempts: 1,
    createdAt: now, finishedAt: now, reviewAlertId: "alert-" + i,
  }));
  page.on("pageerror", e => errors.push(e.message));
  await page.addInitScript(() => localStorage.setItem("bbhyper-language", "da"));
  await page.route("**/*", async route => {
    const req = route.request(), url = new URL(req.url()), path = url.pathname;
    if (url.origin !== origin) return route.abort();
    const json = json => route.fulfill({ json });
    if (path === "/api/v1/session") return json({ csrfToken: "fixture", user: { username: "qa", permissions } });
    if (path === "/api/v1/inventory") return json({ hosts: [], resources: [] });
    if (path === "/api/v1/jobs/running-count") return json({ running: 0 });
    if (path === "/api/v1/jobs" && url.searchParams.get("view") === "dashboard") {
      if (!canAck) return json(jobs);
      assert.equal(url.searchParams.get("scope"), "all");
      const open = jobs.filter(j => j.reviewAlertId);
      const page = Math.min(Number(url.searchParams.get("page")), Math.max(0, Math.ceil(open.length / 30) - 1));
      return json({ recent: jobs.slice(0, 30), reviews: open.slice(page * 30, (page + 1) * 30), page, pageSize: 30, total: open.length });
    }
    if (path === "/api/v1/alerts/inbox") {
      const alerts = jobs.filter(j => j.reviewAlertId).map(j => ({
        id: j.reviewAlertId, kind: "job.failed", severity: "warning", source: j.kind, firstSeen: now,
      }));
      return json({ total: alerts.length, critical: 0, alerts });
    }
    if (path.endsWith("/ack")) {
      posts.push([path, req.method(), req.headers()["x-csrf-token"]]);
      if (posts.length === 1) return route.fulfill({ status: 503, json: { code: "unavailable" } });
      const job = jobs.find(j => path === "/api/v1/alerts/" + j.reviewAlertId + "/ack");
      if (!job) return route.fulfill({ status: 404 });
      delete job.reviewAlertId;
      return route.fulfill({ status: 204 });
    }
    if (path.startsWith("/api/v1/")) return json([]);
    return route.fulfill({ path: resolve(dist, path === "/" ? "index.html" : path.slice(1)) });
  });
  try {
    await page.goto(origin);
    const panel = page.locator(".dashboard-jobs");
    const open = panel.getByText("Kræver kontrol (3)", { exact: true });
    const ack = panel.getByRole("button", { name: /^Kvittér for/ });
    await open.click();
    assert.equal(await ack.count(), canAck ? 3 : 0);
    if (!canAck) return;
    await ack.first().click();
    await panel.getByRole("alert").waitFor();
    assert.equal(await ack.count(), 3);
    await ack.first().click();
    await panel.locator("tbody tr").nth(2).waitFor({ state: "detached" });
    assert.deepEqual(posts[1], ["/api/v1/alerts/alert-0/ack", "POST", "fixture"]);
    const bell = page.getByRole("button", { name: /Notifikationscenter .*2 ukvitterede/ });
    await bell.click();
    await page.locator(".notification-center").getByRole("button", { name: /^Kvittér/ }).first().click();
    await panel.locator("tbody tr").nth(1).waitFor({ state: "detached" });
    await page.keyboard.press("Escape");
    await ack.first().click();
    await panel.getByText("Ingen opgaver kræver kontrol.").waitFor();
    await page.reload();
    await panel.locator("tbody tr").nth(2).waitFor();
    assert.equal(await panel.locator(".attention-filter").count(), 0);
    for (let i = 0; i < 31; i++) jobs.push({ ...jobs[0], id: "more-" + i, reviewAlertId: "new-" + i });
    await page.reload();
    await panel.getByText("Kræver kontrol (31)").click();
    await panel.getByRole("button", { name: "Næste" }).click();
    await panel.getByText("31–31 / 31").waitFor();
    assert.equal(await ack.count(), 1);
    await ack.click();
    await panel.locator("tbody tr").nth(29).waitFor();
    assert.equal(await ack.count(), 30);
    assert.equal(posts.at(-1)[0], "/api/v1/alerts/new-30/ack");
    await panel.getByText("Vis seneste").click();
    await panel.getByText("Kræver kontrol (30)").waitFor();
    assert.deepEqual(errors, []);
  } finally {
    await page.close();
  }
}

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.BBHYPER_CHROME });
  try {
    await exercise(browser, false);
    await exercise(browser, true);
    console.log("Job review acknowledgement passed");
  } finally {
    await browser.close();
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
