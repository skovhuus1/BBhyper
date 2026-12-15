import type { GuestUplink, Host, Resource } from "./api";

type Group = NonNullable<Host["capabilities"]["portGroups"]>[number];
export function networkPath(host:string,group:Group,resources:Resource[],ports?:GuestUplink[] | null) {
  function matches(vlan?:number,generation?:string) {
    return vlan===group.vlan && (generation ?? "")===(group.generation ?? "");
  }
  const guests=resources.filter(vm=>vm.hostId===host && vm.kind==="vm" &&
    (matches(vm.networkVlan,vm.networkGeneration)||vm.additionalNetworkAdapters?.some(adapter=>matches(adapter.vlan,adapter.generation))));
  const candidates=ports?.filter(port=>port.binding?.groups.some(item=>item.vlan===group.vlan));
  const links=candidates?.filter(port=>port.binding?.groups.some(item=>matches(item.vlan,item.generation)));
  const mismatch=candidates?.length!==links?.length;
  return {guests,links,mismatch};
}

export type Issue = "unavailable" | "stale" | "vlan" | "generation" | "mode" | "unknown" | "down" | "mtu" | "tag" | "guest";
export type Inventory = {hostId:string;ports:GuestUplink[] | null}[];

// Compare observations only. An absent physical uplink may be intentional on
// overlay networks, so this is not a certificate of end-to-end connectivity.
export function compareNetworks(vm:Resource,from:Host,to:Host,inventory:Inventory) {
  const adapters=[
    {slot:0,vlan:vm.networkVlan,generation:vm.networkGeneration,mtu:vm.networkMtu,linkUp:vm.networkLinkUp},
    ...(vm.additionalNetworkAdapters ?? [])
  ];
  return adapters.filter(nic=>nic.vlan).map(nic=>{
    const issues=new Set<Issue>();
    if(vm.stale || vm.hostId!==from.id) issues.add("stale");
    if(from.status!=="reachable" || to.status!=="reachable") issues.add("unavailable");
    if(vm.status==="running" && nic.linkUp===false) issues.add("guest");
    function inspect(host:Host) {
      const group=host.capabilities.portGroups?.find(item=>item.vlan===nic.vlan);
      if(!group) {issues.add("vlan");return;}
      if((group.generation??"")!==(nic.generation??"")) issues.add("generation");
      if(group.internetSharing) return {group,links:[],mtu:undefined};
      const {links,mismatch}=networkPath(host.id,group,[],inventory.find(record=>record.hostId===host.id)?.ports);
      if(mismatch) issues.add("generation");
      if(!links?.length) issues.add("unknown");
      if(links?.some(link=>!link.linkUp)) issues.add("down");
      const mtu=links?.length ? Math.min(...links.map(link=>link.device.mtu)) : undefined;
      if(!mtu) issues.add("unknown");
      else if(nic.mtu && nic.mtu>mtu) issues.add("mtu");
      return {group,links:links??[],mtu};
    }
    const source=inspect(from),target=inspect(to);
    if(source && target) {
      if(Boolean(source.group.internetSharing)!==Boolean(target.group.internetSharing)) issues.add("mode");
      if(source.mtu && target.mtu && source.mtu!==target.mtu) issues.add("mtu");
      const tags=(links:GuestUplink[])=>[...new Set(links.map(l=>Boolean(l.binding?.untagged)))].sort().join();
      if(source.links.length && target.links.length && tags(source.links)!==tags(target.links)) issues.add("tag");
    }
    return {nic,source,target,issues:[...issues]};
  });
}
