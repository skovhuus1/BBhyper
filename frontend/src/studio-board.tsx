import { useId, useRef, useState, type DragEvent } from "react";
import type { Translate } from "./i18n";

export type Card = {id:string; title:string; note?:string; disabled?:boolean};
type Props = { t:Translate; label:string; cards:Card[]; targets:Card[];
  allowed?:(source:string,target:string)=>boolean;
  move:(source:string,target:string)=>void; disabled?:boolean; ordered?:boolean;
};

/** A drop edits local form state. Never submit the parent form from here. */
export function StudioBoard({t,label,cards,targets,allowed,move,disabled,ordered}:Props) {
  const instance=useId();
  const drag=useRef<string|null>(null);
  const [picked,pick]=useState<string|null>(null);
  const [over,hover]=useState<string|null>(null);
  const [message,announce]=useState("");
  const source=cards.find(c=>c.id===picked&&!c.disabled);
  function valid(a:Card|undefined,b:Card){
    return !!a&&!disabled&&!a.disabled&&!b.disabled&&(!allowed||allowed(a.id,b.id));
  }
  function finish(){drag.current=null;hover(null)}
  function apply(a:Card|undefined,b:Card){
    finish();
    if(!a||!valid(a,b))return;
    move(a.id,b.id);
    pick(null);
    announce(a.title+" → "+b.title);
  }
  function drop(event:DragEvent<HTMLButtonElement>,target:Card){
    event.preventDefault();
    const card=cards.find(c=>c.id===drag.current);
    const token=event.dataTransfer.getData("application/x-bbh-card");
    if(card&&token===JSON.stringify([instance,card.id]))apply(card,target);
    else finish();
  }
  if(!cards.length||!targets.length)return null;
  return <section className="studio-board full" aria-label={label}>
    <strong>{label}</strong>
    <p>{t("Træk et kort, eller vælg først et kort og derefter et mål.","Drag a card or select a card and then a destination.")}</p>
    <div className="studio-pairs">
      <div>{cards.map((card,i)=><button type="button" className="secondary studio-source" key={card.id}
        disabled={disabled||card.disabled} draggable={!disabled&&!card.disabled} aria-pressed={source===card}
        onDragStart={e=>{
          drag.current=card.id; pick(card.id);announce("");
          e.dataTransfer.effectAllowed="move";
          e.dataTransfer.setData("application/x-bbh-card",JSON.stringify([instance,card.id]));
        }} onDragEnd={finish}
        onClick={()=>{pick(source===card?null:card.id);announce("")}}>
        <span aria-hidden="true">{ordered?i+1:"⠿"}</span>
        <span>{card.title}{card.note&&<small>{card.note}</small>}</span>
      </button>)}</div>
      <span className="studio-arrow" aria-hidden="true">→</span>
      <div>{targets.map(target=><button type="button" key={target.id} className="secondary studio-target"
        disabled={!valid(source,target)} data-hover={over===target.id}
        onClick={()=>apply(source,target)}
        onDragOver={e=>{if(drag.current!==null&&valid(source,target)){e.preventDefault();hover(target.id)}}}
        onDragLeave={()=>hover(null)} onDrop={e=>drop(e,target)}>
        <span>{target.title}{target.note&&<small>{target.note}</small>}</span>
      </button>)}</div>
    </div>
    <small aria-live="polite">{source?source.title:message}</small>
  </section>;
}

export function OrderBoard({t,label,cards,disabled,canMove,move}:{
  t:Translate;label:string;cards:Card[];disabled?:boolean;
  canMove?:(from:number,to:number)=>boolean;move:(from:number,to:number)=>void;
}){
  const index=(id:string)=>cards.findIndex(c=>c.id===id);
  return <StudioBoard ordered t={t} label={label} cards={cards} disabled={disabled}
    targets={cards.map((c,i)=>({id:c.id,title:t("Plads ","Position ")+(i+1),note:c.title}))}
    allowed={(a,b)=>a!==b&&(!canMove||canMove(index(a),index(b)))}
    move={(a,b)=>move(index(a),index(b))}/>;
}
