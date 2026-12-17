import { StudioBoard } from "./studio-board";
import { StudioExplorer } from "./studio-explorer";
import "./docker.css";
import { useEffect, useState } from "react";
import { api, RequestError, type Resource, type Host } from "./api";
import type { Translate } from "./i18n";
import { PageSummary } from "./page-summary";

type Item = { ID:string; Names:string; Image:string; Ports:string; State:string; Status:string };
type LocalImage = { ID:string; Repository:string; Tag:string; Size:string };
const imageLabel=(item:LocalImage)=>item.Repository==="<none>"?item.ID.slice(7,19):item.Repository+":"+item.Tag;
type Result = { images?:LocalImage[]; containers?:Item[]; output?:string; failed?:boolean; truncated?:boolean };
type Props = { hosts:Host[]; resources:Resource[]; t:Translate; csrf?:string; setup:boolean; onSetup:()=>void; onVMs:()=>void };

export function Docker({hosts,resources,t,csrf,setup,onSetup,onVMs}:Props) {
  const machines = resources.filter(r=>r.kind==="vm" && r.dockerHost);
  const [selected,select] = useState("");
  const machine = machines.find(m=>m.id===selected) ?? (!selected ? machines[0] : undefined);
  const host = hosts.find(h=>h.id===machine?.hostId);
  const ready = machine && machine.status==="running" && !machine.paused && !machine.stale && machine.guestAgentEnabled && host?.status==="reachable";
  const [locked,lock] = useState(false);
  return <div className="network-overview docker-panel">
    <section className="surface detail">
      <header className="section-heading"><h2><span className="symbol symbol-container" aria-hidden="true" /> Docker Engine</h2>
        <div className="vm-heading-actions">
          <button type="button" className="secondary" disabled={locked} onClick={onVMs}>{t("Vis VM’er","View VMs")}</button>
          {setup && <button className="primary" type="button" disabled={locked} onClick={onSetup}>{t("Opret Docker-vært","Create Docker host")}</button>}
        </div>
      </header>
      {machines.length ? <label>{t("Docker-vært","Docker host")}
        <select disabled={locked} value={machine?.id ?? ""} onChange={e=>select(e.target.value)}>
          {!machine && <option value="">{t("Vælg vært","Select host")}</option>}
          {machines.map(m=><option key={m.id} value={m.id}>{m.name} · {hosts.find(h=>h.id===m.hostId)?.name} · {m.status==="running"?t("Kører","Running"):m.status==="stopped"?t("Stoppet","Stopped"):m.status}</option>)}
        </select>
      </label> : <>
        <h3>{t("Kør dine apps i en separat Linux-VM","Run your apps in a dedicated Linux VM")}</h3>
        <ol>
          <li>{t("Importér et ubrugt Debian- eller Ubuntu-cloud-image med NoCloud (.qcow2 eller .raw).","Import a fresh Debian or Ubuntu NoCloud image (.qcow2 or .raw).")}</li>
          <li>{t("Vælg et net med internetadgang, tilføj din offentlige SSH-nøgle og start VM’en.","Choose a network with internet access, add your public SSH key and start the VM.")}</li>
          <li>{t("Ved første start installeres Docker og gæsteagenten. Opret derefter containere her.","Docker and the guest agent install on first boot. Then create containers here.")}</li>
        </ol>
        {!setup && <p>{t("Der kræves en online vært med Docker-understøttelse og adgang til at oprette VM’er.","An online Docker-capable host and permission to create VMs are required.")}</p>}
      </>}
      {machine && !ready && <p role="status">{t("Start VM’en, og kontrollér at gæsteagenten er aktiveret og værten er online.","Start the VM and check that the guest agent is enabled and the host is online.")}</p>}
    </section>
    {ready && <Engine key={machine.id} vm={machine} t={t} csrf={csrf} lock={lock} />}
  </div>;
}

function Engine({vm,t,csrf,lock}:{vm:Resource;t:Translate;csrf?:string;lock:(value:boolean)=>void}) {
  const [images,setImages] = useState<LocalImage[]>();
  const [deleting,setDeleting] = useState("");
  const [imageQuery,setImageQuery] = useState("");
  const visibleImages=images?.filter(i=>[imageLabel(i),i.ID].join(" ").toLowerCase().includes(imageQuery.trim().toLowerCase()));
  const [items,setItems] = useState<Item[]>();
  const [search,filter] = useState("");
  const [busy,setBusy] = useState(false);
  const [message,setMessage] = useState("");
  const [creating,create] = useState(false);
  const [preset,pick] = useState("");
  const templates=[
    {image:"nginx:alpine",name:"web",port:8080,target:80,volume:"",mount:""},
    {image:"redis:7-alpine",name:"redis",volume:"redis-data",mount:"/data"},
    {image:"httpd:2.4-alpine",name:"apache",port:8081,target:80,volume:"",mount:""}
  ];
  const sample=templates.find(item=>item.image===preset);
  const [remove,confirm] = useState<Item>();
  const [logs,showLogs] = useState<{name:string;text:string}>();
  const path = "/hosts/"+encodeURIComponent(vm.hostId)+"/vms/"+encodeURIComponent(vm.externalId)+"/docker";
  async function run(action:string,params:object={},name="",signal?:AbortSignal) {
    setBusy(true); lock(true); setDeleting(""); setMessage(""); showLogs(undefined); confirm(undefined);
    try {
      const request = (data:object)=>api<Result>(path,"POST",data,csrf,{signal});
      if(action!=="list") {
        const result = await request({action,...params});
        if(result.failed) setMessage(result.output || t("Docker afviste handlingen.","Docker rejected the operation."));
        else if(action==="logs") {
          showLogs({name,text:(result.output || t("Ingen loglinjer","No log entries"))+(result.truncated?" …":"")});
          return;
        } else {create(false);if(action==="create") filter("");}
      }
      const result = await request({action:"list"});
      if(result.failed) throw new Error();
      setItems(result.containers ?? []);
      // A failure in the optional image inventory must leave container controls usable.
      try {
        const local=await request({action:"images"});
        if(!signal?.aborted) setImages(local.failed ? undefined : local.images ?? []);
      } catch {
        if(!signal?.aborted) setImages(undefined);
      }
    } catch (error) {
      if(error instanceof RequestError && error.code==="invalid_docker_request") {
        setMessage(t("Kontrollér navn, image og indstillinger. Angiv porte og lager i par, og undgå dubletter.","Check the name, image and settings. Enter ports and storage in pairs and avoid duplicates."));
        return;
      }
      if(!signal?.aborted) {
        setItems(undefined);setImages(undefined);
        setMessage(t("Status er ukendt. Kontrollér Docker og QEMU-gæsteagenten i VM’en. Første opstart og download kan tage tid. Opdatér før du prøver igen.","Status unknown. Check Docker and the QEMU guest agent in the VM. First boot and downloads can take time. Refresh before retrying."));
      }
    } finally { if(!signal?.aborted){setBusy(false);lock(false);} }
  }
  useEffect(()=>{
    const controller=new AbortController();
    const timer=setTimeout(()=>void run("list",{},"",controller.signal),0);
    return ()=>{clearTimeout(timer);controller.abort();lock(false);};
  },[path]);
  const displayImage=(ref:string)=>{
    if(!ref.startsWith("sha256:"))return ref;
    const match=images?.find(i=>i.ID===ref && i.Repository!=="<none>");
    return match ? imageLabel(match) : ref.slice(7,19);
  };
  const visible=items?.filter(item=>[item.Names,item.Image,displayImage(item.Image),item.Ports,item.Status].join(" ").toLowerCase().includes(search.trim().toLowerCase()));
  const running=items?.filter(i=>i.State==="running").length;
  return <>
    {items && <PageSummary label="Docker" items={[
      {label:t("Containere","Containers"),value:items.length,icon:"container"},
      {label:t("Kører","Running"),value:running ?? 0,icon:"pulse"},
      {label:t("Lokale images","Local images"),value:images ? new Set(images.map(i=>i.ID)).size : "—",icon:"storage"}
    ]}/>}
    <section className="surface detail" aria-busy={busy}>
      <header className="section-heading"><h2>{vm.name}</h2><div className="vm-heading-actions">
        <button type="button" className="secondary" disabled={busy} onClick={()=>void run("list")}>{busy?t("Arbejder…","Working…"):t("Opdatér","Refresh")}</button>
        <button className={creating?"secondary":"primary"} type="button" disabled={busy||!items} aria-expanded={creating} onClick={()=>{pick("");create(!creating);confirm(undefined);showLogs(undefined);}}>{creating?t("Annullér","Cancel"):t("Tilføj container","Add container")}</button>
      </div></header>
      {message && <p role="alert" className="error" style={{overflowWrap:"anywhere"}}>{message}</p>}
      {items && !busy && !images && <p role="status">{t("Kunne ikke hente lokale images. Prøv Opdatér.","Could not load local images. Try Refresh.")}</p>}
      {images && !creating && <details className="docker-images" onToggle={event=>{if(!event.currentTarget.open)setDeleting("");}}>
        <summary>{t("Lokale images","Local images")} · {new Set(images.map(i=>i.ID)).size}</summary>
        {images.length===0 ? <p>{t("Ingen lokale images. Tilføj en container for at hente et image.","No local images. Add a container to pull an image.")}</p> : <>
          <input type="search" aria-label={t("Søg i lokale images","Search local images")} placeholder={t("Søg efter navn, tag eller ID","Search name, tag or ID")} value={imageQuery} onChange={event=>{setImageQuery(event.target.value);setDeleting("");}}/>
          {visibleImages?.length===0 && <p>{t("Ingen match","No matches")}</p>}
          <div className="table-wrap"><table><thead><tr><th>Image</th><th>{t("Størrelse","Size")}</th><th>{t("Handlinger","Actions")}</th></tr></thead>
          <tbody>{visibleImages?.map(i=>{
            const key=[i.ID,i.Repository,i.Tag].join("/");
            return <tr key={key}><td><strong>{imageLabel(i)}</strong><small title={i.ID}>{i.ID.slice(7,19)}</small></td><td>{i.Size}</td>
              <td><div className="vm-heading-actions">
                <button type="button" className="secondary" disabled={busy} onClick={()=>{pick(i.ID);create(true);setDeleting("");confirm(undefined);showLogs(undefined);setMessage("");}}>{t("Brug image","Use image")}</button>
                <button type="button" className="secondary" disabled={busy} onClick={()=>setDeleting(key)}>{t("Fjern","Remove")}</button>
              </div>{deleting===key && <div role="alert">
                <p>{t("Fjern lokalt image","Remove local image")} <strong>{imageLabel(i)}</strong>? {t("Docker afviser fjernelse, hvis imaget er i brug. Volumener bevares.","Docker refuses removal of images in use. Volumes are retained.")}</p>
                <button type="button" className="secondary" onClick={()=>setDeleting("")}>{t("Annullér","Cancel")}</button>
                <button type="button" className="secondary" disabled={busy} onClick={()=>void run("remove-image",{id:i.ID})}>{t("Bekræft fjernelse","Confirm removal")}</button>
              </div>}</td></tr>;
          })}</tbody></table></div>
        </>}
      </details>}
      {creating && <>
      <label>{t("Start med en skabelon eller vælg selv image","Start with a template or enter an image")}
        <select value={preset} disabled={busy} onChange={event=>{pick(event.target.value);setMessage("");}}>
          {preset.startsWith("sha256:") && <option value={preset}>{t("Lokalt image","Local image")} · {images?.filter(i=>i.ID===preset).map(imageLabel).join(", ") || preset.slice(7,19)}</option>}
          <option value="">{t("Tom formular","Blank form")}</option>
          {templates.map(item=><option key={item.image} value={item.image}>{item.image} · {item.port ? "TCP "+item.port : t("Intern","Internal")}</option>)}
        </select>
      </label>
      <p className="field-note">{t("Skift af skabelon nulstiller felterne. Gennemgå porte og lager før start.","Changing template resets the fields. Review ports and storage before starting.")}</p>
      <details>
        <summary>{t("Image til container","Image to container")}</summary>
        <StudioBoard t={t} label={t("Vælg image til ny container","Choose image for new container")} disabled={busy}
          cards={[...templates.map(item=>({id:item.image,title:item.image,note:item.port?"TCP "+item.port:t("Intern","Internal")})),
            ...Array.from(new Map((images??[]).map(i=>[i.ID,{id:i.ID,title:imageLabel(i),note:t("Lokalt image","Local image")}])).values())]}
          targets={[{id:"draft",title:t("Ny container","New container"),note:t("Nulstiller formularen","Resets form")}]}
          allowed={image=>image!==preset} move={image=>{pick(image);setMessage("")}}/>
      </details>
      <form key={preset} onSubmit={event=>{
        event.preventDefault();
        const data=new FormData(event.currentTarget);
        const field=(key:string)=>String(data.get(key)??"").trim();
        if(Boolean(field("port"))!==Boolean(field("target")) || Boolean(field("volume"))!==Boolean(field("mount"))) {
          setMessage(t("Udfyld begge portfelter og begge lagerfelter, eller lad hvert par stå tomt.","Complete each pair of port and storage fields or leave both blank."));
          return;
        }
        void run("create",{name:field("name"),image:field("image"),port:Number(field("port")),target:Number(field("target")),
          volume:field("volume"),mount:field("mount"),restart:field("restart"),environment:field("environment"),
          cpuPercent:Number(field("cpuPercent")),memoryMiB:Number(field("memoryMiB")),
          extraPorts:field("extraPorts"),extraVolumes:field("extraVolumes")});
      }}><fieldset className="fields vm-fields" disabled={busy||!items}>
        <label>{t("Navn","Name")}<input name="name" defaultValue={sample?.name} required minLength={2} maxLength={63} placeholder="web" /></label>
        <label>Image<input name="image" defaultValue={sample?.image || preset} readOnly={preset.startsWith("sha256:")} required maxLength={255} placeholder="nginx:alpine" /></label>
        <label>{t("Port på VM’en","VM port")}<input type="number" name="port" defaultValue={sample?.port} min="1" max="65535" placeholder="8080" /></label>
        <label>{t("Port i containeren","Container port")}<input type="number" name="target" defaultValue={sample?.target} min="1" max="65535" placeholder="80" /></label>
        <p className="field-note full">{t("Udfyld begge porte for at offentliggøre TCP på alle VM’ens netkort. Lad begge stå tomme for intern brug.","Fill in both ports to publish TCP on all VM interfaces. Leave both empty for internal use.")}</p>
        <label>{t("Navngivet volumen","Named volume")}<input name="volume" defaultValue={sample?.volume} placeholder="webdata" maxLength={63}/></label>
        <label>{t("Mappe i containeren","Container path")}<input name="mount" defaultValue={sample?.mount} placeholder="/usr/share/nginx/html" maxLength={255}/></label>
        <p className="field-note full">{t("Angiv begge lagerfelter eller ingen. Docker genbruger en volumen med samme navn. Som standard genstarter containeren, medmindre du stopper den.","Use both storage fields or neither. Docker reuses a volume of the same name. By default the container restarts unless stopped.")}</p>
        <details className="full">
          <summary>{t("CPU, RAM, flere porte, lager, miljøvariabler og genstart","CPU, RAM, more ports, storage, environment and restart")}</summary>
          <div className="fields vm-fields">
            <label>{t("CPU-loft i % · 100 = én kerne","CPU limit in % · 100 = one core")}
              <input type="number" name="cpuPercent" min="1" max="10000" placeholder={t("Ingen ekstra grænse","No extra limit")}/></label>
            <label>{t("RAM-loft i MiB","RAM limit in MiB")}
              <input type="number" name="memoryMiB" min="6" max="1048576" placeholder={t("Ingen ekstra grænse","No extra limit")}/></label>
            <label>{t("Ekstra porte · én pr. linje","Extra ports · one per line")}
              <textarea name="extraPorts" rows={3} maxLength={400} placeholder={"8443:443/tcp\n5353:53/udp"}/></label>
            <label>{t("Ekstra volumener · én pr. linje","Extra volumes · one per line")}
              <textarea name="extraVolumes" rows={3} maxLength={600} placeholder={"data:/data\nconfig:/config"}/></label>
            <label>{t("Miljøvariabler uden hemmeligheder","Non-secret environment variables")}
              <textarea name="environment" rows={3} maxLength={900} placeholder="TZ=Europe/Copenhagen"/></label>
            <label>{t("Genstartspolitik","Restart policy")}<select name="restart">
              <option value="unless-stopped">{t("Medmindre stoppet manuelt","Unless stopped manually")}</option>
              <option value="always">{t("Altid","Always")}</option>
              <option value="on-failure">{t("Ved fejl","On failure")}</option>
              <option value="no">{t("Aldrig","Never")}</option>
            </select></label>
          </div>
        </details>
        <button className="primary" type="submit">{preset.startsWith("sha256:")?t("Start lokalt","Start locally"):t("Hent og start","Pull and start")}</button>
      </fieldset></form></>}
      {items?.length===0 && <p className="empty">{t("Ingen containere endnu. Vælg Tilføj container for at starte din første app.","No containers yet. Choose Add container to start your first app.")}</p>}
      {items && items.length>0 && <label>{t("Find container","Find container")}
        <input type="search" value={search} onChange={event=>{filter(event.target.value);confirm(undefined);}} placeholder={t("Navn, image, port eller status","Name, image, port or status")}/>
      </label>}
      {items && items.length>0 && !visible?.length && <p className="empty">{t("Ingen match","No matches")}</p>}
      {visible&&<StudioExplorer t={t} label={t("Docker-kort","Docker map")} entries={visible.map(i=>({
        id:i.ID,title:i.Names,note:i.State+" · "+displayImage(i.Image),icon:"container",
        path:[{label:"VM",value:vm.name},{label:"Image",value:displayImage(i.Image)},{label:"Container",value:i.Names},
          {label:t("Porte","Ports"),value:i.Ports},{label:"Status",value:i.Status}],
        action:t("Vis log","Show log"),open:busy?undefined:()=>void run("logs",{id:i.ID},i.Names)
      }))}/>}
      {visible && visible.length>0 && <div className="table-wrap"><table><thead><tr>
        <th>{t("Navn","Name")}</th><th>Status</th><th>{t("Porte","Ports")}</th><th>{t("Handlinger","Actions")}</th>
      </tr></thead><tbody>{visible.map(i=>{
        const active=i.State==="running"||i.State==="restarting";
        const stopped=["exited","created","dead"].includes(i.State);
        const button=(action:string,label:string)=><button type="button" className="secondary" disabled={busy} onClick={()=>void run(action,{id:i.ID},i.Names)}>{label}</button>;
        return <tr key={i.ID}><td><strong>{i.Names}</strong><small title={i.Image}>{displayImage(i.Image)}</small></td>
          <td><span className="status" data-state={i.State}><i aria-hidden="true"/>{i.State==="running"?t("Kører","Running"):i.State==="exited"?t("Stoppet","Stopped"):i.State}</span><small>{i.Status}</small></td><td>{i.Ports||"—"}</td>
          <td><div className="vm-heading-actions">
            {active && button("stop","Stop")}{active && button("restart",t("Genstart","Restart"))}
            {stopped && button("start","Start")}{button("logs","Log")}
            {stopped && <button type="button" className="secondary" disabled={busy} onClick={()=>confirm(i)}>{t("Fjern","Remove")}</button>}
          </div>{remove?.ID===i.ID && <div role="alert">
            <p>{t("Fjern","Remove")} <strong>{i.Names}</strong>? {t("Lokale ændringer går tabt. Volumener bevares.","Local changes will be lost. Volumes are retained.")}</p>
            <button className="secondary" type="button" onClick={()=>confirm(undefined)}>{t("Annullér","Cancel")}</button>
            {button("remove",t("Bekræft fjernelse","Confirm removal"))}
          </div>}</td></tr>;
      })}</tbody></table></div>}
      {logs && <><h3>{logs.name} · Log</h3><button type="button" className="secondary docker-close" onClick={()=>showLogs(undefined)}>{t("Luk","Close")}</button>
        <pre className="docker-terminal">{logs.text}</pre></>}
    </section>
  </>;
}
