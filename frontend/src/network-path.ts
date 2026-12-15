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
