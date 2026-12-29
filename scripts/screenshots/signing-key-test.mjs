// The signing key is sent only to a station whose firmware accepts it.
// Run against `npm run dev` in web/; every API answer is simulated.
import { chromium } from 'playwright';
import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';

const base=process.env.GW_OTA_TEST_BASE || 'http://127.0.0.1:5187';
const browser=await chromium.launch({executablePath:'/usr/bin/chromium',headless:true,args:['--no-sandbox']});
const errors=[];
const page=await browser.newPage({viewport:{width:1150,height:1500}});
page.setDefaultTimeout(8000);
page.on('pageerror',e=>errors.push(e.message));
page.on('dialog',d=>d.accept());
let plain=[], signed=[], next=100;
await page.route(url=>url.pathname.startsWith('/api/'),async route=>{
  const path=new URL(route.request().url()).pathname, method=route.request().method();
  let data=[];
  if(path==='/api/remote-actions/command-credentials')data=[{id:1,target_call:'MINGMT',signed_target:'N0CALL-7',name:'MINGMT control',last_counter:36}];
  else if(path==='/api/radio-ota-signing-key')data={present:true,key_id:1,fingerprint:'382fc2',public_key:'A'.repeat(43)};
  else if(path==='/api/messages' && method==='POST'){plain.push(route.request().postDataJSON());data={id:++next,direction:'out'};}
  else if(/^\/api\/messages\/\d+$/.test(path))data={id:Number(path.split('/').pop()),status:'acked'};
  else if(path==='/api/messages')data={cursor:'',changes:[]};
  else if(method==='POST' && path.includes('remote')){signed.push(route.request().postDataJSON().command);data={counter:40+signed.length,message:{id:++next}};}
  await route.fulfill({json:data});
});
await page.route('**/tests/signing-key.html',route=>route.fulfill({contentType:'text/html',body:`<!doctype html><html><body><div id="app"></div><script type="module">
import '/src/app.css';
import {mount} from '/node_modules/.vite/deps/svelte.js';
import Drawer from '/src/components/messages/remote_actions/RemoteActionsDrawer.svelte';
import {messages} from '/src/lib/messagesStore.svelte.js';
window.receive=(id,text)=>messages.messageById.set(id,{id,direction:'in',thread_key:'MINGMT',text});
mount(Drawer,{target:document.getElementById('app'),props:{open:true,target:'MINGMT'}});
</script></body></html>`}));
const receive=(text)=>page.evaluate(([id,t])=>window.receive(id,t),[++next,text]);
const install=()=>page.getByRole('button',{name:'Install signing key',exact:true}).click();
const until=async(check,what)=>{for(let i=0;i<80;i++){if(check())return;await page.waitForTimeout(100);}assert.fail(what);};
try{
  await page.goto(base+'/tests/signing-key.html');
  await install();
  await until(()=>plain.length===1,'version not requested');
  assert.deepEqual(plain[0],{to:'MINGMT',text:'?APRSV'});
  await receive('CA2RXU_LoRa_iGate v4.0.2RXT-OTA2.3 2026-12-10 20:19:37 UTC *kp*');
  const alert=page.getByRole('alert').filter({hasText:'MINGMT runs 4.0.2RXT-OTA2.3, too old'});
  await alert.waitFor();
  assert.deepEqual(signed,[]);
  await alert.scrollIntoViewIfNeeded();
  await mkdir('scratch/signing-key',{recursive:true});
  await page.screenshot({path:'scratch/signing-key/too-old.png'});

  // Updated since: the old answer in the conversation must not be trusted.
  await install();
  await until(()=>plain.length===2,'version not requested again');
  await receive('CA2RXU_LoRa_iGate v4.0.2RXT-OTA2.11 2026-12-28 22:13:12 UTC *ab*');
  await until(()=>signed.length===2,'key not sent after the update');
  assert.match(signed[0],/^KEY=1,1,A,A{22}$/);
  assert.match(signed[1],/^KEY=1,1,B,A{21}$/);
  assert.equal(await alert.count(),0);

  // A version already known to accept the key is not asked again.
  await install();
  await until(()=>signed.length===4,'key not sent');
  assert.equal(plain.length,2);
  assert.deepEqual(errors,[]);
  console.log('PASS: OTA2.3 refused with its reason, OTA2.11 accepted after a new version request, known version not asked again. No radio used.');
}finally{await browser.close();}
