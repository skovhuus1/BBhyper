export type Pool={id:string;vlan:number;subnet:string;first:string;last:string;gateway?:string;dns:string};
export type Reservation={id:string;pool:string;host:string;generation?:string;guest:string;address:string;vm?:string;failed?:boolean};
export type Plan={pools:Pool[];reservations:Reservation[]};

function numberOf(ip:string){
  return ip.split(".").reduce((n,octet)=>n*256+Number(octet),0);
}
export function addresses(pool:Pool,reservations:Reservation[]){
  const first=numberOf(pool.first),last=numberOf(pool.last);
  const used=new Set(reservations.filter(item=>item.pool===pool.id).map(item=>numberOf(item.address)));
  let next=first;
  while(next<=last && used.has(next))next++;
  const capacity=last-first+1;
  return {capacity,used:used.size,free:capacity-used.size,
    next:next>last?"":[24,16,8,0].map(bits=>(next>>>bits)&255).join(".")};
}

export function assignment(plan:Plan,host:string,vlan:number,generation:string|undefined,guest:string){
  const poolIDs=new Map(plan.pools.filter(p=>p.vlan===vlan).map(p=>[p.id,p]));
  const match=plan.reservations.find(r=>!r.vm && r.guest===guest.trim() && r.host===host &&
    (r.generation??"")===(generation??"") && poolIDs.has(r.pool));
  const pool=match && poolIDs.get(match.pool);
  if(!match||!pool)return;
  return {address:match.address+"/"+pool.subnet.split("/")[1],gateway:pool.gateway??"",dns:pool.dns};
}
