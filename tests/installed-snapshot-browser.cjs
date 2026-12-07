const assert = require('node:assert/strict');
const { readFile } = require('node:fs/promises');
const { chromium, expect } = require('playwright/test');

async function run() {
  const origin = new URL(process.argv[2]);
  assert.equal(origin.protocol, 'https:');
  assert.equal(origin.hostname, '127.0.0.1');
  const password = (await readFile(process.argv[3], 'utf8')).replace(/\r?\n$/, '');
  const guestName = 'Filesystem snapshot fixture';
  const restoredName = 'Recovered scheduled generation';
  const browser = await chromium.launch();
  try {
    const context = await browser.newContext({ ignoreHTTPSErrors: true, locale: 'da-DK', viewport: { width: 1440, height: 900 } });
    const page = await context.newPage();
    const pageErrors = [];
    page.on('pageerror', error => pageErrors.push(error.message));

    async function read(path) {
      try {
        const response = await context.request.get(new URL(path, origin).href, { timeout: 5000 });
        return response.ok() ? await response.json() : undefined;
      } catch {
        return undefined;
      }
    }

    await expect.poll(async () => (await read('/api/v1/session'))?.setupRequired,
      { timeout: 120_000 }).toBe(false);
    await page.goto(origin.href);
    await page.getByLabel('Brugernavn eller e-mail').fill('bbhyper-ci');
    await page.getByLabel('Adgangskode').fill(password);
    await page.getByRole('button', { name: 'Log ind', exact: true }).click();
    await page.getByRole('button', { name: 'Backup og gendannelse', exact: true }).click();
    const plans = page.getByRole('region', { name: 'Snapshotplaner' });
    await plans.getByLabel('VM til snapshotplan').selectOption({ label: guestName });
    await plans.getByRole('button', { name: 'Opret snapshotplan' }).click();
    const editor = plans.getByRole('form', { name: 'Rediger snapshotplan' });
    await editor.getByLabel('Cron i UTC').fill('* * * * *');
    await editor.getByLabel('Bevar snapshots').fill('2');
    // Let the independent appliance probe observe the initial schedule before it is due.
    await expect.poll(() => new Date().getUTCSeconds(), { timeout: 12_000 }).toBeLessThan(54);
    const savedResponse = page.waitForResponse(response => response.request().method() === 'PUT' &&
      new URL(response.url()).pathname.includes('/snapshot-plans/'));
    await editor.getByRole('button', { name: 'Gem snapshotplan' }).click();
    const saved = await savedResponse;
    assert.ok(saved.ok(), `Saving the plan returned HTTP ${saved.status()}`);
    const generationsPath = new URL(saved.url()).pathname + '/generations';
    const row = plans.getByRole('row').filter({ hasText: guestName });
    await expect(row).toContainText('2 gemmes');

    let catalog;
    await expect.poll(async () => {
      catalog = await read(generationsPath);
      return catalog?.sourceState === 'stopped' && catalog.restoreCapable && catalog.generations?.length === 2;
    }, { timeout: 260_000, intervals: [1000, 2000, 2500] }).toBe(true);
    const selected = catalog.generations[1].id;
    await page.getByRole('button', { name: 'Oversigt', exact: true }).click();
    await page.getByRole('button', { name: guestName, exact: true }).first().click();
    const vm = page.getByRole('dialog', { name: guestName });
    await vm.getByRole('tab', { name: 'Snapshots', exact: true }).click();
    const form = vm.getByRole('region', { name: 'Snapshotgenerationer' });
    await form.getByRole('button', { name: new RegExp(catalog.generations[1].name) }).click();
    await expect(form.getByText(selected, { exact: true })).toBeVisible();
    await form.getByLabel('Navn på ny VM').fill(restoredName);
    const restoreResponse = page.waitForResponse(response => response.request().method() === 'POST' &&
      new URL(response.url()).pathname.endsWith('/snapshot-generations/' + selected + '/restores'));
    await form.getByRole('button', { name: 'Gendan som ny VM' }).click();
    const restored = await restoreResponse;
    assert.equal(restored.status(), 202);
    const restore = await restored.json();
    assert.equal(restore.request.generationId, selected);
    assert.equal(restore.request.name, restoredName);
    await expect(page.getByRole('heading', { name: 'Opgaver' })).toBeVisible();
    await expect(page.getByText(selected, { exact: true })).toBeVisible();
    await expect.poll(async () => (await read('/api/v1/jobs/' + restore.id))?.status,
      { timeout: 60_000 }).toBe('completed');
    const job = await read('/api/v1/jobs/' + restore.id);
    assert.equal(job.result.generationId, selected);
    assert.equal(job.result.vmId, restore.id);
    assert.deepEqual(pageErrors, []);
    console.log('BBHYPER_INSTALLED_SNAPSHOT_BROWSER_OK');
  } finally {
    await browser.close();
  }
}

run().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
