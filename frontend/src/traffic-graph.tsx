import { useState } from "react";
import type {MetricHistory} from "./api";
import type {Translate} from "./i18n";

export function TrafficGraph({history,t}:{history:MetricHistory;t:Translate}) {
  const [stamp,setStamp]=useState<string>();
  const points=history.points;
  if(history.stale||!points.some(p=>p.receiveBytesPerSecond!=null||p.sendBytesPerSecond!=null))
    return <p>{t("Ingen aktuelle trafikmålinger","No recent traffic samples")}</p>;
  const index=points.findIndex(p=>p.at===stamp);
  const at=index<0?points.length-1:index;
  const locale=t("da-DK","en-GB");
  const series=[points.map(p=>p.receiveBytesPerSecond),points.map(p=>p.sendBytesPerSecond)];
  const max=Math.max(1,...series.flat().map(n=>n??0));
  const x=(i:number)=>points.length===1?120:i*240/(points.length-1);
  const y=(v:number)=>92-84*v/max;
  const format=(v:number|null)=>v==null?"—":(v*8/1e6).toLocaleString(locale,{maximumFractionDigits:3})+" Mbit/s";
  const time=new Date(points[at].at).toLocaleString(locale);
  return <section className="plot">
    <strong>{t("Værtens trafik","Host traffic")}</strong>
    <div className="numbers">{series.map((d,i)=><span key={i}>{i?t("↑ Ud","↑ Out"):t("↓ Ind","↓ In")}<strong>{format(d[at])}</strong></span>)}</div>
    <svg aria-hidden="true" viewBox="0 0 240 96" onPointerMove={e=>{
      const r=e.currentTarget.getBoundingClientRect();
      setStamp(points[Math.round((e.clientX-r.left)*(points.length-1)/r.width)]?.at);
    }}>
      {[8,36,64,92].map(h=><path key={h} d={"M0 "+h+"h240"} stroke="var(--line)" strokeDasharray="3 4"/>)}
      <path d={"M"+x(at)+" 0v96"} stroke="var(--line-strong)"/>
      {series.map((d,i)=>{
        const path=d.map((v,j)=>v==null?"":(d[j-1]==null||Date.parse(points[j].at)-Date.parse(points[j-1].at)>history.bucketSeconds*1500?"M":"L")+x(j)+" "+y(v)).join(" ");
        const value=d[at];
        return <g key={i} color={i?"var(--lav)":"var(--accent)"}>
          <path d={path} stroke="currentColor" fill="none" strokeWidth="1.8"/>
          {value!=null&&<circle cx={x(at)} cy={y(value)} r="3" fill="currentColor"/>}
        </g>
      })}
    </svg>
    <input type="range" min={0} max={points.length-1} aria-label={t("Trafikmåling","Traffic sample")} aria-valuetext={time} value={at} onChange={e=>setStamp(points[+e.target.value].at)}/>
    <small>{time}</small>
    {index>=0&&<button type="button" onClick={()=>setStamp(undefined)}>{t("Følg seneste","Follow latest")}</button>}
  </section>;
}
