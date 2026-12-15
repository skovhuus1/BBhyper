import assert from "node:assert/strict";
import test from "node:test";
import { scopedInventory } from "../src/inventory-scope.ts";

test("reused cluster names, VLANs and guest names stay in the selected site", () => {
  const hosts = ["east", "west"].map(id => ({
    id, datacenterId: "dc-" + id, clusterId: "cl-" + id, cluster: "Production",
    capabilities: { portGroups: [{ vlan: 10, name: "LAN-" + id }] },
  }));
  const resources = hosts.flatMap(host => ["host", "vm", "container", "storage"].map(kind =>
    ({ hostId: host.id, kind, name: "same" })));
  const inventory = { hosts, resources: [...resources, {hostId:"removed", kind:"vm"}] };
  assert.deepEqual(scopedInventory(inventory, { kind:"all" }).resources, resources);
  for (const host of hosts) {
    for (const [kind,id] of [["datacenter",host.datacenterId], ["cluster",host.clusterId], ["host",host.id]]) {
      const view = scopedInventory(inventory, {kind,id});
      assert.deepEqual(view.hosts, [host]);
      assert.equal(view.hosts[0].capabilities.portGroups[0].name, "LAN-" + host.id);
      assert.deepEqual(view.resources, resources.filter(row => row.hostId === host.id));
    }
  }
  assert.deepEqual(scopedInventory(inventory, {kind:"cluster",id:"missing"}), {hosts:[],resources:[]});
});
