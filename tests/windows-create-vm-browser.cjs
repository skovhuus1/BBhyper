const assert = require("node:assert/strict");
const { once } = require("node:events");
const { readFile } = require("node:fs/promises");
const { createServer } = require("node:http");
const { extname, resolve, sep } = require("node:path");
const { chromium } = require("playwright-core");

const dist = resolve(process.argv[2] ?? "frontend/dist");
const microsoftMedia = "26100.32230.260111-0550.lt_release_svc_refresh_SERVER_EVAL_x64FRE_en-us.iso";
const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };

async function check(browser, origin, language, width, supported, media) {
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
      if (pathname === "/api/v1/inventory") {
        const resources = created ? [{
          id: created.id, externalId: created.id, hostId: host.id, kind: "vm", name: created.name, status: "stopped",
          ...(supported ? { systemDiskBus: created.diskBus, modernCPU: created.modernCPU } : {}),
        }] : [];
        return route.fulfill({ json: { hosts: [host], resources } });
      }
      if (pathname === "/api/v1/hosts/host/vms") {
        assert.equal(route.request().method(), "POST");
        assert.equal(route.request().headers()["x-csrf-token"], "fixture");
        created = route.request().postDataJSON();
        return route.fulfill({ status: 202, json: { id: created.id } });
      }
      if (pathname === "/api/v1/jobs") return route.fulfill({ json: [] });
      if (created && pathname === "/api/v1/jobs/" + created.id) return route.fulfill({ json: {
        id: created.id, hostId: host.id, kind: "vm.create", status: "completed", createdAt: new Date().toISOString(),
        request: created, result: { id: created.id, state: "stopped" }, events: [],
      } });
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

    await page.reload();
    await page.getByRole("button", { name: created.name, exact: true }).first().click();
    const vm = page.getByRole("dialog", { name: created.name });
    await vm.getByRole("tab", { name: t("Indstillinger", "Settings"), exact: true }).click();
    const hardware = vm.locator(".vm-settings-section").filter({ has: page.getByRole("heading", {
      name: t("Virtualisering og firmware", "Virtualization and firmware"), exact: true,
    }) });
    const setting = label => hardware.locator("dl > div").filter({ has: page.getByText(label, { exact: true }) }).locator("dd");
    const diskValue = supported ? "SATA" : t("Ukendt", "Unknown");
    const cpuValue = supported ? t("Windows-kompatibel (SSE4.2 og POPCNT)", "Windows-compatible (SSE4.2 and POPCNT)") : t("Ukendt", "Unknown");
    assert.equal(await setting(t("Systemdiskens controller", "System disk controller")).textContent(), diskValue);
    assert.equal(await setting(t("CPU-model", "CPU model")).textContent(), cpuValue);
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
      await Promise.all([
        check(browser, origin, "da", 1440, true, microsoftMedia),
        check(browser, origin, "en", 390, true, "WindowsServer2025.iso"),
        check(browser, origin, "en", 1440, false, "Windows-Server-2025-Evaluation-en-us.iso"),
      ]);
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
