const assert=require("node:assert/strict");
const path=require("node:path");
const { chromium }=require("playwright-core");
const esbuild=require(path.resolve("frontend/node_modules/esbuild"));
const app=esbuild.buildSync({stdin:{loader:"tsx",resolveDir:path.resolve("frontend/src"),contents:`
import {createRoot} from "react-dom/client";
import {useState} from "react";
import {QuickUpdate} from "./quick-update";
function Test(){
 const [state,refresh]=useState(window.initial),[busy,setBusy]=useState("");
 window.publishState=refresh;
 return <QuickUpdate state={state} refresh={refresh} busy={busy} setBusy={setBusy} canPower={true}
   hosts={[{id:"a",capabilities:{vmPower:true}}]} csrf="fixture"
   release={{id:"pkg",manifest:{version:"v2",channel:"development"}}} t={(da,en)=>da}/>;
}
createRoot(document.querySelector("main")).render(<Test/>);`},jsx:"automatic",bundle:true,write:false,outfile:"out.js"});
const asset=ext=>app.outputFiles.find(f=>f.path.endsWith(ext)).text;
async function test(browser,scenario){
 const page=await browser.newPage({viewport:{width:scenario==="single"?390:1280,height:800}});
 page.setDefaultTimeout(5000);
 const errors=[],calls=[],lookups=[],checks=[];
 const firstShutdown=["shutdown-first","pci","missing","stale","running","mismatch","no-storage","drift","late-failure"].includes(scenario);
 const unscheduled=["pci","missing","stale","running","mismatch","no-storage"].includes(scenario);
 const prepare=["prepare","history","job-failed","wrong-id"].includes(scenario);
 page.on("pageerror",err=>errors.push(err.message));
 const scheduled={planId:"plan",version:"v2",state:"scheduled"};
 const host={hostId:"a",host:"Alpha",canReboot:true,ready:true,boot:{revision:"one",update:prepare?null:scheduled},
 guests:[{id:"1",name:"test"}]};
 const state={bootHosts:[host],downloads:[],distributions:[],bootJobs:[],plans:[],ready:true,distributionReady:true};
 if(unscheduled){
   host.boot.update=null;
   state.plans.push({id:"ready",kind:"update.prepare",status:"completed",hostId:"a",result:{version:"v2",manifestId:"pkg",planId:"plan"}});
 }
 if(firstShutdown || ["mixed","failed","protected"].includes(scenario)){
   host.clusterId="cluster";host.restartBlocker="guests";
   host.guests.push({id:"2",name:"VM2"},{id:"3",name:"VM3"});
   for(const id of ["b","c","offline","outside"])state.bootHosts.push({hostId:id,host:id,clusterId:id==="outside"?"other":"cluster",ready:id!=="offline",boot:{revision:"rev",update:null}});
 }
 await page.route("**/*",route=>{
   const req=route.request(),url=new URL(req.url());
   if(url.pathname==="/")return route.fulfill({contentType:"text/html",body:"<style>"+asset(".css")+"</style><main></main><script>window.initial="+JSON.stringify(state)+";"+asset(".js")+"</script>"});
   const p=url.pathname.replace("/api/v1",""),data=req.postDataJSON();
   const send=json=>route.fulfill({json});
   if(p==="/updates"){
     if(scenario==="lxc")host.blockedGuests=["LXC · Web"];
     if(scenario==="changed")host.guests.push({id:"unexpected",name:"new"});
     if(scenario==="history"){
       const visible={...state};
       for(const key of ["downloads","distributions","plans","bootJobs"])
         visible[key]=Array.from({length:30},(_,i)=>({id:"later-"+i,hostId:"other",status:"completed",request:{}}));
       return send(visible);
     }
     return send(state);
   }
   if(p==="/inventory"){
     const resources=host.guests.map(g=>({kind:"vm",status:"running",hostId:"a",externalId:g.id,protection:{shutdown:scenario==="protected" && g.id==="3"}}));
     for(const [vm,target] of (firstShutdown?[["2","b"],["3","c"]]:[["1","b"],["2","c"]])){
       if(target==="c" && (scenario==="missing" || (scenario==="drift" && calls.length)))continue;
       resources.push({kind:"vm",pciReservation:scenario==="pci" && target==="c"?{kind:"gpu",device:"0000:03:00.0",group:7}:undefined,status:scenario==="running" && target==="c"?"running":"stopped",hostId:target,
         externalId:vm,stale:scenario==="stale" && target==="c"});
     }
     return send({resources});
   }
   if(p==="/updates/clusters/cluster/preflight"){
     assert.equal(req.method(),"POST");
     assert.equal(req.headers()["x-csrf-token"],"fixture");
     assert.equal(calls.length,0);
     assert.equal(data.source,"a");
     checks.push([data.vm,data.target]);
     if(scenario==="no-storage" && data.target==="c")return route.fulfill({status:409,json:{code:"update_job_conflict"}});
     return send({...data,live:data.target==="b",vm:scenario==="mismatch"?"unrelated":data.vm});
   }
   if(p.startsWith("/jobs/"))return send({id:p.split("/")[2],status:scenario==="cancel"?"running":scenario==="shutdown-failed"?"failed":"completed"});
   if(p.startsWith("/updates/jobs/")){
     assert.equal(req.method(),"GET");
     const id=p.split("/")[3];
     lookups.push(id);
     const job=[...state.downloads,...state.distributions,...state.plans,...state.bootJobs].find(j=>j.id===id);
     assert(job);
     if(scenario==="job-failed")return send({...job,status:"failed"});
     if(scenario==="wrong-id")return send({...job,id:"unrelated"});
     return send(job);
   }
   calls.push([p,data]);
   const j={id:data.jobId,status:"completed",hostId:"a",request:data};
   if(p==="/updates/download")state.downloads.push({...j,kind:"update.download"});
   else if(p==="/updates/distribute")state.distributions.push({...j,kind:"update.deliver"});
   else if(p.endsWith("/plan")||p.endsWith("/prepare"))state.plans.unshift({...j,kind:p.endsWith("/plan")?"update.plan":"update.prepare",result:{version:"v2",manifestId:"pkg",planId:"plan",reviewConfig:["nginx.conf"]}});
   else if(p.endsWith("/schedule")){
     host.boot={revision:"two",update:scheduled};state.bootJobs.push({...j,request:{action:"schedule"}});
   }else if(p.endsWith("/power")){
     if(["cancel","shutdown-failed"].includes(scenario))return send({...j,id:data.id,status:"queued"});
     host.guests=host.guests.filter(g=>g.id!==p.split("/")[4]);
     if(!host.guests.length)delete host.restartBlocker;
     return send({...j,id:data.id,status:"queued"});
   }else if(p.endsWith("/rollout")){
     state.rollouts=[{id:data.id,clusterId:"cluster",state:scenario==="failed" || (scenario==="late-failure" && data.target==="c")?"paused":"completed",moves:[{vm:data.vm,to:data.target,phase:"confirmed"}]}];
     host.guests=host.guests.filter(g=>g.id!==data.vm);
   }else if(p.endsWith("/reboot"))state.bootJobs.push({...j,request:{action:"reboot",planId:"plan"}});
   else return route.abort();
   return send({...j,status:"queued"});
 });
 try{
   await page.goto("https://fixture.invalid/");
   const modal=page.getByRole("dialog",{name:"Aktive VM’er på Alpha"});
   const go=modal.locator("button.primary");
   const open=page.getByRole("button",{name:/Genstart og installér/});
   if(prepare)await page.getByText("Hent og klargør").click();
   else await open.click();
   if(["job-failed","wrong-id"].includes(scenario)){
     await page.getByRole("alert").waitFor();
     assert.equal(calls.length,1);
     assert.deepEqual(lookups,[calls[0][1].jobId]);
     assert.deepEqual(errors,[]);
     console.log(scenario,"OK");return;
   }
   const select=page.getByLabel("Handling for test");
   await select.waitFor();
   assert(await go.isDisabled());
   if(scenario==="single"){
     assert(await modal.evaluate(d=>d.matches(":modal") && d.scrollWidth<=d.clientWidth+1));
     await select.selectOption("shutdown");
     // A disappeared and reappearing guest must never recover a previous shutdown choice.
     const withGuest=structuredClone(state);
     withGuest.bootHosts[0].guests.push({id:"extra",name:"temporary"});
     await page.evaluate(s=>window.publishState(s),withGuest);
     await page.getByLabel("Handling for temporary").waitFor();
     await page.evaluate(s=>window.publishState(s),state);
     await page.getByLabel("Handling for temporary").waitFor({state:"detached"});
     assert.equal(await select.inputValue(),"");
     assert(await go.isDisabled());
     await select.selectOption("shutdown");
     await modal.getByRole("button",{name:"Vent",exact:true}).click();
     await open.click();
     assert.equal(await select.inputValue(),"");
     await page.keyboard.press("Escape");
     assert.deepEqual(calls,[]);
     await open.click();
   }
   assert.equal(await select.locator("option").count(),host.clusterId?4:2);
   if(host.clusterId){
     await select.selectOption(firstShutdown?"shutdown":"b");await page.getByLabel("Handling for VM2").selectOption(firstShutdown?"b":"c");
     assert(await go.isDisabled());
     await page.getByLabel("Handling for VM3").selectOption(firstShutdown?"c":"shutdown");
   }else await select.selectOption("shutdown");
   if(prepare){
     assert(await go.isDisabled());await page.getByRole("checkbox").check();
   }
   await go.click();
   if(scenario==="lxc"){
     await page.getByRole("alert").waitFor();
     assert.match(await page.getByRole("alert").innerText(),/LXC · Web/);
     assert.deepEqual(calls,[]);
     assert(await page.getByRole("status").filter({hasText:"LXC · Web"}).isVisible());
   }else if(unscheduled){
     await page.getByRole("alert").waitFor();
     assert.deepEqual(calls,[]);
     if(scenario==="pci")assert.match(await page.getByRole("alert").innerText(),/PCI/);
     assert.equal(checks.length,scenario==="no-storage"?2:scenario==="mismatch"?1:0);
     assert.match(await page.getByRole("alert").innerText(),scenario==="mismatch"?/VM2 → b/:/VM3 → c/);
   }else if(["drift","late-failure"].includes(scenario)){
     await page.getByRole("alert").waitFor();
     assert.equal(calls.length,scenario==="drift"?1:2);
     assert(calls.every(([p])=>p.endsWith("/rollout")));
     assert.match(await page.locator("main").innerText(),/Flyttet · VM2 → b/);
     assert.match(await page.getByRole("alert").innerText(),/VM3 → c/);
   }else if(scenario==="cancel"){
     await page.getByText("Lukker ned · test").waitFor();
     await page.getByRole("button",{name:"Stop næste trin"}).click();
     await page.getByText(/Næste trin stoppet/).waitFor();
     await open.click();
     await select.waitFor();
     assert.equal(calls.length,1);
   }else if(["changed","failed","protected","shutdown-failed"].includes(scenario)){
     await page.getByRole("alert").waitFor();
     assert.equal(calls.length,scenario.endsWith("failed")?1:0);
   }else{
     await page.getByText(/Genstart bestilt/).waitFor();
     assert.equal(calls.at(-1)[0],"/updates/hosts/a/reboot");
     assert.equal(calls.at(-1)[1].revision,prepare?"two":"one");
     assert.equal(calls.at(-2)[1].action,"shutdown");
     assert.equal(calls.length,prepare?7:(scenario==="mixed" || firstShutdown)?4:2);
     if(host.clusterId){
       assert.deepEqual(checks,firstShutdown?[["2","b"],["3","c"]]:[["1","b"],["2","c"]]);
       assert.deepEqual(calls.slice(0,2).map(([,d])=>[d.vm,d.target]),checks);
       assert.equal(calls[2][0],"/hosts/a/vms/"+(firstShutdown?"1":"3")+"/power");
     }
     if(prepare){
       assert.equal(calls[4][1].replaceConfig,true);
       for(const [,d] of calls)if(d.jobId)assert(lookups.includes(d.jobId));
     }
   }
   assert.deepEqual(errors,[]);
   console.log(scenario,"OK");
 }catch(error){console.error(errors,await page.locator("main").innerText(),calls.map(([p])=>p));throw error}
 finally{await page.close()}
}
(async()=>{
 const browser=await chromium.launch({executablePath:process.env.BBHYPER_CHROME});
 try{for(const scenario of ["single","lxc","prepare","history","job-failed","wrong-id","mixed","shutdown-first","pci","missing","stale","running","mismatch","no-storage","drift","late-failure","changed","failed","protected","cancel","shutdown-failed"])await test(browser,scenario)}finally{await browser.close()}
})().catch(err=>{console.error(err);process.exitCode=1});
