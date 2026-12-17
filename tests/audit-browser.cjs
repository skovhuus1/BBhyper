const assert = require("node:assert/strict");
const { mkdir, readFile } = require("node:fs/promises");
const { extname, resolve } = require("node:path");
const { chromium } = require("playwright-core");

const origin = "http://127.0.0.1:19092";
const dist = resolve(process.argv[2] ?? "frontend/dist");
const mime = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };
const event = (id, fields) => ({ id, actor: "audit-admin", actorId: "actor-1", action: "auth.user.create",
  subject: "lab-operator", subjectId: "user-2", result: "success", occurredAt: "2026-12-08T15:00:00Z", ...fields });
const created = event("event-1");
const denied = event("event-2", { actor: "audit-reader", action: "auth.user.change", result: "denied" });
const failed = event("event-3", { action: "auth.user.change", result: "failed" });

async function exercise(browser, language, width, permissions) {
  const t = (da, en) => language === "da" ? da : en;
  const page = await browser.newPage({ viewport: { width, height: 900 } });
  const errors = [];
  const requests = [];
  page.on("pageerror", error => errors.push(error.message));
  try {
    await page.addInitScript(locale => localStorage.setItem("bbhyper-language", locale), language);
    await page.route(origin + "/**", async route => {
      const url = new URL(route.request().url());
      const json = body => route.fulfill({ json: body });
      if (url.pathname === "/api/v1/session") return json({ csrfToken: "fixture", user: { username: "qa", permissions } });
      if (url.pathname === "/api/v1/inventory") return json({ hosts: [], resources: [] });
      if (url.pathname === "/api/v1/jobs/running-count") return json({ running: 0 });
      if (url.pathname === "/api/v1/audit") {
        const query = Object.fromEntries(url.searchParams);
        requests.push(query);
        if (query.search === "unknown") return json({ entries: [] });
        if (query.result === "denied") return json({ entries: [denied] });
        return json(query.before ? { entries: [failed] } : { entries: [created, denied], next: denied.id });
      }
      if (url.pathname.startsWith("/api/v1/")) return json([]);
      try {
        const body = await readFile(resolve(dist, url.pathname === "/" ? "index.html" : url.pathname.slice(1)));
        return await route.fulfill({ body, contentType: mime[extname(url.pathname)] ?? "text/html" });
      } catch {
        return route.fulfill({ status: 404 });
      }
    });
    await page.goto(origin);

    const nav = page.getByRole("navigation", { name: t("Arbejdsområder", "Workspaces") });
    if (!permissions.includes("audit.read")) {
      await page.getByRole("heading", { name: t("Driftsoversigt", "Operations dashboard"), exact: true }).waitFor();
      assert.equal(await nav.getByRole("button", { name: t("Auditlog", "Audit log"), exact: true, includeHidden: true }).count(), 0);
      assert.equal(requests.length, 0);
      return;
    }
    const heading = page.getByRole("heading", { name: t("Auditlog", "Audit log"), exact: true });
    if (permissions.includes("tasks.read")) {
      const name = t("Opgaver og hændelser", "Jobs and events");
      await nav.getByRole("button", { name }).click();
      const tabs = page.getByRole("navigation", { name, exact: true });
      await tabs.getByRole("link", { name: t("Auditlog", "Audit log"), exact: true }).click();
    }
    await heading.waitFor();
    await page.getByRole("button", { name: t("Opret bruger", "Create user"), exact: true }).waitFor();
    await page.getByRole("button", { name: t("Vis flere", "Show more"), exact: true }).click();
    const rows = page.getByRole("row");
    await rows.filter({ hasText: t("Fejlet", "Failed") }).waitFor();
    assert.equal(requests.at(-1).before, denied.id);
    assert.equal(await rows.count(), 4);
    const timeline=page.locator(".studio-explorer");
    await timeline.locator("summary").click();
    await timeline.getByRole("slider").press("End");
    assert.equal(await timeline.getByRole("slider").inputValue(),"2");
    await timeline.getByRole("slider").press("Home");
    assert.equal(await timeline.getByRole("slider").inputValue(),"0");
    await timeline.locator("summary").click();
    const action = rows.filter({ hasText: "audit-reader" }).getByRole("button", { name: t("Ændr bruger", "Change user"), exact: true });
    await action.click();
    const detail = page.getByRole("complementary", { name: t("Hændelsesdetaljer", "Event details") });
    await detail.getByText("auth.user.change", { exact: true }).waitFor();
    if (width < 700) {
      const row = rows.filter({ hasText: "audit-reader" });
      assert.equal(await row.evaluate(element => getComputedStyle(element).display), "grid");
      assert.equal(await detail.evaluate(element => document.activeElement === element), true);
      await detail.getByRole("button", { name: "Back to action" }).click();
      assert.equal(await action.evaluate(element => document.activeElement === element), true);
    }
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1));
    if (process.env.BBHYPER_DESIGN_CAPTURE) {
      await page.evaluate(() => scrollTo(0, 0));
      await mkdir(process.env.BBHYPER_DESIGN_CAPTURE, { recursive: true });
      await page.screenshot({ path: process.env.BBHYPER_DESIGN_CAPTURE + "/auditlog-" + width + ".png", fullPage: true });
    }

    const search = page.getByRole("searchbox", { name: t("Aktør, handling eller mål", "Actor, action or target") });
    const submit = page.getByRole("button", { name: t("Søg", "Search"), exact: true });
    await search.fill("audit-reader");
    await page.getByRole("combobox", { name: t("Resultat", "Result"), exact: true }).selectOption("denied");
    await submit.click();
    await rows.filter({ hasText: "audit-reader" }).waitFor();
    assert.deepEqual(requests.at(-1), { search: "audit-reader", result: "denied", before: "" });
    assert.equal(await rows.count(), 2);

    await search.fill("unknown");
    await submit.click();
    await page.getByRole("status").filter({ hasText: t("Ingen handlinger matcher søgningen.", "No actions match the filters.") }).waitFor();
    assert.deepEqual(errors, []);
    console.log("BBHYPER_AUDIT_BROWSER_OK", language, width);
  } finally {
    await page.close();
  }
}

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.BBHYPER_CHROME, args: ["--no-sandbox"] });
  try {
    await exercise(browser, "da", 1440, ["inventory.read", "tasks.read", "audit.read"]);
    await exercise(browser, "en", 390, ["audit.read"]);
    await exercise(browser, "da", 1440, ["inventory.read", "tasks.read"]);
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
