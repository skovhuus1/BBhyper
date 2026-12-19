const assert = require("node:assert/strict");
const { createHash } = require("node:crypto");
const { once } = require("node:events");
const { createServer } = require("node:http");
const { mkdir, readFile } = require("node:fs/promises");
const { extname, resolve } = require("node:path");
const { chromium } = require("playwright-core");

let origin;
let sessions = 0;
const dist = resolve(process.argv[2] ?? "frontend/dist");
const frame = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGPQcYwGAAFlAMl4LWrzAAAAAElFTkSuQmCC", "base64");
const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".png": "image/png", ".webp": "image/webp" };
const host = { id: "local", name: "bbhyper", status: "reachable", datacenterId: "dc", datacenter: "Lab",
  lastContact: "2026-12-08T06:00:00Z", version: "0.1.0", kernel: "6.12", capabilities: {
    kvmDevice: true, qemu: { available: true }, lxc: { available: false }, guestUplinkManagement: true,
    portGroupManagement: true, vmPower: true,
    hostHardware: { model: "BBHyper lab host", uptimeSeconds: 86400, cpuTemperature: 44 },
    portGroups: [{ vlan: 20, name: "Servers" }],
  } };
const resources = [
  { id: "host", hostId: host.id, kind: "host", externalId: host.id, name: host.name, cpuCapacity: 8, memoryBytes: 2 ** 30, totalMemory: 8 * 2 ** 30 },
  { id: "storage", hostId: host.id, kind: "storage", name: "ISO storage", diskBytes: 10 * 2 ** 30, totalDisk: 14 * 2 ** 30 },
  { id: "guest", hostId: host.id, externalId: "guest", kind: "vm", name: "QA guest", status: "running",
    pciReservation:{kind:"gpu",device:"0000:03:00.0",group:0},
    configurationRevision: "a".repeat(64), memoryBytes: 2 ** 30, totalMemory: 2 ** 31, networkVlan: 20 },
].map(item => ({ stale: false, observedAt: host.lastContact, ...item }));

function replyToVNC(request, socket) {
  sessions++;
  const accept = createHash("sha1")
    .update(request.headers["sec-websocket-key"] + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").digest("base64");
  socket.write("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n");
  socket.on("error", () => socket.destroy());
  function send(data) {
    const header = data.length < 126 ? Buffer.from([0x82, data.length]) : Buffer.from([0x82, 126, data.length >> 8, data.length & 255]);
    if (socket.writable) socket.write(Buffer.concat([header, data]));
  }
  const name = Buffer.from("QA guest");
  const init = Buffer.alloc(24 + name.length);
  init.writeUInt16BE(640, 0);
  init.writeUInt16BE(400, 2);
  Buffer.from([32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0]).copy(init, 4);
  init.writeUInt32BE(name.length, 20);
  name.copy(init, 24);
  const responses = [Buffer.from([1, 1]), Buffer.alloc(4), init];
  const pictureHeader = Buffer.from([0, 0, 0, 1, 0, 16, 0, 16, 0, 96, 0, 48, 0, 0, 0, 0]);
  const picture = Buffer.concat([pictureHeader, Buffer.alloc(96 * 48 * 4, Buffer.from([170, 125, 32, 0]))]);
  let pending = Buffer.alloc(0);
  let step = 0;
  let sentPicture = false;
  socket.on("data", chunk => {
    pending = Buffer.concat([pending, chunk]);
    while (pending.length >= 6) {
      const opcode = pending[0] & 15;
      const extended = (pending[1] & 127) === 126;
      if (extended && pending.length < 8) return;
      const header = extended ? 4 : 2;
      const length = extended ? pending.readUInt16BE(2) : pending[1] & 127;
      const end = header + 4 + length;
      if (pending.length < end) return;
      pending = pending.subarray(end);
      if (opcode === 8) {
        socket.end(Buffer.from([0x88, 0]));
        return;
      }
      if (opcode !== 2) continue;
      if (step < responses.length) send(responses[step++]);
      else if (!sentPicture) {
        sentPicture = true;
        send(picture);
      }
    }
  });
  send(Buffer.from("RFB 003.008\n"));
}

async function check(browser, language, width) {
  const page = await browser.newPage({ viewport: { width, height: 900 } });
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  let screenshots = 0;
  let uplinkReads = 0;
  let delayPoll=false, releasePoll;
  const delayed=new Promise(resolve=>{releasePoll=resolve});
  const secondHost = { ...host, id: "secondary", name: "Secondary host" };
  let visibleHosts = [host];
  const startingSessions = sessions;
  const t = (da, en) => language === "da" ? da : en;
  await page.clock.install();
  await page.addInitScript(locale => localStorage.setItem("bbhyper-language", locale), language);
  await page.route(origin + "/api/v1/**", async route => {
    const path = new URL(route.request().url()).pathname;
    const json = value => route.fulfill({ json: value });
    if (path === "/api/v1/session") return json({ csrfToken: "fixture", user: { username: "qa", permissions: [
      "inventory.read", "vms.console", "vms.power", "tasks.read", "metrics.read", "backups.read", "updates.manage", "media.import", "network.portgroups.manage",
    ] } });
    if (path === "/api/v1/identity/access") return json([]);
    if (path === "/api/v1/inventory") return json({ hosts: visibleHosts, resources });
    if (path === "/api/v1/jobs") return json([{
      id: "job-start", hostId: host.id, kind: "vm.power", request: { vmId: "guest", action: "start" },
      status: "completed", createdAt: "2026-12-08T05:59:00Z", startedAt: "2026-12-08T05:59:01Z", finishedAt: "2026-12-08T05:59:09Z",
    }]);
    if (path === "/api/v1/jobs/running-count") return json({ running: 0 });
    if (path === "/api/v1/updates" && delayPoll) {
      delayPoll=false;
      await delayed;
      return json({ready:true,installedVersion:"obsolete",downloads:[],distributions:[],plans:[],bootHosts:[]});
    }
    if (path === "/api/v1/updates") return json({
      ready: true, distributionReady: true, repository: "fixture/BBHyper", installedVersion: "0.1.0",
      downloads: [], distributions: [], plans: [],
      bootJobs:[{id:"old-reboot",hostId:host.id,kind:"update.boot",createdAt:host.lastContact,
        status:"failed",errorCode:"update_boot_interrupted",request:{action:"reboot",planId:"plan",revision:"old"}}],
      bootHosts: [{hostId:host.id,host:host.name,ready:true,canReboot:true,observedAt:host.lastContact,guests:[{id:"guest",name:"QA guest"}],boot:{revision:"one",update:{version:"0.1.1",planId:"plan",state:"scheduled"}}}],
    });
    if (path === "/api/v1/updates/check") return json({ release: { id: "fixture", manifest: { version: "0.1.1", artifacts: [] } } });
    if (path.endsWith("/console-preview")) {
      screenshots++;
      return route.fulfill({ body: frame, contentType: "image/png" });
    }
    if (path.endsWith("/network/uplinks")) {
      if (path.startsWith("/api/v1/hosts/secondary/")) return json([{
        device: { interface: "eth1", mac: "02:00:00:00:00:11", index: 5, mtu: 1500 }, linkUp: true,
        binding: { groups: [{ vlan: 20 }] }, speedMbps: 1000, duplex: "full",
      }]);
      const sample = uplinkReads++;
      const baseline = 2n ** 58n;
      const receiveBytes = sample < 2 ? baseline + BigInt(sample) * 80_000_000n : 650n;
      const sendBytes = sample < 2 ? baseline + BigInt(sample) * 10_000_000n : 850n;
      return json([{
        device: { interface: "eth0", mac: "02:00:00:00:00:10", index: 4, mtu: 1500 },
        linkUp: true, binding: { groups: [{ vlan: 20 }] }, speedMbps: 2500, duplex: "full",
        traffic: { sampledAtMillis: 1_700_000_000_000 + 20_000 * sample, receiveBytes: String(receiveBytes), sendBytes: String(sendBytes) },
      }]);
    }
    if (path.endsWith("/metrics")) return json({ points: [{ at: host.lastContact, cpuPercent: 12, memoryBytes: 2 ** 30,
      receiveBytesPerSecond: 4e6, sendBytesPerSecond: 2e6 }], stale: false });
    return json({});
  });

  async function capture(name) {
    if (!process.env.BBHYPER_DESIGN_CAPTURE) return;
    await mkdir(process.env.BBHYPER_DESIGN_CAPTURE, { recursive: true });
    await page.screenshot({path: process.env.BBHYPER_DESIGN_CAPTURE + "/" + name + "-" + width + ".png"});
  }
  const nav = page.getByRole("navigation", { name: t("Arbejdsområder", "Workspaces") });
  async function openNavigation() {
    if (width < 700) {
      const picker = page.getByRole("button", { name: "Navigation", exact: true });
      if (await picker.getAttribute("aria-expanded") === "false") await picker.click();
    }
  }
  async function navigate(label, group) {
    await openNavigation();
    if (group) {
      const summary = nav.locator("summary").filter({ hasText: group });
      if (!await summary.evaluate(element => element.parentElement.open)) await summary.press("Enter");
    }
    await nav.getByRole("button", { name: label, exact: true }).click();
  }
  try {
    await page.goto(origin);
    await page.getByRole("heading", { name: host.name, exact: true }).waitFor();
    await page.waitForFunction(() => document.querySelector(".dashboard-server")?.naturalWidth > 0);
    await page.getByRole("heading", { name: t("Seneste opgaver", "Recent jobs") }).waitFor();
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), true);
    await capture("forside");
    await openNavigation();
    const inventory = page.getByRole("button", { name: t("Inventar", "Inventory"), exact: true });
    assert.equal(await inventory.getAttribute("aria-expanded"), "true");
    const infrastructure = nav.locator("summary").filter({ hasText: t("Infrastruktur", "Infrastructure") });
    const operations = nav.locator("summary").filter({ hasText: t("Drift", "Operations") });
    const storageLink = nav.getByRole("button", { name: t("Lager", "Storage"), exact: true });
    assert.equal(await nav.getByRole("button", { name: t("Virtuelle maskiner", "Virtual machines"), exact: true }).isVisible(), true);
    assert.equal(await storageLink.isVisible(), false);
    assert.equal(await operations.evaluate(element => element.parentElement.open), false);
    await capture("venstremenu");
    await infrastructure.press("Enter");
    assert.equal(await storageLink.isVisible(), true);
    await infrastructure.press("Space");
    assert.equal(await storageLink.isVisible(), false);
    await infrastructure.press("Enter");
    await operations.press("Enter");
    assert.equal(await storageLink.isVisible(), false);
    await operations.press("Space");
    const updateLabel = t("Opdateringer", "Updates");
    await navigate(updateLabel,t("Drift","Operations"));
    await openNavigation();
    assert.equal(await operations.evaluate(element => element.parentElement.open), true);
    assert.equal(await nav.getByRole("button", { name: updateLabel, exact: true }).getAttribute("aria-current"), "page");
    await operations.press("Space");
    assert.equal(await operations.evaluate(element => element.parentElement.open), false);
    await page.getByRole("navigation", { name: t("Forside", "Home"), exact: true })
      .getByRole("button", { name: t("Oversigt", "Overview"), exact: true }).click();

    await page.getByRole("button", { name: "QA guest", exact: true }).last().click();
    const dialog = page.getByRole("dialog", { name: "QA guest" });
    await dialog.getByRole("img", { name: t("Aktuelt billede af gæstens skærm", "Current guest display") }).waitFor();
    await page.waitForFunction(() => document.querySelector(".vm-console-preview img")?.naturalWidth > 0);
    assert.ok(screenshots >= 1);
    assert.equal(sessions, startingSessions);
    const preview = await dialog.getByRole("button", { name: t("Åbn interaktiv konsol", "Open interactive console") }).boundingBox();
    const details = await dialog.getByRole("heading", { name: t("VM-detaljer", "VM details") }).boundingBox();
    const storage = await dialog.getByRole("heading", { name: t("Lager", "Storage"), exact: true }).boundingBox();
    assert.ok(preview.y + preview.height <= storage.y, "VM device cards should start below the preview");
    if (width > 900) {
      assert.ok(preview.x + preview.width <= details.x, "VM details should sit beside the preview");
      assert.ok(details.y < storage.y, "VM details should start before the device cards");
    } else {
      assert.ok(details.y > storage.y, "VM details should stack below the device cards");
    }
    await capture("vm-overblik");
    await dialog.getByRole("tab",{name:t("Indstillinger","Settings"),exact:true}).click();
    const pci=dialog.getByText("0000:03:00.0",{exact:true});
    await pci.waitFor();
    assert.match(await pci.locator("..").innerText(),/GPU .*IOMMU 0/);
    await dialog.getByRole("tab",{name:t("Overblik","Overview"),exact:true}).click();
    await dialog.getByRole("button", { name: t("Åbn interaktiv konsol", "Open interactive console") }).click();
    await dialog.getByText(t("Tilsluttet", "Connected"), { exact: true }).waitFor();
    assert.equal(sessions, startingSessions + 1);
    const display = dialog.getByRole("region", { name: t("VM-skærm", "VM display") });
    const checkCentered = () => display.evaluate(frame => {
      const outer = frame.getBoundingClientRect();
      const inner = frame.querySelector("canvas").getBoundingClientRect();
      return Math.max(Math.abs(outer.left + outer.width / 2 - inner.left - inner.width / 2),
        Math.abs(outer.top + outer.height / 2 - inner.top - inner.height / 2));
    });
    await page.waitForFunction(() => document.querySelector(".graphical-console-screen canvas")?.width === 640);
    assert.ok(await checkCentered() < 3, "Fit should center the guest display in its frame");
    await dialog.getByRole("button", { name: t("Zoom ind", "Zoom in"), exact: true }).click();
    await page.waitForFunction(() => (document.querySelector(".graphical-console-scroll")?.scrollLeft ?? 0) > 0);
    assert.ok(await checkCentered() < 3, "Zoom should keep the center of the guest display visible");
    await capture("vm-konsol");
    await dialog.getByRole("button", { name: t("Luk", "Close"), exact: true }).click();

    await navigate(t("Værter", "Hosts"));
    const hardware = page.getByRole("heading", { name: t("Hardware- og sundhedsstatus", "Hardware and health") });
    await hardware.waitFor();
    if (width > 1264) {
      const usage = await page.locator(".dashboard-usage .dash-panel").first().boundingBox();
      const health = await hardware.locator("..").boundingBox();
      assert.ok(Math.abs(usage.y - health.y) < 3, "Host health and resource usage should share the top row");
    }
    await page.getByRole("row").filter({ hasText: "BBHyper lab host" }).getByText("44 °C", { exact: true }).waitFor();
    await capture("vaerter");
    await navigate(t("Gæstenetværk", "Guest networks"));
    const networkTitle = await page.getByRole("heading", { name: t("Netværksadministration", "Network administration") }).boundingBox();
    const createGroup = page.locator(".network-heading").getByRole("button", { name: t("Opret portgruppe", "Create port group"), exact: true });
    const createButton = await createGroup.boundingBox();
    const uplinkButton = await page.getByRole("button", { name: t("Se fysiske uplinks", "View physical uplinks"), exact: true }).boundingBox();
    assert.ok(Math.abs(createButton.y - uplinkButton.y) < 3, "Network actions should line up");
    if (width < 600) assert.ok(networkTitle.y + networkTitle.height < createButton.y, "Mobile actions should sit below the title");
    const adapter = page.getByRole("row").filter({ hasText: "02:00:00:00:00:10" });
    await adapter.getByRole("cell", { name: t("2,5 Gbit/s", "2.5 Gbit/s") }).waitFor();
    await adapter.getByRole("cell", { name: t("Fuld", "Full"), exact: true }).waitFor();
    await adapter.getByRole("cell", { name: "—", exact: true }).waitFor();
    await page.clock.fastForward(21_000);
    await adapter.getByRole("cell", { name: "32 Mbit/s / 4 Mbit/s" }).waitFor();
    await page.getByRole("heading", { name: t("Netværkstopologi", "Network topology") }).waitFor();
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), true);
    await capture("netvaerk");
    await page.clock.fastForward(21_000);
    await adapter.getByRole("cell", { name: "—", exact: true }).waitFor();
    await page.getByRole("button", { name: t("Se portgrupper", "View port groups"), exact: true }).click();
    const tabs = page.getByRole("tablist", { name: t("Netværksafsnit", "Networking sections") });
    const localTab = tabs.getByRole("tab", { name: t("Lokale portgrupper og VLAN", "Local port groups and VLANs") });
    const localPanel = page.getByRole("tabpanel", { name: t("Lokale portgrupper og VLAN", "Local port groups and VLANs") });
    await localPanel.waitFor();
    assert.equal(await tabs.getByRole("tab", { selected: true }).getAttribute("id"), "tab-network-local");
    await page.waitForFunction(() => document.activeElement?.id === "tab-network-local");
    assert.equal(await adapter.isVisible(), false);
    await createGroup.click();
    const groupName = localPanel.getByRole("textbox", { name: t("Navn", "Name"), exact: true });
    await page.waitForFunction(() => document.activeElement?.id === "network-port-group-name");
    await groupName.fill("Backup VLAN");
    await localTab.press("End");
    const topologyTab = tabs.getByRole("tab", { name: t("Topologi", "Topology") });
    assert.equal(await topologyTab.getAttribute("aria-selected"), "true");
    assert.equal(await localPanel.isVisible(), false);
    await page.locator("#network-topology").getByRole("button", { name: /eth0/ }).click();
    await page.locator("#network-topology").getByRole("button", { name: /Fysiske uplinks|Physical uplinks/ }).click();
    await page.waitForFunction(() => document.activeElement?.id === "tab-network-uplinks");
    const uplinkPanel = page.getByRole("tabpanel", { name: t("Fysiske uplinks", "Physical uplinks") });
    await uplinkPanel.getByRole("combobox", { name: t("Fysisk port", "Physical port"), exact: true }).waitFor();
    assert.equal(await uplinkPanel.getByRole("combobox", { name: t("Vært", "Host"), exact: true }).inputValue(), host.id);
    await capture("netvaerk-uplinks");
    await localTab.click();
    assert.equal(await groupName.inputValue(), "Backup VLAN");
    await capture("netvaerk-portgrupper");
    await localTab.press("Home");
    assert.equal(await tabs.getByRole("tab", { name: t("Overblik", "Overview"), exact: true }).getAttribute("aria-selected"), "true");
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), true);
    await navigate(updateLabel, t("Drift", "Operations"));
    await page.getByRole("button", { name: t("Søg efter opdateringer", "Check for updates"), exact: true }).click();
    const release = page.getByRole("heading", { name: t("Tilgængelig version", "Available version") + " 0.1.1" }).locator("../..");
    await release.waitFor();
    const available = await release.boundingBox();
    const source = await page.locator("#update-source").boundingBox();
    if (width > 1056) assert.ok(available.x + available.width <= source.x, "Update source should sit alongside the release");
    else assert.ok(source.y + source.height <= available.y, "Update source should come first on mobile");
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), true);
    const guided=page.getByRole("region",{name:t("Guidet opdatering","Guided update")});
    await guided.getByText(/QA guest/).waitFor();
    await guided.locator("button[aria-haspopup=dialog]").click();
    const review=guided.getByRole("dialog");
    await review.getByText("QA guest",{exact:true}).waitFor();
    assert(await review.locator("button.primary").isDisabled());
    await page.keyboard.press("Escape");
    await review.waitFor({state:"hidden"});
    await capture("opdateringer");
    await page.locator("section").filter({has:page.locator("#update-boot-hosts-heading")}).locator("button[aria-haspopup=dialog]").last().click();
    await review.waitFor();
    assert(await review.evaluate(d=>d.matches(":modal") && d.scrollWidth<=d.clientWidth+1));
    await review.getByRole("combobox").selectOption("shutdown");
    assert(await review.locator("button.primary").isEnabled());
    await capture("vm-opdatering");
    await review.getByRole("button",{name:t("Vent","Wait"),exact:true}).click();
    await review.waitFor({state:"hidden"});

    const retry=page.getByRole("button",{name:t("Gennemgå genstart","Review reboot"),exact:true});
    await retry.click();
    await review.waitFor();
    assert.equal(await review.getByRole("combobox").inputValue(),"");
    assert(await review.locator("button.primary").isDisabled());
    await page.keyboard.press("Escape");
    await review.waitFor({state:"hidden"});
    // Hold an old inventory poll across an action and release it after the new status.
    delayPoll=true;
    const isPoll=req=>new URL(req.url()).pathname==="/api/v1/updates";
    const pending=page.waitForRequest(isPoll,{timeout:8000});
    await page.clock.fastForward(4000);
    const old=await pending;
    const fresh=page.waitForResponse(res=>isPoll(res.request()) && res.request()!==old,{timeout:8000});
    await page.getByRole("button",{name:t("Søg efter opdateringer","Check for updates"),exact:true}).click();
    await (await fresh).finished();
    const late=page.waitForResponse(res=>res.request()===old,{timeout:8000});
    releasePoll();
    await (await late).finished();
    await page.clock.runFor(100);
    assert.equal(await page.getByText("obsolete",{exact:true}).count(),0);
    assert(await guided.isVisible());

    visibleHosts = [host, secondHost];
    await page.reload();
    await navigate(t("Gæstenetværk", "Guest networks"));
    await page.getByRole("row").filter({hasText:"eth1"}).getByRole("button",{name:secondHost.name,exact:true}).click();
    const hostPicker = uplinkPanel.getByRole("combobox", { name: t("Vært", "Host"), exact: true });
    const portPicker = uplinkPanel.getByRole("combobox", { name: t("Fysisk port", "Physical port"), exact: true });
    assert.equal(await hostPicker.inputValue(), secondHost.id);
    await portPicker.selectOption("eth1");
    await hostPicker.selectOption(host.id);
    await portPicker.selectOption("eth0");
    assert.equal(await uplinkPanel.getByText(host.name + " / eth0", { exact: true }).isVisible(), true);

    assert.deepEqual(errors, []);
    console.log("BBHYPER_REFERENCE_LAYOUT_OK", language, width);
  } finally {
    await page.close();
  }
}

(async () => {
  const server = createServer(async (request, reply) => {
    const path = new URL(request.url, "http://localhost").pathname;
    const file = path === "/" ? "index.html" : path.slice(1);
    try {
      const body = await readFile(resolve(dist, file));
      reply.writeHead(200, {
        "Content-Type": types[extname(file)] ?? "application/octet-stream",
        "Content-Security-Policy": "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'",
      }).end(body);
    } catch {
      reply.writeHead(404).end();
    }
  });
  server.on("upgrade", (request, socket) => {
    if (request.url === "/api/v1/hosts/local/vms/guest/graphical-console") replyToVNC(request, socket);
    else socket.destroy();
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  origin = "http://127.0.0.1:" + server.address().port;
  const browser = await chromium.launch({ executablePath: process.env.BBHYPER_CHROME, args: ["--no-sandbox"] });
  try {
    await check(browser, "da", 1779);
    await check(browser, "da", 1440);
    await check(browser, "en", 390);
  } finally {
    await browser.close();
    server.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
