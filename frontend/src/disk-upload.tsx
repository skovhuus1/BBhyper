import { useEffect, useRef, useState } from "react";
import { api, request } from "./api";
import type { Translate } from "./i18n";

const formats=["qcow2","raw","vmdk","vhd","vhdx","ova","xva.gz","xva.zst","xva"];
const chunk=4*1024*1024;
type Progress={offset:number;size:number;name?:string;error?:string};

export function DiskUpload({host,csrf,t,lock,onReady,clear,disabled}:{
 host:string;csrf:string;t:Translate;lock:(active:boolean)=>void;onReady:(name:string)=>void;clear:()=>void;disabled:boolean;
}){
 const [mode,choose]=useState<"local"|"url">("local");
 const [file,pick]=useState<File>();
 const [url,setURL]=useState("");
 const [format,setFormat]=useState("");
 const [progress,setProgress]=useState<Progress>();
 const [failure,setFailure]=useState("");
 const [running,setRunning]=useState(false);
 const current=useRef<AbortController|null>(null);
 useEffect(()=>()=>current.current?.abort(),[]);
 function reset(name:string){
   clear();setProgress(undefined);setFailure("");
   setFormat(formats.find(f=>name.split(/[?#]/)[0].toLowerCase().endsWith("."+f))??"");
 }
 async function start(){
   if(running||disabled||!format||current.current)return;
   const ctrl=new AbortController();
   current.current=ctrl;
   const path="/hosts/"+host+"/disk-uploads/"+crypto.randomUUID();
   const headers={"Upload-Format":format};
   const options={headers,signal:ctrl.signal};
   setRunning(true);lock(true);clear();setFailure("");
   setProgress({offset:0,size:file?.size??0});
   try{
     let name="";
     if(mode==="local" && file){
       let offset=0;
       while(offset<file.size){
         const data=file.slice(offset,offset+chunk);
         const result=await api<Progress>(path,"PUT",data,csrf,{...options,headers:{...headers,"Upload-Offset":String(offset)}});
         if(result.offset!==offset+data.size)throw new Error();
         offset=result.offset;
         setProgress({offset,size:file.size});
       }
       name=(await api<{name:string}>(path,"POST",{action:"finish",size:offset},csrf,options)).name;
     }else{
       const response=await request(path,"POST",{action:"url",url},csrf,options,"application/x-ndjson");
       const reader=response.body!.pipeThrough(new TextDecoderStream()).getReader();
       let pending="";
       for(;;){
         const {done,value}=await reader.read();
         if(done)break;
         pending+=value;
         const lines=pending.split("\n");
         pending=lines.pop()!;
         for(const line of lines){
           const part:Progress=JSON.parse(line);
           if(part.error)throw new Error();
           if(part.name)name=part.name;
           else setProgress(part);
         }
       }
     }
     if(!name||ctrl.signal.aborted)throw new Error();
     setURL("");setProgress(undefined);onReady(name);
   }catch{
     await api(path,"POST",{action:"cancel"},csrf,{headers}).catch(()=>undefined);
     setProgress(undefined);
     setFailure(ctrl.signal.aborted?t("Overførslen blev afbrudt.","Transfer cancelled."):
       t("Overførsel mislykkedes. Kontrollér filen, ledig plads og værtens version. URL’er skal bruge offentlig HTTPS.",
       "Transfer failed. Check the file, available space and host version. URLs must use public HTTPS."));
   }finally{current.current=null;setRunning(false);lock(false)}
 }
 return <div className="full disk-transfer">
   <fieldset disabled={disabled||running}>
     <legend>{t("Overfør disk eller VM-arkiv","Transfer a disk or VM archive")}</legend>
     <div className="form-actions">{(["local","url"] as const).map(m=><button type="button" className={mode===m?"primary":"secondary"}
       key={m} aria-pressed={mode===m} onClick={()=>{if(m!==mode){choose(m);pick(undefined);setURL("");reset("")}}}>
       {m==="local"?t("Fil fra computer","File from computer"):t("Hent fra URL","Download from URL")}</button>)}</div>
     {mode==="local"?<label>{t("Vælg diskfil","Choose disk file")}<input type="file" accept={formats.map(f=>"."+f).join(",")}
       onChange={e=>{const f=e.target.files?.[0];pick(f);reset(f?.name??"")}}/></label>:
       <label>{t("Direkte HTTPS-link","Direct HTTPS link")}<input autoComplete="off" type="text" inputMode="url" value={url}
       onChange={e=>{setURL(e.target.value.trim());reset(e.target.value.trim())}} placeholder="https://…/disk.qcow2"/></label>}
     <label>{t("Filformat","File format")}<select value={format} onChange={e=>{setFormat(e.target.value);clear()}}>
       <option value="">{t("Vælg format","Select format")}</option>{formats.map(f=><option key={f} value={f}>{f.toUpperCase()}</option>)}</select></label>
     <p className="field-note">{t("Brug en selvstændig disk eller et komplet arkiv, højst 2 TiB. Værten skal have plads til både kildefil og ny disk. Filen bliver i importmappen.",
       "Use a standalone disk or a complete archive up to 2 TiB. The host needs room for both the source and new disk. The source remains in the import folder.")}</p>
     <button type="button" className="primary" disabled={!format||(mode==="local"?(!file?.size||file.size>2**41):!/^https:\/\//i.test(url))}
       onClick={start}>{t("Overfør og kontrollér","Transfer and check")}</button>
   </fieldset>
   {running&&progress&&<div role="status"><progress max={progress.size>0?progress.size:1} value={progress.size>0?progress.offset:undefined}/>
     {" "+(progress.offset/2**20).toFixed(1)+" MiB "}{progress.size>0 && Math.floor(progress.offset*100/progress.size)+" % "}
     <button type="button" className="secondary" onClick={()=>current.current?.abort()}>{t("Afbryd","Cancel")}</button></div>}
   {failure&&<p role="alert">{failure}</p>}
 </div>
}
