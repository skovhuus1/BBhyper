import { useState, type ReactNode } from "react";
import type { Translate } from "./i18n";

type Entry = {
  id:string; title:string; note?:string; icon:string;
  path:{label:string;value:ReactNode}[];
  action?:string; open?:(button:HTMLButtonElement)=>void;
};

/** All entries come from the already scoped, filtered page. Opening a path never submits a change. */
export function StudioExplorer({entries,label,t,timeline=false}:{entries:Entry[];label:string;t:Translate;timeline?:boolean}) {
  const [expanded,expand]=useState(false);
  const [picked,pick]=useState("");
  const [query,filter]=useState("");
  const matches=entries.filter(item=>[item.title,item.note].join(" ").toLowerCase().includes(query.trim().toLowerCase()));
  const item=matches.find(row=>row.id===picked)??matches[0];
  const index=matches.indexOf(item);
  if(!entries.length)return null;
  return <details className="studio-explorer" onToggle={event=>expand(event.currentTarget.open)}>
    <summary>{label} · {entries.length}</summary>
    {expanded&&<div className="studio-browser">
      <div>
        <input type="search" aria-label={label} placeholder={t("Søg i kortet","Search map")} value={query} onChange={e=>filter(e.target.value)}/>
        <div className="studio-choices">
          {matches.map(row=><button type="button" className="secondary" key={row.id} aria-pressed={row===item}
            onClick={()=>pick(row.id)}><span className={"symbol symbol-"+row.icon} aria-hidden="true"/>
            <span>{row.title}<small>{row.note}</small></span></button>)}
          {!matches.length&&<p role="status">{t("Ingen resultater","No results")}</p>}
        </div>
      </div>
      {item&&<div className="studio-detail" key={item.id}>
        <strong>{item.title}</strong>
        <dl>{item.path.map(({label,value},i)=><div key={i}><dt>{label}</dt><dd>{value??"—"}</dd></div>)}</dl>
        {item.open&&<button type="button" className="secondary" onClick={event=>item.open?.(event.currentTarget)}>{item.action} →</button>}
      </div>}
      {timeline&&matches.length>1&&<label>{t("Tidslinje på denne side","Timeline on this page")} · {index+1} / {matches.length}
        <input type="range" min={0} max={matches.length-1} aria-valuetext={item.title+" · "+item.note} value={index} onChange={e=>pick(matches[+e.target.value].id)}/>
      </label>}
    </div>}
  </details>;
}
