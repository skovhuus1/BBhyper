import { stateText } from "./vms";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type ExternalISO, type Host } from "./api";
import { errorText, type Translate } from "./i18n";
import { ISOBrowser } from "./iso-library";

type Size = { vcpus:number; memoryMiB:number; diskGiB:number };
type Template = Size & { id:string; title:string; hostId:string; image:ExternalISO; networkVlan:number; networkGeneration:string; start:boolean };
type Order = { id:string; name:string; status:string };
type Profile = { revision:string; templates:Template[]; quota:Size; used:Size; vms:Order[] };
type Props = { t:Translate; csrf:string };
const path = "/self-service";
const dimensions = [["vcpus","vCPU"],["memoryMiB","RAM (MiB)"],["diskGiB","Disk (GiB)"]] as const;

function Quota({profile,t}:{profile:Profile;t:Translate}) {
  return <dl className="properties" aria-label={t("Forbrug og kvote","Usage and quota")}>
    {dimensions.map(([field,label])=><div key={field}><dt>{label}</dt>
      <dd>{profile.used[field]} / {profile.quota[field]}</dd></div>)}
  </dl>;
}

export function SelfService({t,csrf}:Props) {
  const [profile,set] = useState<Profile>();
  const [revision,refresh] = useState(0);
  const [selected,select] = useState("");
  const [name,rename] = useState("");
  const [busy,work] = useState(false);
  const [problem,fail] = useState<unknown>();
  const pending = useRef<{id:string; name:string; templateId:string; revision:string}|undefined>(undefined);
  useEffect(()=>{
    let active=true;
    const read=()=>void api<Profile>(path).then(value=>{if(active && Array.isArray(value?.templates)) set(value);},
      e=>{if(active) fail(e);});
    read();
    const timer=setInterval(read,15000);
    return ()=>{active=false; clearInterval(timer);};
  },[revision]);
  if(!profile || (!profile.templates.length && !profile.vms.length && !pending.current)) return null;
  const item=profile.templates.find(row=>row.id===selected) ?? profile.templates[0];
  const full=item && dimensions.some(([key])=>item[key]+profile.used[key]>profile.quota[key]);
  async function submit(e:FormEvent) {
    e.preventDefault();
    if(!profile||busy||(!pending.current&&(!item||full))) return;
    pending.current ??= {id:crypto.randomUUID(),templateId:item.id,revision:profile.revision,name:name.trim()};
    work(true);fail(undefined);
    try {
      await api<Order>(path,"POST",pending.current,csrf);
      pending.current=undefined; rename("");refresh(n=>n+1);
    } catch(e) {
      if(e instanceof RequestError && e.status>=400 && e.status<500) { pending.current=undefined; refresh(n=>n+1); }
      fail(e);
    } finally {work(false);}
  }
  return <section className="panel" aria-label={t("Selvbetjening","Self-service")}>
    <h2>{t("Mine virtuelle maskiner","My virtual machines")}</h2>
    <Quota profile={profile} t={t}/>
    {(item || pending.current) && <form className="filters" onSubmit={submit}>
      <label>{t("Godkendt skabelon","Approved template")}
        <select value={item?.id} disabled={busy||!!pending.current} onChange={e=>select(e.target.value)}>
          {profile.templates.map(row=><option key={row.id} value={row.id}>{row.title} · {row.vcpus} vCPU · {row.memoryMiB} MiB · {row.diskGiB} GiB</option>)}
        </select>
      </label>
      <label>{t("VM-navn","VM name")}<input value={name} onChange={e=>rename(e.target.value)} maxLength={160} required disabled={busy||!!pending.current}/></label>
      <button className="primary" disabled={busy||!name.trim()||(full&&!pending.current)}>{pending.current?t("Genprøv samme bestilling","Retry same order"):t("Bestil VM","Request VM")}</button>
    </form>}
    {full && <p role="status">{t("Der er ikke plads til denne skabelon i din kvote.","This template exceeds your remaining quota.")}</p>}
    {problem!=null && <p role="alert">{errorText(problem,t)}</p>}
    <ul>{profile.vms.map(vm=><li key={vm.id}>{vm.name} · {stateText(vm.status,t)}</li>)}</ul>
  </section>;
}

export function TemplateAdmin({account,hosts,t,csrf}:Props & {account:string;hosts:Host[]}) {
  const [open,expand]=useState(false);
  const [profile,set]=useState<Profile>();
  const [target,select]=useState("");
  const [image,choose]=useState<ExternalISO>();
  const [browse,show]=useState(false);
  const [problem,fail]=useState<unknown>();
  const [busy,work]=useState(false);
  const [revision,refresh]=useState(0);
  const url=path+"/"+account;
  useEffect(()=>{
    if(!open)return;
    let active=true;
    void api<Profile>(url).then(value=>{if(active)set(value);},e=>{if(active)fail(e);});
    return ()=>{active=false;};
  },[open,url,revision]);
  const host=hosts.find(h=>h.id===target && h.status==="reachable" && h.capabilities.vmCreate);
  const lan = host?.capabilities.portGroups?.find(g=>g.vlan===host.capabilities.defaultLANVlan && !g.internetSharing);
  async function save(form:HTMLFormElement,remove?:string) {
    if(!profile||busy)return;
    for(const [key] of dimensions) {
      const field = form.elements.namedItem("limit"+key);
      if(!(field instanceof HTMLInputElement) || !field.reportValidity()) return;
    }
    const values=new FormData(form);
    const size=(prefix:string)=>({vcpus:Number(values.get(prefix+"vcpus")),memoryMiB:Number(values.get(prefix+"memoryMiB")),diskGiB:Number(values.get(prefix+"diskGiB"))});
    const templates=profile.templates.filter(x=>x.id!==remove);
    if(!remove) {
      if(!host||!image)return;
      const group=host.capabilities.portGroups?.find(g=>g.generation && g.vlan+":"+g.generation===values.get("network"));
      if(values.get("network") && !group)return;
      templates.push({id:crypto.randomUUID(),hostId:host.id,title:String(values.get("title")).trim(),image,
        networkVlan:group?.vlan??0,networkGeneration:group?.generation??"",start:values.has("start"),...size("")});
    }
    work(true);fail(undefined);
    try{
      await api(url,"PUT",{templates,revision:profile.revision,quota:size("limit")},csrf);
      choose(undefined);select("");set(undefined);refresh(n=>n+1);
    }catch(e){fail(e);}finally{work(false);}
  }
  return <details onToggle={e=>expand(e.currentTarget.open)}>
    <summary>{t("Selvbetjening og VM-kvoter","Self-service and VM quotas")}</summary>
    {problem!=null && <p role="alert">{errorText(problem,t)}</p>}
    {profile && <form key={profile.revision} className="vm-fields" onSubmit={e=>{e.preventDefault();void save(e.currentTarget);}}>
      <strong className="full">{t("Samlet kvote","Total quota")}</strong>
      {dimensions.map(([key,label],i)=><label key={key}>{label}<input type="number" min={0} required name={"limit"+key}
        defaultValue={profile.revision?profile.quota[key]:[4,8192,100][i]}/></label>)}
      <button type="button" className="secondary" disabled={busy} onClick={e=>void save(e.currentTarget.form!,"quota")}>{t("Gem kvote","Save quota")}</button>
      {profile.templates.map(x=><div key={x.id} className="full filters"><span>{x.title} · {x.image.path} · {x.vcpus} vCPU · {x.memoryMiB} MiB · {x.diskGiB} GiB</span>
        <button type="button" className="secondary" disabled={busy} onClick={e=>void save(e.currentTarget.form!,x.id)}>{t("Fjern godkendelse","Revoke approval")}</button></div>)}
      <strong className="full">{t("Ny skabelon","New template")}</strong>
      <label>{t("Navn","Name")}<input required maxLength={160} name="title"/></label>
      <label>{t("Vært","Host")}<select required value={target} onChange={e=>{select(e.target.value);choose(undefined);show(false);}}>
        <option value="">{t("Vælg vært","Select host")}</option>
        {hosts.filter(h=>h.status==="reachable"&&h.capabilities.vmCreate).map(h=><option key={h.id} value={h.id}>{h.name}</option>)}
      </select></label>
      {dimensions.map(([key,label],i)=><label key={key}>{label}<input type="number" name={key} min={1} required defaultValue={[2,2048,20][i]}/></label>)}
      {host && <label>{t("Netværk","Network")}<select key={host.id} name="network"
        defaultValue={lan?.generation ? lan.vlan+":"+lan.generation : ""}>
        <option value="">{t("Frakoblet","Disconnected")}</option>
        {host.capabilities.portGroups?.filter(g=>g.generation).map(g=><option key={g.vlan} value={g.vlan+":"+g.generation}>{g===lan && host.capabilities.defaultLANUntagged ? t("Utagget LAN (routerens DHCP)", "Untagged LAN (router DHCP)") : g.name}</option>)}
      </select></label>}
      <label><input type="checkbox" name="start"/>{t("Start efter oprettelse","Start after creation")}</label>
      <button type="button" className="secondary" disabled={!host||busy} onClick={()=>show(true)}>{image?.path??t("Vælg ISO","Choose ISO")}</button>
      <button className="primary" disabled={!host||!image||busy}>{t("Godkend skabelon","Approve template")}</button>
    </form>}
    {browse&&host&&<ISOBrowser key={host.id} host={host} csrf={csrf} t={t} onClose={()=>show(false)} onChoose={ref=>{choose(ref);show(false);}}/>}
  </details>;
}
