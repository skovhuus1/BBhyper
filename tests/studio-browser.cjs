// Component integration checks. All API traffic is intercepted in a fresh browser context.
const assert=require("node:assert/strict");
const path=require("node:path");
const { chromium }=require("playwright-core");
const esbuild=require(path.resolve("frontend/node_modules/esbuild"));
const app=esbuild.buildSync({stdin:{loader:"tsx",resolveDir:path.resolve("frontend/src"),contents:`
import {createRoot} from "react-dom/client";
import {VMBootOrderSelect} from "./vm-boot-order";
import {RecoveryPlanEditor} from "./recovery-plan-editor";
import {CreateVM} from "./vms";
import {Docker} from "./docker";
import ZFS from "./zfs-pool-create";
import {StudioExplorer} from "./studio-explorer";
import "./studio.css";
const t=(da,en)=>innerWidth<700?en:da;
const hosts=["a","b"].map(id=>({id,name:id,datacenterId:id,datacenter:id,status:"reachable",capabilities:{}}));
const vms=["A","B","C"].map(vmId=>({vmId,sourceHostId:"a",destinationHostId:"b",destinationStoreId:"s",timeoutSeconds:60,dependsOn:vmId==="B"?["A"]:[]}));
createRoot(document.querySelector("main")).render(<>
<CreateVM hosts={hosts} isoSources={[]} t={t} canImport={false} csrf="fixture"/>
<form id="boot"><VMBootOrderSelect t={t}/></form>
<RecoveryPlanEditor hosts={hosts} resources={[]} plan={{id:"p",config:{name:"Plan",primaryDatacenterId:"a",secondaryDatacenterId:"b",rpoSeconds:60,rtoSeconds:600,vms}}} t={t}/>
<ZFS t={t} hostId="a" hostName="Local" capacity={String} csrf="fixture"/>
<Docker hosts={hosts} csrf="fixture" t={t} resources={[{kind:"vm",id:"v",externalId:"d",name:"docker",dockerHost:true,guestAgentEnabled:true,status:"running",hostId:"a"}]}/>
<StudioExplorer label="Compare" t={t} entries={["Alpha","Beta"].map((title,i)=>({id:title,title,icon:"vm",path:[{label:"RAM",value:i+1}]}))}/>
</>);`},jsx:"automatic",bundle:true,write:false,outfile:"out.js"});
const asset=ext=>app.outputFiles.find(f=>f.path.endsWith(ext)).text;
async function test(browser,width){
  const page=await browser.newPage({viewport:{width,height:900}});
  page.setDefaultTimeout(4500);
  const errors=[];
  page.on("pageerror",err=>errors.push(err.message));
  await page.route("**/*",route=>{
    const req=route.request(),url=new URL(req.url());
    if(url.pathname==="/")return route.fulfill({contentType:"text/html",body:"<style>"+asset(".css")+"</style><main></main><script>"+asset(".js")+"</script>"});
    if(url.pathname.endsWith("/docker")&&["list","images"].includes(req.postDataJSON().action))
      return route.fulfill({json:{containers:[],images:[]}});
    if(req.method()!=="GET")errors.push(req.method()+" "+url.pathname);
    if(url.pathname.endsWith("/pool-candidates"))return route.fulfill({json:{disks:["sda","sdb","sdc"].map((id,i)=>({id,revision:"r",device:id,sizeBytes:1234,blocked:i===2?"in_use":undefined}))}});
    return route.fulfill({json:{points:[]}});
  });
  await page.goto("http://localhost/");
  async function move(board,a,b){
    const from=board.locator(".studio-source").nth(a),to=board.locator(".studio-target").nth(b);
    if(width>700)await from.dragTo(to);else {await from.click();await to.click()}
  }
  const wizard=page.locator(".vm-wizard");
  await wizard.locator("summary").filter({hasText:/Placér VM|Place VM/}).click();
  await move(wizard,0,1);
  assert.equal(await wizard.locator('select[name=host]').inputValue(),"b");
  const boot=page.locator("#boot");
  await boot.locator("summary").click();
  async function reorder(panel){
    const cards=panel.locator(".studio-order>ol>li");
    if(width>700)await cards.last().dragTo(cards.first());
    else for(const i of [2,1])await cards.nth(i).locator("button").first().click();
  }
  await reorder(boot);
  assert.equal(await boot.locator("select").inputValue(),"network,disk,cdrom");
  const plan=page.locator(".recovery-plan-editor");
  await plan.locator("[type=submit]").click();
  const sequence=plan.locator(".studio-order>ol>li");
  assert.ok(await sequence.nth(1).locator("button").first().isDisabled());
  await reorder(plan);
  assert.match(await sequence.first().innerText(),/C/);
  const pool=page.locator(".studio-board").filter({hasText:"sda"});
  await pool.waitFor();
  assert.equal(await pool.locator(".studio-source").count(),2);
  await move(pool,0,0);
  assert.ok(await page.getByRole("checkbox",{name:/sda/}).isChecked());
  await move(pool,0,1);
  assert.ok(!await page.getByRole("checkbox",{name:/sda/}).isChecked());
  const docker=page.locator("button.primary[aria-expanded=false]").first();
  await docker.click();
  await page.locator("summary").filter({hasText:/Image (.il|to) container/}).click();
  await move(page.locator(".studio-board").filter({hasText:"nginx:alpine"}),0,0);
  assert.equal(await page.locator("input[name=image]").inputValue(),"nginx:alpine");
  const compare=page.locator(".studio-explorer").filter({hasText:"Compare"});
  await compare.locator("summary").click();
  const pin=compare.locator(".studio-target");
  if(width>700)await compare.locator(".studio-choices button").first().dragTo(pin);
  else await pin.click();
  await compare.locator(".studio-choices button").last().click();
  assert.equal(await compare.locator(".studio-comparison dd").innerText(),"1");
  assert.deepEqual(errors,[]);
  console.log("STUDIO_BOARD_OK",width);
  await page.close();
}
(async()=>{
  const browser=await chromium.launch({executablePath:process.env.BBHYPER_CHROME});
  try{for(const width of [1440,390])await test(browser,width)}finally{await browser.close()}
})().catch(err=>{console.error(err);process.exitCode=1});
