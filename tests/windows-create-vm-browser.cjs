const assert = require("node:assert/strict");
const { once } = require("node:events");
const { readFile } = require("node:fs/promises");
const { createServer } = require("node:http");
const { extname, resolve, sep } = require("node:path");
const { chromium } = require("playwright-core");

const dist = resolve(process.argv[2] ?? "frontend/dist");
const microsoftMedia = "26100.32230.260111-0550.lt_release_svc_refresh_SERVER_EVAL_x64FRE_en-us.iso";
const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };

async function check(browser, origin, language, width, supported, media, { format, transfer, importModernCPU = false } = {}) {
  const t = (da, en) => language === "da" ? da : en;
  const importing = Boolean(format);
  const ova = format === "ova";
  const diskSource = { name: "WindowsServer2025." + (format ?? "qcow2"), revision: "a".repeat(64), virtualBytes: 64 * 1024 ** 3,
    ...(ova ? { suggested: { diskBus: "sata", modernCPU: true, manifest: true } } : {}) };
  const submitPath = importing ? "/disk-imports" : "/vms";
  const host = { id: "host", name: "Lab host", status: "reachable", datacenterId: "lab", datacenter: "Lab",
    capabilities: { vmCreate: true, isoMedia: [media], qemu: { available: true }, kvmDevice: true,
      ...(supported ? { vmCreateSATA: true, vmModernCPU: true } : {}),
      ...(importing ? { vmDiskImport: true } : {}),
      ...(ova ? { vmPackageImport: true } : {}),
      ...(importModernCPU ? { vmImportModernCPU: true } : {}) } };
  const context = await browser.newContext({ viewport: { width, height: 900 } });
  const unexpected = new Set();
  let created;
  try {
    await context.addInitScript(locale => localStorage.setItem("bbhyper-language", locale), language);
    await context.route(origin + "/**", async route => {
      const { pathname } = new URL(route.request().url());
      if (pathname === "/api/v1/session") return route.fulfill({ json: { csrfToken: "fixture",
        user: { id: "fixture", username: "fixture", permissions: ["inventory.read", "vms.create", "tasks.read", "media.import"] } } });
      if (pathname === "/api/v1/inventory") {
        const resources = created ? [{
          id: created.id, externalId: created.id, hostId: host.id, kind: "vm", name: created.name, status: "stopped",
          ...(supported ? { systemDiskBus: created.diskBus, modernCPU: created.modernCPU } : {}),
        }] : [];
        return route.fulfill({ json: { hosts: [host], resources } });
      }
      if (pathname.startsWith("/api/v1/hosts/host/disk-uploads/")) {
        const req=route.request();
        assert.equal(req.headers()["upload-format"],format);
        if(transfer==="url"){
          assert.deepEqual(req.postDataJSON(),{action:"url",url:"https://example.org/demo.qcow2"});
          return route.fulfill({contentType:"application/x-ndjson",body:JSON.stringify({offset:3,size:3})+"\n"+JSON.stringify({name:diskSource.name})+"\n"});
        }
        if(req.method()==="PUT"){
          assert.equal(req.headers()["upload-offset"],"0");
          assert.equal(req.postDataBuffer().toString(),"abc");
          return route.fulfill({json:{offset:3}});
        }
        assert.deepEqual(req.postDataJSON(),{action:"finish",size:3});
        return route.fulfill({json:{name:diskSource.name}});
      }
      if (pathname === "/api/v1/hosts/host/disk-imports/preview") {
        assert.deepEqual(route.request().postDataJSON(), { name: diskSource.name });
        return route.fulfill({ json: diskSource });
      }
      if (pathname === "/api/v1/hosts/host" + submitPath) {
        assert.equal(route.request().method(), "POST");
        assert.equal(route.request().headers()["x-csrf-token"], "fixture");
        created = route.request().postDataJSON();
        return route.fulfill({ status: 202, json: { id: created.id } });
      }
      if (pathname === "/api/v1/jobs") return route.fulfill({ json: [] });
      if (created && pathname === "/api/v1/jobs/" + created.id) return route.fulfill({ json: {
        id: created.id, hostId: host.id, kind: importing ? "vm.import" : "vm.create", status: "completed", createdAt: new Date().toISOString(),
        request: created, result: { id: created.id, state: "stopped" }, events: [],
      } });
      if (pathname === "/api/v1/identity/access" || pathname === "/api/v1/backup-namespaces")
        return route.fulfill({ json: [] });
      if (pathname === "/api/v1/jobs/running-count")
        return route.fulfill({ json: { running: 0, active: 0 } });
      if (pathname.startsWith("/api/")) {
        unexpected.add(route.request().method() + " " + pathname);
        return route.fulfill({ status: 404, json: { code: "missing_fixture" } });
      }
      const asset = resolve(dist, pathname === "/" ? "index.html" : pathname.slice(1));
      if (!asset.startsWith(dist + sep)) return route.fulfill({ status: 404 });
      try { return await route.fulfill({ body: await readFile(asset), contentType: types[extname(asset)] }); }
      catch { return route.fulfill({ status: 404 }); }
    });

    const page = await context.newPage();
    const errors = [];
    page.on("pageerror", error => errors.push(error.message));
    await page.goto(origin);
    await page.getByRole("button", { name: transfer?"Import VM":t("Opret VM", "Create VM"), exact: true }).click();
    const wizard = page.getByRole("region", { name: transfer?"Import VM":t("Opret virtuel maskine", "Create virtual machine") });
    const steps = wizard.getByRole("list", { name: t("Oprettelsestrin", "Creation steps") });
    await wizard.getByLabel(t("VM-navn", "VM name")).fill("Windows Server 2025");
    if(transfer){
      await steps.getByRole("button",{name:"Disk source"}).click();
      if(transfer==="url"){
        await wizard.getByText("Download from URL",{exact:true}).click();
        await wizard.getByLabel("Direct HTTPS link").fill("https://example.org/demo.qcow2");
      }else await wizard.getByLabel("Choose disk file").setInputFiles({name:"demo.qcow2",mimeType:"application/octet-stream",buffer:Buffer.from("abc")});
      await wizard.getByText("Transfer and check",{exact:true}).click();
      await wizard.getByText(/Verified ·/).first().waitFor({timeout:5000});
    }else if (importing) {
      await steps.getByRole("button", { name: t("Lager", "Storage") }).click();
      await wizard.getByRole("combobox", { name: t("Systemdisk", "System disk"), exact: true }).selectOption("import");
      const sourceLabel = ova ? t("Diskfil eller VM-eksport", "Disk file or VM export") : t("Diskfil på værten", "Disk file on host");
      await wizard.getByLabel(sourceLabel, { exact: true }).fill(diskSource.name);
      await wizard.getByRole("button", { name: t("Kontrollér disk", "Check disk"), exact: true }).click();
      await wizard.getByText(t("Virtuel kapacitet", "Virtual capacity"), { exact: false }).waitFor();
    } else {
      await steps.getByRole("button", { name: t("Installationsmedie", "Installation media") }).click();
      await wizard.locator('select[name="iso"]').selectOption(media);
    }
    await steps.getByRole("button", { name: t("Beregning", "Compute") }).click();
    if (importing) await wizard.getByLabel("RAM (MiB)", { exact: true }).fill("4096");
    else assert.equal(await wizard.getByLabel("RAM (MiB)", { exact: true }).inputValue(), "4096");
    const cpu = wizard.getByLabel(t("CPU til nyere Windows (SSE4.2 og POPCNT)", "CPU for recent Windows releases (SSE4.2 and POPCNT)"));
    if (ova) {
      assert.equal(await cpu.isChecked(), true);
      if (!importModernCPU) await wizard.getByText("Recent Windows releases require a host that can expose SSE4.2 and POPCNT.").waitFor();
    } else if (importing && importModernCPU) {
      assert.equal(await cpu.isChecked(), false);
      await cpu.check();
    } else if (!importing && supported) {
      assert.equal(await cpu.isChecked(), true);
    } else {
      assert.equal(await cpu.count(), 0);
    }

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

    const review = steps.getByRole("button", { name: t("Gennemgang", "Review") });
    const submit = wizard.getByRole("button", { name: importing ? t("Importér VM", "Import VM") : t("Opret VM", "Create VM"), exact: true });
    await review.click();
    if (ova && !importModernCPU) {
      await submit.click();
      await wizard.getByText("This host cannot expose SSE4.2 and POPCNT to the VM.", { exact: true }).waitFor();
      assert.equal(created, undefined);
      await steps.getByRole("button", { name: t("Beregning", "Compute") }).click();
      await cpu.uncheck();
      await review.click();
    }
    await Promise.all([
      page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith(submitPath)),
      submit.click(),
    ]);
    const expectModernCPU = importing ? importModernCPU : supported;
    assert.equal(created.diskBus, supported || importing ? "sata" : undefined);
    assert.equal(created.modernCPU, expectModernCPU ? true : undefined);
    if (importing) {
      assert.deepEqual(created.source, diskSource);
      assert.equal(created.iso, undefined);
    } else {
      assert.equal(created.diskGiB, 64);
      assert.equal(created.iso, media);
    }

    await page.reload();
    await page.getByRole("button", { name: created.name, exact: true }).first().click();
    const vm = page.getByRole("dialog", { name: created.name });
    await vm.getByRole("tab", { name: t("Indstillinger", "Settings"), exact: true }).click();
    const hardware = vm.locator(".vm-settings-section").filter({ has: page.getByRole("heading", {
      name: t("Virtualisering og firmware", "Virtualization and firmware"), exact: true,
    }) });
    const setting = label => hardware.locator("dl > div").filter({ has: page.getByText(label, { exact: true }) }).locator("dd");
    const diskValue = supported ? "SATA" : t("Ukendt", "Unknown");
    const cpuValue = expectModernCPU ? t("Windows-kompatibel (SSE4.2 og POPCNT)", "Windows-compatible (SSE4.2 and POPCNT)") : t("Ukendt", "Unknown");
    assert.equal(await setting(t("Systemdiskens controller", "System disk controller")).textContent(), diskValue);
    assert.equal(await setting(t("CPU-model", "CPU model")).textContent(), cpuValue);
    assert.deepEqual(errors, []);
    assert.deepEqual([...unexpected], [], "Missing Windows wizard API fixtures");
    const marker = ova ? "WINDOWS_OVA_CPU_OK" : importing ? "WINDOWS_DISK_IMPORT_CPU_OK" : "WINDOWS_WIZARD_SATA_AND_CPU_OK";
    console.log(marker, language, width, expectModernCPU);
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
        check(browser, origin, "da", 1440, true, microsoftMedia, { format: "qcow2", importModernCPU: true }),
        ...["url","local"].map(transfer=>check(browser,origin,"en",390,true,microsoftMedia,{format:"qcow2",transfer})),
        check(browser, origin, "en", 390, true, microsoftMedia, { format: "qcow2" }),
        check(browser, origin, "da", 1440, true, microsoftMedia, { format: "ova", importModernCPU: true }),
        check(browser, origin, "en", 390, true, microsoftMedia, { format: "ova" }),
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
