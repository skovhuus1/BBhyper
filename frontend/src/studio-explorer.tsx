import { useId, useRef, useState, type ReactNode } from "react";
import type { Translate } from "./i18n";

type Entry = {
  id:string; title:string; note?:string; icon:string;
  path:{label:string;value:ReactNode}[];
  action?:string; open?:(button:HTMLButtonElement)=>void;
};

/** All entries come from the already scoped, filtered page. Opening a path never submits a change. */
export function StudioExplorer({entries,label,t,timeline=false}:{entries:Entry[];label:string;t:Translate;timeline?:boolean}) {
  const [expanded,expand]=useState(false);
  const instance=useId();
  const dragging=useRef<string|null>(null);
  const [reference,setReference]=useState<string>();
  const [picked,pick]=useState("");
  const [query,filter]=useState("");
  const matches=entries.filter(item=>[item.title,item.note].join(" ").toLowerCase().includes(query.trim().toLowerCase()));
  const item=matches.find(row=>row.id===picked)??matches[0];
  const compare=entries.find(row=>row.id===reference);
  const index=matches.indexOf(item);
  if(!entries.length)return null;
  return <details className="studio-explorer" onToggle={event=>expand(event.currentTarget.open)}>
    <summary>{label} · {entries.length}</summary>
    {expanded&&<div className="studio-browser">
      <div>
        <input type="search" aria-label={label} placeholder={t("Søg i kortet","Search map")} value={query} onChange={e=>filter(e.target.value)}/>
        <div className="studio-choices">
          {matches.map(row=><button type="button" className="secondary" key={row.id} aria-pressed={row===item}
            draggable onDragStart={e=>{
              dragging.current=row.id;
              e.dataTransfer.effectAllowed="copy";
              e.dataTransfer.setData("application/x-bbh-compare",JSON.stringify([instance,row.id]));
            }} onDragEnd={()=>{dragging.current=null}}
            onClick={()=>pick(row.id)}><span className={"symbol symbol-"+row.icon} aria-hidden="true"/>
            <span>{row.title}<small>{row.note}</small></span></button>)}
          {!matches.length&&<p role="status">{t("Ingen resultater","No results")}</p>}
        </div>
      </div>
      {item&&<div className="studio-detail" key={item.id}>
        <strong>{item.title}</strong>
        <dl>{item.path.map(({label,value},i)=><div key={i}><dt>{label}</dt><dd>{value??"—"}</dd></div>)}</dl>
        {entries.length>1&&<div className="studio-comparison">
          <button type="button" className="secondary studio-target"
            onClick={()=>setReference(item.id)}
            onDragOver={e=>{if(dragging.current!==null){e.preventDefault();e.dataTransfer.dropEffect="copy"}}}
            onDrop={e=>{
              e.preventDefault();
              const id=dragging.current;
              dragging.current=null;
              if(id!==null&&entries.some(r=>r.id===id)&&e.dataTransfer.getData("application/x-bbh-compare")===JSON.stringify([instance,id]))setReference(id);
            }}>{t("Træk et kort hertil, eller fasthold det valgte til sammenligning","Drop a card here or pin the selected card to compare")}</button>
          {compare&&<div aria-live="polite">
            <strong>{compare.title} · {compare.note}</strong>
            <button type="button" className="secondary" onClick={()=>setReference(undefined)}>{t("Fjern sammenligning","Clear comparison")}</button>
            {compare===item?<p>{t("Vælg et andet kort.","Select another card.")}</p>:<dl>{compare.path.map(({label,value},i)=><div key={i}>
              <dt>{label}</dt><dd>{value??"—"}</dd>
            </div>)}</dl>}
          </div>}
        </div>}
        {item.open&&<button type="button" className="secondary" onClick={event=>item.open?.(event.currentTarget)}>{item.action} →</button>}
      </div>}
      {timeline&&matches.length>1&&<label>{t("Tidslinje på denne side","Timeline on this page")} · {index+1} / {matches.length}
        <input type="range" min={0} max={matches.length-1} aria-valuetext={item.title+" · "+item.note} value={index} onChange={e=>pick(matches[+e.target.value].id)}/>
      </label>}
    </div>}
  </details>;
}
