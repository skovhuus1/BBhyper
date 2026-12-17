const assert = require("node:assert/strict");
const { chromium } = require("playwright-core");
const { resolve } = require("node:path");

const origin = "http://127.0.0.1:19092";
const dist = resolve(process.argv[2] ?? "frontend/dist");

async function exercise(browser) {
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  page.setDefaultTimeout(7500);
  const permissions = ["inventory.read", "tasks.read"];
  const errors = [];
  const now = new Date().toISOString();
  const job = {
    kind: "vm.filesystem.restore", id: "restored", status: "queued", phase:"filesystem_restore_on_host",
    request: {name: "Regnskab QA", vmId:"restored", sourceVmId:"src", generationId:"old"},
    progress: { stage:"copy", percent:42 }, hostId:"node",
    attempts: 1, createdAt:now, startedAt:now, events:[{status:"queued",at:now}],
  };
  const jobs = [job,...Array.from({length:29},(_,i)=>({...job,id:"j"+i,status:"completed",finishedAt:now,
      request:{...job.request,name:"Long-"+String(i).repeat(100)}}))];
  page.on("pageerror", e => errors.push(e.message));
  await page.addInitScript(() => localStorage.setItem("bbhyper-language", "da"));
  await page.route("**/*", async route => {
    const req = route.request(), url = new URL(req.url()), path = url.pathname;
    if (url.origin !== origin) return route.abort();
    const json = json => route.fulfill({ json });
    if (path === "/api/v1/session") return json({ csrfToken: "fixture", user: { username: "qa", permissions } });
    if (path === "/api/v1/inventory") return json({ hosts: [], resources: [] });
    if (path === "/api/v1/jobs/running-count") return json({ running: 0, active:job.status==="completed"?0:1 });
    if (path === "/api/v1/jobs") return json(url.searchParams.get("view")==="dashboard"?jobs:{jobs,next:""});
    if (path === "/api/v1/jobs/restored") return json(job);
    if (path.startsWith("/api/v1/")) return json([]);
    return route.fulfill({ path: resolve(dist, path === "/" ? "index.html" : path.slice(1)) });
  });
  await page.goto(origin);
  const badge=page.locator(".nav-job-count");
  await badge.getByText("(1)",{exact:true}).or(page.locator(".nav-job-count").filter({hasText:"(1)"})).first().click();
  const list=page.locator(".jobs-list");
  await list.getByText("Kopierer disken",{exact:true}).waitFor();
  assert.equal(await list.locator("progress").first().getAttribute("value"), "42");
  for (const width of [1440,390]) {
    await page.setViewportSize({width,height:860});
    await page.locator("button.studio-jump:visible").first().click();
    const dialog=page.locator("dialog.studio-index[open]");
    await dialog.getByText(/Gendan VM fra snapshot · Regnskab QA/).first().waitFor();
    assert(await dialog.evaluate(el=>{
      const results=[...el.querySelectorAll("section button")];
      return results.length>=30 && el.scrollWidth<=el.clientWidth+1 && results.every((button,index)=>
        button.scrollHeight<=button.clientHeight+1 && button.scrollWidth<=button.clientWidth+1 &&
        (!index||button.getBoundingClientRect().top>=results[index-1].getBoundingClientRect().bottom));
    }),"Overlapping search rows at "+width);
    await dialog.locator("input").fill("Regnskab");
    await dialog.locator("input").press("Enter");
    await dialog.waitFor({state:"hidden"});
  }
  await page.setViewportSize({width:1440,height:900});
  await list.locator("select").selectOption("active");
  await list.getByRole("button",{name:/Regnskab QA/}).click();
  const detail=page.locator("aside.detail");
  await detail.getByText("Kopierer disken",{exact:true}).waitFor();
  job.progress={stage:"verify",percent:38};
  await detail.locator("progress[value='38']").waitFor();
  job.progress={stage:"publish"};
  await detail.getByText("Registrerer ny VM",{exact:true}).waitFor();
  assert.equal(await detail.locator("progress").getAttribute("value"),null);
  job.status="completed";
  job.finishedAt=new Date().toISOString();
  job.result={vmId:job.id,virtualBytes:1073741824};
  await badge.waitFor({state:"hidden"});
  await detail.locator(".task-meter").waitFor({state:"detached"});
  await list.locator("select").selectOption("");
  await list.locator("progress[value='100']").first().waitFor();
  assert.deepEqual(errors,[]);
  await page.close();
}

(async()=>{
  const browser=await chromium.launch({executablePath:process.env.BBHYPER_CHROME});
  try {await exercise(browser);console.log("Restore progress, activity badge and search rows passed")}
  finally {await browser.close()}
})().catch(err=>{console.error(err);process.exitCode=1});
