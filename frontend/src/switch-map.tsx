import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import type { Host, Resource, GuestUplink } from "./api";
import type { Translate } from "./i18n";
import "./switch-map.css";
import { TrafficGraph } from "./traffic-graph";
import type { MetricHistory } from "./api";
function Device(){return <svg aria-hidden="true" className="hardware" viewBox="0 0 200 156" fill="none">
<defs>{[["#a7a5ff","#5348d8"],["#6259ee","#2e297e"],["#c8d1ff","#7266ee"],["#5955d4","#201955"]].map(([a,b],i)=><linearGradient key={i} id={"h"+i} x1="0" x2="1" y1="0" y2="1"><stop stopColor={a}/><stop offset="1" stopColor={b}/></linearGradient>)}</defs>
{[40,20,0].map((y,i)=><g key={y} transform={"translate(0 "+y+")"}>
<path d="M12 50L100 87L188 50V65Q188 68 184 70L105 105Q100 107 95 105L16 70Q12 68 12 65Z" fill="url(#h1)" stroke="#989aff"/>
<path d="M100 90L188 50V65Q188 68 184 70L100 106Z" fill="url(#h3)"/>
<path d="M15 46L95 11Q100 9 105 11L185 46Q192 50 185 54L105 90Q100 92 95 90L15 54Q8 50 15 46Z" fill={i===2?"url(#h2)":"url(#h0)"} stroke="#cfcbff" strokeWidth="1.5"/>
{Array.from({length:8},(_,j)=><g key={j}><path d={"M"+(20+9*j)+" "+(60+4*j)+"l6 2.7v6l-6-2.7Z"} fill="#141544"/><circle cx={23+9*j} cy={63+4*j} r="1.5" fill={(j+i)%3?"#50ffdb":"#7775ff"}/><path d={"M"+(113+j*9)+" "+(90-j*4)+"v5"} stroke="#121435" strokeWidth="3"/></g>)}</g>)}
<path d="M63 48L103 30M86 29L106 29L105 38M137 52L97 70M114 71L94 71L95 62M74 61L125 38" stroke="white" strokeWidth="5" strokeLinecap="round" strokeLinejoin="round"/></svg>}


type Group = NonNullable<Host["capabilities"]["portGroups"]>[number];
type Props = {
  history?: MetricHistory; host: Host; resources: Resource[]; ports?: GuestUplink[] | null; t: Translate;
  openVM?: (id:string)=>void; openPorts:()=>void; openGroups:()=>void;
  renderMove?: (vm:Resource, group:Group, slot:number, close:()=>void)=>ReactNode;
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

export function SwitchMap({history,host,resources,ports,t,openVM,openGroups,openPorts,renderMove,rate}:Props) {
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
  function connectionLabel(group:Group){
    if(group.internetSharing)return "NAT · "+group.vlan;
    const bindings=ports?.filter(p=>groupOf(p,group))??[];
    if(bindings.length&&bindings.every(p=>p.binding?.untagged))return t("Utagget LAN","Untagged LAN");
    if(bindings.some(p=>p.binding?.untagged))return t("Blandet · VLAN ","Mixed · VLAN ")+group.vlan;
    return "VLAN "+group.vlan;
  }
  const canMove=(n:typeof current)=>!!(renderMove&&online&&n&&!n.vm.stale&&n.vm.configurationRevision&&
    (n.slot?host.capabilities.vmMultipleNetworkAdapters:host.capabilities.vmEdit&&n.vm.cpuCapacity&&n.vm.totalMemory));
  function choose(key:string){pick(key);inspect("vm");focusGroup(0);plan(undefined)}
  function propose(key:string,g:Group) {
    const n=adapters.find(item=>item.key===key);
    if(!n||!canMove(n)||n.group===g||(n.slot&&!g.generation))return;
    choose(key);plan({key,target:g,revision:n.vm.configurationRevision});
  }
  const map=useRef<HTMLDivElement>(null);
  const [lines,setLines]=useState<string[]>([]);
  const edges:[string,string,string][]=[];
  const selected=info==="sw"?undefined:pending?target:info==="vm"&&current?current.group:chosen;
  const active=online && current?.vm.status==="running"&&!current.vm.stale&&!current.vm.paused&&current.linkUp!==false;
  adapters.forEach((n,i)=>{
    if(n.group)edges.push(["vm"+i,"g"+n.group.vlan,(info==="vm"?n===current:info!=="sw")&&!pending&&n.group===selected?(active?"on":"focus"):""]);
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
      const headers=root.querySelectorAll("h4");
      const stacked=headers[2].getBoundingClientRect().top>headers[1].getBoundingClientRect().bottom;
      setLines((JSON.parse(signature) as string[][]).map(([from,to])=>{
        const a=bounds(from),b=bounds(to);
        const x=a.right-base.left,y=a.top+a.height/2-base.top,u=b.left-base.left,v=b.top+b.height/2-base.top,k=(x+u)/2;
        // In the stacked layout route the links around the cards, including wrapped uplinks.
        if(stacked&&to==="switch"){
          const rail=base.width-6;
          return "M"+x+" "+y+" H"+rail+" V"+v+" H"+(b.right-base.left);
        }
        if(stacked&&from==="switch"){
          const rail=6;
          return "M"+(a.left-base.left)+" "+y+" H"+rail+" V"+(b.top-base.top-5)+" H"+(u+b.width/2)+" V"+(b.top-base.top);
        }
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
      <span>{renderMove?t("Træk et netkort til en portgruppe, eller vælg en ny forbindelse nedenfor.","Drag an adapter to a port group or select a connection below."):t("Vælg et led for at se detaljer.","Select a node for details.")}</span>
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
          <small>{connectionLabel(g)}</small></button>)}
      </div>
      <div><h4>{t("Virtuel switch","Virtual switch")}</h4><div className="sm-middle">
        <button type="button" data-node="switch" aria-pressed={info==="sw"} onClick={()=>{plan(undefined);inspect("sw")}}>
          <Device/><strong>Open vSwitch</strong><small>{host.name}</small>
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
      <div className="summary">
        <small>{{vm:t("Virtuelt netkort","VM adapter"),group:t("Portgruppe","Port group"),port:t("Fysisk port","Physical port"),sw:t("Virtuel switch","Virtual switch")}[info]}</small>
        <h3><Icon kind={info}/>{detailTitle??"—"}</h3>
        {info==="vm"&&current&&<div>VIF #{current.slot} · {active?current.observedIps?.join(", ")||t("Kører","Running"):current.vm.stale||!online?t("Ukendt","Unknown"):current.vm.status==="stopped"?t("Stoppet","Stopped"):current.vm.status}</div>}
        <p>{info==="vm"&&current?<>{current.macAddress} · {current.group?name(current.group):t("Ingen gyldig portgruppe","No valid port group")} {current.vlan?t("· Internt VLAN ","· Internal VLAN ")+current.vlan:""}</>:
        info==="port"&&port?<>MTU {port.device.mtu} · {port.linkUp?t("Oppe","Up"):t("Nede","Down")} {rate?.(port)}</>:
        info==="sw"?t("Vælg en portgruppe for at følge forbindelsen gennem switchen.","Select a port group to trace its path through the switch."):
        chosen&&<>VLAN {chosen.vlan} · {adapters.filter(n=>n.group===chosen).length} VIF</>}</p>
      </div>
      {history&&<TrafficGraph history={history} t={t}/>}
      {info==="vm"&&canMove(current)&&<select aria-label={current.slot?t("Flyt netkort","Move adapter")+" VIF #"+current.slot:t("Flyt primært netkort","Move primary adapter")} value={target?.vlan??""}
        onChange={e=>{const g=groups.find(x=>x.vlan===+e.target.value);if(g)propose(current.key,g);else plan(undefined)}}>
        <option value="">{t("Flyt til portgruppe…","Move to port group…")}</option>
        {groups.filter(g=>g!==current.group&&(!current.slot||g.generation)).map(g=><option key={g.vlan} value={g.vlan}>{name(g)} · {g.vlan}</option>)}
      </select>}
      {info==="vm"?current&&openVM&&<button type="button" onClick={()=>openVM(current.vm.id)}>{t("Netkort og IP","Adapters and IP")} →</button>:
        <button type="button" onClick={info==="group"?openGroups:openPorts}>{info==="group"?t("Portgrupper","Port groups"):t("Fysiske uplinks","Physical uplinks")} →</button>}
    </div>
    {selected&&!selected.internetSharing&&ports&&!ports.some(p=>groupOf(p,selected)&&p.linkUp)&&<p role="status">{t("Ingen aktiv fysisk port på denne portgruppe. Kontrollér uplink eller et eventuelt overlay.","No active physical port on this group. Check the uplink or overlay.")}</p>}
    {pending&&<div autoFocus tabIndex={-1} className="sm-preview" role="region" aria-label={t("Foreslået ændring","Proposed change")}>
      <strong>{t("Forslag","Preview")} · {current?.vm.name} · VIF #{current?.slot} · {current?.group?name(current.group):"—"} → {name(pending.target)}</strong>
      {!target||!canMove(current)||current.key!==pending.key||current.vm.configurationRevision!==pending.revision?
        <p role="alert">{t("Konfigurationen er ændret. Vælg igen.","Configuration changed. Select again.")}</p>:
        current.vm.status!=="stopped"?<p>{t("Stop VM’en før skiftet. Intet er ændret.","Stop the VM before switching. Nothing has changed.")}</p>:
        <div key={current.key+"/"+target.vlan+"/"+target.generation+"/"+pending.revision}>{renderMove?.(current.vm,target,current.slot,()=>plan(undefined))}</div>}
      {(!target||!canMove(current)||current?.vm.status!=="stopped"||current?.key!==pending.key||current?.vm.configurationRevision!==pending.revision)&&
        <button type="button" onClick={()=>plan(undefined)}>{t("Annullér","Cancel")}</button>}
    </div>}
    <small>{t("Linjerne viser konfigurationen, ikke målte pakker. Stiplede linjer viser forslag.","Lines show configuration, not measured packets. Dashed lines indicate proposed changes.")}</small>
  </div>;
}
