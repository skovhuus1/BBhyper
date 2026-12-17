import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import type { Host, Resource, GuestUplink } from "./api";
import type { Translate } from "./i18n";
import "./switch-map.css";

type Group = NonNullable<Host["capabilities"]["portGroups"]>[number];
type Props = {
  host: Host; resources: Resource[]; ports?: GuestUplink[] | null; t: Translate;
  openVM?: (id:string)=>void; openPorts:()=>void; openGroups:()=>void;
  renderMove?: (vm:Resource, group:Group, close:()=>void)=>ReactNode;
  rate?: (port:GuestUplink)=>string;
};
const shapes = {
  vm:"M3 4H21V17H3Z M12 17V21 M7 21H17",
  group:"M8 3H16V9H8Z M12 9V13 M5 16V13H19V16 M2 16H8V21H2Z M16 16H22V21H16Z",
  sw:"M2 5H22V19H2Z M5 10H17L14 7 M19 14H7L10 17",
  port:"M3 3H21V17H16V21H8V17H3Z M7 7V11 M12 7V11 M17 7V11",
};
function Icon({kind}:{kind:keyof typeof shapes}) {
  return <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinejoin="round" strokeLinecap="round" aria-hidden="true"><path d={shapes[kind]}/></svg>;
}

export function SwitchMap({host,resources,ports,t,openVM,openGroups,openPorts,renderMove,rate}:Props) {
  const groups=host.capabilities.portGroups??[];
  const name=(g:Group)=>g.internetSharing?t("Internetdeling","Internet sharing"):g.vlan===1?t("Lokalt gæstenet","Local guest network"):g.name;
  const online=host.status==="reachable";
  const adapters=resources.filter(vm=>vm.kind==="vm" && vm.hostId===host.id).flatMap(vm=>[
    {slot:0,vlan:vm.networkVlan,generation:vm.networkGeneration,macAddress:vm.networkMac,observedIps:vm.networkObservedIps,linkUp:vm.networkLinkUp},
    ...(vm.additionalNetworkAdapters??[]),
  ].filter(n=>n.vlan || !n.slot).map(n=>({vm,...n,key:vm.id+"-"+n.slot,
    group:groups.find(g=>g.vlan===n.vlan && (g.generation??"")===(n.generation??""))})));
  const [picked,pick]=useState("");
  const [drag,dragging]=useState("");
  const [over,hover]=useState(0);
  const [paused,pause]=useState(false);
  const [info,inspect]=useState<"vm"|"group"|"sw"|"port">("vm");
  const [vlan,focusGroup]=useState(0);
  const [device,focusDevice]=useState("");
  const [pending,plan]=useState<{key:string;target:Group;revision?:string}>();
  const current=adapters.find(n=>n.key===picked)??adapters[0];
  const chosen=groups.find(g=>g.vlan===vlan)??current?.group??groups[0];
  const target=pending && groups.find(g=>g.vlan===pending.target.vlan&&g.generation===pending.target.generation);
  const port=ports?.find(p=>p.device.interface===device)??ports?.[0];
  const groupOf=(p:GuestUplink,g?:Group)=>!!g && p.binding?.groups.some(b=>b.vlan===g.vlan && (b.generation??"")===(g.generation??""));
  const canMove=(n:typeof current)=>!!(renderMove&&online&&host.capabilities.vmEdit&&n&&!n.slot&&!n.vm.stale&&n.vm.configurationRevision&&n.vm.cpuCapacity&&n.vm.totalMemory);
  function choose(key:string){pick(key);inspect("vm");focusGroup(0);plan(undefined)}
  function propose(key:string,g:Group) {
    const n=adapters.find(item=>item.key===key);
    if(!n||!canMove(n)||n.group===g)return;
    choose(key);plan({key,target:g,revision:n.vm.configurationRevision});
  }
  const map=useRef<HTMLDivElement>(null);
  const [lines,setLines]=useState<string[]>([]);
  const edges:[string,string,string][]=[];
  const selected=pending?target:info==="vm"&&current?current.group:chosen;
  const active=online && current?.vm.status==="running"&&!current.vm.stale&&!current.vm.paused&&current.linkUp!==false;
  adapters.forEach((n,i)=>{
    if(n.group)edges.push(["vm"+i,"g"+n.group.vlan,n===current&&!pending&&n.group===selected?(active?"on":"focus"):""]);
    if(n===current&&target)edges.push(["vm"+i,"g"+target.vlan,"proposal"]);
  });
  groups.forEach(g=>edges.push(["g"+g.vlan,"switch",selected===g?(pending?"proposal":"focus"):""]));
  ports?.forEach((p,i)=>edges.push(["switch","p"+i,!p.binding?"off":!p.linkUp?"fault":groupOf(p,selected)?(pending?"proposal":"focus"):""]));
  if(groups.some(g=>g.internetSharing)) edges.push(["switch","nat",selected?.internetSharing?"focus":""]);
  const signature=JSON.stringify(edges.map(([from,to])=>[from,to]));
  useLayoutEffect(()=>{
    const root=map.current!;
    function draw(){
      const base=root.getBoundingClientRect();
      const bounds=(id:string)=>root.querySelector('[data-node="'+id+'"]')!.getBoundingClientRect();
      setLines((JSON.parse(signature) as string[][]).map(([from,to])=>{
        const a=bounds(from),b=bounds(to);
        const x=a.right-base.left,y=a.top+a.height/2-base.top,u=b.left-base.left,v=b.top+b.height/2-base.top,k=(x+u)/2;
        return "M"+x+" "+y+" C"+k+" "+y+" "+k+" "+v+" "+u+" "+v;
      }));
    }
    const observer=new ResizeObserver(draw);
    observer.observe(root);root.querySelectorAll("[data-node]").forEach(n=>observer.observe(n));draw();
    return ()=>observer.disconnect();
  },[signature]);
  const detailTitle=info==="sw"?"Open vSwitch":info==="port"?port?.device.interface:info==="group"?chosen&&name(chosen):current?.vm.name;
  return <div className="sm">
    <div className="sm-tools">
      <span>{renderMove?t("Træk et primært netkort til en portgruppe, eller vælg en ny forbindelse nedenfor.","Drag a primary adapter to a port group or select a connection below."):t("Vælg et led for at se detaljer.","Select a node for details.")}</span>
      <button type="button" onClick={()=>pause(!paused)}>{paused?t("Vis flow","Show flow"):t("Sæt flow på pause","Pause flow")}</button>
    </div>
    <div className="sm-scroll">
    <div className="sm-board" ref={map} data-paused={paused}>
      <svg className="sm-lines" aria-hidden="true">{edges.map(([from,to,kind],i)=>kind!=="off"&&<path key={from+to} d={lines[i]} className={kind+(from.startsWith("vm")?" mobile":"")}/>)}</svg>
      <div><h4>{t("Virtuelle netkort","VM adapters")} · {adapters.length}</h4>
        {!adapters.length&&<p>{t("Ingen VM’er","No VMs")}</p>}
        {adapters.map((n,i)=><button type="button" key={n.key} data-node={"vm"+i} aria-pressed={current===n&&info==="vm"}
          draggable={canMove(n)} onDragStart={e=>{dragging(n.key);e.dataTransfer.effectAllowed="move";e.dataTransfer.setData("text/plain",n.vm.name)}}
          onDragEnd={()=>{dragging("");hover(0)}} onClick={()=>choose(n.key)}>
          <Icon kind="vm"/><strong>{n.vm.name}</strong><small>VIF #{n.slot} · {n.vm.stale||!online?t("Ukendt","Unknown"):n.vm.status==="running"&&!n.vm.paused?n.observedIps?.[0]??t("Kører","Running"):n.vm.paused?t("Pause","Paused"):n.vm.status==="stopped"?t("Stoppet","Stopped"):n.vm.status}</small>
        </button>)}
      </div>
      <div><h4>{t("Portgrupper","Port groups")} · {groups.length}</h4>
        {groups.map(g=><button type="button" key={g.vlan} data-node={"g"+g.vlan} data-drop={over===g.vlan} aria-pressed={selected===g}
          onDragOver={e=>{if(drag){e.preventDefault();hover(g.vlan)}}} onDragLeave={()=>hover(0)}
          onDrop={e=>{e.preventDefault();if(drag) propose(drag,g);hover(0);dragging("")}}
          onClick={()=>{plan(undefined);focusGroup(g.vlan);inspect("group")}}>
          <Icon kind="group"/><strong>{name(g)}</strong>
          <small>{g.internetSharing?"NAT":host.capabilities.defaultLANUntagged&&g.vlan===host.capabilities.defaultLANVlan?t("Utagget","Untagged"):"VLAN"} · {g.vlan}</small></button>)}
      </div>
      <div><h4>{t("Virtuel switch","Virtual switch")}</h4><div className="sm-middle">
        <button type="button" data-node="switch" aria-pressed={info==="sw"} onClick={()=>{plan(undefined);inspect("sw")}}>
          <Icon kind="sw"/><strong>Open vSwitch</strong><small>{host.name}</small>
          <span className="sm-sockets">{groups.map(g=><i key={g.vlan} data-lit={selected===g}/>)}</span>
        </button></div></div>
      <div><h4>{t("Udgående forbindelser","Egress")}</h4><div className="sm-middle">
        {ports?.map((p,i)=><button key={p.device.interface} type="button" data-node={"p"+i} aria-pressed={!!groupOf(p,selected)} data-fault={!p.linkUp}
          onClick={()=>{plan(undefined);focusDevice(p.device.interface);inspect("port");focusGroup(p.binding?.groups[0]?.vlan??0)}}>
          <Icon kind="port"/><strong>{p.device.interface}</strong>
          <small>{!p.linkUp?t("Link nede","Link down"):!p.binding?t("Ikke tilknyttet","Unbound"):p.binding.untagged?t("Utagget LAN","Untagged LAN"):"802.1Q"}</small></button>)}
        {!ports?.length&&<p>{ports?t("Ingen porte","No ports"):t("Portstatus ukendt","Port status unknown")}</p>}
        {groups.some(g=>g.internetSharing)&&<button type="button" data-node="nat" aria-pressed={!!selected?.internetSharing}
          onClick={()=>{plan(undefined);focusGroup(groups.find(g=>g.internetSharing)!.vlan);inspect("group")}}>
          <Icon kind="port"/><strong>NAT</strong><small>172.30.254.0/24</small></button>}
      </div></div>
    </div></div>
    <div className="sm-inspect">
      <div><strong>{detailTitle??"—"}</strong>
        <p>{info==="vm"&&current?<>{current.macAddress} · {current.group?name(current.group):t("Ingen gyldig portgruppe","No valid port group")} {current.vlan?"· VLAN "+current.vlan:""}</>:
        info==="port"&&port?<>MTU {port.device.mtu} · {port.linkUp?t("Oppe","Up"):t("Nede","Down")} {rate?.(port)}</>:
        info==="sw"?t("Vælg en portgruppe for at følge forbindelsen gennem switchen.","Select a port group to trace its path through the switch."):
        chosen&&<>VLAN {chosen.vlan} · {adapters.filter(n=>n.group===chosen).length} VIF</>}</p>
      </div>
      {info==="vm"&&canMove(current)&&<select aria-label={t("Flyt primært netkort","Move primary adapter")} value={target?.vlan??""}
        onChange={e=>{const g=groups.find(x=>x.vlan===+e.target.value);if(g)propose(current.key,g);else plan(undefined)}}>
        <option value="">{t("Flyt til portgruppe…","Move to port group…")}</option>
        {groups.filter(g=>g!==current.group).map(g=><option key={g.vlan} value={g.vlan}>{name(g)} · {g.vlan}</option>)}
      </select>}
      {info==="vm"?current&&openVM&&<button type="button" onClick={()=>openVM(current.vm.id)}>{t("Netkort og IP","Adapters and IP")} →</button>:
        <button type="button" onClick={info==="group"?openGroups:openPorts}>{info==="group"?t("Portgrupper","Port groups"):t("Fysiske uplinks","Physical uplinks")} →</button>}
    </div>
    {selected&&!selected.internetSharing&&ports&&!ports.some(p=>groupOf(p,selected)&&p.linkUp)&&<p role="status">{t("Ingen aktiv fysisk port på denne portgruppe. Kontrollér uplink eller et eventuelt overlay.","No active physical port on this group. Check the uplink or overlay.")}</p>}
    {pending&&<div className="sm-preview" role="region" aria-label={t("Foreslået ændring","Proposed change")}>
      <strong>{t("Forslag","Preview")} · {current?.vm.name} · VIF #0 · {current?.group?name(current.group):"—"} → {name(pending.target)}</strong>
      {!target||!canMove(current)||current.key!==pending.key||current.vm.configurationRevision!==pending.revision?
        <p role="alert">{t("Konfigurationen er ændret. Vælg igen.","Configuration changed. Select again.")}</p>:
        current.vm.status!=="stopped"?<p>{t("Stop VM’en før skiftet. Intet er ændret.","Stop the VM before switching. Nothing has changed.")}</p>:
        <div key={current.key+"/"+target.vlan}>{renderMove?.(current.vm,target,()=>plan(undefined))}</div>}
      {(!target||!canMove(current)||current?.vm.status!=="stopped"||current?.key!==pending.key||current?.vm.configurationRevision!==pending.revision)&&
        <button type="button" onClick={()=>plan(undefined)}>{t("Annullér","Cancel")}</button>}
    </div>}
    <small>{t("Linjerne viser konfigurationen, ikke målte pakker. Stiplede linjer viser forslag.","Lines show configuration, not measured packets. Dashed lines indicate proposed changes.")}</small>
  </div>;
}
