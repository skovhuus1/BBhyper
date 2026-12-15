import { useState } from "react";
import type { Host, Resource } from "./api";
import type { Translate } from "./i18n";
import { compareNetworks, type Inventory, type Issue } from "./network-path";

export function NetworkCheck({host,hosts,resources,inventory,t,openUplinks}:{
  host:Host; hosts:Host[]; resources:Resource[]; inventory:Inventory; t:Translate; openUplinks:(host:string)=>void;
}) {
  const [id,choose]=useState("");
  const [destination,setDestination]=useState("");
  const guests=resources.filter(vm=>vm.kind==="vm" && vm.hostId===host.id);
  const targets=hosts.filter(other=>other.id!==host.id);
  const vm=guests.find(item=>item.id===id);
  const target=targets.find(item=>item.id===destination);
  const paths=vm && target ? compareNetworks(vm,host,target,inventory) : undefined;
  const labels:Record<Issue,string>={
    unavailable:t("En vært er utilgængelig","A host is unreachable"),
    stale:t("VM-data er forældede","VM data is stale"),
    vlan:t("VLAN mangler","VLAN missing"),
    generation:t("Portgruppe eller binding har en anden generation","Port group or binding generation differs"),
    mode:t("Forskellig NAT-konfiguration","Different NAT configuration"),
    tag:t("Forskellig VLAN-tagging","Different VLAN tagging"),
    down:t("Uplink uden link","Uplink down"),
    guest:t("Gæstens netkort er nede","Guest adapter down"),
    mtu:t("MTU passer ikke","MTU mismatch"),
    unknown:t("Uplink eller MTU kan ikke bekræftes. Kontrollér eventuel VXLAN.","Cannot verify uplink or MTU. Check VXLAN if applicable.")
  };
  function details(path:NonNullable<typeof paths>[number]["source"]) {
    if(!path) return "—";
    if(path.group.internetSharing) return "NAT";
    return <>{path.group.name}<br/>{path.links.map(link=>link.device.interface+" · MTU "+link.device.mtu+(link.linkUp?"":" ↓")).join(", ")||"—"}</>;
  }
  return <section className="surface net-path">
    <header className="section-heading"><h2>{t("Kontrollér netværk før flytning","Check networking before moving")}</h2></header>
    {!targets.length||!guests.length ? <p>{t("Vælg en kildevært med mindst én VM. Der skal også være en anden vært i den valgte visning.","Select a source with at least one VM. Another host must also be in view.")}</p> :
    <div className="fields vm-fields">
      <label>VM · {host.name}<select value={vm?.id??""} onChange={event=>choose(event.target.value)}>
        <option value="">{t("Vælg VM","Select VM")}</option>
        {guests.map(item=><option key={item.id} value={item.id}>{item.name}</option>)}
      </select></label>
      <label>{t("Målvært","Target host")}<select value={target?.id??""} onChange={event=>setDestination(event.target.value)}>
        <option value="">{t("Vælg vært","Select host")}</option>
        {targets.map(item=><option key={item.id} value={item.id}>{item.datacenter} / {item.name}</option>)}
      </select></label>
    </div>}
    {paths && target && (paths.length ? <>
      <div className="table-wrap"><table><thead><tr>
        <th>{t("Netkort","Adapter")}</th><th>{host.name}</th><th>{target.name}</th><th>{t("Kontrol","Checks")}</th>
      </tr></thead><tbody>{paths.map(({nic,source,target:to,issues})=><tr key={nic.slot}>
        <td>{nic.slot===0?t("Primært","Primary"):"NIC "+nic.slot} · VLAN {nic.vlan}{nic.mtu?" · MTU "+nic.mtu:""}</td>
        <td>{details(source)}</td><td>{details(to)}</td>
        <td>{issues.length ? issues.map(issue=><div key={issue}>• {labels[issue]}</div>) : t("Ingen fundne afvigelser","No differences detected")}</td>
      </tr>)}</tbody></table></div>
      <footer><span>{t("Kontrollen bruger inventaret. Den sender ingen testtrafik og flytter ingen VM’er.","Checks inventory only. No test traffic is sent and no VM is moved.")}</span>
        <button type="button" className="secondary" onClick={()=>openUplinks(target.id)}>{t("Se målværtens uplinks","View target uplinks")}</button></footer>
    </> : <p>{t("Ingen tilsluttede netkort.","No attached adapters.")}</p>)}
  </section>;
}
