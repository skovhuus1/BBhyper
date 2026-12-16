const assert = require("node:assert/strict");
const { readFile } = require("node:fs/promises");
const { extname,resolve } = require("node:path");
const { chromium } = require("playwright-core");
const origin = "http://127.0.0.1:19094";
const dist = resolve(process.argv[2] ?? "frontend/dist");
const mime = {".html":"text/html",".js":"text/javascript",".css":"text/css"};

async function exercise(browser, admin) {
  const page = await browser.newPage({ viewport: { width:admin?1440:390, height:900 }});
  page.setDefaultTimeout(5000);
  const permissions = admin ? ["inventory.read","users.read","users.manage"] : [];
  const errors = [], changes = [];
  let direct = false;
  page.on("pageerror", e => errors.push(e.message));
  await page.addInitScript(() => localStorage.setItem("bbhyper-language","da"));
  await page.route("**/*", async route => {
    const req = route.request(), url = new URL(req.url());
    if (url.origin !== origin) return route.abort();
    const json = body => route.fulfill({ json:body });
    if (url.pathname === "/api/v1/identity/access/vm-2/power") {
      changes.push([req.headers()["x-csrf-token"],req.postDataJSON()]);
      return json({id:"scoped-job",status:"queued"});
    }
    if (url.pathname === "/api/v1/session") return json({ csrfToken:"fixture", user:{id:"self",username:"operator",permissions} });
    if (url.pathname === "/api/v1/inventory") {
      if (!admin) errors.push("global inventory requested");
      return json({hosts:[],resources:[]});
    }
    if (url.pathname === "/api/v1/identity/users") return json({accounts:[{id:"guest",username:"scoped-user",roles:[],active:true}],total:1,
      roles:[{id:"read-only",name:"Reader",permissions:["inventory.read"]}]});
    if (url.pathname === (admin?"/api/v1/identity/users/guest/access":"/api/v1/identity/access")) {
      if (req.method()==="PATCH") {
        const input = req.postDataJSON();
        changes.push([req.headers()["x-csrf-token"],input]);
        direct = input.grant;
        return route.fulfill({status:204});
      }
      const vm={kind:"vm",id:"vm-1",name:"Alpine",direct:[],inherited:["read-only"]};
      return json(admin?[vm,{kind:"host",id:"host-2",name:direct?"":"North",unavailable:direct,direct:direct?["read-only"]:[],inherited:[]}]:[vm,{...vm,id:"vm-2",name:"Debian",status:"stopped",power:true,inherited:["infrastructure-operator"]}]);
    }
    if (url.pathname.startsWith("/api/v1/")) return json([]);
    try {
      const file=resolve(dist,url.pathname==="/"?"index.html":url.pathname.slice(1));
      return route.fulfill({body:await readFile(file),contentType:mime[extname(file)]??"text/html"});
    } catch {return route.fulfill({status:404});}
  });
  const button = name => page.getByRole("button",{name,exact:true});
  await page.goto(origin);
  if (admin) {
    await page.locator("summary").filter({hasText:"Administration"}).click();
    await button("Brugere og rettigheder").click();
    await button("scoped-user").click();
    await button("Vis adgang").click();
    await button("Giv læseadgang").click();
    await page.getByText("Utilgængelig ressource",{exact:true}).waitFor();
    assert.equal(await button("Giv læseadgang").count(),0);
    await button("Fjern direkte læseadgang").click();
    await button("Giv læseadgang").waitFor();
    assert.deepEqual(changes,[true,false].map(grant=>["fixture",{kind:"host",id:"host-2",role:"read-only",grant}]));
  }
  if(!admin){
    page.once("dialog", dialog=>dialog.accept());
    await button("Start").click();
    await page.getByText(/scoped-job/).waitFor();
    assert.equal(changes.length,1);
    assert.equal(changes[0][0],"fixture");
    assert.equal(changes[0][1].action,"start");
    assert.equal(changes[0][1].confirmed,true);
  }
  await page.getByText("Arvet · read-only",{exact:true}).waitFor();
  await page.getByRole("searchbox",{name:"Søg i ressourcer"}).fill("Alpine");
  const list=page.locator(".inventory-grants li");
  assert.equal(await list.count(),1);
  assert.match(await list.innerText(),/Alpine/);
  assert.equal(await list.locator("button").count(),0);
  assert.deepEqual(errors,[]);
  await page.close();
}
(async()=>{
  const browser=await chromium.launch({executablePath:process.env.BBHYPER_CHROME});
  try { for(const admin of [true,false]) await exercise(browser,admin); }
  finally {await browser.close();}
  console.log("Inventory access desktop and mobile passed");
})().catch(err=>{console.error(err);process.exitCode=1;});
