import type { Host, Resource } from "./api";
import type { VMStoreKey } from "./vm-disk-locations";

export function storageRows(capabilities: Host["capabilities"], local: Resource[], diskKeys: Iterable<VMStoreKey>) {
  const pools = capabilities.zfs?.pools ?? [];
  const storeNames = new Map<VMStoreKey, string>();
  for (const resource of local) {
    if (resource.storageVMStoreId) storeNames.set(`mounted:${resource.storageVMStoreId}`, resource.name);
  }
  for (const pool of pools) {
    if (pool.guid) storeNames.set(`zfs:${pool.guid}`, pool.name);
  }
  const mountOptions = new Map((capabilities.vmDataStores ?? []).map(store => [store.id, store]));
  const keys = new Set<VMStoreKey>();
  if (capabilities.vmCreate) keys.add("host");
  for (const id of mountOptions.keys()) keys.add(`mounted:${id}`);
  for (const key of diskKeys) keys.add(key);
  const extraKeys = [...keys].filter(key => !storeNames.has(key));
  return { local, pools, storeNames, mountOptions, extraKeys, count: local.length + pools.length + extraKeys.length };
}
