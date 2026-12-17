// Disposable OIDC test provider. No BBHyper account credentials in the browser.
const { chromium } = require("playwright-core");
const { createHmac } = require("node:crypto");
const { createServer } = require("node:http");
const assert = require("node:assert/strict");

async function main() {
  const challenge = process.argv[2];
  const server = createServer((_, res) => res.end("<!doctype html><title>Virtual test provider</title>"));
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  const origin = "http://localhost:" + server.address().port;
  let browser;
  try {
    browser = await chromium.launch({executablePath: process.env.BBHYPER_CHROME});
    const page = await browser.newPage();
    await page.goto(origin);
    const cdp = await page.context().newCDPSession(page);
    await cdp.send("WebAuthn.enable");
    const {authenticatorId} = await cdp.send("WebAuthn.addVirtualAuthenticator", {options: {
      protocol: "ctap2", transport: "usb", hasResidentKey: true, hasUserVerification: true,
      isUserVerified: true, automaticPresenceSimulation: true,
    }});
    const result = await page.evaluate(async challenge => {
      const b64 = raw => btoa(String.fromCharCode(...new Uint8Array(raw)));
      const enrollment = await navigator.credentials.create({publicKey:{
        rp: {name:"BBHyper fixture",id:"localhost"},
        user:{id:crypto.getRandomValues(new Uint8Array(32)),name:"fixture",displayName:"Virtual user"},
        challenge:crypto.getRandomValues(new Uint8Array(32)),pubKeyCredParams:[{type:"public-key",alg:-7}],
        authenticatorSelection:{userVerification:"required",residentKey:"required"},timeout:10000,
      }});
      const assertion = await navigator.credentials.get({publicKey:{
        challenge:new TextEncoder().encode(challenge),rpId:"localhost",userVerification:"required",
        allowCredentials:[{type:"public-key",id:enrollment.rawId}],timeout:10000,
      }});
      if (assertion.id !== enrollment.id) throw new Error("credential mismatch");
      const r=assertion.response;
      return {key:b64(enrollment.response.getPublicKey()),data:b64(r.authenticatorData),
        client:b64(r.clientDataJSON),signature:b64(r.signature),origin:location.origin};
    },challenge);
    await cdp.send("WebAuthn.removeVirtualAuthenticator",{authenticatorId});
    const lost=await page.evaluate(async()=>{
      const controller=new AbortController();
      setTimeout(()=>controller.abort(),350);
      try {
        await navigator.credentials.get({publicKey:{challenge:crypto.getRandomValues(new Uint8Array(32)),rpId:"localhost",userVerification:"required"},signal:controller.signal});
        return false;
      } catch(e) {return ["AbortError","NotAllowedError"].includes(e.name);}
    });
    assert.equal(lost,true);
    process.stdout.write(JSON.stringify(result));
  } finally {
    if (browser) await browser.close();
    server.close();
  }
}

if (process.argv[2]==="totp") {
  let input="";
  process.stdin.on("data",chunk=>input+=chunk);
  process.stdin.on("end",()=>{
    const {secret,step}=JSON.parse(input);
    const counter=Buffer.alloc(8);
    counter.writeBigUInt64BE(BigInt(step));
    const hash=createHmac("sha1",Buffer.from(secret,"base64")).update(counter).digest();
    const code=(hash.readUInt32BE(hash.at(-1)&15)&0x7fffffff)%1000000;
    process.stdout.write(String(code).padStart(6,"0"));
  });
} else main().catch(e=>{console.error(e);process.exitCode=1;});
