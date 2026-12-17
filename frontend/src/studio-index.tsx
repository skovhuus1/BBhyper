import { useRef, useState } from "react";
import type {Translate} from "./i18n";

// Index only rendered headings, section toggles and row labels. Never read field values.
function sections(root:HTMLElement){
  const entries:{node:HTMLElement;title:string;section:string}[]=[];
  let section="";
  for(const node of root.querySelectorAll<HTMLElement>("h1,h2,h3,h4,summary,tbody>tr>th:first-child,tbody>tr>td:first-child")){
    if(!node.getClientRects().length||node.closest("[hidden],[aria-hidden=true],.studio-index,pre")||
       node.querySelector("input,textarea,select,[data-secret]"))continue;
    const row=node.matches("td,th");
    const raw=node.innerText.trim().replace(/\s+/g," ").slice(0,120);
    const label=row ? node.parentElement?.dataset.indexLabel : undefined;
    const title=label||raw;
    if(!title)continue;
    if(!row)section=title;
    entries.push({node,title,section:row?[section,label?raw:""].filter(Boolean).join(" · "):""});
  }
  return entries;
}

export function StudioIndex({t}:{t:Translate}){
  const modal=useRef<HTMLDialogElement>(null);
  const [items,setItems]=useState<ReturnType<typeof sections>>([]);
  const [query,filter]=useState("");
  const matches=items.filter(i=>(i.title+" "+i.section).toLowerCase().includes(query.trim().toLowerCase()));
  function jump(node:HTMLElement){
    modal.current?.close();
    if(!node.isConnected||!node.getClientRects().length)return;
    const target=node.querySelector<HTMLElement>("a,button:enabled")??node;
    if(!target.matches("summary,a,button,[tabindex]")){
      target.tabIndex=-1;
      target.addEventListener("blur",()=>target.removeAttribute("tabindex"),{once:true});
    }
    target.focus({preventScroll:true});
    target.scrollIntoView({block:"center",inline:"nearest"});
    if(!matchMedia("(prefers-reduced-motion: reduce)").matches)
      node.animate([{backgroundColor:"var(--selection)"},{backgroundColor:"transparent"}],{duration:1200});
  }
  const label=t("Find på siden","Find on page");
  return <>
    <button type="button" className="secondary studio-jump" aria-label={label} title={label} onClick={e=>{
      const root=e.currentTarget.closest<HTMLElement>("dialog")??document.getElementById("workspace");
      if(root){filter("");setItems(sections(root));modal.current?.showModal();modal.current?.querySelector("input")?.focus()}
    }}>
      <svg width="19" height="19" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true"><path d="M2 5h20M2 11h7M2 17h6M18 17l4 4"/><circle cx="15" cy="14" r="4.5"/></svg>
    </button>
    <dialog ref={modal} className="studio-index" aria-label={label} onClose={()=>{setItems([]);filter("")}}>
      <div><strong>{label}</strong><button className="secondary" type="button" onClick={()=>modal.current?.close()}>{t("Luk","Close")}</button></div>
      <input type="search" aria-label={label} value={query} placeholder={t("Søg i afsnit og viste rækker","Search sections and visible rows")} onChange={e=>filter(e.target.value)}
        onKeyDown={e=>{if(e.key==="Enter"&&matches.length){e.preventDefault();jump(matches[0].node)}}}/>
      <section aria-label={t("Søgeresultater","Search results")}>
        {matches.map(({node,title,section},i)=><button type="button" className="secondary" key={i} onClick={()=>jump(node)}>
          <span>{title}</span>{section&&<small>{section}</small>}
        </button>)}
        {!matches.length&&<p role="status">{t("Ingen resultater","No results")}</p>}
      </section>
    </dialog>
  </>;
}
