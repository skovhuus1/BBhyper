import type { Inventory } from "./api";

export type Scope = { kind: "all" } | { kind: "datacenter" | "cluster" | "host"; id: string };

// Scope by immutable IDs. Names and VLAN numbers can repeat across sites.
export function scopedInventory(inventory: Inventory, scope: Scope) {
  const hosts = inventory.hosts.filter(host => {
    switch (scope.kind) {
      case "all": return true;
      case "datacenter": return scope.id === host.datacenterId;
      case "cluster": return scope.id === host.clusterId;
      case "host": return scope.id === host.id;
    }
  });
  const ids = new Set(hosts.map(host => host.id));
  return { hosts, resources: inventory.resources.filter(resource => ids.has(resource.hostId)) };
}
