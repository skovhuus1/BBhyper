const assert = require("node:assert/strict");
const { readFile } = require("node:fs/promises");
const { extname,resolve } = require("node:path");
const { chromium } = require("playwright-core");
const origin = "http://127.0.0.1:19094";
const dist = resolve(process.argv[2] ?? "frontend/dist");
const mime = {".html":"text/html",".js":"text/javascript",".css":"text/css"};

async function exercise(browser,width) {
 const page=await browser.newPage({viewport:{width,height:900}});
 page.setDefaultTimeout(5000);
 const errors=[],submitted=[],prompts=[];
 const hosts=["Nord","Syd"].map((host,i)=>({hostId:"host-"+i,host,clusterId:"cluster",cluster:"Lab",ready:true,canReboot:true,
   restartBlocker:i?"":"guests",observedAt:new Date().toISOString(),boot:{revision:"revision-"+i,update:{state:"scheduled",version:"0.1.0-dev.164"}}}));
 let plan;
 page.on("pageerror",err=>errors.push(err.message));
 page.on("dialog",async dialog=>{prompts.push(dialog.message());await dialog.accept()});
 await page.addInitScript(()=>localStorage.setItem("bbhyper-language","da"));
 await page.route("**/*",async route=>{
 const req=route.request(),url=new URL(req.url());
 if(url.origin!==origin)return route.abort();
 const json=body=>route.fulfill({json:body});
 switch(url.pathname){
 case "/api/v1/session":return json({csrfToken:"fixture",user:{id:"self",username:"operator",permissions:["inventory.read","updates.manage","vms.power"]}});
 case "/api/v1/inventory":return json({hosts:[],resources:[]});
 case "/api/v1/updates":return json({ready:true,distributionReady:true,repository:"local",installedVersion:"0.1.0-dev.163",downloads:[],distributions:[],plans:[],installations:[],bootHosts:hosts,bootJobs:[],rollouts:plan?[plan]:[]});
 case "/api/v1/updates/clusters/cluster/rollout":{
 const x=req.postDataJSON();
 submitted.push([req.headers()["x-csrf-token"],x]);
 plan={id:x.id,clusterId:"cluster",evacuate:true,index:0,state:x.action==="start"?"paused":"running",reason:x.action==="start"?"move_failed":"verifying",
 steps:hosts.map(h=>({hostId:h.hostId,version:h.boot.update.version,automatic:true})),
 moves:[{vm:"linux-a",name:"Debian 13",from:"host-0",to:"host-1",live:true,phase:"confirmed"},{vm:"linux-b",name:"Ubuntu 24.04",reason:"profile",from:"host-0",to:"host-1",live:false,phase:"verify"}]};
 return json({});
 }
 }
 if(url.pathname.startsWith("/api/v1/"))return json([]);
 try{const file=resolve(dist,url.pathname==="/"?"index.html":url.pathname.slice(1));return route.fulfill({body:await readFile(file),contentType:mime[extname(file)]??"text/html"})}catch{return route.fulfill({status:404})}
 });
 const button=name=>page.getByRole("button",{name,exact:true});
 await page.goto(origin);
 if(width<600)await page.locator("button.platform-navigation-toggle").click();
 await page.locator("summary").filter({hasText:/^Drift/}).click();
 await page.locator("button.nav-item").filter({hasText:"Opdateringer"}).click();
 await button("Flyt VM’er automatisk og opdatér").click();
 await page.getByText("Ubuntu 24.04",{exact:true}).waitFor();
 assert.equal(await button("Stop udrulning").count(),0);
 const panel=page.locator(".rollout-panel");
 assert.equal(await panel.locator('[aria-current="step"] strong').innerText(),"Nord");
 assert.equal(await panel.locator(".rollout-move").count(),2);
 assert.match(await panel.innerText(),/CPU eller QEMU/);
 assert.ok(await panel.evaluate(el=>el.scrollWidth<=el.clientWidth+1&&el.getBoundingClientRect().right<=window.innerWidth+1));
 if(process.env.BBHYPER_ROLLOUT_PREVIEW)await panel.screenshot({path:resolve(process.env.BBHYPER_ROLLOUT_PREVIEW,"rollout-"+width+".png")});
 assert.match(await page.locator("body").innerText(),/Normal flytning med nedetid/);
 assert.match(await page.locator("body").innerText(),/Liveflytning/);
 await button("Genoptag").click();
 await page.getByText(/Kontrollerer VM på begge værter/).waitFor();
 assert.equal(submitted.length,2);
 for(const [csrf,x] of submitted){
 assert.equal(csrf,"fixture");assert.ok(x.evacuate&&x.automatic&&x.approved);assert.equal(x.id,submitted[0][1].id);
 assert.deepEqual(x.hosts.map(h=>h.revision),["revision-0","revision-1"]);
 }
 assert.deepEqual(submitted.map(i=>i[1].action),["start","resume"]);
 assert.equal(prompts.length,2);
 assert.ok(prompts.every(s=>s.includes("nedetid")&&s.includes("Nord → Syd")));
 assert.deepEqual(errors,[]);
 await page.close();
}
(async()=>{
 const browser=await chromium.launch({executablePath:process.env.BBHYPER_CHROME});
 try{for(const width of [1440,390])await exercise(browser,width)}
 finally{await browser.close()}
 console.log("Cluster migration controls passed on desktop and mobile");
})().catch(err=>{console.error(err);process.exitCode=1;});
