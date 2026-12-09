const assert = require("node:assert/strict");
const { once } = require("node:events");
const { readFile } = require("node:fs/promises");
const { createServer } = require("node:http");
const { extname, resolve, sep } = require("node:path");
const { chromium } = require("playwright-core");

const dist = resolve(process.argv[2] ?? "frontend/dist");
const media = "Windows-Server-2025-Evaluation-en-us.iso";
const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };

async function check(browser, origin, language, width, supported) {
  const t = (da, en) => language === "da" ? da : en;
  const host = { id: "host", name: "Lab host", status: "reachable", datacenterId: "lab", datacenter: "Lab",
    capabilities: { vmCreate: true, isoMedia: [media], qemu: { available: true }, kvmDevice: true,
      ...(supported ? { vmCreateSATA: true, vmModernCPU: true } : {}) } };
  const context = await browser.newContext({ viewport: { width, height: 900 } });
  let created;
  try {
    await context.addInitScript(locale => localStorage.setItem("bbhyper-language", locale), language);
    await context.route(origin + "/**", async route => {
      const { pathname } = new URL(route.request().url());
      if (pathname === "/api/v1/session") return route.fulfill({ json: { csrfToken: "fixture",
        user: { id: "fixture", username: "fixture", permissions: ["inventory.read", "vms.create", "tasks.read"] } } });
      if (pathname === "/api/v1/inventory") return route.fulfill({ json: { hosts: [host], resources: [] } });
      if (pathname === "/api/v1/hosts/host/vms") {
        assert.equal(route.request().method(), "POST");
        assert.equal(route.request().headers()["x-csrf-token"], "fixture");
        created = route.request().postDataJSON();
        return route.fulfill({ status: 202, json: { id: created.id } });
      }
      if (pathname === "/api/v1/jobs") return route.fulfill({ json: [] });
      if (pathname.startsWith("/api/")) return route.fulfill({ json: {} });
      const asset = resolve(dist, pathname === "/" ? "index.html" : pathname.slice(1));
      if (!asset.startsWith(dist + sep)) return route.fulfill({ status: 404 });
      try { return await route.fulfill({ body: await readFile(asset), contentType: types[extname(asset)] }); }
      catch { return route.fulfill({ status: 404 }); }
    });

    const page = await context.newPage();
    const errors = [];
    page.on("pageerror", error => errors.push(error.message));
    await page.goto(origin);
    await page.getByRole("button", { name: t("Opret VM", "Create VM"), exact: true }).click();
    const wizard = page.getByRole("region", { name: t("Opret virtuel maskine", "Create virtual machine") });
    const steps = wizard.getByRole("list", { name: t("Oprettelsestrin", "Creation steps") });
    await wizard.getByLabel(t("VM-navn", "VM name")).fill("Windows Server 2025");
    await steps.getByRole("button", { name: t("Installationsmedie", "Installation media") }).click();
    await wizard.locator('select[name="iso"]').selectOption(media);
    await steps.getByRole("button", { name: t("Beregning", "Compute") }).click();
    assert.equal(await wizard.getByLabel("RAM (MiB)", { exact: true }).inputValue(), "4096");
    const cpu = wizard.getByLabel(t("CPU til nyere Windows (SSE4.2 og POPCNT)", "CPU for recent Windows releases (SSE4.2 and POPCNT)"));
    if (supported) assert.equal(await cpu.isChecked(), true);
    else assert.equal(await cpu.count(), 0);

    await steps.getByRole("button", { name: t("Lager", "Storage") }).click();
    const disk = wizard.getByRole("combobox", { name: t("Diskcontroller", "Disk controller"), exact: true });
    if (supported) {
      assert.equal(await disk.inputValue(), "sata");
      await disk.selectOption("virtio");
      assert.equal(await disk.inputValue(), "virtio");
      await disk.selectOption("sata");
    } else {
      assert.equal(await disk.count(), 0);
      await wizard.getByText("Update the host to select SATA for Windows Setup.").waitFor();
    }

    await steps.getByRole("button", { name: t("Gennemgang", "Review") }).click();
    await Promise.all([
      page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/vms")),
      wizard.getByRole("button", { name: t("Opret VM", "Create VM"), exact: true }).click(),
    ]);
    assert.equal(created.diskBus, supported ? "sata" : undefined);
    assert.equal(created.modernCPU, supported ? true : undefined);
    assert.equal(created.diskGiB, 64);
    assert.equal(created.iso, media);
    assert.deepEqual(errors, []);
    console.log("WINDOWS_WIZARD_SATA_AND_CPU_OK", language, width, supported);
  } finally {
    await context.close();
  }
}

(async () => {
  const server = createServer((_request, response) => response.writeHead(404).end());
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  try {
    const origin = "http://127.0.0.1:" + server.address().port;
    const browser = await chromium.launch({ executablePath: process.env.BBHYPER_CHROME, args: ["--no-sandbox"] });
    try {
      await Promise.all([check(browser, origin, "da", 1440, true), check(browser, origin, "en", 390, true),
        check(browser, origin, "en", 1440, false)]);
    } finally {
      await browser.close();
    }
  } finally {
    server.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
