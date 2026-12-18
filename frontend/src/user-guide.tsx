import type { Article } from "./handbook-data";
import { HandbookPage } from "./handbook";
import { useEffect, useMemo, useRef, useState } from "react";
import type { Translate } from "./i18n";
import "./user-guide.css";

type Area = "network" | "overview" | "storage" | "monitor" | "docker" | "backups" | "updates" | "hosts" | "jobs";
type Topic = { id: Area; title: string; steps: [string, string][] };

function chapters(t: Translate): Topic[] {
  return [
    { id: "network", title: t("LAN og internet", "LAN and internet"), steps: [
      [t("Netkort", "Adapter"), t("Åbn VM’en og vælg Netværk. Notér portgruppen og MAC-adressen, så du kan kontrollere det samme netkort efter skiftet.", "Open the VM and select Network. Note its port group and MAC address to identify the same adapter afterwards.")],
      [t("Portgruppe", "Port group"), t("Vælg Utagget LAN og Gem netværk. Under Gæstenetværk og Fysiske uplinks skal porten være oppe. Det interne VLAN-nummer kræver ingen VLAN-opsætning på routeren.", "Select Untagged LAN and Save network. Check that the physical uplink is up in Guest networks. The internal VLAN number requires no VLAN setup on the router.")],
      ["DHCP", t("Start VM’en med automatisk IPv4. Se IP og gateway i gæstens konsol. Hvis adressen mangler, kontrollér DHCP og om den fysiske port tillader gæstens MAC-adresse.", "Start the VM with automatic IPv4. Check its address and gateway in the guest console. If missing, check DHCP and whether the physical port allows the guest MAC address.")],
      ["HTTPS", t("Prøv curl -IL ubuntu.com i en Linux-gæst. Hvis IP virker, men navne fejler, kontrollér DNS. En lokal IP alene beviser ikke internetadgang.", "Run curl -IL ubuntu.com inside a Linux guest. If IP works but names fail, check DNS. A local address alone does not prove internet connectivity.")],
    ] },
    { id: "overview", title: t("Din første VM", "Your first VM"), steps: [
      ["ISO", t("Vælg værten. Kontrollér under Installationsmedier, at det ønskede ISO-image er tilgængeligt.", "Select a host. Check Installation media for the ISO image you want.")],
      [t("Opret VM", "Create VM"), t("Vælg Opret VM. Angiv navn, vCPU, RAM og disk. Lad der være ledig hukommelse til værten og andre gæster.", "Select Create VM. Set the name, vCPUs, memory and disk. Reserve memory for the host and other guests.")],
      [t("Konsol", "Console"), t("Vælg netværk og ISO, opret VM’en og start den. Følg installationen i Konsol. Kontrollér destinationsdisken, før du skriver til den.", "Choose a network and ISO, create the VM and start it. Follow the installer in Console. Check the target disk before writing to it.")],
      [t("Systemdisk", "Boot disk"), t("Når installationen er færdig, frakobl ISO’en. Kontrollér efter genstart, at gæsten starter fra systemdisken.", "After installation, detach the ISO. Verify that the guest boots from its system disk after restart.")],
    ] },
    { id: "storage", title: t("Lokalt lager", "Local storage"), steps: [
      [t("Identitet", "Identity"), t("Åbn Infrastruktur og Fysiske diske. Sammenhold serienummer, kapacitet og anvendelse. Enhedsnavnet kan ændre sig efter genstart.", "Open Infrastructure and Physical disks. Compare serial number, capacity and use. Device names can change after reboot.")],
      [t("Indhold", "Contents"), t("Kontrollér eksisterende filsystemer og sikkerhedskopier. Formatering sletter data. Brug aldrig systemdisken eller en disk med aktive gæster.", "Check existing filesystems and backups. Formatting erases data. Never use the system disk or a disk with active guests.")],
      [t("Filsystem", "Filesystem"), t("På en tom disk kan du oprette lokalt lager med ext4 eller XFS. Hvis et job afbrydes efter formatering, kontrollér jobbets detaljer før du genoptager det.", "On an empty disk, create local storage with ext4 or XFS. If interrupted after formatting, inspect job details before resuming.")],
      [t("Kontrol", "Verify"), t("Åbn Lager og kontrollér status, kapacitet og ledig plads. Ved manglende montering skal du undersøge årsagen før en ny formatering.", "Open Storage and check status, capacity and available space. Investigate missing mounts before considering reformatting.")],
    ] },
    { id: "monitor", title: t("CPU og hukommelse", "CPU and memory"), steps: [
      [t("Tidsrum", "Time range"), t("Åbn Overvågning og vælg en vært. Sammenlign den sidste time med et helt døgn for at skelne kortvarige spidser fra vedvarende belastning.", "Open Monitoring and select a host. Compare one hour with a full day to distinguish brief spikes from sustained load.")],
      ["CPU", t("Sammenhold CPU-grafen med starttidspunkter for VM’er og backup. En kort top under opstart kan være forventelig.", "Compare CPU peaks with VM starts and backups. A short peak during startup can be expected.")],
      ["RAM", t("Sammenlign brugt og samlet RAM. Flyt skyderen i eksemplet og se, hvordan flere gæster reducerer ledig hukommelse.", "Compare used and total RAM. Move the sample slider to see how extra guests reduce available memory.")],
      ["I/O", t("Hvis CPU og RAM har plads, men gæsten er langsom, sammenhold I/O-ventetid med lagerets aktivitet.", "If CPU and RAM have headroom but a guest is slow, compare I/O wait with storage activity.")],
    ] },
    { id: "docker", title: "Docker", steps: [
      [t("Docker-VM", "Docker VM"), t("Åbn Docker under Infrastruktur. Vælg den dedikerede Linux-VM og kontrollér forbindelsen til Docker.", "Open Docker under Infrastructure. Select the dedicated Linux VM and verify its Docker connection.")],
      ["Image", t("Vælg et betroet image med et bestemt versionsmærke. Kontrollér kravene til miljøvariabler og diskplads.", "Choose a trusted image with a specific version tag. Check its environment variables and disk requirements.")],
      [t("Porte", "Ports"), t("Knyt en ledig port på Docker-VM’en til tjenestens interne port. Tilknyt en vedvarende mappe til data, der skal bevares.", "Map an available Docker VM port to the service’s internal port. Mount persistent storage for data you need to keep.")],
      [t("Log", "Logs"), t("Start containeren. Se status og log, og prøv tjenesten på Docker-VM’ens IP og den publicerede port.", "Start the container. Inspect status and logs, then test the service on the Docker VM address and published port.")],
    ] },
    { id: "backups", title: t("Backup og gendannelse", "Backup and restore"), steps: [
      [t("Kilde", "Source"), t("Vælg en VM og identificér de diske og data, der skal beskyttes.", "Choose a VM and identify which disks and data to protect.")],
      [t("Mål", "Target"), t("Åbn Backup og gendannelse. Kontrollér, at destinationen er tilgængelig og har plads. Brug helst et separat lager.", "Open Backup and recovery. Verify target availability and space. Prefer independent storage.")],
      [t("Backup", "Backup"), t("Kør en backup. Kontrollér at opgaven fuldføres, og at gendannelsespunktet er synligt.", "Run a backup. Verify completion and check that the restore point appears.")],
      [t("Prøve", "Test"), t("Gendan som en ny VM på et isoleret netværk. Bekræft indhold og opstart uden at overskrive originalen.", "Restore as a new VM on an isolated network. Verify contents and startup without overwriting the original.")],
    ] },
    { id: "hosts", title: t("Forbind to værter","Connect two hosts"), steps: [
      [t("Anden vært","Second host"), t("Log ind som superadministrator på begge paneler. Åbn Værter → Forbind værter. Vælg Tilslut denne vært på den anden server, og kopiér værtsoplysningerne.","Sign in to both panels as super administrator. Open Hosts → Connect hosts. On the second server choose Join this host and copy the host details.")],
      [t("Hovedpanel","Main panel"), t("Vælg Tilføj en anden vært. Indsæt oplysningerne, kontrollér adressen og opret registreringskoden.","Choose Add another host. Paste the details, verify the address and create the registration code.")],
      [t("Forbind","Connect"), t("Indsæt koden på den anden vært. Kontrollér hovedpanelets adresse, før du giver det varig administratoradgang. Afvent bekræftelse.","Paste the code on the second host. Check the main panel address before granting permanent administrative access. Wait for confirmation.")],
      [t("Klynge","Cluster"), t("To fritstående værter i samme datacenter kan samles i en klynge. Delt lager, ejerskab og quorum kræver yderligere opsætning.","Two standalone hosts in the same datacenter can form a cluster. Shared storage, ownership and quorum require additional setup.")],
    ] },
    { id: "updates", title: t("Opdater værten", "Update the host"), steps: [
      [t("Udgave", "Release"), t("Åbn Drift og Opdateringer. Kontrollér kanal og version. Læs begrænsningerne og tjek dine sikkerhedskopier.", "Open Operations and Updates. Check channel and version. Read limitations and verify backups.")],
      [t("Pakke", "Package"), t("Søg efter opdateringer. Vælg værten, og tryk Hent og klargør. Panelet overfører og kontrollerer pakken.", "Check for updates. Select the host and choose Download and prepare. The panel transfers and checks the package.")],
      [t("Plan", "Plan"), t("Gennemgå lokale filer. Vælg normal nedlukning eller en destinationsnode for hver aktiv VM. Vent beholder VM’en i drift og blokerer genstart. Hvert flyttemål skal have en stoppet VM med samme id og adgang til den delte disk.", "Review local files. Choose graceful shutdown or a destination node for each active VM. Wait keeps the VM running and blocks reboot. Each destination needs a stopped VM with the same ID and access to the shared disk.")],
      [t("Genstart", "Restart"), t("Godkend valgene samlet og bliv på siden. Guiden kontrollerer alle mål og gennemfører flytninger før de valgte nedlukninger. Ved fejl viser listen, hvilke VM’er du skal kontrollere. Kontrollér version, lager, netværk og VM’er bagefter. Flyttede VM’er bliver på målet.", "Approve once and stay on this page. The guide checks all targets and completes migrations before selected shutdowns. If interrupted, the list identifies guests to check. Check version, storage, network and guests afterwards. Migrated VMs stay on their destinations.")],
    ] },
    { id: "jobs", title: t("Kræver kontrol", "Needs review"), steps: [
      [t("Opgave", "Job"), t("Åbn Kræver kontrol på oversigten. Find opgaven via navn, tidspunkt og vært.", "Open Needs review on the dashboard. Identify the job by name, time and host.")],
      [t("Årsag", "Cause"), t("Læs fejlen og hændelserne. Kontrollér den faktiske tilstand på værten, før du gentager en handling.", "Read the error and events. Check actual host state before repeating an action.")],
      [t("Kvittér", "Acknowledge"), t("Kvittér først, når du har vurderet alarmen. Den forsvinder fra organisationens kontrolliste. Kvittering reparerer ikke fejlen.", "Acknowledge after reviewing the alert. It leaves the organization’s review list. Acknowledgement does not fix the error.")],
      [t("Historik", "History"), t("Opgaver og hændelser bevarer den oprindelige status. En ny fejl efter et genforsøg kan give en ny alarm.", "Jobs and events retains the original status. A new failure after retry can trigger a new alert.")],
    ] },
  ];
}

function Example({id,t}:{id:Area;t:Translate}) {
  const [amount, setAmount] = useState(4);
  const [nat, setNat] = useState(false);
  const [ack,setAck] = useState(false);
  if (id === "network") return <div className="ug-example">
    <div>{["LAN","NAT"].map(mode => <button key={mode} type="button" aria-pressed={nat === (mode==="NAT")}
      onClick={()=>setNat(mode==="NAT")}>{mode}</button>)}</div>
    <p>{nat ? t("Værten tildeler en privat IP og deler sin internetforbindelse.", "The host assigns a private IP and shares its Internet connection.") :
      t("Routeren tildeler en IP på dit lokale netværk.", "Your router assigns an address on your LAN.")}</p>
    <strong>{nat ? "172.30.254.15/24" : "192.168.1.50/24"}</strong>
    <span className="ug-wire" aria-hidden="true"/><strong>{nat ? t("Vært · NAT", "Host · NAT") : "Router"}</strong>
  </div>;
  if (id==="jobs") return <div className="ug-example">
    <p role="status">{t("Kræver kontrol", "Needs review")} · {ack ? 0 : 1}</p>
    <button type="button" onClick={()=>setAck(!ack)}>{ack ? t("Gentag øvelse","Repeat exercise") : t("Kvittér i eksemplet","Acknowledge example")}</button>
    <p>{t("Historik · Fejlet", "History · Failed")}</p></div>;
  if (!["monitor","storage","overview","backups"].includes(id)) return null;
  const disk=id==="storage"||id==="backups";
  const total=disk?1000:24, used=amount*(disk?100:3);
  return <div className="ug-example">
    <label>{disk ? t("Antal kopier à 100 GiB","Copies of 100 GiB each") : t("VM’er à 3 GiB RAM","VMs at 3 GiB RAM each")} · {amount}
      <input type="range" min="1" max={disk?10:8} value={amount} onChange={e=>setAmount(+e.target.value)}/></label>
    <div className="ug-bar" role="meter" aria-label={t("I brug","Used")} aria-valuenow={used} aria-valuemin={0} aria-valuemax={total}>
      <div style={{width:used/total*100+"%"}}/></div>
    <p>{used} / {total} GiB · {total-used} GiB {t("ledig før værtsforbrug","free before host overhead")}</p>
    {used===total && <strong>{t("Ingen reserve. Reducér antallet.", "No headroom. Reduce the count.")}</strong>}
  </div>;
}

function normalize(text:string) {
  return text.toLowerCase().normalize("NFD").replace(/[\u0300-\u036f]/g,"").replaceAll("æ","ae").replaceAll("ø","oe")
    .replace(/[^a-z0-9]+/g," ").trim();
}

export function UserGuide({t,links}:{t:Translate;links:Partial<Record<Area,()=>void>>}) {
  const dialog=useRef<HTMLDialogElement>(null);
  const [id,setID]=useState<Area>("network");
  const [step,setStep]=useState(0);
  const [query,setQuery]=useState("");
  const [play,setPlay]=useState(false);
  const [open,setOpen]=useState(false);
  const [library,setLibrary]=useState<Article[]>();
  const [unavailable,setUnavailable]=useState(false);
  const [reload,retry]=useState(0);
  const [page,setPage]=useState("");
  const [checks,setChecks]=useState<Record<string,number[]>>({});
  const [group,setGroup]=useState("");
  const content=useRef<HTMLElement>(null);
  const list=useRef<HTMLDivElement>(null);
  const topics=chapters(t);
  const current=topics.find(x=>x.id===id)!;
  const term=normalize(query);
  const words=term.split(" ");
  function matches(value:string) {
    return words.every(w=>value.includes(w)) || value.replaceAll(" ","").includes(term.replaceAll(" ",""));
  }
  const results=group?[]:topics.filter(x=>matches(normalize([x.title,...x.steps.flat()].join(" "))));
  const index=useMemo(()=>library?.map(x=>({x,headline:normalize(x.title),body:normalize([x.title,x.group,...x.text].join(" "))}))??[],[library]);
  const found=index.filter(({x,body})=>(!group||group===x.group)&&matches(body));
  if(term) found.sort((a,b)=>Number(matches(b.headline))-Number(matches(a.headline))||Number(!!a.x.manual)-Number(!!b.x.manual));
  const article=library?.find(a=>a.id===page);
  const destinations:Record<string,Area>={
    "008":"overview","002":"overview",boot:"overview","019":"overview","011":"monitor","027":"storage","030":"storage",
    lan:"network","031":"network","032":"network","048":"hosts",token:"hosts",updates:"updates","041":"updates",
    "061":"overview","062":"backups","064":"backups",docker:"docker",ports:"docker","095":"jobs"
  };
  const destination=article?.procedure&&links[destinations[article.procedure]];
  const procedures=found.filter(({x})=>x.procedure);
  const references=found.filter(({x})=>!x.procedure);
  function go(slug:string){
    setPage(slug);select(0);
    if (!found.some(item=>item.x.id===slug)) {setGroup("");setQuery("")}
  }
  function show(slug=""){
    setPage(slug);setGroup("");setQuery("");setOpen(true);select(0);
    if(!dialog.current?.open) dialog.current?.showModal();
  }
  useEffect(()=>{
    function read(event:Event){show((event as CustomEvent<string>).detail)}
    window.addEventListener("bbhyper:guide",read);
    return ()=>window.removeEventListener("bbhyper:guide",read);
  },[]);
  useEffect(()=>{
    if(!open || library) return;
    let active=true;
    setUnavailable(false);
    import("./handbook-data").then(data=>{if(active)setLibrary(data.articles)}).catch(()=>{if(active)setUnavailable(true)});
    return ()=>{active=false};
  },[open,reload,library]);
  useEffect(()=>{
    content.current?.scrollTo(0,0);
    list.current?.querySelector<HTMLElement>("[aria-current]")?.scrollIntoView({block:"nearest",inline:"nearest"});
  },[page,id,open,library]);
  useEffect(()=>{list.current?.scrollTo(0,0)},[term,group]);
  const title=t("Brugervejledning","User guide");
  const last=step===current.steps.length-1;
  function select(index:number){setPlay(false);setStep(index)}
  useEffect(()=>{
    if (!play) return;
    if (last) {setPlay(false);return}
    const timer=setTimeout(()=>setStep(step+1),6500);
    return ()=>clearTimeout(timer);
  },[play,step,last]);
  return <>
    <button className="platform-icon ug-open" type="button" title={title} aria-label={title} aria-haspopup="dialog"
      onClick={()=>show()}><span aria-hidden="true">?</span></button>
    <dialog className="ug" aria-labelledby="ug-title" ref={dialog} onClose={()=>{
      // A queued close event may arrive after help was reopened from a VM dialog.
      if(dialog.current?.open)return;
      setOpen(false);setPlay(false);setQuery("");
    }}>
      {open && <>
      <header><h2 id="ug-title">{title}</h2><button type="button" onClick={()=>dialog.current?.close()}>{t("Luk","Close")} ×</button></header>
      <div className="ug-body"><nav aria-label={t("Emner","Topics")}>
        <input type="search" placeholder={t("Søg fx CPU-vægt, DHCP…","Search CPU, DHCP…")} aria-label={t("Søg i vejledningen","Search guide")} value={query} onChange={e=>{setQuery(e.target.value);setPlay(false)}} onKeyDown={event=>{
          if(event.key!=="Enter")return;
          if(found.length && (matches(found[0].headline)||!results.length))go(found[0].x.id);
          else if(results.length){setPage("");setID(results[0].id);select(0)}
        }}/>
        <select aria-label={t("Filtrér emner","Filter topics")} value={group} onChange={e=>{setGroup(e.target.value);setQuery("");setPlay(false)}}>
          <option value="">{t("Alle emner","All topics")}</option>
          <option value="Trin for trin">{t("Trin for trin","How-to guides · Danish")}</option>
          {[...new Set(library?.filter(x=>!x.procedure).map(x=>x.group))].map(name=><option key={name}>{name}</option>)}
        </select>
        <small role="status">{t("Emner","Topics")} · {results.length+found.length}</small>
        <div ref={list} className="ug-list">
          {results.length>0&&<strong>{t("Interaktive øvelser","Interactive tutorials")}</strong>}
          {results.map(x=><button type="button" key={x.id} aria-current={!page&&x.id===id?"page":undefined} onClick={()=>{setPage("");setID(x.id);select(0)}}>{x.title}</button>)}
          {!library&&!unavailable&&<p>{t("Henter opslagsværk…","Loading reference…")}</p>}
          {unavailable&&<button type="button" onClick={()=>retry(n=>n+1)}>{t("Hent opslagsværket igen","Retry loading reference")}</button>}
          {procedures.length>0&&<strong>{t("Trin for trin","How-to guides · Danish")}</strong>}
          {procedures.map(({x})=><button type="button" key={x.id} lang="da" aria-current={x.id===page?"page":undefined}
            onClick={()=>go(x.id)}>{x.title}<small>{checks[x.id]?.length??0} / {x.text.length-1} trin</small></button>)}
          {references.length>0&&<strong>{t("Opslagsværk","Reference · Danish")}</strong>}
          {references.map(({x})=><button type="button" lang="da" key={x.id} aria-current={x.id===page?"page":undefined}
            onClick={()=>go(x.id)}>{x.title}<small>{x.group}</small></button>)}
          {library&&!results.length&&!found.length&&<p>{t("Ingen emner fundet","No topics found")}<button type="button" onClick={()=>{setGroup("");setQuery("")}}>{t("Vis alle","Show all")}</button></p>}
        </div>
      </nav><section ref={content}>
        {page ? (article&&library ? <HandbookPage key={page} article={article} articles={library} go={go}
          checked={checks[page]??[]} mark={values=>setChecks(old=>({...old,[page]:values}))}
          openArea={destination?()=>{dialog.current?.close();destination()}:undefined}/> :
          <p role="status">{unavailable?t("Kunne ikke hente vejledningen","Guide unavailable"):t("Henter emne…","Loading topic…")}</p>) : <>
        <small>{t("Øvelse med eksempeldata · Ingen ændringer på værten","Sample exercise · No host changes")}</small>
        <h3>{current.title}</h3>
        {library&&<button type="button" className="ug-how" onClick={()=>{
          setQuery("");setGroup("Trin for trin");select(0);
          setPage("how-"+({network:"lan",overview:"002",storage:"027",monitor:"011",docker:"docker",backups:"062",hosts:"048",updates:"updates",jobs:"095"})[id]);
        }}>{t("Åbn trinvis tjekliste","Open step-by-step checklist · Danish")} →</button>}
        <div className="ug-steps" data-play={play}>{current.steps.map(([name],i)=><button type="button" key={name}
          aria-current={i===step?"step":undefined} onClick={()=>select(i)}><b>{i+1}</b>{name}</button>)}</div>
        <div className="ug-instruction" aria-live="polite"><strong>{step+1} / {current.steps.length} · {current.steps[step][0]}</strong>
        <p>{current.steps[step][1]}</p></div>
        <div className="ug-controls">
          <button type="button" disabled={!step} onClick={()=>select(step-1)}>← {t("Forrige","Previous")}</button>
          <button type="button" onClick={()=>{if(last)setStep(0);setPlay(!play)}}>{play?t("Pause","Pause"):t("Afspil trin","Play steps")}</button>
          <button type="button" onClick={()=>select(last?0:step+1)}>{last?t("Forfra","Restart"):t("Næste","Next")} →</button>
        </div>
        <Example key={id} id={id} t={t}/>
        {library&&<div className="ug-related">{({network:["lan","031","032"],overview:["002","019","boot"],storage:["027","026","030"],monitor:["011","013","topology"],jobs:["095","061"],docker:["docker","ports","volumes"],hosts:["048","057"],updates:["updates","041"],backups:["061","064","069"]})[id].map(slug=><button type="button" key={slug} onClick={()=>go(slug)}>{library.find(x=>x.id===slug)?.title} →</button>)}</div>}
        {links[id] && <button className="ug-link" type="button" onClick={()=>{dialog.current?.close();links[id]?.()}}>{t("Åbn i BBHyper","Open in BBHyper")} →</button>}
        </>}
      </section></div></>}
    </dialog>
  </>;
}
