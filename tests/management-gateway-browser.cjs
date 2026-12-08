const assert = require("node:assert/strict");
const { readFile } = require("node:fs/promises");
const { extname, resolve } = require("node:path");
const { chromium } = require("playwright-core");

const origin = "http://127.0.0.1:19089";
const dist = resolve(process.argv[2] ?? "frontend/dist");
const type = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };
const path = "/api/v1/hosts/host-a/network/management-gateway";
const host = { id: "host-a", name: "Lab host", status: "reachable", datacenterId: "lab", datacenter: "Lab",
  capabilities: { portGroupManagement: true, vmEdit: true, portGroups: [] } };
const vm = { id: "guest", externalId: "vm", hostId: host.id, kind: "vm", name: "Lab VM", status: "stopped",
  configurationRevision: "d".repeat(64), networkVlan: 0, cpuCapacity: 2, totalMemory: 2147483648 };

async function exercise(browser, locale, width, loseConnection) {
  const t = (da, en) => locale === "da" ? da : en;
  const context = await browser.newContext({ viewport: { width, height: 900 } });
  try {
    await context.addInitScript(language => localStorage.setItem("bbhyper-language", language), locale);
    const before = { device: "eno1", gateway: "192.0.2.1" };
    const after = { device: "eno1", gateway: "192.0.2.3" };
    const revision = "a".repeat(64);
    let state = { status: "idle", before, interface: { address: "192.0.2.2/24" } };
    let previews;
    let reads = 0;
    const commands = [];
    await context.route(origin + "/**", async route => {
      const request = route.request();
      const name = new URL(request.url()).pathname;
      const reply = (json, status = 200) => route.fulfill({ json, status });
      if (name === "/api/v1/session") return reply({ csrfToken: "fixture", user: { username: "test",
        permissions: ["inventory.read", "connections.manage", "network.portgroups.manage", "vms.edit"] } });
      if (name === "/api/v1/inventory") return reply({ hosts: [host], resources: [vm] });
      if (name === path && request.method() === "GET") {
        if (loseConnection && state.status === "pending") {
          if (++reads === 1) return reply({ code: "management_gateway_unavailable" }, 502);
          state = { ...state, status: "rolled_back", secondsRemaining: 0 };
        }
        return reply(state);
      }
      if (name === path && request.method() === "POST") {
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        const command = request.postDataJSON();
        commands.push(command.action);
        assert.match(command.id, /^[0-9a-f-]{36}$/);
        if (command.action === "preview") {
          assert.equal(command.gateway, after.gateway);
          previews = command.id;
          return reply({ ...state, id: previews, status: "preview", after, revision });
        }
        assert.equal(command.id, previews);
        if (command.action === "apply") {
          assert.equal(command.gateway, after.gateway);
          assert.equal(command.revision, revision);
          state = { ...state, id: previews, status: "pending", after, revision, origin: "controller", secondsRemaining: 89 };
          return loseConnection ? reply({ code: "management_gateway_unavailable" }, 502) : reply(state);
        }
        assert.equal(command.action, "confirm");
        state = { ...state, status: "confirmed", secondsRemaining: 0 };
        return reply(state);
      }
      if (name.startsWith("/api/")) return reply([]);
      const file = name === "/" ? "index.html" : name.slice(1);
      try { return await route.fulfill({ body: await readFile(resolve(dist, file)), contentType: type[extname(file)] }); }
      catch { return route.fulfill({ status: 404 }); }
    });

    const page = await context.newPage();
    const errors = [];
    page.on("pageerror", error => errors.push(error.message));
    await page.goto(origin);
    const card = page.locator("#network-management details");
    const title = card.locator("summary").filter({ hasText: t("Management-gateway", "Management gateway") });
    await page.getByRole("button", { name: vm.name, exact: true }).first().click();
    const dialog = page.getByRole("dialog", { name: vm.name, exact: true });
    await dialog.getByRole("tab", { name: t("Netværk", "Network"), exact: true }).click();
    await dialog.getByRole("button", { name: t("Klargør netværk", "Set up network"), exact: true }).press("Enter");
    const back = page.getByRole("button", { name: t("Tilbage til VM-netværk", "Back to VM network"), exact: true });
    await back.waitFor();
    assert.equal(await back.evaluate(button => button === document.activeElement), true);
    await page.getByRole("heading", { name: t("Lokale portgrupper", "Local port groups"), exact: true }).waitFor();
    assert.equal(await title.count(), 0);
    await back.press("Enter");
    await dialog.getByRole("button", { name: t("Luk", "Close"), exact: true }).click();
    if (width <= 832) await page.getByRole("button", { name: t("Navigation", "Navigation"), exact: true }).press("Enter");
    await page.getByRole("button", { name: t("Gæstenetværk", "Guest networks"), exact: true }).first().click();
    await page.getByRole("tab", { name: t("Management-gateway", "Management gateway"), exact: true }).click();
    await title.press("Enter");
    await card.getByText(before.gateway, { exact: true }).waitFor();
    await card.getByRole("textbox", { name: t("Ny IPv4-gateway", "New IPv4 gateway"), exact: true }).fill(after.gateway);
    await card.getByRole("button", { name: t("Forhåndsvis", "Preview"), exact: true }).press("Enter");
    await card.getByText(after.gateway, { exact: true }).waitFor();
    assert.deepEqual(commands, ["preview"]);
    await card.getByRole("button", { name: t("Prøv gateway i 90 sekunder", "Try gateway for 90 seconds") }).press("Enter");
    if (loseConnection) {
      await card.getByText("The connection was interrupted. The panel is retrying the status check.", { exact: true }).waitFor();
      await card.getByText("The previous gateway was restored.", { exact: true }).waitFor();
      await card.getByText(before.gateway, { exact: true }).waitFor();
      assert.deepEqual(commands, ["preview", "apply"]);
    } else {
      await card.getByText("Afventer bekræftelse · 89 sekunder", { exact: true }).waitFor();
      await card.getByRole("button", { name: "Gem gateway", exact: true }).press("Enter");
      await card.getByText("Den nye gateway er gemt.", { exact: true }).waitFor();
      assert.deepEqual(commands, ["preview", "apply", "confirm"]);
    }
    assert.equal(await card.evaluate(element => element.scrollWidth <= element.clientWidth + 1), true);
    assert.deepEqual(errors, []);
    console.log(`BBHYPER_MANAGEMENT_GATEWAY_BROWSER_OK ${locale} ${width}px`);
  } finally {
    await context.close();
  }
}

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.BBHYPER_CHROME, args: ["--no-sandbox"] });
  try {
    await Promise.all([exercise(browser, "da", 1440, false), exercise(browser, "en", 390, true)]);
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
