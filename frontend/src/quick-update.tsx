import { useEffect, useRef, useState } from "react";
import { api, RequestError, type Host, type HostBootUpdate, type Inventory, type UpdateState, type UpdateRelease, type BootUpdateJob, type NodeUpdateJob, type UpdateJob, type VMPowerJob } from "./api";
import { errorText, type Translate } from "./i18n";
import { powerActionsFor } from "./vm-power";
import "./quick-update.css";

type Props = {
  state: UpdateState; hosts: Host[]; release?: UpdateRelease | null; csrf: string;
  canPower: boolean; busy: string; setBusy: (value:string)=>void;
  refresh: (state:UpdateState)=>void; t: Translate; focus?: string; review?: {hostId:string};
};
type Job = {id:string; status:string; errorCode?:string};
class Stop extends Error {}
const active = (job:Job) => ["queued","retrying","running"].includes(job.status);
const reserved = (h:HostBootUpdate) => ["scheduled","reboot_failed","rebooting"].includes(h.boot.update?.state ?? "");
const members = (h:HostBootUpdate) => (h.guests ?? []).map(g=>g.id).sort().join(",");
function conflict(s:UpdateState,h:HostBootUpdate){
  return s.bootJobs?.some(j=>j.hostId===h.hostId && active(j)) ||
    s.rollouts?.some(r=>r.clusterId===h.clusterId && ["running","paused"].includes(r.state));
}

export function QuickUpdate({state,hosts,release,csrf,canPower,busy,setBusy,refresh,t,focus,review}:Props){
  const nodes=state.bootHosts ?? [];
  const [picked,pick]=useState("");
  const [reviewHost,setReviewHost]=useState("");
  const dialog=useRef<HTMLDialogElement>(null);
  function openReview(hostId:string){
    pick(hostId);
    choose({key:"",actions:{}});
    agree("");
    setReviewHost(hostId);
  }
  useEffect(()=>{if(review)openReview(review.hostId)},[review]);
  const [choice,choose]=useState<{key:string;actions:Record<string,string>}>({key:"",actions:{}});
  const [consent,agree]=useState("");
  const [progress,show]=useState("");
  const [issue,fail]=useState("");
  const [effects,report]=useState<string[]>([]);
  const running=useRef<AbortController|null>(null);
  useEffect(()=>()=>running.current?.abort(),[]);
  const host=nodes.find(h=>h.hostId===(picked||focus)) ?? nodes.find(reserved) ?? nodes[0];
  const id=host?.hostId;
  const planned=host && reserved(host);
  const [prepared,remember]=useState<NodeUpdateJob>();
  const latestPrep=state.plans?.find(j=>j.hostId===id && j.kind==="update.prepare" && j.status==="completed") ??
    (prepared?.hostId===id?prepared:undefined);
  const prep=latestPrep?.result && (!release || latestPrep.result.manifestId===release.id) &&
    latestPrep.result.planId!==host?.boot.update?.planId && (release || !host?.boot.update || latestPrep.result.installedVersion===host.boot.update.version)
    ?latestPrep:undefined;
  const plan=planned?host.boot.update:prep?.result;
  const guests=host?.guests??[];
  const eligible=(h:HostBootUpdate)=>host?.clusterId && h.clusterId===host.clusterId && h.hostId!==id &&
    h.ready && (!h.restartBlocker || h.restartBlocker==="guests") && h.boot.update?.state!=="rebooting";
  const peers=nodes.filter(eligible);
  const key=host && JSON.stringify([id,host.clusterId,plan?.planId,host.boot.revision,members(host),host.blockedGuests,peers.map(p=>p.hostId)]);
  // A transient inventory change invalidates approval even if the old list later returns.
  useEffect(()=>{
    choose({key:"",actions:{}});
    agree("");
  },[key]);
  const actions=key===choice.key?choice.actions:{};
  const moveTo=(vm:string)=>peers.find(p=>p.hostId===actions[vm]);
  const shutting=guests.filter(g=>actions[g.id]==="shutdown").length;
  const shutdown=canPower && hosts.some(h=>h.id===id && h.capabilities.vmPower);
  const files=planned?[]:prep?.result?.reviewConfig??[];
  const warning=t("Planen eller gæstelisten er ændret. Kontrollér status før du fortsætter.","The plan or guest list changed. Check the status before continuing.");
  const guestWarning=host?.blockedGuests?.length ? t("Stop aktive LXC-containere og kontrollér gæster med ukendt eller forældet status. ","Stop active LXC containers and check guests with unknown or stale status. ")+host.blockedGuests.join(", ") : "";
  const blocked=host && (!!guestWarning || !host.ready || conflict(state,host) || (host.restartBlocker && (host.restartBlocker!=="guests" || !guests.length)));
  const canStart=host?.canReboot && !blocked && plan && plan.version!=="" && host.boot.update?.state!=="rebooting" &&
    (!files.length || consent===key) && (!guests.length || (canPower && (guests.every(g=>!!moveTo(g.id) || (actions[g.id]==="shutdown" && shutdown)))));

  const reviewing=!!plan && !!guests.length && !busy && id===reviewHost && host?.boot.update?.state!=="rebooting";
  useEffect(()=>{
    if(reviewing)dialog.current?.showModal();
    else if(reviewHost)setReviewHost("");
  },[reviewing,reviewHost]);
  async function run(prepare:boolean){
    if(!host || busy || running.current || (prepare?!release:!canStart))return;
    const controller=new AbortController();
    running.current=controller;
    const signal=controller.signal;
    pick(id); setBusy("quick");fail("");report([]);show(t("Kontrollerer værten…","Checking host…"));
    const request=<T,>(path:string,data?:object)=>{
      signal.throwIfAborted();
      return api<T>(path,data?"POST":"GET",data,csrf,{signal});
    };
    async function read(){
      const next=await request<UpdateState>("/updates");
      signal.throwIfAborted();
      refresh(next);
      return next;
    }
    async function waitFor<T>(check:()=>Promise<T|undefined>){
      const end=Date.now()+900000;
      do{
        const result=await check();
        if(result!==undefined)return result;
        await new Promise(resolve=>setTimeout(resolve,1500));
      }while(Date.now()<end);
      throw new Stop(t("Tidsgrænsen er nået. Kontrollér igangværende opgaver.","Timed out. Check active jobs."));
    }
    function done(job:Job){
      if(active(job))return false;
      if(job.status!=="completed")throw new Stop(job.errorCode?errorText(new RequestError(409,job.errorCode),t):t("Opgaven blev afbrudt. Se opgavehistorikken.","Job interrupted. Check job history."));
      return true;
    }
    async function follow(jobId:string){
      return waitFor(async()=>{
        const j=await request<UpdateJob|NodeUpdateJob|BootUpdateJob>("/updates/jobs/"+encodeURIComponent(jobId));
        if(j.id!==jobId)throw new Stop(warning);
        return done(j)?j:undefined;
      });
    }
    async function job(path:string,body:object,label:string){
      show(label);
      const submitted=await request<Job>(path,{...body,jobId:crypto.randomUUID()});
      return follow(submitted.id);
    }
    function verify(s:UpdateState,revision:string,remaining:string[]){
      const h=s.bootHosts?.find(x=>x.hostId===id);
      if(h?.blockedGuests?.length)throw new Stop(warning+" · "+h.blockedGuests.join(", "));
      if(!h?.ready || h.clusterId!==host.clusterId || h.boot.revision!==revision || conflict(s,h) ||
        members(h)!==remaining.slice().sort().join(",") || (h.restartBlocker && (h.restartBlocker!=="guests" || !remaining.length)))throw new Stop(warning);
      return h;
    }
    try{
      const latest=await read();
      let revision=host.boot.revision;
      // Finish every migration before the first standalone shutdown.
      const moving=guests.filter(g=>moveTo(g.id));
      const ordered=[...moving,...guests.filter(g=>!moveTo(g.id))];
      const left=ordered.map(g=>g.id);
      const current=verify(latest,revision,left);
      if(prepare && release){
        if(reserved(current))throw new Stop(warning);
        const data={channel:release.manifest.channel,manifestId:release.id};
        if(!latest.downloads.some(j=>j.status==="completed" && j.request.manifestId===release.id))
          await job("/updates/download",data,t("1/4 · Henter signeret pakke","1/4 · Downloading signed package"));
        const sent=await job("/updates/distribute",{...data,hostId:id},t("2/4 · Sender til ","2/4 · Transferring to ")+host.host);
        const preview=await job("/updates/distributions/"+sent.id+"/plan",{},t("3/4 · Kontrollerer kompatibilitet","3/4 · Checking compatibility"));
        if(preview.kind!=="update.plan" || preview.result?.manifestId!==release.id || preview.hostId!==id)throw new Stop(warning);
        const result=await job("/updates/plans/"+preview.id+"/prepare",{},t("4/4 · Klargør installation","4/4 · Preparing installation"));
        if(result.kind!=="update.prepare" || result.hostId!==id || result.result?.manifestId!==release.id)throw new Stop(warning);
        remember(result);
        const ready=await read();
        if(ready.bootHosts?.find(h=>h.hostId===id)?.guests?.length)openReview(id);
        show(t("Klar til gennemgang","Ready for review"));return;
      }
      if(!plan || !current.canReboot)throw new Stop(warning);
      async function validateRemaining(s:UpdateState){
        const inventory=await request<Inventory>("/inventory");
        for(const g of ordered){
          if(!left.includes(g.id))continue;
          const vm=inventory.resources.find(v=>v.hostId===id && v.kind==="vm" && v.externalId===g.id);
          const dest=moveTo(g.id);
          if(!vm || vm.stale || vm.status!=="running" || vm.paused)throw new Stop(g.name+" · "+warning);
          if(!powerActionsFor(vm).includes("shutdown"))
            throw new Stop(g.name+t(" er beskyttet mod nedlukning."," is protected against shutdown."));
          if(!dest){
            if(actions[g.id]!=="shutdown")throw new Stop(warning);
            continue;
          }
          const target=inventory.resources.find(v=>v.hostId===dest.hostId && v.kind==="vm" && v.externalId===g.id);
          if([vm,target].some(v=>v?.pciReservation && v.pciReservation.kind!=="none"))
            throw new Stop(g.name+" → "+dest.host+t(" · Kontrollér og frigiv PCI- eller GPU-reservationen før flytning."," · Check and release the PCI or GPU reservation before migration."));
          if(!s.bootHosts?.some(n=>n.hostId===dest.hostId && eligible(n)) || !target || target.stale ||
            target.paused || target.status!=="stopped" || target.protection?.shutdown)
            throw new Stop(g.name+" → "+dest.host+t(" kræver en tilgængelig, stoppet VM med samme id og frisk status på målet.",
              " requires an available, stopped VM with the same ID and current status on the destination."));
        }
      }
      if(ordered.length)await validateRemaining(latest);
      for(const guest of moving){
        const dest=moveTo(guest.id)!;
        const pair=guest.name+" → "+dest.host;
        show(t("Kontrollerer flytning · ","Checking migration · ")+pair);
        const data={source:id,vm:guest.id,target:dest.hostId};
        try{
          const checked=await request<typeof data & {live:boolean}>("/updates/clusters/"+current.clusterId+"/preflight",data);
          if(checked.source!==id || checked.vm!==guest.id || checked.target!==dest.hostId || typeof checked.live!=="boolean")
            throw new Stop(pair+" · "+warning);
        }catch(error){
          if(error instanceof RequestError && error.status===409)
            throw new Stop(pair+t(" kunne ikke godkendes. Kontrollér klyngen, delt lager, VM-indstillinger og ledig kapacitet.",
              " could not be verified. Check cluster health, shared storage, VM settings and available capacity."));
          throw error;
        }
      }
      if(!planned){
        if(!prep)throw new Stop(warning);
        const checked=await follow(prep.id);
        if(checked.kind!=="update.prepare" || checked.hostId!==id || checked.result?.planId!==plan.planId)throw new Stop(warning);
        const fresh=await read();
        const beforeSchedule=verify(fresh,revision,left);
        if(!beforeSchedule.canReboot || reserved(beforeSchedule))throw new Stop(warning);
        if(ordered.length)await validateRemaining(fresh);
        await job("/updates/preparations/"+prep.id+"/schedule",{revision,replaceConfig:files.length>0},t("Planlægger installation","Scheduling installation"));
        report([t("Installation planlagt ved næste genstart på ","Installation scheduled for next reboot on ")+host.host]);
        revision=await waitFor(async()=>{
          const h=(await read()).bootHosts?.find(x=>x.hostId===id);
          if(!h || h.boot.revision===revision)return;
          if(h.boot.update?.planId!==plan.planId || h.boot.update.state!=="scheduled")throw new Stop(warning);
          return h.boot.revision;
        });
      }
      for(const guest of ordered){
        const s=await read();
        const h=verify(s,revision,left);
        if(!h.canReboot || h.boot.update?.planId!==plan.planId)throw new Stop(warning);
        await validateRemaining(s);
        const fresh=await read();
        const rechecked=verify(fresh,revision,left);
        const target=moveTo(guest.id);
        if(!rechecked.canReboot || rechecked.boot.update?.planId!==plan.planId ||
          (target && !fresh.bootHosts?.some(n=>n.hostId===target.hostId && eligible(n))))throw new Stop(guest.name+" · "+warning);
        if(target){
          show(guest.name+" → "+target.host);
          const op=crypto.randomUUID();
          report(old=>[...old,t("Kontrollér flytning af ","Check migration of ")+guest.name+" → "+target.host+" · "+op]);
          await request("/updates/clusters/"+h.clusterId+"/rollout",{id:op,source:id,approved:true,action:"migrate",vm:guest.id,target:target.hostId});
          await waitFor(async()=>{
            const r=(await read()).rollouts?.find(r=>r.id===op);
            if(!r || r.state==="running")return;
            if(r.state!=="completed" || !r.moves?.some(m=>m.vm===guest.id && m.to===target.hostId && m.phase==="confirmed"))
              throw new Stop(guest.name+" → "+target.host+" · "+t("Flytning stoppet. Se klyngeforløbet og kontrollér målværten.","Migration stopped. Check the cluster rollout and destination host."));
            return true;
          });
        }else{
          if(actions[guest.id]!=="shutdown")throw new Stop(warning);
          show(t("Lukker ned · ","Shutting down · ")+guest.name);
          const op=crypto.randomUUID();
          report(old=>[...old,t("Kontrollér nedlukning af ","Check shutdown of ")+guest.name+" · "+op]);
          const j=await request<VMPowerJob>("/hosts/"+id+"/vms/"+encodeURIComponent(guest.id)+"/power",{id:op,action:"shutdown"});
          if(j.id!==op)throw new Stop(warning);
          if(!done(j))await waitFor(async()=>done(await request<Job>("/jobs/"+j.id))?true:undefined);
        }
        left.shift();
        await waitFor(async()=>{
          const h=(await read()).bootHosts?.find(x=>x.hostId===id);
          return h?.ready && !h.blockedGuests?.length && !h.guests?.some(g=>g.id===guest.id) && (left.length || h.restartBlocker!=="guests")?true:undefined;
        });
        const result=target?t("Flyttet · ","Moved · ")+guest.name+" → "+target.host:t("Lukket ned · ","Shut down · ")+guest.name;
        report(old=>[...old.slice(0,-1),result]);
      }
      const final=verify(await read(),revision,[]);
      if(!final.canReboot || final.boot.update?.planId!==plan.planId)throw new Stop(warning);
      show(t("Sender genstart til ","Sending reboot to ")+host.host);
      const reboot=await request<Job>("/updates/hosts/"+id+"/reboot",{jobId:crypto.randomUUID(),approved:true,revision,planId:plan.planId});
      if(!done(reboot))await follow(reboot.id);
      remember(undefined);
      choose({key:"",actions:{}});agree("");
      show(t("Genstart bestilt. Følg opstartopgaven og kontrollér versionen efter genstart.","Reboot requested. Check the boot job and version after reboot."));
    }catch(error){
      if(!signal.aborted){show("");fail(error instanceof Stop?error.message:errorText(error,t));}
    }finally{
      running.current=null;
      setBusy("");
    }
  }
  if(!host || (!release && !plan && !progress && !issue && !nodes.some(reserved)))return null;
  const working=busy==="quick";
  const failed=state.bootJobs?.find(j=>j.hostId===id && j.request.action==="reboot" && j.request.planId===plan?.planId);
  const completed=host.boot.update?.state==="installed" && host.boot.update.version===release?.manifest.version;
  const controls=<>
        {!!files.length && <label><input type="checkbox" checked={consent===key} onChange={e=>agree(e.target.checked?key:"")}/> {t("Erstat lokale konfigurationsfiler","Replace local configuration files")} · {files.join(", ")}</label>}
        {!!guests.length && <>

          <fieldset disabled={!!busy || !canPower}><legend>{t("Hvad skal der ske med hver VM?","What should happen to each VM?")}</legend>
            {guests.length>1 && shutdown && <div><button type="button" className="secondary" onClick={()=>choose({key,actions:Object.fromEntries(guests.map(g=>[g.id,"shutdown"]))})}>{t("Vælg nedlukning for alle","Select shutdown for all")}</button></div>}
            {guests.map(g=><label key={g.id}><strong>{g.name}</strong>
              <select aria-label={t("Handling for ","Action for ")+g.name} value={moveTo(g.id)?.hostId ?? (actions[g.id]==="shutdown"?"shutdown":"")} onChange={e=>choose({key,actions:{...actions,[g.id]:e.target.value}})}>
                <option value="">{t("Vent · behold i drift","Wait · keep running")}</option>
                <option value="shutdown" disabled={!shutdown}>{t("Luk normalt ned","Shut down gracefully")}</option>
                {!!peers.length && <optgroup label={t("Hvilken node vil du flytte VM’en til?","Which node should receive this VM?")}>
                  {peers.map(p=><option key={p.hostId} value={p.hostId}>{t("Migrér til ","Migrate to ")}{p.host}</option>)}
                </optgroup>}
              </select>
            </label>)}
            {!!shutting && shutting<guests.length && <small>{t("Alle flyttemål kontrolleres først. Valgte nedlukninger venter, til alle flytninger er bekræftet.","All destinations are checked first. Selected shutdowns wait for every migration to be confirmed.")}</small>}
            {!!shutting && <small>{t("Ingen tvangsstop. Kun VM’er med automatisk start starter selv igen.","No forced stops. Only autostart VMs restart automatically.")}</small>}
            <small>{peers.length?t("Live når muligt, ellers nedlukning og start på målet. Kræver delt QCOW2 og tilsvarende VM på målet. VM’erne bliver på målet.","Live when possible, otherwise shutdown and restart on target. Requires shared QCOW2 and matching target VMs. Guests stay there."):t("Migrering kræver en anden klar vært i samme klynge.","Migration requires another ready host in this cluster.")}</small>
          </fieldset>
          {!canPower && <p>{t("Du skal have adgang til VM-styring og opgavestatus.","VM power and job access are required.")}</p>}
        </>}
        {!host.canReboot && <p>{t("Værten tillader ikke fjernstart af opdateringen.","This host does not support remote reboot.")}</p>}
        <div className="update-vm-actions">
          {!!guests.length && <button type="button" className="secondary" onClick={()=>setReviewHost("")}>{t("Vent","Wait")}</button>}
          <button type="button" className="primary" disabled={!!busy || !canStart} onClick={()=>{setReviewHost("");void run(false)}}>
          {guests.length && guests.every(g=>moveTo(g.id))?t("Migrér og genstart vært","Migrate and reboot host"):guests.length && shutting===guests.length?t("Luk VM’er ned og genstart vært","Shut down VMs and reboot host"):guests.length?t("Anvend valg og genstart vært","Apply choices and reboot host"):t("Genstart vært og installér","Reboot host and install")}
        </button></div>

  </>;
  return <section className="surface quick-update" aria-label={t("Guidet opdatering","Guided update")}>
    <header className="section-heading"><h2>{t("Opdatér vært","Update host")} · {plan?.version ?? release?.manifest.version ?? host.host}</h2>
      {nodes.length>1?<select aria-label={t("Vælg vært","Select host")} disabled={!!busy} value={id} onChange={e=>{pick(e.target.value);show("");fail("");report([]);choose({key:"",actions:{}});agree("")}}>
        {nodes.map(n=><option key={n.hostId} value={n.hostId}>{n.host}{reserved(n)?" · "+n.boot.update?.version:""}</option>)}
      </select>:<strong>{host.host}</strong>}
    </header>
    <div className="update-panel">
      {working && <p>{t("Bliv på siden. Hvis du forlader den, stopper de næste trin. Allerede startede opgaver fortsætter.","Stay on this page. Leaving stops future steps. Submitted jobs continue.")}</p>}
      {progress && <p role="status">{progress}</p>}
      {working && <div><button type="button" className="secondary" onClick={()=>{running.current?.abort();show(t("Næste trin stoppet. Allerede bestilte handlinger kan fortsætte. Kontrollér opstartsplanen.","Next steps stopped. Submitted operations can continue. Check the boot plan."))}}>{t("Stop næste trin","Stop next steps")}</button></div>}
      {effects.length>0 && <ul aria-live="polite" style={{overflowWrap:"anywhere"}}>{effects.map((effect,i)=><li key={i}>{effect}</li>)}</ul>}
      {issue && <p role="alert" className="error">{issue}</p>}
      {!working && failed?.status==="failed" && failed.errorCode && <p role="alert">{errorText(new RequestError(409,failed.errorCode),t)}</p>}
      {!working && blocked && <p role="status">{guestWarning || (!host.ready?t("Afventer frisk værtsstatus.","Waiting for fresh host status."):conflict(state,host)?t("En opstartopgave eller klyngehandling er i gang. Se status nedenfor.","A boot or cluster operation is active. Check status below."):host.restartBlocker==="guests"?t("Andre gæster eller ventende gæsteopgaver blokerer genstart.","Other guests or pending guest jobs block reboot."):t("Klyngen blokerer genstart. Kontrollér værternes status og reservationer.","Cluster blocks reboot. Check host health and reservations."))}</p>}
      {!working && completed && <p>{t("Versionen er allerede installeret.","This version is already installed.")}</p>}
      {!working && !completed && !plan && release && <>
        <p>{t("Hent, overfør, kontrollér og klargør pakken i ét trin. Værten bliver ved med at køre.","Download, transfer, check and prepare in one step. The host stays online.")}</p>
        <div><button className="primary" disabled={!!busy || !!blocked || !state.distributionReady || !state.ready} onClick={()=>void run(true)}>{t("Hent og klargør","Download and prepare")}</button></div>
      </>}
      {!working && plan && host.boot.update?.state!=="rebooting" && <>
        {!planned && prep?.result && <p>{prep.result.installedVersion} → {plan.version} · {prep.result.add} {t("tilføjes","added")} · {prep.result.replace} {t("udskiftes","replaced")}</p>}
        <p>{planned?t("Installationen er planlagt til næste genstart.","Installation is scheduled for next reboot."):t("Pakken er klar. Installationen planlægges, før gæsterne håndteres.","Package ready. Installation will be scheduled before handling guests.")}</p>
        {guests.length>0 ? <>
          <p>{t("Aktive VM’er","Active VMs")} · {guests.map(g=>g.name).join(", ")}</p>
          <div><button type="button" className="primary" aria-haspopup="dialog" disabled={!!busy}
            onClick={()=>openReview(id)}>{t("Genstart og installér","Reboot and install")}…</button></div>
          {reviewing && <dialog ref={dialog} className="update-vm-dialog" aria-labelledby="update-vm-title" onCancel={()=>setReviewHost("")}>
            <h2 id="update-vm-title">{t("Aktive VM’er på ","Active VMs on ")}{host.host}</h2>
            <p>{t("Vælg en handling for hver VM før genstart. Ingen VM’er stoppes eller flyttes, før du godkender.","Choose an action for each VM before reboot. No VM will stop or move until you approve.")}</p>
            {planned && <p>{t("Opdateringen er allerede planlagt. Hvis du vælger Vent, gælder planen stadig ved næste genstart.","The update is already scheduled. Waiting keeps the plan for the next reboot.")}</p>}
            {blocked && <p role="alert">{guestWarning || warning}</p>}
            {controls}
          </dialog>}
        </> : controls}
      </>}
    </div>
  </section>;
}
