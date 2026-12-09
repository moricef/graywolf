import { chromium } from 'playwright';
import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';

const base=process.env.GW_OTA_TEST_BASE || 'http://127.0.0.1:5187';
const browser=await chromium.launch({executablePath:'/usr/bin/chromium',headless:true,args:['--no-sandbox']});
const errors=[];
let saves=0, savedSecret='';
let rejectSave=false;
let settings={bridge:'COM8',via:'',target_board:'qrp-labs-lightgateway-plus',has_route_secret:false,normal:{frequency_hz:433775000,bandwidth_hz:125000,spreading_factor:7,coding_rate:5,power_dbm:2},transfer:{frequency_hz:433775000,bandwidth_hz:500000,spreading_factor:5,coding_rate:5,power_dbm:2}};
const page=await browser.newPage({viewport:{width:1150,height:950}});
page.setDefaultTimeout(5000);
page.on('pageerror',e=>errors.push(e.message));
// Match API paths only: a **/api/** glob also intercepts /src/api/messages.js.
await page.route(url=>url.pathname.startsWith('/api/'),async route=>{
  const path=new URL(route.request().url()).pathname;
  let data=[];
  if(path==='/api/remote-actions/command-credentials')data=[{id:1,target_call:'TLGRPH',signed_target:'N7UV',name:'TLGRPH control',last_counter:36}];
  else if(path==='/api/radio-ota/TLGRPH')data={controller:'N7UV-13',signed_target:'N7UV',settings,job:null,engine_ready:true};
  else if(path.endsWith('/settings')){
    if(rejectSave){await route.fulfill({status:400,json:{error:'Route settings refused: test diagnostic'}});return;}
    saves++;
    const body=route.request().postDataJSON();
    savedSecret=body.route_secret || savedSecret;
    settings={...body,has_route_secret:!!savedSecret,route_key_fingerprint:'66687a'};
    // Match Go Settings JSON: these fields use omitempty, not empty strings.
    delete settings.route_secret;
    if(!settings.relay_recipient)delete settings.relay_recipient;
    if(!settings.chain?.length)delete settings.chain;
    if(!settings.target_normal)delete settings.target_normal;
    data=settings;
  }
  await route.fulfill({json:data});
});
await page.route('**/tests/ota-drawer.html',route=>route.fulfill({contentType:'text/html',body:`<!doctype html><html><body><div id="app"></div><script type="module">
import '/src/app.css';
import {mount} from '/node_modules/.vite/deps/svelte.js';
import Drawer from '/src/components/messages/remote_actions/RemoteActionsDrawer.svelte';
mount(Drawer,{target:document.getElementById('app'),props:{open:true,target:'TLGRPH'}});
</script></body></html>`}));

try{
  await page.goto(base+'/tests/ota-drawer.html');
  await page.getByRole('button',{name:'Update firmware over LoRa',exact:true}).click();
  await page.getByRole('button',{name:'View / edit radio settings',exact:true}).click();
  await page.locator('#ota-via').fill('FLGSTF');
  await page.locator('#ota-route-key').fill('A'.repeat(43));
  await page.getByRole('button',{name:'Save OTA settings',exact:true}).click();
  await page.getByRole('button',{name:'View / edit radio settings',exact:true}).click();
  await page.waitForTimeout(100);
  assert.deepEqual(errors,[],'Reopening after a real-shaped save response must not crash Svelte');
  await page.locator('#ota-route-key').waitFor();
  assert.equal(await page.locator('#ota-relay-recipient').inputValue(),'');
  assert.equal(await page.locator('#ota-route-key').inputValue(),'');
  await page.getByText(/Saved key fingerprint: 66687a/).waitFor();
  await page.getByRole('button',{name:'Save OTA settings',exact:true}).click();
  assert.equal(savedSecret,'A'.repeat(43));
  await page.getByRole('button',{name:'View / edit radio settings',exact:true}).click();
  await page.locator('#ota-route-key').waitFor();
  // Closing an unsaved editor and reopening must also retain a valid draft.
  await page.locator('#ota-relay-recipient').fill('FLGSTF');
  await page.getByRole('button',{name:'Close firmware update',exact:true}).click();
  await page.getByRole('heading',{name:'Firmware update over LoRa · TLGRPH',exact:true}).waitFor({state:'hidden'});
  await page.getByRole('button',{name:'Update firmware over LoRa',exact:true}).click();
  await page.locator('#ota-route-key').waitFor();
  assert.equal(await page.locator('#ota-relay-recipient').inputValue(),'FLGSTF');
  await mkdir('scratch/ota-drawer',{recursive:true});
  for(const [name,width,height]of[['desktop',1150,950],['mobile',390,844]]){
    await page.setViewportSize({width,height});
    await page.locator('#ota-route-key').scrollIntoViewIfNeeded();
    await page.screenshot({path:`scratch/ota-drawer/${name}.png`,fullPage:true});
  }
  rejectSave=true;
  await page.getByRole('button',{name:'Save OTA settings',exact:true}).click();
  const alert=page.getByRole('alert').filter({hasText:'Route settings refused: test diagnostic'});
  await alert.waitFor();
  const colors=await alert.evaluate(el=>{
    const reference=document.createElement('span');
    reference.style.color='var(--color-danger, #cf4040)';
    el.append(reference);
    const expected=getComputedStyle(reference).color;
    reference.remove();
    return {actual:getComputedStyle(el).color,expected};
  });
  assert.equal(colors.actual,colors.expected,'Footer error must use the theme danger color');
  for(const [width,height]of[[1150,950],[390,844]]){
    await page.setViewportSize({width,height});
    const box=await alert.boundingBox();
    assert.ok(box && box.y>=0 && box.y+box.height<=height,'Error must remain visible outside the scrolled form');
  }
  await page.getByRole('button',{name:'Close firmware update',exact:true}).click();
  await page.getByTestId('remote-actions-drawer').getByLabel('Close',{exact:true}).click();
  await page.getByTestId('remote-actions-drawer').waitFor({state:'hidden'});
  assert.equal(saves,2);
  assert.deepEqual(errors,[]);
  console.log('PASS: real command drawer -> OTA, omitted optional fields after save, route key retained, draft reopen, desktop/mobile and closure of both windows. No radio used.');
}finally{await browser.close();}
