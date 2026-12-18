import { useState, type ReactNode } from "react";
import type { Article } from "./handbook-data";

function CpuExample() {
  const [a,setA]=useState(100);
  const [b,setB]=useState(200);
  const [limit,setLimit]=useState(0);
  const [idle,setIdle]=useState(false);
  const ideal=idle ? 100 : 100*a/(a+b);
  const share=Math.min(ideal,limit || 100);
  const second=idle?0:100-share;
  const percent=(n:number)=>n.toLocaleString("da-DK",{maximumFractionDigits:1})+" %";
  return <div className="ug-example ug-cpu">
    <strong>Fordel én ledig CPU-kerne</strong>
    <p>Forenklet regneeksempel med to VM’er i samme gruppe og samme adgang til kernen. Prøv at ændre vægt, loft eller belastning.</p>
    <div className="ug-knobs">
      <label>Vægt A · {a}<input type="range" min="1" max="500" value={a} onChange={e=>setA(+e.target.value)}/></label>
      <label>Vægt B · {b}<input type="range" min="1" max="500" value={b} disabled={idle} onChange={e=>setB(+e.target.value)}/></label>
      <label>Loft A · {limit?limit+" %":"Intet"}<input type="range" min="0" max="100" step="5" value={limit} onChange={e=>setLimit(+e.target.value)}/></label>
    </div>
    <div className="ug-allocation" aria-hidden="true"><i style={{width:share+"%"}}/><i style={{width:second+"%"}}/></div>
    <output aria-live="polite"><b>A · {percent(share)}</b><b>B · {percent(second)}</b><span>Ledig · {percent(100-share-second)}</span></output>
    <p>{share<ideal?"Loftet begrænser A, selv hvis A har høj vægt.":idle?"Når B er ledig, kan A bruge resten af kernen op til sit loft.":"A får cirka "+a+" / ("+a+" + "+b+") af tiden, når begge er travle."}</p>
    <button type="button" aria-pressed={idle} onClick={()=>setIdle(!idle)}>{idle?"Giv B arbejde":"Sæt B i tomgang"}</button>{" "}
    <button type="button" onClick={()=>{setA(100);setB(200);setLimit(0);setIdle(false)}}>Nulstil</button>
    <small>Eksempeldata. Ingen ændringer på værten. Den virkelige fordeling afhænger også af andre processer og af hvor mange tråde gæsten kan bruge.</small>
  </div>;
}

function inline(line:string) {
  return line.split(/(\*\*[^*]+\*\*|`[^`]+`)/g).map((part,i)=>part.startsWith("**")?<strong key={i}>{part.slice(2,-2)}</strong>:
    part.startsWith("`")?<code key={i}>{part.slice(1,-1)}</code>:part);
}

// Render local instructions as text. Shell examples are never executed by the guide.
function Manual({lines}:{lines:string[]}) {
  const body:ReactNode[]=[];
  let code:string[]|undefined;
  lines.forEach((line,i)=>{
    if (line.startsWith("```")) {
      if(code) {body.push(<pre key={i}><code>{code.join("\n")}</code></pre>);code=undefined}
      else code=[];
    } else if (code) code.push(line);
    else if (line.trim()) body.push(<p key={i}>{inline(line.replace(/^- /,"• "))}</p>);
  });
  return <>{body}</>;
}

const related: Record<string,string[]> = {
  "011":["cpu-cap","topology","reserve","013"],"cpu-cap":["011","012"],"002":["011","013","007","boot"],
  "013":["012","011","reserve"],"019":["cdrom","061","vif"],"005":["boot","cdrom"],
  "061":["095","064","019","lan"],"064":["061","063","065","080"],"095":["061","093","085"],
  "048":["041","045","057","updates"],"045":["041","049","048","updates"],"041":["015","040","047"],
  "031":["lan","vif","032","036"],lan:["031","032","036","040"],"032":["031","035","lan"],
  "027":["format","disk","030"],"026":["030","025"],docker:["ports","volumes","019"],updates:["045","046","041"]
};

export function HandbookPage({article,articles,go,checked,mark,openArea}:{
  article:Article;articles:Article[];go:(id:string)=>void;checked:number[];mark:(indices:number[])=>void;openArea?:()=>void;
}) {
  const guide=articles.find(a=>a.procedure===article.id);
  if(article.procedure){
    const [before,...steps]=article.text;
    const reference=articles.find(a=>a.id===(article.procedure==="token"?"048":article.procedure));
    const next=steps.findIndex((_,i)=>!checked.includes(i));
    return <article lang="da" className="ug-page ug-procedure">
      <small>Trin for trin · Tjekliste</small><h3>{article.title}</h3>
      <p className="ug-intro">{inline(before)}</p>
      <div className="ug-meter">
        <strong role="status">{checked.length} af {steps.length} trin markeret</strong>
        <button type="button" disabled={!checked.length} onClick={()=>mark([])}>Nulstil trin</button>
        <progress aria-label="Markerede trin" value={checked.length} max={steps.length}/>
      </div>
      <small>Du markerer selv trinnene. Listen ændrer intet på værten og huskes indtil siden genindlæses.</small>
      <ol>{steps.map((step,i)=><li key={i} aria-current={i===next?"step":undefined}>
        <label><input type="checkbox" checked={checked.includes(i)}
          onChange={e=>mark(e.target.checked?[...checked,i]:checked.filter(n=>n!==i))}/>
          <span><b>{i===steps.length-1?"Kontrollér resultatet":"Trin "+(i+1)}</b>{inline(step)}</span>
        </label>
      </li>)}</ol>
      <div className="ug-related">
        {openArea&&<button type="button" onClick={openArea}>Åbn i BBHyper →</button>}
        {reference&&<button type="button" onClick={()=>go(reference.id)}>{reference.title} →</button>}
      </div>
    </article>
  }
  const others=related[article.id]??articles.filter(x=>x.group===article.group && x.id!==article.id).slice(0,3).map(x=>x.id);
  return <article lang="da" className="ug-page">
    <small>{article.group}</small><h3>{article.title}</h3>
    {article.manual ? <><div className="ug-advice">Teknisk vejledning · Kontrollér værtsrolle, version og eksempelværdier før brug. Kommandoer kan ændre systemet.</div>
      <Manual lines={article.text}/></> : <>
      <p className="ug-intro">{article.text[0]}</p>
      {guide&&<button type="button" className="ug-how" onClick={()=>go(guide.id)}>Trin for trin · {guide.title} →</button>}
      <h4>Sådan bruger du det</h4><p>{article.text[1]}</p>
      {["011","cpu-cap"].includes(article.id)&&<CpuExample/>}
      <div className="ug-advice"><strong>Det skal du holde øje med</strong><p>{article.text[2]}</p></div>
      <h4>Læs videre</h4>
      <div className="ug-related">{others.map(id=><button type="button" key={id} onClick={()=>go(id)}>{articles.find(x=>x.id===id)?.title} →</button>)}</div>
    </>}
  </article>;
}
