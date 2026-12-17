import { useEffect, useState } from "react";
import { api, type Host } from "./api";
import { errorText, type Translate } from "./i18n";
import type { ManagedJoinStatus } from "./managed-host-profile";
import "./host-pairing.css";

type Props = { hosts: Host[]; csrf: string; t: Translate; refresh: () => void };
type Identity = { systemUuid: string; version: string; address: string; name: string };
type Local = {
  systemUuid: string; version: string; addresses: string[];
  state: "available" | "waiting" | "connected"; origin?: string; address?: string;
};
type Approval = { code: string; expiresAt: string; id: string; target: Identity };
const localPath = "/nodes/local-pairing";
const registrations = "/nodes/pxe/registrations";

function readIdentity(value: string): Identity | undefined {
  try {
    if (!value.startsWith("BBH-HOST-1 ") || value.length > 1024) return;
    const { systemUuid, version, address, name } = JSON.parse(value.slice(11));
    if (typeof systemUuid !== "string" || !/^[\da-f]{8}-(?:[\da-f]{4}-){3}[\da-f]{12}$/.test(systemUuid) ||
        typeof version !== "string" || !/^[\da-zA-Z.+-]{1,64}$/.test(version) ||
        typeof address !== "string" || !/^\d{1,3}(?:\.\d{1,3}){3}$/.test(address) ||
        address.split(".").some(n => +n > 255) || typeof name !== "string" || !name.trim() || name.length > 160) return;
    return {systemUuid,version,address,name};
  } catch { return; }
}

function controller(code: string) {
  try {
    const url = new URL(code);
    if (url.protocol === "https:" && !url.username && !url.password && !url.search && url.pathname === "/" &&
        /^#bbh1\.[\w-]{43}\.[\w-]{43}$/.test(url.hash) && code === url.origin + "/" + url.hash && url.origin !== location.origin) return url.origin;
  } catch { /* Pasting a partial or invalid code must never submit it. */ }
}

function CopyValue({value,secret,t}:{value:string;secret?:boolean;t:Translate}) {
  const [copied,setCopied]=useState(false);
  const [manual,setManual]=useState(false);
  async function copy(){
    try { await navigator.clipboard.writeText(value); setCopied(true); }
    catch { setManual(true); }
  }
  return <div className="pair-copy">
    <button className="primary" type="button" onClick={()=>void copy()}>
      {copied?t("Kopieret","Copied"):secret?t("Kopiér registreringskode","Copy registration code"):t("Kopiér værtsoplysninger","Copy host details")}
    </button>
    <button className="secondary" type="button" onClick={()=>setManual(!manual)}>{manual?t("Skjul","Hide"):t("Vis til manuel kopiering","Show for manual copy")}</button>
    {manual && <input readOnly aria-label={secret?t("Registreringskode","Registration code"):t("Værtsoplysninger","Host details")} autoComplete="off" value={value} onFocus={e=>e.currentTarget.select()}/>}
  </div>;
}

function Member({local,host,csrf,t,changed}:{local:Local;host:Host;csrf:string;t:Translate;changed:(v:Local)=>void}) {
  const [selected,select]=useState("");
  const address=selected || (local.addresses.includes(location.hostname)?location.hostname:local.addresses.length===1?local.addresses[0]:"");
  const [input,setInput]=useState("");
  const [busy,setBusy]=useState(false);
  const [error,setError]=useState<unknown>();
  const code=input.trim(), origin=controller(code);
  const details="BBH-HOST-1 "+JSON.stringify({systemUuid:local.systemUuid,version:local.version,address,name:host.name});
  async function accept(){
    if(!origin || busy || !local.addresses.includes(address))return;
    setBusy(true);setError(undefined);
    try{
      const result=await api<Local>(localPath,"POST",{origin,address,code,confirmed:true},csrf);
      setInput("");changed(result);
    }catch(e){setError(e)}finally{setBusy(false)}
  }
  if(local.state!=="available")return <div className="pair-card" role="status">
    <h3>{local.state==="connected"?t("Registrering bekræftet","Registration confirmed"):t("Afventer bekræftelse fra hovedpanelet","Waiting for the main panel")}</h3>
    <p>{local.address} → {local.origin}</p>
    <p>{local.state==="connected"?t("Brug hovedpanelet til fælles drift. Kontrollér placeringen under Værter.","Manage both hosts in the main panel. Check placement under Hosts."):
      t("Hovedpanelet skal kunne nå denne vært på TCP 9450. Værten prøver automatisk igen.","The main panel needs TCP 9450 access to this host. The host retries automatically.")}</p>
  </div>;
  return <>
    <div className="pair-card">
      <h3>{t("1 · Send oplysningerne til hovedpanelet","1 · Send details to the main panel")}</h3>
      <label>{t("Denne værts management-IP","This host’s management IP")}
        <select value={address} disabled={busy} onChange={e=>{select(e.target.value);setInput("")}}>
          <option value="">{t("Vælg IPv4-adresse","Select IPv4 address")}</option>
          {local.addresses.map(ip=><option key={ip}>{ip}</option>)}
        </select>
      </label>
      {!local.addresses.length && <p role="alert">{t("Værten mangler en brugbar IPv4-adresse.","No usable IPv4 address on this host.")}</p>}
      <p>{host.name} · {local.version} · {local.systemUuid}</p>
      {address && <CopyValue key={address} value={details} t={t}/>}
      <p>{t("Vælg Tilføj en anden vært i hovedpanelet. Indsæt oplysningerne dér og kopiér koden tilbage hertil.","Choose Add another host in the main panel. Paste the details there and copy the code back here.")}</p>
    </div>
    <div className="pair-card">
      <h3>{t("2 · Godkend hovedpanelet","2 · Approve the main panel")}</h3>
      <label>{t("Registreringskode fra hovedpanelet","Registration code from main panel")}
        <input type="password" maxLength={1200} autoComplete="off" disabled={!address || busy} value={input} onChange={e=>{setInput(e.target.value);setError(undefined)}}/>
      </label>
      {code && !origin && <p role="alert">{t("Indsæt hele koden fra et andet BBHyper-panel.","Paste the complete code from another BBHyper panel.")}</p>}
      {origin && <p><strong>{origin}</strong> {t("får varig administratoradgang til denne vært og dens VM’er. Kontrollér adressen, og brug kun kode fra dit eget hovedpanel.","will have persistent administrative access to this host and its VMs. Check the address and use only your own main panel’s code.")}</p>}
      {!!error && <p role="alert">{errorText(error,t)}</p>}
      <button type="button" className="primary" disabled={!origin || busy || !address} onClick={()=>void accept()}>
        {busy?t("Forbinder…","Connecting…"):t("Godkend og forbind","Approve and connect")}
      </button>
    </div>
  </>;
}

function ClusterForm({primary,peer,csrf,t,refresh}:{primary:Host;peer:Host;csrf:string;t:Translate;refresh:()=>void}){
  const [name,setName]=useState("");
  const [busy,setBusy]=useState(false);
  const [error,setError]=useState<unknown>();
  const [saved,save]=useState("");
  async function create(){
    if(!name.trim() || busy || saved)return;
    setBusy(true);setError(undefined);
    try {
      await api("/nodes/pair-cluster","POST",{hostId:primary.id,peerId:peer.id,datacenterId:primary.datacenterId,name:name.trim()},csrf);
      save(name.trim());refresh();
    } catch(e){setError(e)} finally {setBusy(false)}
  }
  const cluster=saved || (primary.clusterId && primary.clusterId===peer.clusterId?primary.cluster:"");
  return <div className="pair-card">
    <h3>{primary.name} ↔ {peer.name}</h3>
    {cluster?<p role="status">{t("Fælles klynge","Shared cluster")} · {primary.datacenter} / {cluster}</p>:
      primary.clusterId || peer.clusterId || primary.datacenterId!==peer.datacenterId?
        <p>{t("Kun to fritstående værter i samme datacenter kan danne en ny klynge.","Only standalone hosts in the same datacenter can form a new cluster.")}</p>:
        <>
          <label>{t("Navn på ny klynge","New cluster name")}<input value={name} disabled={busy} maxLength={160} onChange={e=>setName(e.target.value)}/></label>
          <p>{t("Valgfrit. Begge værter samles under klyngen i inventaret. Ingen VM’er flyttes.","Optional. Groups both hosts in inventory. No VMs are moved.")}</p>
          {!!error && <p role="alert">{errorText(error,t)}</p>}
          <button type="button" className="primary" disabled={busy || !name.trim() || [primary,peer].some(h=>h.status!=="reachable")} onClick={()=>void create()}>{t("Opret klynge med begge værter","Create cluster with both hosts")}</button>
        </>}
    <small>{t("Migrering kræver desuden delt lager, tilsvarende VM på målet og klyngeejerskab. Quorum og automatisk overtagelse skal konfigureres særskilt.","Migration also requires shared storage, a matching VM on the target and cluster ownership. Quorum and automatic failover require separate setup.")}</small>
  </div>;
}
function Primary({hosts,host,local,csrf,t,refresh}:Props & {host:Host;local?:Local}){
  const [request,setRequest]=useState("");
  const [name,setName]=useState("");
  const [busy,setBusy]=useState(false);
  const [error,setError]=useState<unknown>();
  const [approval,setApproval]=useState<Approval>();
  const [registered,register]=useState<ManagedJoinStatus>();
  const [expired,expire]=useState(false);
  const target=readIdentity(request.trim());
  const self=target && (target.systemUuid===local?.systemUuid || target.address===location.hostname || local?.addresses.includes(target.address));
  const duplicate=target && hosts.some(h=>h.endpoint==="https://"+target.address+":9450");
  const peer=hosts.find(h=>h.id===registered?.hostId);
  async function issue(){
    if(!target || !name.trim() || busy || self || duplicate)return;
    const id=approval?.id??crypto.randomUUID();
    setBusy(true);setError(undefined);
    try {
      const result=await api<{code:string;expiresAt:string}>(registrations+"/"+id+"/pairing-code","POST",{
        ...target,name:name.trim(),datacenterId:host.datacenterId,clusterId:host.clusterId??"",confirmed:true
      },csrf);
      expire(false);setApproval({...result,id,target:{...target,name:name.trim()}});
    }catch(e){setError(e)}finally{setBusy(false)}
  }
  useEffect(()=>{
    if(!approval || registered?.hostId || expired)return;
    const abort=new AbortController();
    let timer:ReturnType<typeof setTimeout>;
    async function poll(){
      try{
        const list=await api<ManagedJoinStatus[]>(registrations,"GET",undefined,undefined,{signal:abort.signal});
        if(abort.signal.aborted)return;
        const match=list.find(j=>j.launchId===approval!.id);
        setError(undefined);
        if(match?.hostId){
          register(match);setApproval(a=>a?{...a,code:""}:a);refresh();return;
        }
      }catch(e){if(abort.signal.aborted)return;setError(e)}
      if(Date.now()>=Date.parse(approval!.expiresAt)){expire(true);return}
      timer=setTimeout(poll,4000);
    }
    void poll();
    return ()=>{clearTimeout(timer);abort.abort()};
  },[approval,expired,registered?.hostId,refresh]);

  return <>
    <div className="pair-card">
      <h3>{t("1 · Modtag oplysninger fra den anden vært","1 · Receive the other host’s details")}</h3>
      {!approval && <>
        <p>{t("Åbn Værter → Forbind værter på den anden server, vælg Tilslut denne vært og kopiér værtsoplysningerne.","On the second server open Hosts → Connect hosts, choose Join this host and copy the host details.")}</p>
        <label>{t("Værtsoplysninger fra den anden server","Host details from the other server")}
          <input value={request} maxLength={1024} disabled={busy} placeholder="BBH-HOST-1 …" autoComplete="off" onChange={e=>{
            setRequest(e.target.value);setName(readIdentity(e.target.value.trim())?.name??"");setError(undefined);
          }}/>
        </label>
        {request && !target && <p role="alert">{t("Kopiér hele feltet med værtsoplysninger.","Copy the full host details field.")}</p>}
        {self && <p role="alert">{t("Du har valgt denne server. Brug oplysningerne fra den anden vært.","This is the same server. Use the other host’s information.")}</p>}
        {duplicate && <p role="alert">{t("Adressen er allerede tilsluttet. Se værterne i inventaret.","Address already connected. Check hosts in inventory.")}</p>}
        {target && <label>{t("Navn i hovedpanelet","Name in main panel")}<input value={name} onChange={e=>setName(e.target.value)} maxLength={160} disabled={busy}/></label>}
      </>}
      {target && <p><strong>{approval?.target.name??name}</strong> · {target.address} · {target.version}<br/>{target.systemUuid}</p>}
      <p>{t("Placering","Placement")} · {host.datacenter}{host.cluster?" / "+host.cluster:""}</p>
      {!approval && <button className="primary" type="button" disabled={!target || !!self || !!duplicate || busy || !name.trim()} onClick={()=>void issue()}>{t("Opret registreringskode","Create registration code")}</button>}
      {!!error && <p role="alert">{errorText(error,t)}</p>}
    </div>
    {!registered?.hostId && <div className="pair-card">
      <h3>{t("2 · Bekræft forbindelsen","2 · Confirm connection")}</h3>
      {!approval?<p>{t("Kontrollér IP, version og system-UUID. Denne vært skal kunne nå den nye agent på TCP 9450.","Check IP, version and system UUID. This host needs access to the new agent on TCP 9450.")}</p>:expired?
        <><p role="alert">{t("Koden er udløbet.","The code expired.")}</p>
        <button type="button" className="secondary" disabled={busy} onClick={()=>void issue()}>{t("Udsted ny kode","Issue new code")}</button></>:
        <>
          <p>{t("Indsæt koden på den anden server. Hold koden privat, og lad guiden stå åben.","Paste the code on the other server. Keep it private and leave this guide open.")}</p>
          <CopyValue value={approval.code} secret t={t}/>
          <p role="status">{t("Afventer vært · koden udløber ","Waiting for host · code expires ")}{new Date(approval.expiresAt).toLocaleString(t("da-DK","en-GB"))}</p>
        </>}
    </div>}
    {registered?.hostId && <div className="pair-card" role="status">
      <h3>{t("Registrering bekræftet","Registration confirmed")}</h3>
      <p>{registered.name} · {peer?.status==="reachable"?t("Agent online","Agent online"):t("Afventer aktiv forbindelse","Waiting for a live connection")}</p>
      <button type="button" className="secondary" onClick={refresh}>{t("Opdatér status","Refresh status")}</button>
    </div>}
    {peer && <ClusterForm primary={host} peer={peer} csrf={csrf} t={t} refresh={refresh}/>}
  </>;
}

export default function HostPairing(props:Props){
  const {hosts,t,csrf,refresh}=props;
  const [mode,select]=useState<"primary"|"member"|"group">("primary");
  const [local,setLocal]=useState<Local>();
  const [error,fail]=useState<unknown>();
  const [retry,reload]=useState(0);
  const [selected,pick]=useState("");
  const host=hosts.find(h=>h.endpoint==="https://127.0.0.1:9450");
  const others=hosts.filter(h=>h.id!==host?.id && h.datacenterId===host?.datacenterId);
  const peer=others.find(h=>h.id===selected)??(!selected && others.length===1?others[0]:undefined);
  useEffect(()=>{
    if(!host)return;
    const abort=new AbortController();
    let timer:ReturnType<typeof setTimeout>;
    async function read(){
      try{
        const state=await api<Local>(localPath,"GET",undefined,undefined,{signal:abort.signal});
        if(abort.signal.aborted)return;
        setLocal(state);fail(undefined);
        if(state.state==="waiting")timer=setTimeout(read,4000);
      }catch(e){if(!abort.signal.aborted)fail(e)}
    }
    void read();
    return ()=>{abort.abort();clearTimeout(timer)};
  },[host?.id,retry,local?.state==="waiting"]);
  if(!host)return <p role="alert">{t("Denne guide kræver en lokal BBHyper-vært med eget panel.","A local BBHyper host with its own panel is required.")}</p>;
  return <section className="surface host-pairing" aria-label={t("Forbind værter","Connect hosts")}>
    <header className="section-heading"><h2>{t("Forbind værter","Connect hosts")} · {host.name}</h2><span>{location.host}</span></header>
    <div className="pair-options">
      <button type="button" aria-pressed={mode==="primary"} onClick={()=>select("primary")}>{t("Tilføj en anden vært","Add another host")}</button>
      <button type="button" aria-pressed={mode==="member"} onClick={()=>select("member")}>{t("Tilslut denne vært","Join this host")}</button>
      {!!others.length && <button type="button" aria-pressed={mode==="group"} onClick={()=>select("group")}>{t("Opret klynge","Create cluster")}</button>}
    </div>
    <div className="pair-grid">
      {mode==="primary" && <Primary {...props} host={host} local={local}/>}
      {mode==="member" && <>
        {!!error && <div className="pair-card"><p role="alert">{errorText(error,t)}</p>
          <button type="button" className="secondary" onClick={()=>reload(v=>v+1)}>{t("Kontrollér igen","Check again")}</button></div>}
        {local?<Member local={local} host={host} csrf={csrf} t={t} changed={value=>{setLocal(value);reload(v=>v+1)}}/>:
          !error && <p role="status">{t("Henter værtsoplysninger…","Reading host details…")}</p>}
      </>}
      {mode==="group" && <>
        <div className="pair-card">
          <h3>{host.name} · {host.datacenter}</h3>
          <label>{t("Anden vært i datacentret","Other host in datacenter")}
            <select value={peer?.id??""} onChange={e=>pick(e.target.value)}>
              <option value="">{t("Vælg vært","Select host")}</option>
              {others.map(h=><option key={h.id} value={h.id}>{h.name} · {h.endpoint}</option>)}
            </select>
          </label>
        </div>
        {peer && <ClusterForm key={peer.id} primary={host} peer={peer} csrf={csrf} t={t} refresh={refresh}/>}
      </>}
    </div>
  </section>;
}
