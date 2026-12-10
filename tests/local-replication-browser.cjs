const assert = require("node:assert/strict");
const { once } = require("node:events");
const { readFile } = require("node:fs/promises");
const { createServer } = require("node:http");
const { extname, resolve } = require("node:path");
const { chromium } = require("playwright-core");

const dist = resolve(process.argv[2] ?? "frontend/dist");
const zfsHost = { id: "host", name: "OpenZFS host", status: "reachable", datacenterId: "lab", datacenter: "Lab",
  capabilities: { vmLocalReplication: true, zfs: { state: "available", datasets: true, pools: [
    { guid: "1", name: "Source pool", health: "ONLINE", vmVolumeAvailableBytes: 2 ** 32 },
    { guid: "2", name: "Replica pool", health: "ONLINE", vmVolumeAvailableBytes: 2 ** 32 },
  ] } } };
const zfsVM = { id: "guest", externalId: "vm", hostId: zfsHost.id, kind: "vm", status: "stopped",
  name: "Replica fixture", configurationRevision: "a".repeat(64), systemDiskZfsPoolGuid: "1", totalDisk: 2 ** 30 };
const historyPath = "/api/v1/hosts/host/vms/vm/local-replications";
const planPath = "/api/v1/hosts/host/vms/vm/local-replication-plans";

async function check(browser, origin, locale, width, { permitted = true, qcow2 = false, running = false, live = false } = {}) {
  const context = await browser.newContext({ viewport: { width, height: 900 } });
  const page = await context.newPage();
  const t = (da, en) => locale === "da" ? da : en;
  const requests = [];
  const planRequests = [];
  const host = qcow2 ? { ...zfsHost, capabilities: { vmQcow2Replication: true, vmLiveQcow2Replication: live, vmDataStores: [
    { id: "1", name: "System datastore", capacityBytes: 2 ** 32, freeBytes: 2 ** 31 },
    { id: "2", name: "Replica datastore", capacityBytes: 2 ** 32, freeBytes: 2 ** 31 },
    { id: "3", name: "Data disk datastore", capacityBytes: 2 ** 32, freeBytes: 2 ** 31 },
    { id: "4", name: "Full datastore", capacityBytes: 2 ** 32, freeBytes: 0 },
  ] } } : zfsHost;
  const vm = qcow2 ? { ...zfsVM, systemDiskZfsPoolGuid: undefined, systemDiskStorageId: "1",
    status: running ? "running" : "stopped", qcow2LiveEligible: live,
    dataDisks: [{ id: "data", slot: 1, sizeGiB: 1, storageId: "3" }] } : zfsVM;
  const waiting = running && !live;
  let history = [];
  let plans = [];
  try {
    await page.addInitScript(locale => localStorage.setItem("bbhyper-language", locale), locale);
    await context.route(origin + "/api/v1/**", async route => {
      const request = route.request();
      const path = new URL(request.url()).pathname;
      const json = (value, status = 200) => route.fulfill({ json: value, status });
      if (path === "/api/v1/session") return json({ csrfToken: "fixture", user: { username: "qa",
        permissions: ["inventory.read", ...(permitted ? ["vms.storage.replicate"] : [])] } });
      if (path === "/api/v1/inventory") return json({ hosts: [host], resources: [vm] });
      if (path === planPath && request.method() === "GET") return json(plans);
      if (path === planPath + "/2" && request.method() === "PUT") {
        const body = request.postDataJSON();
        planRequests.push(body);
        plans = [{ ...body, revision: "saved-revision-" + planRequests.length, id: "fixture-plan",
          ...(qcow2 ? { destinationStoreId: "2" } : { destinationPoolGuid: "2" }),
          nextRunAt: "2026-12-10T09:00:00Z", availableAt: "2026-12-10T08:00:00Z",
          ...(waiting ? { lastOutcome: "vm_replication_requires_stopped" } :
            { lastSnapshotAt: "2026-12-10T08:00:00Z", actualRpoSeconds: 3661, rpoTargetMet: false }) }];
        return json(plans[0]);
      }
      if (path === historyPath && request.method() === "GET") return json(history);
      if (path === historyPath && request.method() === "POST") {
        const body = request.postDataJSON();
        requests.push(body);
        if (requests.length === 1) return json({ code: "request_failed" }, 503);
        history = [{ id: body.id, hostId: host.id, kind: "vm.storage.replicate", status: "completed",
          request: { ...body, vmId: vm.externalId, sourcePoolGuid: vm.systemDiskZfsPoolGuid, replicaId: body.id },
          result: { capturedAt: "2026-12-10T08:00:00Z", ...(qcow2 ?
            { destinationStoreId: "2", chunkWrittenBytes: 20528, fullDisks: 2, incrementalDisks: 0, live: body.live } :
            { streamBytes: 20528, incremental: false }) } }];
        return json(history[0], 202);
      }
      return json([]);
    });
    await page.goto(origin);
    await page.getByRole("button", { name: vm.name, exact: true }).filter({ visible: true }).first().click();
    const dialog = page.getByRole("dialog").filter({ hasText: vm.name });
    await dialog.getByRole("tab", { name: t("Lager", "Storage"), exact: true }).click();
    const section = dialog.getByRole("region", { name: t("Lokal replikering", "Local replication"), exact: true });
    if (!permitted) {
      assert.equal(await section.count(), 0);
      assert.equal(requests.length, 0);
      return;
    }
    const target = section.getByRole("combobox", { name: qcow2 ? t("Mållager", "Destination datastore") : t("Målpulje", "Destination pool") });
    assert.equal(await target.locator("option[value='1']").count(), 0);
    await target.selectOption("2");
    const submit = section.getByRole("button", { name: live && running ?
      t("Replikér under drift", "Replicate while running") : qcow2 ?
      t("Replikér VM-diske", "Replicate VM disks") : t("Replikér systemdisk", "Replicate system disk") });
    if (qcow2) {
      assert.equal(await target.locator("option[value='3']").count(), 0);
      assert.equal(await target.locator("option[value='4']").evaluate(option => option.disabled), true);
    }
    if (waiting) {
      await section.getByText(t("Luk VM’en ned før replikering.", "Shut down the VM before replicating."), { exact: true }).waitFor();
      assert.equal(await submit.isDisabled(), true);
      assert.equal(requests.length, 0);
    } else {
      await submit.click();
      await section.getByRole("button", { name: t("Send samme opgave igen", "Resend the same job") }).click();
      await section.getByText(t("Fuldført", "Completed"), { exact: true }).waitFor();
      if (live && running) await section.getByText(t("Under drift", "Live"), { exact: true }).waitFor();
      await section.getByText(new Intl.NumberFormat(t("da-DK", "en-GB")).format(20528) + " B", { exact: true }).waitFor();
      await section.getByRole("checkbox", { name: t("Start en ny fuld replika", "Start a new full replica") }).check();
      assert.equal(requests.length, 2);
      assert.deepEqual(requests[0], requests[1]);
      assert.equal(qcow2 ? requests[0].destinationStoreId : requests[0].destinationPoolGuid, "2");
      assert.equal(requests[0].live, live && running ? true : undefined);
      assert.equal(requests[0].revision, vm.configurationRevision);
      assert.equal(await section.evaluate(element => element.scrollWidth <= element.clientWidth + 2), true);
    }
    const planner = section.getByRole("region", { name: t("Planlagt replikering", "Scheduled replication"), exact: true });
    await planner.getByRole("button", { name: t("Planlæg replikering", "Schedule replication") }).click();
    const planDestination = planner.getByRole("combobox", { name: qcow2 ? t("Planens mållager", "Plan destination datastore") :
      t("Planens målpulje", "Plan destination pool") });
    await planDestination.selectOption("2");
    if (qcow2) assert.equal(await planDestination.locator("option[value='3']").count(), 0);
    await planner.getByRole("spinbutton", { name: t("Interval (minutter)", "Interval (minutes)") }).fill("30");
    await planner.getByRole("spinbutton", { name: t("RPO-mål (minutter)", "RPO target (minutes)") }).fill("60");
    const allowLive = planner.getByRole("checkbox", { name: t("Tillad replikering under drift", "Allow replication while running") });
    if (live) await allowLive.check();
    else assert.equal(await allowLive.count(), 0);
    await planner.getByRole("button", { name: t("Gem plan", "Save plan") }).click();
    if (waiting) {
      await planner.getByText(t("Afventer nedlukning af VM’en", "Waiting for the VM to shut down"), { exact: true }).waitFor();
      await planner.getByText(t("Intet bekræftet replikapunkt", "No confirmed replica point"), { exact: true }).waitFor();
    } else {
      await planner.getByText(t("Målet overskredet", "Target exceeded"), { exact: false }).waitFor();
    }
    await planner.getByRole("button", { name: t("Redigér plan", "Edit plan") }).click();
    if (live) assert.equal(await allowLive.isChecked(), true);
    await planner.getByRole("checkbox", { name: t("Aktiv plan", "Active plan") }).uncheck();
    await planner.getByRole("button", { name: t("Gem plan", "Save plan") }).click();
    await planner.getByText(t("På pause", "Paused"), { exact: true }).waitFor();
    const settings = { intervalMinutes: 30, rpoMinutes: 60, ...(live ? { allowLive: true } : {}) };
    assert.deepEqual(planRequests, [
      { ...settings, enabled: true },
      { ...settings, revision: "saved-revision-1", enabled: false },
    ]);
    assert.equal(await section.evaluate(element => element.scrollWidth <= element.clientWidth + 2), true);
  } finally {
    await context.close();
  }
}

async function main() {
  const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };
  const server = createServer(async (request, response) => {
    try {
      const path = new URL(request.url, "http://127.0.0.1").pathname;
      const file = path.startsWith("/assets/") ? path.slice(1) : "index.html";
      response.setHeader("Content-Type", types[extname(file)] ?? "application/octet-stream");
      response.end(await readFile(resolve(dist, file)));
    } catch {
      response.writeHead(404).end();
    }
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  try {
    const browser = await chromium.launch({ executablePath: process.argv[3] ?? process.env.BBHYPER_CHROME, args: ["--no-sandbox"] });
    try {
      const origin = "http://127.0.0.1:" + server.address().port;
      await check(browser, origin, "da", 1440);
      await check(browser, origin, "en", 390);
      await check(browser, origin, "da", 1440, { permitted: false });
      await check(browser, origin, "da", 1440, { qcow2: true });
      await check(browser, origin, "en", 390, { qcow2: true });
      await check(browser, origin, "en", 390, { qcow2: true, running: true });
      await check(browser, origin, "da", 1440, { qcow2: true, running: true, live: true });
      await check(browser, origin, "en", 390, { qcow2: true, running: true, live: true });
      console.log("Local replication browser passed for OpenZFS and stopped/live QCOW2 on Danish desktop and English mobile.");
    } finally { await browser.close(); }
  } finally { server.close(); }
}

main().catch(error => { console.error(error); process.exitCode = 1; });
