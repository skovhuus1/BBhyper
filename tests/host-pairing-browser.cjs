const assert=require("node:assert/strict");
const path=require("node:path");
const { chromium }=require("playwright-core");
const esbuild=require(path.resolve("frontend/node_modules/esbuild"));
const app=esbuild.buildSync({stdin:{loader:"tsx",resolveDir:path.resolve("frontend/src"),contents:`
import {createRoot} from "react-dom/client";
import {useCallback,useState} from "react";
import HostPairing from "./host-pairing";
import "./style.css";
function Test(){
 const [hosts,update]=useState(window.initial);
 const refresh=useCallback(async()=>update((await (await fetch("/api/v1/inventory")).json()).hosts),[]);
 return <HostPairing hosts={hosts} refresh={refresh} csrf="fixture" t={(da,en)=>da}/>;
}
createRoot(document.querySelector("main")).render(<Test/>);`},jsx:"automatic",bundle:true,write:false,outfile:"out.js",external:["tailwindcss","/assets/*"],loader:{".woff2":"dataurl",".svg":"dataurl",".webp":"dataurl",".png":"dataurl"}});
const asset=ext=>app.outputFiles.find(f=>f.path.endsWith(ext)).text;
const origin="https://192.0.2.1";
const code=origin+"/#bbh1."+"A".repeat(43)+"."+"B".repeat(43);
const request="/api/v1/nodes/pxe/registrations";
const connect="/api/v1/nodes/local-pairing";
const group="/api/v1/nodes/pair-cluster";
const host=n=>({name:"Node "+n,id:"host"+n,datacenter:"Site",datacenterId:"dc",endpoint:"https://127.0.0.1:9450",status:"reachable"});
const target=n=>({version:"0.1.0-dev.167",systemUuid:"09e22926-15c6-40cf-8405-e156a52f7d8"+n,addresses:["192.0.2."+n],state:"available"});
async function test(browser){
 const errors=[],posts=[];
 let issued,connected=false,grouped=false;
 async function panel(n,width){
   const page=await browser.newPage({viewport:{width,height:900}});
   page.setDefaultTimeout(9500);
   page.on("pageerror",err=>errors.push(err.message));
   await page.route("**/*",route=>{
     const req=route.request(),url=new URL(req.url()),p=url.pathname;
     const json=(obj,status=200)=>route.fulfill({json:obj,status});
     const local=host(n),other={...host(2),endpoint:"https://192.0.2.2:9450"};
     if(grouped)for(const h of [local,other])Object.assign(h,{clusterId:"cl",cluster:"Lab"});
     const hosts=connected&&n===1?[local,other]:[local];
     if(p==="/")return route.fulfill({contentType:"text/html",body:"<meta charset=utf-8><style>body{margin:0}*{box-sizing:border-box}"+asset(".css")+"</style><main></main><script>window.initial="+JSON.stringify(hosts)+";"+asset(".js")+"</script>"});
     if(req.method()==="POST"){
       const body=req.postDataJSON();
       posts.push({p,n,body,csrf:req.headers()["x-csrf-token"]});
       if(p.startsWith(request+"/")&&p.endsWith("/pairing-code")){
         issued={launchId:p.split("/").at(-2),name:body.name,expiresAt:new Date(Date.now()+3600000).toISOString()};
         return json({code,expiresAt:issued.expiresAt},201);
       }
       if(p===connect && n===2 && issued && body.code===code){
         connected=true;
         return json({...target(2),state:"waiting",origin,address:"192.0.2.2"});
       }
       if(p===group&&connected){grouped=true;return json({id:"cl"},201)}
       return json({code:"node_pair_failed"},409);
     }
     if(p===connect)return json(connected&&n===2?{...target(2),state:"connected",origin,address:"192.0.2.2"}:target(n));
     if(p===request)return json(issued?[{...issued,...(connected?{hostId:"host2",hostStatus:"reachable"}:{})}]:[]);
     if(p==="/api/v1/inventory")return json({hosts});
     return route.abort();
   });
   await page.goto("https://192.0.2."+n+"/");
   return page;
 }
 const main=await panel(1,1280),peer=await panel(2,390);
 const button=(page,name)=>page.getByRole("button",{name,exact:true});
 await button(peer,"Tilslut denne vært").click();
 await button(peer,"Vis til manuel kopiering").click();
 const value=await peer.getByLabel("Værtsoplysninger",{exact:true}).inputValue();
 const input=main.getByLabel("Værtsoplysninger fra den anden server");
 await input.fill(value.replace("192.0.2.2","192.0.2.1"));
 assert(await button(main,"Opret registreringskode").isDisabled());
 await input.fill(value);
 await button(main,"Opret registreringskode").click();
 await button(main,"Vis til manuel kopiering").click();
 const returned=await main.getByLabel("Registreringskode",{exact:true}).inputValue();
 const destination=peer.getByLabel("Registreringskode fra hovedpanelet");
 await destination.fill(returned.replace("192.0.2.1","192.0.2.2"));
 assert(await button(peer,"Godkend og forbind").isDisabled());
 await destination.fill(returned);
 await peer.getByText(/varig administratoradgang/).waitFor();
 for(const p of [main,peer])assert(await p.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1));
 await button(peer,"Godkend og forbind").click();
 await peer.getByText("Registrering bekræftet").waitFor();
 await main.getByText("Registrering bekræftet").waitFor();
 assert.equal(posts.length,2);
 assert.equal(posts[0].body.systemUuid,target(2).systemUuid);
 assert.equal(posts[0].body.datacenterId,"dc");
 assert.deepEqual(posts[1].body,{origin,code,address:"192.0.2.2",confirmed:true});
 assert.equal(await main.getByLabel("Registreringskode",{exact:true}).count(),0);
 await main.getByLabel("Navn på ny klynge").fill("Lab");
 await button(main,"Opret klynge med begge værter").click();
 await main.getByText(/Fælles klynge.*Lab/).waitFor();
 assert.deepEqual(posts[2].body,{hostId:"host1",peerId:"host2",datacenterId:"dc",name:"Lab"});
 assert(posts.every(p=>p.csrf==="fixture"));
 await peer.reload();
 await button(peer,"Tilslut denne vært").click();
 await peer.getByText("Registrering bekræftet").waitFor();
 assert.equal(posts.length,3);
 assert.deepEqual(errors,[]);
 console.log("HOST_PAIRING_TWO_PANELS_OK");
}
(async()=>{const browser=await chromium.launch({executablePath:process.env.BBHYPER_CHROME});try{await test(browser)}finally{await browser.close()}})().catch(e=>{console.error(e);process.exitCode=1});
