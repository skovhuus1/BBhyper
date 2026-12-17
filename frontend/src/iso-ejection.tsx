import {useEffect, useState} from "react";
import {api, type Inventory, type Resource, type VMInstallationJob} from "./api";
import {jobErrorText, type Translate} from "./i18n";

export function mediaKey(vm:Resource){
  return JSON.stringify([vm.id,vm.hostId,vm.externalId,vm.isoStorageId,vm.iso,vm.isoSha256,vm.isoTemporary,
    vm.externalISO?.store,vm.externalISO?.path,vm.externalISO?.revision]);
}

type Watch={
  id:string; media:string; started:number;
  phase:"queued"|"sync"|"failed"|"timeout"|"removed";
  error?:string;
};

// Keep tracking above the VM dialog, including when the operator opens the job or changes tabs.
export function useISOEjection(data:Inventory|null,readJobs:boolean,refresh:()=>Promise<void>){
  const [jobs,set]=useState<Map<string,Watch>>(new Map());
  function watch(vm:Resource,id:string){
    const job:Watch={id,media:mediaKey(vm),started:Date.now(),phase:"queued"};
    set(previous=>new Map(previous).set(vm.id,job));
  }
  function dismiss(vm:string){
    set(previous=>{const next=new Map(previous);next.delete(vm);return next});
  }
  useEffect(()=>{
    if(!data||!jobs.size)return;
    const next=new Map(jobs);
    for(const [key,job] of jobs){
      const vm=data.resources.find(r=>r.id===key&&r.kind==="vm");
      if(!vm){next.delete(key);continue}
      if(vm.stale||!data.hosts.some(h=>h.id===vm.hostId&&h.status==="reachable"))continue;
      if(vm.iso||vm.externalISO){
        if(job.phase==="removed"||job.media!==mediaKey(vm))next.delete(key);
      }else if(job.phase!=="removed")next.set(key,{...job,phase:"removed"});
    }
    if([...jobs].some(([key,value])=>next.get(key)!==value))set(next);
  },[data,jobs]);

  useEffect(()=>{
    const work=[...jobs].filter(([,j])=>j.phase==="queued"||j.phase==="sync");
    if(!work.length)return;
    const controller=new AbortController();
    const signal=controller.signal;
    let timer:ReturnType<typeof setTimeout>;
    async function check(){
      const changed=new Map<string,Watch>();
      let needsInventory=false;
      await Promise.all(work.map(async ([key,job])=>{
        if(Date.now()-job.started>90000){
          changed.set(key,{...job,phase:"timeout"});
          needsInventory=true;
          return;
        }
        if(job.phase==="sync"||!readJobs){needsInventory=true;return}
        try{
          const result=await api<VMInstallationJob>("/jobs/"+job.id,"GET",undefined,undefined,{signal});
          if(result.id!==job.id||result.kind!=="vm.finish-installation")return;
          if(result.status==="completed"){
            changed.set(key,{...job,phase:"sync"});
            needsInventory=true;
          }else if(["failed","cancelled","canceled","recovery_required"].includes(result.status)){
            changed.set(key,{...job,phase:"failed",error:result.errorCode});
            needsInventory=true;
          }
        }catch{
          // Inventory can still confirm removal when the job detail endpoint is unavailable.
          needsInventory=true;
        }
      }));
      if(signal.aborted)return;
      if(needsInventory)await refresh();
      if(signal.aborted)return;
      if(changed.size)set(previous=>{
        const next=new Map(previous);
        for(const [key,job] of changed)if(previous.get(key)?.id===job.id)next.set(key,job);
        return next;
      });
      else timer=setTimeout(check,2000);
    }
    timer=setTimeout(check,work.some(([,j])=>j.phase==="sync")?1200:400);
    return ()=>{controller.abort();clearTimeout(timer)};
  },[jobs,readJobs,refresh]);
  return {jobs,watch,dismiss};
}

export function EjectionStatus({job,t,dismiss,open,refresh}:{
  job:Watch;t:Translate;dismiss:()=>void;open?:()=>void;refresh:()=>void
}){
  const failed=job.phase==="failed";
  const waiting=job.phase==="timeout";
  return <section className="detail-footer studio-eject">
    <p role={failed||waiting?"alert":"status"}>
      {failed?job.error?jobErrorText(job.error,t):t("Frakoblingen blev ikke gennemført.","Ejection did not complete."):
        waiting?t("Frakobling er endnu ikke bekræftet. Kontrollér opgaven og inventaret.","Ejection is unconfirmed. Check the job and inventory."):
        job.phase==="removed"?t("Værten viser et tomt ISO-drev.","The host reports an empty ISO drive."):
        job.phase==="sync"?t("Opgaven er fuldført. Afventer nyt inventar fra værten.","Job completed. Waiting for fresh host inventory."):
        t("Afventer bekræftelse på frakobling…","Waiting for ejection confirmation…")}
    </p>
    <div className="vm-heading-actions">
      {open&&<button type="button" className="secondary" onClick={open}>{t("Se opgave","View job")}</button>}
      {waiting&&<button type="button" className="secondary" onClick={refresh}>{t("Opdatér inventar","Refresh inventory")}</button>}
      {(failed||waiting||job.phase==="removed")&&<button type="button" className="secondary" onClick={dismiss}>
        {failed?t("Tilbage til ISO","Back to ISO"):t("Luk besked","Dismiss message")}
      </button>}
    </div>
  </section>;
}
