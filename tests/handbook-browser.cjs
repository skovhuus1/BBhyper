const assert = require("node:assert/strict");
const { chromium } = require("playwright-core");
const { resolve } = require("node:path");
const fs = require("node:fs");
const features = Object.values(require("../backend/features/registry.json")).find(Array.isArray);
const entries = fs.readFileSync("frontend/src/handbook-data.ts","utf8").split(/\r?\n/).filter(s=>/^[\w-]+\|/.test(s));
const keys = entries.map(row=>row.split("|")[0]);
assert.equal(new Set(keys).size,keys.length);
for (const feature of features) assert(keys.includes(feature.id),feature.name);
for (const row of entries) {
  const fields=row.split("|");
  assert.equal(fields.length,5,row);
  assert(fields.slice(2).every(text=>text.length>35),row);
}

const dist=resolve(process.argv[2]??"frontend/dist");
const origin="http://127.0.0.1:19092";
async function exercise(browser,width,lang) {
  const page=await browser.newPage({viewport:{width,height:900},reducedMotion:"reduce"});
  const errors=[];
  page.setDefaultTimeout(5200);
  page.on("pageerror",e=>errors.push(e.message));
  await page.addInitScript(lang=>localStorage.setItem("bbhyper-language",lang),lang);
  let downloads=0;
  await page.route("**/*",route=>{
    const url=new URL(route.request().url()), path=url.pathname;
    if(url.origin!==origin) return route.abort();
    const json=json=>route.fulfill({json});
    if(path==="/api/v1/session")return json({csrfToken:"test",user:{username:"test",permissions:["inventory.read"]}});
    if(path==="/api/v1/inventory")return json({hosts:[],resources:[]});
    if(path.startsWith("/api/v1/"))return json([]);
    if(path.includes("handbook-data")) downloads++;
    return route.fulfill({path:resolve(dist,path==="/"? "index.html":path.slice(1))});
  });
  await page.goto(origin);
  const trigger=page.locator("button.ug-open");
  await trigger.waitFor();
  assert.equal(downloads,0);
  await trigger.click();
  const guide=page.locator("dialog.ug[open]");
  const nav=guide.locator("nav");
  const search=nav.getByRole("searchbox");
  await nav.getByText("CPU-vægt, CPU-loft og prioritering",{exact:false}).first().waitFor();
  assert.equal(downloads,1);
  const count=await nav.locator("button").count();
  assert(count>entries.length+100,count);
  await search.fill("cpu vaegt");
  await search.press("Enter");
  await guide.locator(".ug-cpu").waitFor();
  const share=guide.locator("output");
  assert.match(await share.innerText(),/33,3 %/);
  await guide.getByRole("button",{name:"Sæt B i tomgang"}).click();
  assert.match(await share.innerText(),/100 %/);
  const limit=guide.locator(".ug-cpu input").last();
  await limit.press("ArrowRight");
  assert.match(await share.innerText(),/95 %/);
  await guide.getByRole("button",{name:"Nulstil"}).click();
  const fits=()=>guide.evaluate(el=>[el,...el.querySelectorAll("nav,.ug-list,section,.ug-page,.ug-cpu")].every(x=>x.scrollWidth<=x.clientWidth+1));
  assert(await fits(),"CPU overflow "+width);
  if(process.env.BBHYPER_DESIGN_CAPTURE) await guide.screenshot({path:resolve(process.env.BBHYPER_DESIGN_CAPTURE,"guide-"+width+".png")});
  await guide.locator(".ug-related button").first().click();
  await guide.getByRole("heading",{name:"CPU-loft i procent og vCPU"}).waitFor();
  await search.fill("cdrom");
  await search.press("Enter");
  await guide.locator(".ug-page").getByText(/sudo apt update igen/).waitFor();
  await nav.locator("select").selectOption("Teknisk vejledning");
  await search.fill("Forbind to installerede");
  await search.press("Enter");
  await guide.getByRole("heading",{name:"Forbind to installerede BBHyper-værter"}).waitFor();
  assert(await fits(),"technical overflow "+width);
  await search.fill("");
  await page.keyboard.press("Escape");
  await guide.waitFor({state:"hidden"});
  await page.evaluate(()=>window.dispatchEvent(new CustomEvent("bbhyper:guide",{detail:"061"})));
  await guide.getByRole("heading",{name:"Snapshots og gendan denne VM"}).waitFor();
  assert(await fits(),"snapshot overflow "+width);
  await nav.locator("select").selectOption("Trin for trin");
  assert.equal(await nav.locator(".ug-list button").count(),23);
  await search.fill("Importér en VM fra fil");
  await search.press("Enter");
  const checklist=guide.locator(".ug-procedure");
  await checklist.getByRole("heading",{name:"Importér en VM fra fil eller URL"}).waitFor();
  assert(await fits(),"import checklist overflow "+width);
  const first=checklist.getByRole("checkbox").first();
  await first.check();
  assert.equal(await checklist.locator("progress").getAttribute("value"),"1");
  await checklist.locator(".ug-related button").last().click();
  await guide.locator(".ug-page .ug-how").click();
  assert(await first.isChecked());
  await checklist.getByRole("button",{name:"Nulstil trin"}).click();
  assert(!await first.isChecked());
  await nav.locator("select").selectOption("Trin for trin");
  for(const item of await nav.locator(".ug-list button").all()){
    await item.click();
    assert(await checklist.getByRole("checkbox").count()>=3);
    assert(await fits(),"checklist overflow "+await item.innerText());
  }
  for (const id of ["011","061","011","061"]) {
    await guide.evaluate((el,detail)=>{
      el.close();
      window.dispatchEvent(new CustomEvent("bbhyper:guide",{detail}));
    },id);
    await guide.locator(".ug-page h3").filter({hasText:id==="011"?"CPU-vægt":"Snapshots"}).waitFor();
    await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(()=>resolve(true)))));
    assert.equal(await guide.locator(".ug-page").count(),1);
  }
  assert.deepEqual(errors,[]);
  console.log("Guide OK",lang,width,features.length,"registered",entries.length,"reference",count,"total");
  await page.close();
}
(async()=>{
  const browser=await chromium.launch({executablePath:process.env.BBHYPER_CHROME});
  try {await exercise(browser,1440,"da");await exercise(browser,390,"en")}
  finally{await browser.close()}
})().catch(err=>{console.error(err);process.exitCode=1});
