const assert = require("node:assert/strict");
const { readFile } = require("node:fs/promises");
const { extname, resolve } = require("node:path");
const { chromium } = require("playwright-core");

const origin = "http://127.0.0.1:19091";
const dist = resolve(process.argv[2] ?? "frontend/dist");
const mime = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };
const plansPath = "/api/v1/recovery/plans";
const time = "2026-12-10T11:00:00Z";
const datastore = (id, name) => ({ id, name, freeBytes: 2 ** 30, capacityBytes: 2 ** 31 });
const hosts = [
  { id: "source", name: "Primary host", datacenterId: "primary", datacenter: "Primary", status: "reachable",
    capabilities: { vmQcow2ReplicaPeer: true, vmQcow2Replication: true, vmDataStores: [datastore("source-store", "Source scratch")] } },
  { id: "destination", name: "Recovery host", datacenterId: "secondary", datacenter: "Secondary", status: "reachable",
    capabilities: { vmReplicaNetworkExercise: true, vmReplicaExerciseParticipant: true, vmQcow2ReplicaPeer: true,
      vmDataStores: [datastore("store", "Recovery storage")] } },
  { id: "other", name: "Other host", datacenterId: "secondary", datacenter: "Secondary", status: "reachable",
    capabilities: { vmReplicaNetworkExercise: true, vmReplicaExerciseParticipant: true, vmQcow2ReplicaPeer: true,
      vmDataStores: [datastore("store", "Recovery storage")] } },
  { id: "legacy", name: "Legacy host", datacenterId: "secondary", datacenter: "Secondary", status: "reachable",
    capabilities: { vmReplicaNetworkExercise: true, vmQcow2ReplicaPeer: true, vmDataStores: [datastore("store", "Recovery storage")] } },
];
const resources = ["Database", "Web"].map(vm => ({ kind: "vm", externalId: vm, name: vm, hostId: "source" }));
const points = [["Database", "destination"], ["Web", "other"], ["Web", "legacy"]].map(([vm, host], index) => ({
  id: "point-" + index, vmId: vm, vmName: vm, sourceHostId: "source", sourceHostName: "Primary host",
  sourceDatacenterId: "primary", sourceStoreId: "source-store", destinationHostId: host, destinationHostName: hosts.find(item => item.id === host).name,
  targetDatacenterId: "secondary", storeName: "Recovery storage", available: true, receipt: { storeId: "store", capturedAt: time },
}));

async function exercise(browser, locale, width) {
  const t = (da, en) => locale === "da" ? da : en;
  const context = await browser.newContext({ viewport: { width, height: 900 } });
  try {
    await context.addInitScript(language => localStorage.setItem("bbhyper-language", language), locale);
    const page = await context.newPage();
    const errors = [];
    const startRequests = [];
    let plan, run, job;
    page.on("pageerror", error => errors.push(error.message));
    await context.route(origin + "/**", async route => {
      const request = route.request();
      const path = new URL(request.url()).pathname;
      const reply = (json, status = 200) => route.fulfill({ json, status });
      if (path === "/api/v1/session") return reply({ csrfToken: "fixture", user: {
        username: "test", permissions: ["inventory.read", "tasks.read", "vms.recovery.exercise", "vms.storage.replicate.peer"],
      } });
      if (path === "/api/v1/inventory") return reply({ hosts, resources });
      if (path === "/api/v1/recovery/replica-points") return reply({ points });
      if (path === plansPath) return reply(plan ? [plan] : []);
      if (path.startsWith(plansPath + "/") && request.method() === "PUT") {
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        plan = { id: path.split("/").at(-1), revision: "fixed-revision", updatedAt: time, config: request.postDataJSON().config };
        return reply(plan);
      }
      if (plan && path === plansPath + "/" + plan.id + "/replication") return reply(plan.config.vms.map(vm => ({
        id: "schedule-" + vm.vmId, vmId: vm.vmId, destinationHostId: vm.destinationHostId, enabled: true,
        intervalMinutes: plan.config.replication.intervalMinutes, nextRunAt: time, availableAt: time,
      })));
      if (plan && path === plansPath + "/" + plan.id + "/runs") {
        if (request.method() === "GET") return reply(run ? [run] : []);
        startRequests.push(request.postDataJSON());
        if (startRequests.length === 1) return reply({ code: "connection_lost" }, 503);
        run = { id: startRequests[0].id, planId: plan.id, planRevision: plan.revision, status: "completed", startedAt: time,
          finishedAt: time, actualRpoSeconds: 60, actualRtoSeconds: 8, rtoTargetMet: true, rpoTargetMet: true };
        job = { id: "network-job", kind: "vm.replica.network-check", status: "completed", createdAt: time, finishedAt: time,
          hostId: "destination", events: [], request: { planRunId: run.id, destinationHosts: plan.config.vms.map(vm => vm.destinationHostId),
            vms: plan.config.vms.map((vm, index) => ({
            ...vm.exerciseNetwork, vmId: vm.vmId, pointId: points[index].id, timeoutSeconds: vm.timeoutSeconds,
          })) }, result: { actualRpoSeconds: 60, actualRtoSeconds: 8, cleanupCompleted: true,
            steps: plan.config.vms.map(vm => ({ vmId: vm.vmId, state: "completed", addressVerified: true })) } };
        return reply(run, 202);
      }
      if (run && path === "/api/v1/recovery/plan-runs/" + run.id) return reply({
        ...run, networkJobId: job.id, config: plan.config, steps: plan.config.vms.map((vm, position) => ({
          position, vmId: vm.vmId, destinationHostId: vm.destinationHostId, pointId: points[position].id,
          capturedAt: time, status: "completed", addressVerified: true,
        })),
      });
      if (job && path === "/api/v1/jobs/" + job.id) return reply(job);
      if (path === "/api/v1/jobs") return reply(job ? [job] : []);
      if (path.startsWith("/api/")) return reply([]);
      const file = path === "/" ? "index.html" : path.slice(1);
      try { return await route.fulfill({ body: await readFile(resolve(dist, file)), contentType: mime[extname(file)] }); }
      catch { return route.fulfill({ status: 404 }); }
    });

    await page.goto(origin);
    if (width <= 832) await page.getByRole("button", { name: t("Navigation", "Navigation"), exact: true }).press("Enter");
    const nav = page.getByRole("navigation", { name: t("Arbejdsområder", "Workspaces") });
    await nav.locator("summary").filter({ hasText: t("Drift", "Operations") }).press("Enter");
    await nav.getByRole("button", { name: t("Gendannelsescenter", "Recovery Center"), exact: true }).press("Enter");
    const region = page.getByRole("region", { name: t("Gendannelsesplaner", "Recovery plans"), exact: true });
    await region.getByRole("button", { name: t("Ny gendannelsesplan", "New recovery plan") }).click();
    await region.getByLabel(t("Navn", "Name"), { exact: true }).fill("Service recovery");
    await region.getByLabel(t("Primær lokation", "Primary site")).selectOption("primary");
    await region.getByLabel(t("Sekundær lokation", "Secondary site")).selectOption("secondary");
    await region.getByRole("checkbox", { name: t("Planlæg replikering", "Schedule replication") }).check();
    await region.getByRole("spinbutton", { name: t("Replikeringsinterval (minutter)", "Replication interval (minutes)") }).fill("2");
    const next = region.getByRole("button", { name: t("Fortsæt", "Continue"), exact: true });
    await next.click();
    await region.getByRole("checkbox", { name: t("Brug isoleret øvelsesnet", "Use an isolated exercise network") }).check();
    const mapping = region.getByLabel(t("Replikeret VM og mållager", "Replicated VM and datastore"));
    const add = region.getByRole("button", { name: t("Tilføj VM", "Add VM"), exact: true });
    await mapping.selectOption("Database/source/destination/store");
    await add.click();
    assert.equal(await mapping.getByRole("option", { name: /Other host/ }).count(), 1);
    assert.equal(await mapping.getByRole("option", { name: /Legacy host/ }).count(), 0);
    const newMember = region.locator("details").filter({ has: page.getByText(t("Tilføj VM uden replikapunkt", "Add VM without a replica point"), { exact: true }) });
    await newMember.locator("summary").click();
    await newMember.getByLabel(t("Kilde-VM", "Source VM")).selectOption("source/Web");
    await newMember.getByLabel(t("Målvært", "Destination host")).selectOption("other");
    await newMember.getByLabel(t("Mållager", "Destination datastore")).selectOption("store");
    await newMember.getByRole("button", { name: t("Tilføj til replikeringsplan", "Add to replication schedule") }).click();
    const address = region.getByLabel(t("Øvelses-IP (IPv4/CIDR)", "Exercise IP (IPv4/CIDR)"));
    await address.nth(0).fill("192.0.2.21/24");
    await address.nth(1).fill("192.0.2.22/24");
    await region.getByRole("checkbox", { name: t("Indstil adressen i Linux-gæsten", "Set the address in the Linux guest") }).first().check();
    await region.getByText(t("Afhængigheder og helbredstjek", "Dependencies and health check"), { exact: true }).last().click();
    await region.getByRole("checkbox", { name: t("Kræver Database", "Requires Database") }).check();
    await next.click();
    await region.getByText("Web · Other host · test · 192.0.2.22/24", { exact: false }).waitFor();
    await region.getByRole("button", { name: t("Gem gendannelsesplan", "Save recovery plan") }).click();
    await region.getByText(t("Afventer første replikapunkt", "Waiting for first replica point"), { exact: true }).first().waitFor();
    await region.getByRole("button", { name: t("Afprøv planen isoleret", "Run isolated plan exercise") }).click();
    await region.getByRole("button", { name: t("Send samme planøvelse igen", "Submit the same plan exercise again") }).click();
    await region.getByText(t("Adresse bekræftet", "Address verified"), { exact: false }).first().waitFor();
    assert.deepEqual(startRequests, [startRequests[0], startRequests[0]]);
    assert.deepEqual(plan.config.vms.map(vm => vm.exerciseNetwork), [
      { segment: "test", ipv4: "192.0.2.21/24", configureIpv4: true },
      { segment: "test", ipv4: "192.0.2.22/24" },
    ]);
    assert.deepEqual(plan.config.vms[1].dependsOn, ["Database"]);
    assert.deepEqual(plan.config.vms.map(vm => vm.destinationHostId), ["destination", "other"]);
    assert.deepEqual(plan.config.replication, { enabled: true, intervalMinutes: 2 });
    assert.ok(plan.config.vms.every(vm => vm.sourceStoreId === "source-store"));
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), true);
    await region.getByRole("button", { name: t("Vis testopgave", "View exercise job") }).click();
    const history = page.getByRole("complementary", { name: t("Opgavens forløb", "Job history") });
    await history.getByRole("heading", { name: "Recovery host", exact: true }).waitFor();
    await history.getByText("Other host", { exact: true }).waitFor();
    await history.getByText("192.0.2.22/24", { exact: false }).waitFor();
    assert.deepEqual(errors, []);
  } finally { await context.close(); }
}

(async () => {
  const browser = await chromium.launch({ executablePath: process.argv[3] ?? process.env.BBHYPER_CHROME, args: ["--no-sandbox"] });
  try {
    await exercise(browser, "da", 1440);
    await exercise(browser, "en", 390);
    console.log("Recovery scheduling and exercises across compatible hosts passed on Danish desktop and English mobile.");
  } finally { await browser.close(); }
})().catch(error => { console.error(error); process.exitCode = 1; });
