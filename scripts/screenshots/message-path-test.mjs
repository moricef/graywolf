import { chromium } from 'playwright';
import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';
const base = process.env.GW_TEST_BASE || 'http://127.0.0.1:5187';
const browser = await chromium.launch({headless:true, executablePath:'/usr/bin/chromium', args:['--no-sandbox']});
let prefs={default_path:'WIDE1-1,WIDE2-1',fallback_policy:'rf_only',retention_days:17,retry_max_attempts:5,max_message_text_override:200};
let reject=false, puts=0;
const errors=[];
try {
 const page=await browser.newPage({viewport:{width:1150,height:950}});
 page.on('pageerror',e=>errors.push(e.message));
 page.setDefaultTimeout(10000);
 await page.route(url=>url.pathname.startsWith('/api/'),async route=>{
  const req=route.request(), path=new URL(req.url()).pathname;
  let data={},status=200;
  if(path==='/api/messages/preferences') {
   if(req.method()==='PUT') {
    puts++;
    if(reject) {status=400;data={error:'invalid outgoing RF path element'};}
    else {const next=req.postDataJSON(); for(const key of ['fallback_policy','retention_days','retry_max_attempts','max_message_text_override'])assert.equal(next[key],prefs[key]);prefs=next;data=prefs;}
   } else data=prefs;
  } else if(path==='/api/messages/config') data={tx_channel:1};
  else if(path==='/api/channels') data=[{id:1,name:'LoRa',mode:'aprs'}];
  else if(path.includes('blocklist')) data=[];
  await route.fulfill({status,json:data});
 });
 await page.goto(base+'/tests/message-path.html');
 const input=page.getByLabel('RF digipeater path',{exact:true});
 await input.waitFor();
 await page.waitForFunction(()=>document.querySelector('#message-rf-path')?.value==='WIDE1-1,WIDE2-1');
 await input.fill('wide1-1,wide2-2');
 await page.getByRole('button',{name:'Save RF path'}).click();
 await page.waitForFunction(()=>document.querySelector('#message-rf-path')?.value==='WIDE1-1,WIDE2-2');
 assert.equal(prefs.default_path,'WIDE1-1,WIDE2-2');
 await page.reload();await input.waitFor();
 await page.waitForFunction(()=>document.querySelector('#message-rf-path')?.value==='WIDE1-1,WIDE2-2');
 reject=true;await input.fill('BAD*');await page.getByRole('button',{name:'Save RF path'}).click();
 await page.getByRole('alert').waitFor();assert.equal(prefs.default_path,'WIDE1-1,WIDE2-2');
 reject=false;await input.fill('');await page.getByRole('button',{name:'Save RF path'}).click();
 await page.waitForTimeout(150);assert.equal(prefs.default_path,'');
 await page.reload();await input.waitFor();await page.waitForTimeout(200);assert.equal(await input.inputValue(),'');
 await input.fill('WIDE1-1,WIDE2-2');await page.getByRole('button',{name:'Save RF path'}).click();await page.waitForTimeout(150);
 await mkdir('scratch/message-path',{recursive:true});
 for(const [name,width,height] of [['desktop',1150,950],['mobile',390,844]]) {
  await page.setViewportSize({width,height});
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  await page.screenshot({path:`scratch/message-path/${name}.png`,fullPage:true});
 }
 assert.deepEqual(errors,[]);assert.equal(puts,4);
 console.log('Message RF path: save, reload, rejection, direct RF, sibling preferences and desktop/mobile passed.');
} finally {await browser.close();}
