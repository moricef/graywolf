import { chromium } from 'playwright';
import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';

const base=process.env.GW_OTA_TEST_BASE || 'http://127.0.0.1:5187';
const browser=await chromium.launch({headless:true,executablePath:'/usr/bin/chromium',args:['--no-sandbox']});
const errors=[];
const settings={bridge:'COM4',target_board:'qrp-labs-lightgateway-plus',normal:{frequency_hz:433775000,bandwidth_hz:125000,spreading_factor:7,coding_rate:6,power_dbm:2},transfer:{frequency_hz:433775000,bandwidth_hz:500000,spreading_factor:5,coding_rate:5,power_dbm:2}};
const jobs={DEMO:{id:'old-demo',target:'DEMO',state:'succeeded',written:512,total:512,expected_version:'old-demo-version',post_install_verified:true,started:'2026-12-08T10:00:00Z'},OTHER:{id:'old-other',target:'OTHER',state:'succeeded',written:512,total:512,expected_version:'old-other-version',post_install_verified:true,started:'2026-12-08T11:00:00Z'}};
const pending=[];
let hold=true;
let checks=0;
let failFirstStatus=false;
const page=await browser.newPage({viewport:{width:1150,height:950}});
page.on('pageerror',e=>errors.push(e.message));
page.setDefaultTimeout(10000);
await page.route('**/api/**',async route=>{
  const path=new URL(route.request().url()).pathname;
  if(path==='/api/kiss/available-serial-ports')return route.fulfill({json:[]});
  const match=path.match(/^\/api\/radio-ota\/([^/]+)(\/preflight)?$/);
  if(!match)throw Error('Unexpected request '+path);
  const target=match[1];
  if(match[2]){
    checks++;
    if(hold){await new Promise(resolve=>pending.push(resolve));}
    // A deliberately late response must never replace another station's job.
    try {await route.fulfill({status:202,json:{id:'check-'+target,target,state:'ready',options:{preflight_only:true}}});}catch{}
  }else {
    if(failFirstStatus){failFirstStatus=false;return route.fulfill({status:503,json:{error:'status unavailable'}});}
    await route.fulfill({json:{controller:'F4MLV-2',signed_target:target+'-15',settings,job:jobs[target],engine_ready:true}});
  }
});

async function selectImage(){
  await page.getByLabel('Expected firmware version',{exact:true}).fill('new-version');
  await page.getByLabel('Application firmware (.bin)').setInputFiles({name:'firmware.bin',mimeType:'application/octet-stream',buffer:Buffer.alloc(512)});
  await page.waitForFunction(()=>!document.querySelector('#ota-expected-version')?.disabled);
}
async function clickCheck(){
  page.once('dialog',d=>d.accept());
  await page.getByRole('button',{name:'Check preparation',exact:true}).click();
}

try{
  await page.goto(base+'/tests/radio-ota.html');
  await page.getByText('old-demo-version',{exact:false}).waitFor();
  assert.equal(await page.getByRole('progressbar').count(),0,'A completed old attempt must not look like a current transfer');
  await page.getByText('Previous attempt',{exact:true}).waitFor();
  await selectImage();
  await clickCheck();
  await page.getByText('Sending preparation request to Graywolf…',{exact:true}).waitFor();
  assert.equal(await page.getByRole('button',{name:'Check preparation',exact:true}).isDisabled(),true);
  // Close/reopen the SAME component while the POST has not answered.
  await page.evaluate(()=>window.toggleRadioOtaPreview(false));
  await page.getByRole('dialog').waitFor({state:'hidden'});
  await page.evaluate(()=>window.toggleRadioOtaPreview(true));
  await page.getByLabel('Application firmware (.bin)').waitFor();
  await selectImage();
  assert.equal(await page.getByRole('button',{name:'Check preparation',exact:true}).isDisabled(),false,'Closing must not leave the next opening busy');
  // Reopen while an operation is pending, then switch to another target.
  await clickCheck();
  await page.evaluate(()=>window.changeRadioOtaTarget('OTHER'));
  await page.getByText('old-other-version',{exact:false}).waitFor();
  await selectImage();
  assert.equal(await page.getByRole('button',{name:'Check preparation',exact:true}).isDisabled(),false);
  for(const resolve of pending.splice(0))resolve();
  await page.waitForTimeout(200);
  await page.getByText('old-other-version',{exact:false}).waitFor();
  assert.equal(await page.getByText('old-demo-version',{exact:false}).count(),0);
  assert.equal(await page.getByRole('progressbar').count(),0);
  hold=false;
  await clickCheck();
  // Preserve the server result in the simulated persistent status.
  jobs.OTHER={id:'check-OTHER',target:'OTHER',state:'ready',options:{preflight_only:true}};
  await page.getByText('Route checked; no firmware transferred',{exact:true}).waitFor();
  assert.equal(checks,3);
  // Exercise the real browser fetch timeout without waiting a real minute.
  await page.clock.install();
  hold=true;
  await clickCheck();
  await page.getByText('Sending preparation request to Graywolf…',{exact:true}).waitFor();
  await page.clock.runFor(60001);
  await page.getByText(/Graywolf did not respond within 60 seconds/).waitFor();
  assert.equal(await page.getByRole('button',{name:'Check preparation',exact:true}).isDisabled(),false,'A timed-out request must release the button');
  for(const resolve of pending.splice(0))resolve();
  hold=false;
  assert.equal(checks,4);
  // Reload simulates a fresh browser session against persistent job history.
  await page.reload();
  await page.getByText('old-demo-version',{exact:false}).waitFor();
  assert.equal(await page.getByRole('progressbar').count(),0);
  await page.evaluate(()=>window.changeRadioOtaTarget('OTHER'));
  await page.getByText('Route checked; no firmware transferred',{exact:true}).waitFor();
  assert.equal(await page.getByText('old-demo-version',{exact:false}).count(),0);
  jobs.OTHER={id:'active-other',target:'OTHER',state:'running',phase:'sending',written:256,total:512,can_pause:true};
  await page.getByText('Sending firmware · 50%',{exact:true}).waitFor();
  assert.equal(await page.getByRole('progressbar').count(),1);
  jobs.OTHER={...jobs.OTHER,state:'succeeded',written:512,post_install_verified:true};
  await page.getByText('Firmware updated, confirmed and installation verified',{exact:true}).waitFor();
  assert.equal(await page.getByRole('progressbar').count(),0);
  failFirstStatus=true;
  await page.reload();
  await page.getByRole('alert').filter({hasText:'status unavailable'}).waitFor();
  await page.getByLabel('Application firmware (.bin)').waitFor();
  await page.getByText('old-demo-version',{exact:false}).waitFor();
  await page.evaluate(()=>window.changeRadioOtaTarget('OTHER'));
  await page.getByText('Firmware updated, confirmed and installation verified',{exact:true}).waitFor();
  await mkdir('scratch/ota-lifecycle',{recursive:true});
  for(const [name,width,height]of[['desktop',1150,950],['mobile',390,844]]){
    await page.setViewportSize({width,height});
    await page.getByText('Previous attempt',{exact:true}).scrollIntoViewIfNeeded();
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
    await page.screenshot({path:`scratch/ota-lifecycle/${name}.png`,fullPage:true});
  }
  assert.deepEqual(errors,[]);
  console.log('PASS: historical success, active progress, pending/expired request, same-component close/reopen, target switch, late response isolation, initial read recovery, persisted jobs and desktop/mobile. No radio used.');
}finally{
  for(const resolve of pending)resolve();
  await browser.close();
}
