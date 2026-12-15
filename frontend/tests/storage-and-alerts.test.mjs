import assert from "node:assert/strict";
import test from "node:test";
import { alertSource, alertTitle } from "../src/notification-labels.ts";
import { storageRows } from "../src/storage-rows.ts";

const da = (danish) => danish;
const en = (_, english) => english;

test("recovery alerts are distinct from failed jobs in both languages", () => {
  const alert = { kind: "job.failed", severity: "critical", source: "storage.local.change" };
  assert.equal(alertTitle(alert, da), "Opgaven kræver kontrol");
  assert.equal(alertSource(alert, da), "Ændring af lokalt lager");
  assert.equal(alertTitle(alert, en), "Job requires review");
  assert.equal(alertTitle({ ...alert, severity: "warning" }, da), "Job fejlet");
  assert.equal(alertSource({ ...alert, source: "storage.zfs.pool.create" }, en), "ZFS pool creation");
  assert.equal(alertSource({ ...alert, source: "backup.restore" }, da), "Gendannelse af VM");
  assert.equal(alertSource({ ...alert, source: "vm.storage.move" }, en), "VM storage move");
  assert.equal(alertSource({ ...alert, source: "update.download" }, da), "Hentning af opdatering");
  assert.equal(alertSource({ ...alert, source: "future.operation" }, en), "future.operation");
  const host = { ...alert, kind: "host.unreachable" };
  assert.equal(alertTitle(host, da), "Vært utilgængelig");
  assert.equal(alertSource(host, da), host.source);
});

test("the summary includes host storage alongside ISO storage", () => {
  assert.equal(storageRows({}, [], []).count, 0);
  assert.equal(storageRows({ vmCreate: true }, [{ name: "ISO" }], []).count, 2);
});

test("inventory, mount options and VM references share one row per known store", () => {
  const result = storageRows({
    vmCreate: true, vmDataStores: [{ id: "a" }, { id: "b" }],
    zfs: { pools: [{ name: "tank", guid: "7" }, { name: "offline" }] },
  }, [{ storageVMStoreId: "a", name: "A" }],
  ["host", "mounted:a", "mounted:b", "zfs:7", "mounted:missing", "mounted:missing"]);
  assert.deepEqual(result.extraKeys, ["host", "mounted:b", "mounted:missing"]);
  assert.equal(result.count, 6);
});
