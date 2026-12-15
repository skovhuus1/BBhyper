import { useEffect, useState } from "react";
import { api, type Host } from "./api";
import { addresses, assignment, type Plan } from "./ipam";
import { errorText, type Translate } from "./i18n";
import "./addresses.css";

const endpoint="/network/addresses";

export type StaticSettings={address:string;gateway:string;dns:string;loading:boolean};
export function StaticAddress({host,vlan,generation,name,prefix,canManage,t,onChange}:{
  onChange:(value:StaticSettings|undefined)=>void;host:string;vlan:number;generation?:string;name:string;prefix:"guest"|"cloud";canManage:boolean;t:Translate;
}){
  const [values,set]=useState({address:"",gateway:"",dns:""});
  const [busy,lock]=useState(false);
  const [notice,notify]=useState("");
  useEffect(()=>{
    onChange({...values,loading:busy});
    return ()=>onChange(undefined);
  },[values,busy,onChange]);
  async function lookup(){
    lock(true);notify("");
    try{
      const data=await api<Plan>(endpoint);
      const result=assignment(data,host,vlan,generation,name);
      if(result)set(result);
      notify(result?t("Reservation indlæst","Reservation loaded"):t("Ingen ledig reservation til VM-navn, vært og VLAN.","No unused reservation matches this VM name, host and VLAN."));
    }catch(error){notify(errorText(error,t));}finally{lock(false);}
  }
  return <>
    {canManage && <div className="full vm-heading-actions">
      <button type="button" className="secondary" disabled={busy} onClick={lookup}>{t("Hent reservation","Load reservation")}</button>
      <span role="status">{notice}</span>
    </div>}
    {(["address","gateway","dns"] as const).map(field=><label key={field}>
      {field==="address"?t("Statisk IPv4","Static IPv4"):field==="gateway"?t("Gateway (valgfri)","Gateway (optional)"):t("DNS-servere","DNS servers")}
      <input name={prefix+"-"+field} value={values[field]} readOnly={busy}
        onChange={event=>{notify("");set({...values,[field]:event.target.value});}}
        placeholder={{address:"192.0.2.10/24",gateway:"192.0.2.1",dns:"192.0.2.2, 192.0.2.3"}[field]}
        maxLength={{address:18,gateway:15,dns:50}[field]} />
    </label>)}
  </>;
}

export function Addresses({hosts,csrf,t}:{hosts:Host[];csrf?:string;t:Translate}){
  const [plan,show]=useState<Plan>();
  const [selected,select]=useState("");
  const [hostID,pick]=useState("");
  const [creating,create]=useState(false);
  const [busy,lock]=useState(false);
  const [confirm,ask]=useState("");
  const [failure,fail]=useState("");
  type Change={action:"create";pool:Omit<import("./ipam").Pool,"id">}
    | {action:"reserve";host:string;id:string;generation?:string;address:FormDataEntryValue|null;guest:FormDataEntryValue|null}
    | {action:"release"|"remove";id:string};
  async function refresh(change?:Change,signal?:AbortSignal){
    lock(true);fail("");ask("");
    try{
      if(change)await api(endpoint,"POST",change,csrf);
      const updated=await api<Plan>(endpoint,"GET",undefined,undefined,{signal});
      if(!signal?.aborted){
        if(change?.action==="create"){
          const added=updated.pools.find(p=>p.first===change.pool.first && p.vlan===change.pool.vlan);
          if(added)select(added.id);
        }
        show(updated);create(false);
      }
    }catch(error){if(!signal?.aborted)fail(errorText(error,t));}
    finally{if(!signal?.aborted)lock(false);}
  }
  useEffect(()=>{
    const controller=new AbortController();
    void refresh(undefined,controller.signal);
    return ()=>controller.abort();
  },[]);
  const pools=plan?.pools??[];
  const pool=pools.find(item=>item.id===selected)??pools[0];
  const rows=plan?.reservations.filter(item=>item.pool===pool?.id)??[];
  const stats=pool && addresses(pool,rows);
  const candidates=hosts.filter(h=>h.status==="reachable"&&h.capabilities.portGroups?.some(g=>g.vlan===pool?.vlan&&!g.internetSharing));
  const host=candidates.find(h=>h.id===hostID)??candidates[0];
  const generation=host?.capabilities.portGroups?.find(g=>g.vlan===pool?.vlan)?.generation;
  function remove(id:string,action:"release"|"remove"){
    return confirm===id?<div className="vm-heading-actions">
      <button className="secondary" type="button" disabled={busy} onClick={()=>ask("")}>{t("Annullér","Cancel")}</button>
      <button className="primary" type="button" disabled={busy} onClick={()=>void refresh({action,id})}>{action==="release"?t("Bekræft frigivelse","Confirm release"):t("Bekræft fjernelse","Confirm removal")}</button>
    </div>:<button className="secondary" type="button" disabled={busy} onClick={()=>ask(id)}>{action==="release"?t("Frigiv","Release"):t("Fjern pulje","Remove pool")}</button>;
  }
  return <section className="surface ipam" aria-busy={busy}>
    <header className="section-heading">
      <h2>{t("Statiske IPv4-adresser","Static IPv4 addresses")}</h2>
      <div className="vm-heading-actions">
        <button type="button" className="secondary" disabled={busy} onClick={()=>void refresh()}>{t("Opdatér","Refresh")}</button>
        {pools.length>0&&<button type="button" className="primary" disabled={busy} onClick={()=>{create(!creating);fail("");}}>{creating?t("Annullér","Cancel"):t("Ny adressepulje","New address pool")}</button>}
      </div>
    </header>
    <p>{t("Puljer deles på samme VLAN i organisationen. Brug et adresseinterval uden for routerens DHCP-pulje. Ledig betyder, at BBHyper ikke har en reservation.","Pools are shared across the organization on the same VLAN. Use a range outside the router’s DHCP pool. Free means unreserved in BBHyper.")}</p>
    {failure && <p className="error" role="alert">{failure}</p>}
    {plan && (creating||!pool) && <form onSubmit={event=>{
      event.preventDefault();
      const f=new FormData(event.currentTarget);
      const value=(field:string)=>String(f.get(field)??"").trim();
      void refresh({action:"create",pool:{vlan:Number(value("vlan")),subnet:value("subnet"),first:value("first"),last:value("last"),gateway:value("gateway"),dns:value("dns").split(/[,\s]+/).join(",")}});
    }}><fieldset className="fields vm-fields" disabled={busy}>
      <label>VLAN<input name="vlan" type="number" min={1} max={4094} required placeholder="20"/></label>
      <label>{t("Undernet","Subnet")}<input name="subnet" placeholder="192.0.2.0/24" required/></label>
      <label>{t("Første adresse","First address")}<input name="first" placeholder="192.0.2.10" required/></label>
      <label>{t("Sidste adresse","Last address")}<input name="last" placeholder="192.0.2.99" required/></label>
      <label>{t("Gateway (valgfri)","Gateway (optional)")}<input name="gateway" placeholder="192.0.2.1"/></label>
      <label>DNS<input name="dns" required placeholder="192.0.2.1"/></label>
      <button className="primary" type="submit">{t("Opret adressepulje","Create address pool")}</button>
    </fieldset></form>}
    {!creating && pool && stats && <>
      <div className="ipam-grid">{pools.map(item=>{
        const occupancy=addresses(item,plan?.reservations??[]);
        return <button type="button" key={item.id} aria-pressed={pool.id===item.id} disabled={busy}
          onClick={()=>{select(item.id);ask("");fail("");}}>
          <strong>VLAN {item.vlan} · {item.subnet}</strong><span>{item.first} – {item.last}</span>
          <progress aria-hidden="true" max={occupancy.capacity} value={occupancy.used}/>
          <span>{occupancy.used} {t("reserveret","reserved")} · {occupancy.free} {t("ledige","free")}</span>
        </button>;
      })}</div>
      <div className="section-heading"><h3>VLAN {pool.vlan} · {pool.subnet}</h3>
        <span>Gateway {pool.gateway||"—"} · DNS {pool.dns}</span>{rows.length===0&&remove(pool.id,"remove")}</div>
      {!host?<p>{t("Ingen online vært i visningen har dette VLAN uden NAT.","No reachable host in this view offers this VLAN without NAT.")}</p>:
      stats.next?<form key={pool.id+stats.next} onSubmit={event=>{
        event.preventDefault();const f=new FormData(event.currentTarget);
        void refresh({action:"reserve",id:pool.id,guest:f.get("guest"),address:f.get("address"),host:host.id,generation});
      }}><fieldset disabled={busy} className="fields vm-fields">
        <label>{t("Vært","Host")}<select value={host.id} onChange={e=>pick(e.target.value)}>
          {candidates.map(h=><option key={h.id} value={h.id}>{h.datacenter} / {h.name}</option>)}
        </select></label>
        <label>{t("VM-navn","VM name")}<input name="guest" maxLength={160} required placeholder="web-01"/></label>
        <label>IPv4<input name="address" required defaultValue={stats.next}/></label>
        <button type="submit" className="primary">{t("Reservér adresse","Reserve address")}</button>
      </fieldset></form>:<p>{t("Alle adresser er reserveret.","All addresses are reserved.")}</p>}
      <p>{t("Vælg Hent reservation i VM-guiden under Netværk ved cloud-init eller automatisk Ubuntu-installation. Brug samme VM-navn, vært og VLAN.","Select Load reservation under Networking during cloud-init or automated Ubuntu installation. Match the VM name, host and VLAN.")}</p>
      {rows.length>0&&<div className="table-wrap"><table><thead><tr><th>IPv4</th><th>VM</th><th>{t("Vært","Host")}</th><th>Status</th></tr></thead>
        <tbody>{rows.map(item=><tr key={item.id}><td>{item.address}</td><td>{item.guest}</td>
          <td>{hosts.find(h=>h.id===item.host)?.name??item.host}</td><td>{item.failed?<>{t("Job fejlet","Job failed")} {remove(item.id,"release")}</>:item.vm?t("Tildelt","Assigned"):remove(item.id,"release")}</td></tr>)}</tbody>
      </table></div>}
    </>}
  </section>;
}
