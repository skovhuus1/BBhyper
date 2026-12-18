const assert = require("node:assert/strict");
const {resolve} = require("node:path");
const {chromium} = require("playwright-core");
const esbuild = require(resolve("frontend/node_modules/esbuild"));

// A host running the previous agent may still advertise restore capability
// after the operator has attached an extra disk to the snapshot source.
const bundle = esbuild.buildSync({
  stdin: {loader:"tsx", resolveDir:resolve("frontend/src"), contents:`
    import {createRoot} from "react-dom/client";
    import {VMSnapshotWorkspace} from "./backups";
    const vm = {name:"Lab", hostId:"host", externalId:"vm", kind:"vm", status:"stopped",
      dataDisks: location.search ? [{id:"data",slot:1,sizeGiB:4}] : []};
    createRoot(document.querySelector("main")).render(
      <VMSnapshotWorkspace vm={vm} restoreCSRF="fixture" language="da" t={da=>da}/>);
  `},
  jsx:"automatic", bundle:true, write:false, outfile:"out.js", external:["tailwindcss","/assets/*"],
  loader:{".woff2":"dataurl",".svg":"dataurl",".webp":"dataurl",".png":"dataurl"},
});
const script = bundle.outputFiles.find(f=>f.path.endsWith(".js")).text;

(async()=>{
  const browser = await chromium.launch({executablePath:process.env.BBHYPER_CHROME});
  try {
    const page = await browser.newPage();
    const errors = [];
    page.on("pageerror", e=>errors.push(e.message));
    await page.route("**/*",route=>{
      const request = route.request(), path = new URL(request.url()).pathname;
      if (request.method() !== "GET") errors.push(path);
      if (path === "/") return route.fulfill({contentType:"text/html",body:
        '<meta charset="utf-8"><main></main><script>'+script+'</script>'});
      if (path.endsWith("/snapshots")) return route.fulfill({json:{
        sourceRevision:"a".repeat(64), sourceState:"stopped", restoreCapable:true, replaceCapable:true,
        generations:[{id:"old",name:"Before",finishedAt:new Date().toISOString(),location:"local"}],
      }});
      return route.fulfill({json:[]});
    });
    for (const extra of [true,false]) {
      await page.goto("https://fixture.invalid/"+(extra?"?extra":""));
      await page.locator(".snapshot-generation").click();
      const button = page.getByRole("button",{name:"Gendan som ny VM"});
      if (extra) {
        await page.getByText(/VM’en har ekstra datadiske/).waitFor();
        assert.equal(await button.count(),0);
        assert.equal(await page.getByRole("radio").count(),0);
      } else {
        await page.getByLabel("Navn på ny VM").fill("Copy");
        assert(await button.isEnabled());
        assert.equal(await page.getByRole("radio").count(),2);
      }
    }
    assert.deepEqual(errors,[]);
    console.log("SNAPSHOT_SOURCE_DATA_DISKS_OK");
  } finally { await browser.close(); }
})().catch(err=>{console.error(err);process.exitCode=1});
