const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { chromium } = require("/usr/lib/node_modules/playwright");

const dist = path.resolve(process.argv[2]);
const origin = "http://127.0.0.1:18087";
const ports = "/api/v1/hosts/target-host/network/port-groups";
const config = "/api/v1/hosts/target-host/vms/fixture-vm/configuration";
const generation = "a".repeat(64);

async function verify(browser, { language, width, manage = true, status = "stopped", canReadTasks = true, outcome = "completed", guestAgentEnabled = false }) {
  const local = (da, en) => language === "da" ? da : en;
  const host = { id: "target-host", name: "Target host", status: "reachable", datacenterId: "lab", datacenter: "Lab",
    capabilities: { vmEdit: true, vmGuestAgent: true, vmMultipleNetworkAdapters: true, qemu: { available: true }, portGroups: [], portGroupManagement: true } };
  const unrelated = { ...host, id: "first-host", name: "Other host" };
  const vm = { id: "inventory-vm", externalId: "fixture-vm", hostId: host.id, kind: "vm", name: "Test VM", status,
    configurationRevision: "d".repeat(64), networkVlan: 0, totalMemory: 2147483648, cpuCapacity: 2, guestAgentEnabled };
  const context = await browser.newContext({ viewport: { width, height: 900 } });
  await context.addInitScript(locale => localStorage.setItem("bbhyper-language", locale), language);
  const permissions = ["inventory.read", "vms.edit"];
  if (manage) permissions.push("network.portgroups.manage");
  if (canReadTasks) permissions.push("tasks.read");
  const failures = [];
  const creationID = "7e5dbe88-cb7b-4c48-bd60-f6cd148f0cb8";
  let preview, create, attach, attachReads = 0;
  let settle = false;
  const jobBase = { hostId: host.id, attempts: 1, createdAt: new Date().toISOString(), events: [] };
  await context.route(origin + "/**", async route => {
    const request = route.request();
    const pathname = new URL(request.url()).pathname;
    const reply = (json, status = 200) => route.fulfill({ json, status });
    if (pathname === "/api/v1/session") return reply({ csrfToken: "fixture", user: { username: "fixture", permissions } });
    if (pathname === "/api/v1/inventory") return reply({ hosts: [unrelated, host], resources: [vm] });
    if (pathname === "/api/v1/jobs") return reply([]);
    if (pathname === "/api/v1/jobs/running-count") return reply({ running: 0 });
    if (pathname === ports + "/preview") {
      preview = request.postDataJSON();
      return reply({ name: preview.name, vlan: preview.vlan, action: "create", switch: "bbh0", previewToken: "plan" });
    }
    if (pathname === ports) {
      create = request.postDataJSON();
      host.capabilities.portGroups = [{ name: create.name, vlan: create.vlan, generation }];
      return reply({ id: creationID }, 202);
    }
    if (pathname === config) {
      attach = { method: request.method(), body: request.postDataJSON() };
      return reply({ id: attach.body.id }, 202);
    }
    if (pathname === "/api/v1/jobs/" + creationID) {
      return reply({ ...jobBase, id: creationID, kind: "network.portgroup.create", status: "completed", request: create });
    }
    if (attach && pathname === "/api/v1/jobs/" + attach.body.id) {
      attachReads++;
      if (attachReads === 1) return reply({}, 503);
      if (settle && outcome === "completed") Object.assign(vm, {
        networkVlan: 20, networkMac: "52:54:00:d6:03:92", networkGeneration: generation,
        configurationRevision: "e".repeat(64),
      });
      return reply({ ...jobBase, id: attach.body.id, kind: "vm.edit", status: settle ? outcome : "running",
        request: { ...attach.body, vmId: vm.externalId },
        errorCode: settle && outcome === "failed" ? "vm_network_missing" : undefined });
    }
    if (pathname.startsWith("/api/")) return reply({});
    const file = pathname === "/" ? "index.html" : pathname.slice(1);
    const mime = { ".js": "text/javascript", ".css": "text/css", ".html": "text/html" };
    try { return await route.fulfill({ body: await fs.readFile(path.join(dist, file)), contentType: mime[path.extname(file)] }); }
    catch { return route.fulfill({ status: 404 }); }
  });
  const page = await context.newPage();
  page.setDefaultTimeout(7500);
  page.on("pageerror", error => failures.push(error.message));
  try {
    await page.goto(origin);
    await page.getByRole("button", { name: vm.name, exact: true }).first().click();
    const dialog = page.getByRole("dialog", { name: vm.name, exact: true });
    const network = dialog.getByRole("tab", { name: local("Netværk", "Network"), exact: true });
    await network.click();
    const panel = dialog.getByRole("tabpanel");
    const closeTask = page.locator(".jobs-heading").getByRole("button", { name: local("Tilbage", "Back"), exact: true });
    const open = panel.getByRole("button", { name: local("Klargør netværk", "Set up network"), exact: true });
    if (!manage) {
      assert.equal(await open.count(), 0);
      assert.equal(await panel.getByRole("button", { name: local("Tilslut netværk", "Attach network"), exact: true }).count(), 0);
      const help = local("Bed en netværksadministrator", "Ask a network administrator");
      assert.ok((await panel.textContent()).includes(help));
    } else {
      if (status === "running") {
        await panel.getByText(local("Stop VM’en, før du tilslutter netværket.", "Stop the VM before attaching the network."), { exact: false }).waitFor();
        assert.equal(await panel.getByRole("combobox", { name: local("Netværk", "Network"), exact: true }).count(), 0);
        if (process.env.BBH_NETWORK_SCREENSHOTS) await panel.screenshot({
          path: path.join(__dirname, "netvaerk-klargoering-" + language + "-" + width + ".png"), animations: "disabled"
        });
      }
      await open.focus();
      await page.keyboard.press("Enter");
      const back = page.getByRole("button", { name: local("Tilbage til VM-netværk", "Back to VM network"), exact: true });
      await back.waitFor();
      assert.equal(await back.evaluate(button => button === document.activeElement), true);
      assert.equal(await page.getByRole("combobox", { name: local("Vært", "Host"), exact: true }).inputValue(), host.id);
      const editor = page.getByRole("heading", { name: local("Opret portgruppe", "Create port group"), exact: true }).locator("../..");
      await editor.getByRole("textbox", { name: local("Navn", "Name"), exact: true }).fill("Lab");
      await editor.getByRole("spinbutton", { name: "VLAN" }).fill("20");
      await page.getByRole("button", { name: local("Forhåndsvis", "Preview"), exact: true }).click();
      await page.getByRole("button", { name: local("Opret portgruppe", "Create port group"), exact: true }).click();
      assert.equal(preview.vlan, 20);
      assert.equal(create.previewToken, "plan");
      if (canReadTasks) {
        await closeTask.click();
        await back.waitFor();
      }
      await back.click();
      await dialog.waitFor();
      assert.equal(await network.getAttribute("aria-selected"), "true");
      assert.equal(await network.evaluate(tab => tab === document.activeElement), true);
      const picker = panel.getByRole("combobox", { name: local("Netværk", "Network"), exact: true });
      if (status === "running") {
        await panel.getByText(local("Stop VM’en for at ændre dens netværk.", "Stop the VM to change its network."), { exact: true }).waitFor();
        assert.equal(await picker.count(), 0);
        assert.equal(attach, undefined);
        assert.ok(await panel.evaluate(panel => panel.scrollWidth <= panel.clientWidth + 1));
        assert.deepEqual(failures, []);
        console.log("OK", language, width, "prepared port group while VM running without VM mutation");
        return;
      }
      await picker.getByRole("option", { name: /Lab/ }).waitFor({ state: "attached" });
      await picker.selectOption("20");
      if (process.env.BBH_NETWORK_SCREENSHOTS && outcome === "completed" &&
        ((language === "da" && width === 1440) || (language === "en" && width === 390))) {
        await panel.screenshot({ path: path.join(__dirname, "netvaerk-" + language + "-" + width + ".png"), animations: "disabled" });
      }
      await panel.getByRole("button", { name: local("Tilslut netværk", "Attach network"), exact: true }).click();
      assert.equal(attach.method, "PATCH");
      assert.equal(attach.body.revision, vm.configurationRevision);
      assert.equal(attach.body.networkVlan, 20);
      assert.equal(attach.body.networkGeneration, generation);
      await dialog.waitFor();
      const notice = panel.locator(".vm-network-job [role=status]");
      if (canReadTasks) {
        await notice.getByText(local("Prøver at hente status igen…", "Retrying the status check…"), { exact: true }).waitFor();
        assert.ok(await picker.isDisabled());
        await notice.getByText(local("Gemmer netværksændringen…", "Saving the network change…"), { exact: true }).waitFor();
        const viewTask = panel.getByRole("button", { name: local("Se opgave", "View task"), exact: true });
        await viewTask.click();
        await closeTask.click();
        await notice.getByText(local("Gemmer netværksændringen…", "Saving the network change…"), { exact: true }).waitFor();
        assert.equal(await network.getAttribute("aria-selected"), "true");
        settle = true;
        if (outcome === "completed") {
          await notice.getByText(local("Netværksændringen er gemt.", "The network change was saved."), { exact: true }).waitFor();
          await panel.getByText("52:54:00:d6:03:92", { exact: true }).waitFor();
          await panel.getByText(guestAgentEnabled
            ? local("Vises, når VM’en kører", "Shown while the VM is running")
            : local("Gæsteagenten er deaktiveret", "Guest agent is disabled"), { exact: true }).waitFor();
          assert.equal(await panel.locator("details.vm-network-advanced").getAttribute("open"), null);
          if (process.env.BBH_NETWORK_SCREENSHOTS && language === "da" && width === 1440) {
            await panel.screenshot({ path: path.join(__dirname, "netvaerk-gemt-da.png"), animations: "disabled" });
          }
        } else {
          await notice.getByText(local("Netværksændringen kunne ikke gemmes.", "The network change could not be saved."), { exact: true }).waitFor();
          assert.equal(await picker.isEnabled(), true);
        }
      } else {
        await notice.getByText(local("Ændringen er sendt. Opgavestatus kræver læseadgang.", "Change submitted. Task status requires read access."), { exact: true }).waitFor();
        assert.equal(await panel.getByRole("button", { name: local("Se opgave", "View task"), exact: true }).count(), 0);
        assert.equal(attachReads, 0);
      }
    }
    assert.ok(await panel.evaluate(panel => panel.scrollWidth <= panel.clientWidth + 1));
    assert.deepEqual(failures, []);
    console.log("OK", language, width, manage ? "network admin" : "VM editor", status, canReadTasks ? outcome : "no task access");
  } finally { await context.close(); }
}

(async () => {
  const browser = await chromium.launch({ headless: true, args: ["--no-sandbox"] });
  try {
    for (const [language, width] of [["da", 1440], ["en", 390], ["da", 390], ["en", 1440]]) {
      await verify(browser, { language, width, guestAgentEnabled: language === "en" });
    }
    await verify(browser, { language: "en", width: 390, manage: false });
    await verify(browser, { language: "da", width: 1440, status: "running" });
    await verify(browser, { language: "en", width: 320, status: "running" });
    await verify(browser, { language: "da", width: 390, status: "running", manage: false });
    await verify(browser, { language: "da", width: 390, outcome: "failed" });
    await verify(browser, { language: "en", width: 390, canReadTasks: false });
  } finally { await browser.close(); }
})().catch(error => { console.error(error); process.exitCode = 1; });
