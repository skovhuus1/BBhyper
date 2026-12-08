const assert = require("node:assert/strict");
const { readFile } = require("node:fs/promises");
const { extname, resolve } = require("node:path");
const { chromium } = require("playwright-core");

const origin = "http://127.0.0.1:19091";
const dist = resolve(process.argv[2] ?? "frontend/dist");
const mime = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };
const endpoint = host => "/api/v1/hosts/" + host + "/quorum-recovery";
const observedHost = "quorum-host";
const writerHost = "writer-host";
const offlineHost = "offline-host";
const clusterId = "00000000-0000-4000-8000-000000000001";
const vmId = "00000000-0000-4000-8000-000000000002";
const blockedId = "00000000-0000-4000-8000-000000000003";
const hosts = [
  { id: observedHost, name: "Quorum A", status: "reachable" },
  { id: writerHost, name: "Writer B", status: "reachable" },
  { id: offlineHost, name: "Offline C", status: "unreachable" },
].map(host => ({ ...host, datacenter: "Lab", datacenterId: "lab", capabilities: {} }));

async function exercise(browser, locale, width, authorized) {
  const t = (da, en) => locale === "da" ? da : en;
  const context = await browser.newContext({ viewport: { width, height: 900 } });
  try {
    await context.addInitScript(language => localStorage.setItem("bbhyper-language", language), locale);
    const page = await context.newPage();
    const errors = [];
    const calls = [];
    let verified = false;
    page.on("pageerror", error => errors.push(error.message));
    await context.route(origin + "/**", async route => {
      const request = route.request();
      const path = new URL(request.url()).pathname;
      const reply = (json, status = 200) => route.fulfill({ json, status });
      if (path === "/api/v1/session") return reply({ csrfToken: "fixture", user: {
        username: "test",
        permissions: authorized ? ["inventory.read", "clusters.quorum.manage"] : ["inventory.read"],
      } });
      if (path === "/api/v1/inventory") return reply({ hosts, resources: [] });
      if (path.startsWith("/api/v1/hosts/") && path.includes("quorum-recovery")) {
        calls.push({ path, method: request.method(), csrf: request.headers()["x-csrf-token"], body: request.postDataJSON() });
        if (path === endpoint(observedHost)) {
          return reply({ state: "recovering", clusterId, total: 3, verified: verified ? 1 : 0, staged: 0, unlisted: 1, vms: [
            { vmId, name: "Database", state: verified ? "verified" : "awaiting-verification",
              ownerHostId: writerHost, ownerName: "Writer B", canVerify: true,
              verifiedAt: verified ? "2026-12-07T10:00:00Z" : undefined },
            { vmId: blockedId, name: "Archive", state: "awaiting-verification", canVerify: false },
          ] });
        }
        if (path === endpoint(writerHost) + "/verify") {
          if (calls.filter(call => call.method === "POST").length === 1) {
            return reply({ code: "quorum_recovery_writer_changed" }, 409);
          }
          verified = true;
          return reply({ clusterId, vmId, verifiedAt: "2026-12-07T10:00:00Z" });
        }
        return reply({ code: "unexpected_recovery_request" }, 500);
      }
      if (path.startsWith("/api/")) return reply([]);
      const file = path === "/" ? "index.html" : path.slice(1);
      try { return await route.fulfill({ body: await readFile(resolve(dist, file)), contentType: mime[extname(file)] }); }
      catch { return route.fulfill({ status: 404 }); }
    });
    await page.goto(origin);
    if (width <= 832) await page.getByRole("button", { name: t("Navigation", "Navigation"), exact: true }).press("Enter");
    const nav = page.getByRole("navigation", { name: t("Arbejdsområder", "Workspaces") });
    await nav.waitFor();
    const recovery = nav.getByRole("button", { name: t("Gendannelsescenter", "Recovery Center"), exact: true });
    if (!authorized) {
      assert.equal(await nav.getByRole("button", { name: t("Gendannelsescenter", "Recovery Center"), exact: true, includeHidden: true }).count(), 0);
      assert.deepEqual(calls, []);
      assert.deepEqual(errors, []);
      return;
    }
    await nav.locator("summary").filter({ hasText: t("Drift", "Operations") }).press("Enter");
    await recovery.press("Enter");
    await page.getByRole("heading", { name: t("Gendannelsescenter", "Recovery Center"), exact: true }).waitFor();
    await page.getByText("0 / 3 " + t("VM’er verificeret", "VMs verified"), { exact: true }).waitFor();
    await page.getByText(t("1 VM’er uden registrering", "1 VMs absent from"), { exact: false }).waitFor();
    await page.getByText(t("Afventer værten", "Waiting for host"), { exact: true }).waitFor();

    const verify = page.getByRole("button", { name: t("Kontrollér Database", "Verify Database"), exact: true });
    await verify.press("Enter");
    await page.getByRole("alert").getByText(t("VM’ens ejerskab er ændret", "The VM ownership changed"), { exact: false }).waitFor();
    await page.getByRole("button", { name: t("Opdatér status", "Refresh status"), exact: true }).press("Enter");
    await verify.press("Enter");
    await page.getByText("1 / 3 " + t("VM’er verificeret", "VMs verified"), { exact: true }).waitFor();
    await page.getByText(t("Kontrol gemt for", "Verification saved for") + " Database", { exact: true }).waitFor();
    assert.deepEqual(calls.filter(call => call.method === "POST"), Array.from({ length: 2 }, () => ({
      path: endpoint(writerHost) + "/verify", method: "POST", csrf: "fixture", body: { clusterId, vmId },
    })));
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), true);

    await page.getByLabel(t("Aflæs fra vært", "Observe from host"), { exact: true }).selectOption(offlineHost);
    await page.getByText(t("Værten er utilgængelig. Vælg en anden vært.", "This host is unreachable. Select another host."), { exact: true }).waitFor();
    assert.equal(await verify.count(), 0);
    assert.ok(!calls.some(call => call.path.includes(offlineHost)));
    assert.deepEqual(errors, []);
    console.log("BBHYPER_QUORUM_RECOVERY_BROWSER_OK", locale, width);
  } finally {
    await context.close();
  }
}

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.BBHYPER_CHROME, args: ["--no-sandbox"] });
  try {
    await Promise.all([exercise(browser, "da", 1440, true), exercise(browser, "en", 390, true), exercise(browser, "en", 1280, false)]);
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
