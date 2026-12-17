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
const host = { id: "host", name: "Lab host", capabilities: { zfs: { state: "available", pools: [{
  name: "mirror", guid: "18446744073709551615", health: "ONLINE", sizeBytes: 120 * 2 ** 30,
  vmVolumeCapacityBytes: 80 * 2 ** 30, vmVolumeAvailableBytes: 10 * 2 ** 30, backingDisks: ["/dev/vdc", "/dev/vdd"],
}] }, vmFileStorageMove: true, vmBackupTracking: true,
vmHostStorage: { capacityBytes: 30 * 2 ** 30, usedBytes: 14 * 2 ** 30, freeBytes: 15 * 2 ** 30 },
vmDataStores: [
  { id: "ssd-placement", name: "vm-ssd", capacityBytes: 100 * 2 ** 30, freeBytes: 55 * 2 ** 30 },
  { id: "different-placement", name: "vm-ssd", capacityBytes: 90 * 2 ** 30, freeBytes: 50 * 2 ** 30 },
] }, status: "reachable", lastContact: new Date().toISOString(), datacenterId: "lab", datacenter: "Lab",
  clusterId: "production", cluster: "Production" };
const other = { ...host, id: "other", name: "Recovery host", capabilities: {}, datacenterId: "remote", datacenter: "Remote",
  clusterId: "recovery", cluster: "Recovery" };
const standalone = { ...host, id: "standalone", name: "Standalone host", capabilities: {}, clusterId: null, cluster: null };
const resources = [
  { id: "host-metrics", hostId: host.id, kind: "host", name: host.name, status: "reachable", totalMemory: 8 * 2 ** 30 },
  { id: "vm-metrics", externalId: "guest-1", hostId: host.id, kind: "vm", name: "Guest 1", status: "running",
    configurationRevision: "disk-test", systemDiskZfsPoolGuid: "18446744073709551615", totalDisk: 20 * 2 ** 30,
    systemDiskSnapshots: { snapshots: 2, withClones: 1, withHolds: 1, bookmarks: 1 }, dataDisks: [
      { id: "disk-ssd", slot: 1, sizeGiB: 116, allocatedBytes: 1.5 * 2 ** 30, attached: true, storageId: "ssd-placement",
        snapshotDependencies: { snapshots: 0 },
        backing: { device: "/dev/vdb1", disks: ["/dev/vdb"] } },
      { id: "other-disk", slot: 2, sizeGiB: 16, attached: true, storageId: "different-placement", snapshotDependencies: { snapshots: 2 } },
      { id: "host-disk", slot: 3, sizeGiB: 8, allocatedBytes: 1 * 2 ** 30, attached: true },
      { id: "absent-disk", slot: 4, sizeGiB: 8, storageId: "missing-placement" },
    ] },
  { id: "other-metrics", hostId: other.id, kind: "host", name: other.name, status: "reachable" },
  { id: "standalone-metrics", hostId: standalone.id, kind: "host", name: standalone.name, status: "reachable" },
  { id: "storage-metrics", hostId: host.id, kind: "storage", name: "vm-ssd", status: "available", totalDisk: 100 * 2 ** 30,
    diskBytes: 40 * 2 ** 30, storageFreeBytes: 55 * 2 ** 30, storageFilesystem: "ext4", storageVMStoreId: "ssd-placement",
    storageBacking: { device: "/dev/vdb1", disks: ["/dev/vdb"] } },
  { id: "different-storage", hostId: host.id, kind: "storage", name: "vm-ssd", status: "available", totalDisk: 90 * 2 ** 30,
    diskBytes: 40 * 2 ** 30, storageFreeBytes: 50 * 2 ** 30, storageFilesystem: "xfs", storageVMStoreId: "different-placement",
    storageBacking: { device: "/dev/vde", disks: ["/dev/vde"] } },
];

function history(id, stale, period) {
  if (id === "storage-metrics") {
    const bucketSeconds = period === "10m" ? 30 : 60;
    const buckets = period === "10m" ? 20 : 60;
    const start = Date.parse(to) - buckets * bucketSeconds * 1000;
    return {
      from: new Date(start).toISOString(), to, bucketSeconds, retentionDays: 30, lastSampleAt: to, stale: false,
      points: Array.from({ length: buckets + 1 }, (_, index) => {
        const activity = index === buckets ? 1 : .65 + Math.sin(index * 2) * .35;
        return { at: new Date(start + index * bucketSeconds * 1000).toISOString(),
          diskReadIOPS: 8 * activity, diskWriteIOPS: 4 * activity, diskReadBytesPerSecond: Math.round(1048576 * activity),
          diskWriteBytesPerSecond: Math.round(524288 * activity), diskReadLatencyMs: 2 * activity,
          diskWriteLatencyMs: 3 * activity, diskBusyPercent: 14 * activity, diskQueueDepth: 1.5 * activity };
      }),
    };
  }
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
  let canResetTracking = false;
  const resetDisks = [];
  const cbtVM = { id: "cbt-vm", externalId: "cbt-guest", hostId: host.id, kind: "vm", name: "CBT guest", status: "stopped",
    configurationRevision: "cbt-config", totalDisk: 4 * 2 ** 30, dataDisks: [{ id: "cbt-data", slot: 1, sizeGiB: 8, disconnected: true }] };
  const trackingReport = () => ({
    vmId: cbtVM.externalId, configurationRevision: cbtVM.configurationRevision,
    ...(resetDisks.includes("system") ? { state: "unconfigured" } : { state: "tracking", resetRevision: "bitmap-reset" }),
    dataDisks: [resetDisks.includes("cbt-data") ? { diskId: "cbt-data", state: "unconfigured" } :
      { diskId: "cbt-data", state: "tracking", resetRevision: "data-bitmap-reset" }],
  });
  const calls = [];
  const errors = [];
  try {
    await context.addInitScript(locale => localStorage.setItem("bbhyper-language", locale), language);
    await context.route(origin + "/**", async route => {
      const { pathname, searchParams } = new URL(route.request().url());
      const reply = json => route.fulfill({ json });
      if (pathname === "/api/v1/session") return reply({ csrfToken: "fixture",
        user: { id: "reader", username: "reader", permissions: ["inventory.read", "metrics.read", "vms.storage.live_move",
          ...(canResetTracking ? ["backups.create"] : [])] } });
      if (pathname === "/api/v1/inventory") return reply({ hosts: [host, other, standalone],
        resources: canResetTracking ? [...resources, cbtVM] : resources });
      if (pathname === "/api/v1/hosts/host/vms/guest-1/backup-tracking") return reply({
        vmId: "guest-1", state: "unsupported", configurationRevision: "disk-test",
        dataDisks: resources[1].dataDisks.filter(disk => disk.id !== "absent-disk").map(disk => ({ diskId: disk.id, state: "full_copy" })),
      });
      const trackingURL = "/api/v1/hosts/host/vms/cbt-guest/backup-tracking";
      if (pathname === trackingURL + "/reset") {
        assert.equal(route.request().method(), "POST");
        assert.equal(route.request().headers()["x-csrf-token"], "fixture");
        const request = route.request().postDataJSON();
        if (request.diskId) {
          assert.deepEqual(request, { diskId: "cbt-data", revision: "data-bitmap-reset", confirmed: true });
        } else {
          assert.deepEqual(request, { revision: "bitmap-reset", confirmed: true });
        }
        resetDisks.push(request.diskId || "system");
        return reply(trackingReport());
      }
      if (pathname === trackingURL) return reply(trackingReport());
      const metrics = pathname.match(/^\/api\/v1\/inventory\/([^/]+)\/metrics$/);
      if (metrics) {
        calls.push([metrics[1], searchParams.get("period")]);
        return reply(history(metrics[1], stale, searchParams.get("period")));
      }
      if (pathname === "/api/v1/hosts/host/storage/zfs/18446744073709551615/metrics") {
        const period = searchParams.get("period");
        calls.push(["zfs-mirror", period]);
        const fixture = history("storage-metrics", false, period);
        fixture.points = fixture.points.map(({ diskBusyPercent, diskQueueDepth, ...point }) =>
          ({ ...point, poolPendingIO: 3, poolActiveIO: 7 }));
        return reply(fixture);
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

    const storagePage = menu.getByRole("button", { name: t("Lager", "Storage"), exact: true });
    async function openStorage() {
      if (width < 700) await page.getByRole("button", { name: "Navigation", exact: true }).click();
      if (!await storagePage.isVisible()) await menu.locator("summary").filter({ hasText: t("Infrastruktur", "Infrastructure") }).click();
      await storagePage.click();
    }
    await openStorage();
    const card=workspace.locator(".studio-explorer").filter({hasText:t("Lagerkort","Storage map")}).first();
    await card.locator("summary").click();
    await card.locator("input[type=search]").fill("vm-ssd");
    assert.equal(await card.locator(".studio-choices button").count(),2);
    await card.locator(".studio-choices button").last().click();
    assert.equal(await card.locator(".studio-choices button").last().getAttribute("aria-pressed"),"true");
    await card.locator("summary").click();
    const storageRow = workspace.getByRole("row").filter({ has: page.getByRole("rowheader", { name: "vm-ssd" }), hasText: "/dev/vdb" });
    await storageRow.getByText("55 GiB", { exact: true }).waitFor();
    await storageRow.getByText("/dev/vdb", { exact: true }).waitFor();
    const performance = storageRow.getByRole("button", { name: t("Ydeevne for vm-ssd", "Performance for vm-ssd") });
    await performance.click();
    const dialog = page.getByRole("dialog");
    await dialog.getByText("/dev/vdb1", { exact: true }).waitFor();
    const queue = dialog.getByRole("figure", { name: t("Gennemsnitlig kødybde", "Average queue depth") });
    await queue.getByText(t("1,5", "1.5"), { exact: true }).first().waitFor();
    assert.equal(await dialog.locator("canvas").count(), 5);
    assert.equal(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth + 1), true);
    assert.equal(await queue.evaluate(figure => {
      const axis = figure.querySelector(".metric-scale").getBoundingClientRect();
      const plot = figure.querySelector("canvas").getBoundingClientRect();
      return axis.right <= plot.left + 1 && Math.abs(axis.top - plot.top) <= 1 && Math.abs(axis.height - plot.height) <= 1;
    }), true);
    if (process.env.BBHYPER_MONITORING_CAPTURE) {
      await dialog.screenshot({ path: resolve(process.env.BBHYPER_MONITORING_CAPTURE, `datastore-metrics-${width}.png`) });
    }
    assert.ok(calls.some(([resource, period]) => resource === "storage-metrics" && period === "10m"));
    await dialog.getByLabel(t("Periode", "Period")).selectOption("1h");
    const storageDownload = page.waitForEvent("download");
    await dialog.getByRole("button", { name: t("Eksportér CSV", "Export CSV") }).click();
    const storageCSV = await readFile(await (await storageDownload).path(), "utf8");
    assert.match(storageCSV, /^at,diskReadIOPS,diskWriteIOPS,.*diskQueueDepth\r?\n/);
    assert.match(storageCSV, /,8,4,1048576,524288,2,3,14,1\.5\s*$/);
    assert.ok(calls.some(([resource, period]) => resource === "storage-metrics" && period === "1h"));
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "hidden" });
    assert.equal(await performance.evaluate(button => button === document.activeElement), true);

    await workspace.getByRole("button", { name: t("Ydeevne for mirror", "Performance for mirror"), exact: true }).click();
    const zfsQueue = dialog.getByRole("figure", { name: t("Ventende og aktive I/O-forespørgsler", "Pending and active I/O") });
    await zfsQueue.locator(".metrics-values").getByText("7", { exact: true }).waitFor();
    await zfsQueue.locator(".metrics-values").getByText("3", { exact: true }).waitFor();
    assert.equal(await dialog.locator("canvas").count(), 4);
    assert.ok(calls.some(([resource, period]) => resource === "zfs-mirror" && period === "10m"));
    const poolDownload = page.waitForEvent("download");
    await dialog.getByRole("button", { name: t("Eksportér CSV", "Export CSV") }).click();
    const poolCSV = await readFile(await (await poolDownload).path(), "utf8");
    assert.match(poolCSV, /^at,diskReadIOPS,diskWriteIOPS,.*poolPendingIO,poolActiveIO\r?\n/);
    assert.match(poolCSV, /,8,4,1048576,524288,2,3,3,7\s*$/);
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "hidden" });

    await storageRow.getByRole("button", { name: "vm-ssd", exact: true }).click();
    const ssdContents = workspace.getByRole("region", { name: t("VM-diske", "VM disks") + " · vm-ssd" });
    const openDisk = ssdContents.getByRole("button", { name: t("Åbn Datadisk 1", "Open Data disk 1") + " · Guest 1" });
    await openDisk.waitFor();
    await ssdContents.getByText(t("Ingen disksnapshots", "No disk snapshots"), { exact: true }).waitFor();
    assert.equal(await ssdContents.getByRole("row").count(), 2);
    const diskCapacity = ssdContents.locator("dl.page-summary");
    const percent = new Intl.NumberFormat(t("da-DK", "en-GB"), { style: "percent", maximumFractionDigits: 1 });
    await diskCapacity.getByText(t("1,5 GiB", "1.5 GiB"), { exact: true }).waitFor();
    await diskCapacity.getByText("116 GiB", { exact: true }).waitFor();
    await diskCapacity.getByText("55 GiB", { exact: true }).waitFor();
    await diskCapacity.getByText(percent.format(1.16), { exact: true }).waitFor();
    await diskCapacity.getByText(t("Overprovisioneret", "Overprovisioned"), { exact: true }).waitFor();
    const alignedValues = await diskCapacity.locator(".page-summary-item").evaluateAll(cards => {
      const positions = cards.map(card => ({
        row: card.getBoundingClientRect().top,
        value: card.querySelector("dd").getBoundingClientRect().top,
      }));
      return positions.every((point, index) => positions.slice(0, index).every(previous =>
        Math.abs(previous.row - point.row) >= 1 || Math.abs(previous.value - point.value) < 1));
    });
    assert.equal(alignedValues, true);
    assert.equal(await ssdContents.locator(".table-wrap").evaluate(table => table.scrollWidth <= table.clientWidth + 1), true);
    if (width < 700) {
      await ssdContents.locator(".update-cell-label").filter({ hasText: "Backing disks" }).waitFor();
    }
    if (process.env.BBHYPER_MONITORING_CAPTURE) {
      await ssdContents.screenshot({ path: resolve(process.env.BBHYPER_MONITORING_CAPTURE, `datastore-disks-${width}.png`) });
    }
    await openDisk.click();
    const vmDialog = page.getByRole("dialog", { name: "Guest 1" });
    const picked = vmDialog.locator("tr[data-selected='true']");
    await picked.getByRole("rowheader", { name: t("Datadisk 1", "Data disk 1") }).waitFor();
    await picked.getByText("CBT · " + t("Fuld kopi ved backup", "Full copy on backup"), { exact: true }).waitFor();
    const systemRow = vmDialog.getByRole("row").filter({ has: page.getByRole("rowheader", { name: t("Systemdisk", "System disk"), exact: true }) });
    await systemRow.getByText("CBT · " + t("Fuld kopi af ZFS-disken", "Full copy of the ZFS disk"), { exact: true }).waitFor();
    assert.equal(await vmDialog.getByRole("button", { name: t("Nulstil ændringssporing", "Reset change tracking") }).count(), 0);
    assert.equal(await picked.evaluate(row => document.activeElement === row), true);
    await picked.getByRole("button", { name: t("Flyt under drift", "Move live") }).click();
    const destinations = vmDialog.getByRole("combobox", { name: new RegExp("^" + t("Mållager", "Destination storage")) });
    await destinations.locator("option[value='local:different-placement']").waitFor({ state: "attached" });
    const planner=vmDialog.locator(".studio-transfer");
    const to=planner.getByRole("button").filter({hasText:"50 GiB"}).first();
    if(width>700)await planner.locator("[draggable=true]").dragTo(to);
    else await to.click();
    assert.equal(await destinations.inputValue(),"local:different-placement");
    await planner.getByRole("status").waitFor();
    await page.keyboard.press("Escape");
    await vmDialog.waitFor({ state: "hidden" });
    assert.equal(await openDisk.evaluate(button => button === document.activeElement), true);

    const differentStorage = workspace.getByRole("row").filter({ has: page.getByRole("rowheader", { name: "vm-ssd" }), hasText: "/dev/vde" });
    await differentStorage.getByRole("button", { name: "vm-ssd", exact: true }).click();
    const openSnapshotDisk = ssdContents.getByRole("button", { name: t("Åbn Datadisk 2", "Open Data disk 2") + " · Guest 1" });
    await openSnapshotDisk.waitFor();
    await ssdContents.getByText(t("2 interne snapshots", "2 internal snapshots"), { exact: true }).waitFor();
    await openSnapshotDisk.click();
    await vmDialog.getByText(t("2 interne snapshots", "2 internal snapshots"), { exact: true }).waitFor();
    assert.equal(await vmDialog.locator("tr[data-selected='true']").getByRole("button", { name: t("Flyt under drift", "Move live") }).isDisabled(), true);
    await page.keyboard.press("Escape");
    await vmDialog.waitFor({ state: "hidden" });
    assert.equal(await ssdContents.getByRole("row").count(), 2);
    await diskCapacity.getByText(t("Afventer diskaflæsning", "Waiting for disk measurements"), { exact: true }).waitFor();
    assert.equal(await diskCapacity.getByText(t("Overprovisioneret", "Overprovisioned"), { exact: true }).count(), 0);
    await workspace.getByRole("button", { name: "mirror", exact: true }).click();
    const poolContents = workspace.getByRole("region", { name: t("VM-diske", "VM disks") + " · mirror" });
    await poolContents.getByRole("button", { name: t("Åbn Systemdisk", "Open System disk") + " · Guest 1" }).waitFor();
    assert.equal(await poolContents.getByRole("row").count(), 2);
    await poolContents.getByText(/2 ZFS-snapshots/).waitFor();
    await poolContents.getByText(new RegExp(t("1 med afhængige kloner", "1 with dependent clones"))).waitFor();
    await poolContents.locator("dl.page-summary").getByText(percent.format(.25), { exact: true }).waitFor();
    await poolContents.locator("dl.page-summary").getByText("10 GiB", { exact: true }).waitFor();
    const hostStorage = workspace.getByRole("row").filter({ has: page.getByRole("rowheader", { name: t("Lokalt værtslager", "Local host storage") }) });
    for (const value of ["30 GiB", "14 GiB", "15 GiB"]) {
      await hostStorage.getByRole("cell", { name: value, exact: true }).waitFor();
    }
    await workspace.getByRole("button", { name: t("Lokalt værtslager", "Local host storage"), exact: true }).click();
    const localContents = workspace.getByRole("region", { name: t("VM-diske · Lokalt værtslager", "VM disks · Local host storage") });
    await localContents.getByRole("button", { name: t("Åbn Datadisk 3", "Open Data disk 3") + " · Guest 1" }).waitFor();
    assert.equal(await localContents.getByRole("row").count(), 2);
    await localContents.getByText(t("Snapshotstatus ukendt", "Snapshot status unknown"), { exact: true }).waitFor();
    await localContents.locator("dl.page-summary").getByText(percent.format(8 / 30), { exact: true }).waitFor();

    canResetTracking = true;
    await page.reload();
    await openStorage();
    await workspace.getByRole("button", { name: t("Lokalt værtslager", "Local host storage"), exact: true }).click();
    await localContents.getByRole("button", { name: t("Åbn Systemdisk", "Open System disk") + " · CBT guest" }).click();
    const cbtDialog = page.getByRole("dialog", { name: "CBT guest" });
    const cbtSystem = cbtDialog.getByRole("row").filter({ has: page.getByRole("rowheader", { name: t("Systemdisk", "System disk"), exact: true }) });
    const cbtExtra = cbtDialog.getByRole("row").filter({ has: page.getByRole("rowheader", { name: t("Datadisk 1", "Data disk 1"), exact: true }) });
    await cbtSystem.getByText("CBT · " + t("Ændringskort aktivt", "Change map active"), { exact: true }).waitFor();
    await cbtExtra.getByText("CBT · " + t("Ændringskort aktivt", "Change map active"), { exact: true }).waitFor();
    const resetText = t("Nulstil ændringssporing", "Reset change tracking");
    const confirmText = t("Bekræft nulstilling", "Confirm reset");
    const waiting = "CBT · " + t("Afventer fuld backup", "Waiting for a full backup");
    await cbtExtra.getByRole("button", { name: resetText }).click();
    await cbtExtra.getByText(t("Næste backup af Datadisk 1 bliver fuld.", "The next backup of Data disk 1 will be full."), { exact: false }).waitFor();
    await cbtExtra.getByRole("button", { name: t("Annullér", "Cancel") }).click();
    assert.deepEqual(resetDisks, []);
    await cbtExtra.getByRole("button", { name: resetText }).click();
    await cbtExtra.getByRole("button", { name: confirmText }).click();
    await cbtExtra.getByText(waiting, { exact: true }).waitFor();
    await cbtSystem.getByText("CBT · " + t("Ændringskort aktivt", "Change map active"), { exact: true }).waitFor();
    await cbtSystem.getByRole("button", { name: resetText }).click();
    await cbtSystem.getByRole("button", { name: confirmText }).click();
    await cbtSystem.getByText(waiting, { exact: true }).waitFor();
    assert.deepEqual(resetDisks, ["cbt-data", "system"]);
    console.log("BBHYPER_PER_DISK_BACKUP_TRACKING_OK", language, width);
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
