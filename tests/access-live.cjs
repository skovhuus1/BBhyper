// Isolated HTTPS fixture. Session cookies arrive only through stdin.
const { chromium } = require("playwright-core");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const input = JSON.parse(fs.readFileSync(0,"utf8"));
const { origin, user, admin, foreign, account, dc, other } = input;
assert.equal(new URL(origin).hostname, "127.0.0.1");

(async () => {
  const browser = await chromium.launch({executablePath:process.env.BBHYPER_CHROME});
  try {
    async function open(session, width) {
      const context = await browser.newContext({ignoreHTTPSErrors:true,viewport:{width,height:900}});
      await context.route("**/*",route=>new URL(route.request().url()).origin===origin ? route.continue() : route.abort());
      await context.addCookies([{name:"__Host-bbhyper-session",value:session,url:origin+"/",secure:true,httpOnly:true,sameSite:"Strict"}]);
      const page = await context.newPage();
      page.setDefaultTimeout(10000);
      return page;
    }
    const operator = await open(admin,1280);
    const outsider = await open(foreign,1280);
    const session = async page => {
      const response=await page.request.get(origin+"/api/v1/session");
      assert.equal(response.status(),200);
      return (await response.json()).csrfToken;
    };
    const grant = async(page,id,enable) => {
      const token=await session(page);
      const response=await page.request.patch(origin+"/api/v1/identity/users/"+account+"/access",{
        headers:{Origin:origin,"X-CSRF-Token":token},
        data:{id,kind:"datacenter",grant:enable,role:"infrastructure-operator",power:true}
      });
      return response.status();
    };
    assert.equal(await grant(outsider,other,true),403);
    assert.equal(await grant(operator,other,true),403);
    const reader=await open(user,390);
    const errors=[];
    reader.on("pageerror",err=>errors.push(err.name));
    for (const width of [390,1440]) {
      await reader.setViewportSize({width,height:900});
      assert.equal(await grant(operator,dc,true),204);
      await reader.goto(origin+"/");
      const rows=reader.locator(".inventory-grants li");
      await rows.nth(6).waitFor();
      assert.equal(await rows.count(),7);
      assert.equal(await rows.filter({hasText:"Arvet · infrastructure-operator"}).count(),6);
      assert.equal(await rows.filter({hasText:"Direkte · infrastructure-operator"}).count(),1);
      assert.equal(await rows.filter({hasText:"VM-styring"}).count(),1);
      assert.equal(await rows.locator("small[title='"+other+"']").count(),0);
      assert.equal((await reader.request.get(origin+"/api/v1/inventory")).status(),403);
      assert.equal(await grant(operator,dc,false),204);
      await reader.getByRole("button",{name:"Opdatér status",exact:true}).click();
      await reader.getByText("Ingen ressourcer fundet.",{exact:true}).waitFor();
      assert.equal(await rows.count(),0);
    }
    assert.deepEqual(errors,[]);
  } finally {await browser.close();}
})().catch(err=>{console.error(err.name, err.message.slice(0,240));process.exitCode=1;});
