import test from 'node:test';
import assert from 'node:assert/strict';
import { otaRequest, otaProgress, otaPhase, otaStartPath, otaImageDetails, generateRouteSecret, formatRelayChain, parseRelayChain, otaSpreadingFactors, manifestText, manifestVersionMax } from './radioOta.js';

test('delta checks carry the signed bytes only in preparation', async () => {
  const {otaPreflightPath}=await import('./radioOta.js');
  const raw=Uint8Array.from({length:168},(_,i)=>(i*31)&255);
  const opts={expected_version:'new'};
  const query=new URLSearchParams(otaPreflightPath('/ota',opts,raw.buffer).split('?')[1]);
  assert.equal(query.get('delta_manifest'), Buffer.from(raw).toString('base64url'));
  assert.throws(()=>otaPreflightPath('/ota',opts,new ArrayBuffer(167)), /168/);
  const job={state:'ready',delta_base_sha256:'abc',signed_key_id:7};
  assert.match(otaPhase(job),/matches the signed delta base/);
  assert.match(manifestText(job),/verified by Graywolf.*abc/);
  assert.doesNotMatch(otaPhase({...job,state:'failed'}),/matches/);
});

test('OTA requests time out instead of leaving a browser action busy forever', async () => {
 const original=globalThis.fetch;
 let aborted=false;
 globalThis.fetch=(_url,{signal})=>new Promise((_resolve,reject)=>{
  signal.addEventListener('abort',()=>{aborted=true;reject(signal.reason);},{once:true});
 });
 try{
  await assert.rejects(otaRequest('/radio-ota/DEMO/preflight',{method:'POST',binary:true,body:new Blob(['image']),timeoutMs:10}),/Reopen this window.*already have been accepted/);
  assert.equal(aborted,true);
 }finally{globalThis.fetch=original;}
});

test('closing a modal cancels only its browser requests and preserves AbortError', async () => {
 const original=globalThis.fetch;
 const owner=new AbortController();
 let calls=0;
 globalThis.fetch=(_url,{signal})=>new Promise((_resolve,reject)=>{
  calls++;
  if(signal.aborted)reject(signal.reason);
  else signal.addEventListener('abort',()=>reject(signal.reason),{once:true});
 });
 try{
  const pending=otaRequest('/radio-ota/DEMO',{signal:owner.signal,timeoutMs:1000});
  owner.abort();
  await assert.rejects(pending,{name:'AbortError'});
  assert.equal(calls,1);
  await assert.rejects(otaRequest('/radio-ota/OTHER',{signal:owner.signal,timeoutMs:1000}),{name:'AbortError'});
 }finally{globalThis.fetch=original;}
});

test('OTA requests preserve payload, errors and timeout scope through body reading', async () => {
 const original=globalThis.fetch;
 try{
  globalThis.fetch=async (url,options)=>{
   assert.equal(url,'/api/radio-ota/DEMO/settings');
   assert.equal(options.body,JSON.stringify({bridge:'COM4'}));
   assert.equal(options.headers['Content-Type'],'application/json');
   return {ok:false,status:409,json:async()=>({error:'an update is running'})};
  };
  await assert.rejects(otaRequest('/radio-ota/DEMO/settings',{method:'PUT',body:{bridge:'COM4'},timeoutMs:1000}),/an update is running/);
  globalThis.fetch=async (_url,{signal})=>({ok:true,status:200,json:()=>new Promise((_resolve,reject)=>signal.addEventListener('abort',()=>reject(signal.reason),{once:true}))});
  await assert.rejects(otaRequest('/radio-ota/DEMO',{timeoutMs:10}),/did not respond/);
 }finally{globalThis.fetch=original;}
});

test('non-JSON HTTP errors keep their status and successful malformed responses fail explicitly', async () => {
 const original=globalThis.fetch;
 try{
  for(const status of [401,403,500,503]){
   const originalWindow=globalThis.window;
   globalThis.window={location:{hash:''}};
   try{
    globalThis.fetch=async()=>new Response('<html>Unavailable</html>',{status,headers:{'Content-Type':'text/html'}});
    await assert.rejects(otaRequest('/radio-ota/DEMO'),error=>error.message===`HTTP ${status}`);
    if(status===401)assert.equal(globalThis.window.location.hash,'#/login');
   }finally{
    if(originalWindow===undefined)delete globalThis.window;
    else globalThis.window=originalWindow;
   }
  }
  for(const body of ['','<html>Not JSON</html>','{"incomplete":']){
   globalThis.fetch=async()=>new Response(body,{status:200});
   await assert.rejects(otaRequest('/radio-ota/DEMO'),/Invalid JSON response from Graywolf \(HTTP 200\)/);
  }
  globalThis.fetch=async()=>new Response('null',{status:503});
  await assert.rejects(otaRequest('/radio-ota/DEMO'),error=>error.message==='HTTP 503');
  globalThis.fetch=async()=>new Response('{"state":"ready"}',{status:200});
  assert.deepEqual(await otaRequest('/radio-ota/DEMO'),{state:'ready'});
 }finally{globalThis.fetch=original;}
});

test('body-read cancellation and transport errors are not mistaken for bad JSON', async () => {
 const original=globalThis.fetch;
 try{
  for(const cause of [new DOMException('Reading cancelled','AbortError'),new TypeError('Connection lost')]){
   globalThis.fetch=async()=>({ok:false,status:503,json:async()=>{throw cause;}});
   await assert.rejects(otaRequest('/radio-ota/DEMO'),error=>error===cause);
  }
 }finally{globalThis.fetch=original;}
});

test('SF5/SF6 are selectable for SX126x targets, never for TTGO target profiles',()=>{
 for(const board of ['heltec-v3','qrp-labs-lightgateway-plus','lilygo-t-beam-1w']) {
  for(const profile of ['normal','target_normal','transfer']) assert.deepEqual(otaSpreadingFactors(board,profile),[5,6,7,8,9,10,11,12]);
 }
 for(const profile of ['normal','target_normal','transfer']) assert.deepEqual(otaSpreadingFactors('ttgo-lora32-v21',profile),[7,8,9,10,11,12]);
 assert.deepEqual(otaSpreadingFactors('ttgo-lora32-v21','normal',true),[5,6,7,8,9,10,11,12]);
 assert.deepEqual(otaSpreadingFactors('ttgo-lora32-v21','transfer',true),[7,8,9,10,11,12]);
});
test('full byte count is not boot confirmation', () => {
 assert.equal(otaProgress({state:'running',written:512,total:512}),99);
 assert.equal(otaProgress({state:'succeeded',written:512,total:512}),100);
 assert.match(otaPhase({state:'succeeded',post_install_verified:true}),/installation verified/);
});
test('interrupted, paused and failed jobs never become success', () => {
 for (const state of ['failed','paused','interrupted']) assert.notEqual(otaProgress({state,written:512,total:512}),100);
 assert.match(otaPhase({state:'paused'}),/same firmware/);
 assert.match(otaPhase({state:'interrupted'}),/restart/);
});

test('normal updates omit destructive and validation flags; explicit choices travel together', () => {
 const base='/radio-ota/GENATX';
 assert.equal(otaStartPath(base,{expected_version:'new'}),`${base}/firmware?expected_version=new`);
 const query=new URL(otaStartPath(base,{expected_version:'new',replace_existing:true,require_offline:true,exercise_confirm_timeout:true}),'http://localhost').searchParams;
 for(const name of ['replace_existing','require_offline','exercise_confirm_timeout']) assert.equal(query.get(name),'true');
});
test('image descriptor and SHA are read from the selected bytes', async () => {
 const bytes=new Uint8Array(512);bytes.set(new TextEncoder().encode('4.0.2RXT-OTA-B'),48);
 const details=await otaImageDetails(new Blob([bytes]));
 assert.equal(details.descriptor,'4.0.2RXT-OTA-B');assert.equal(details.size,512);assert.match(details.sha256,/^[a-f0-9]{64}$/);
});

test('plain HTTP LAN origins can still select firmware without WebCrypto', async () => {
 const details=await otaImageDetails(new Blob([new Uint8Array(512)]),null);
 assert.equal(details.size,512);assert.equal(details.sha256,'');
});

test('historical success does not invent a final readback proof', () => {
 assert.match(otaPhase({state:'succeeded'}),/final readback not recorded/);
});

test('route keys encode exactly 32 cryptographically random bytes as unpadded Base64URL', () => {
 let calls = 0;
 const source = {getRandomValues(bytes) { calls++; assert.equal(bytes.length,32); bytes.set(Array.from({length:32},(_,i)=>i)); return bytes; }};
 const key=generateRouteSecret(source);
 assert.equal(calls,1);
 assert.equal(key,'AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8');
 assert.match(key,/^[A-Za-z0-9_-]{43}$/);
 assert.equal(Buffer.from(key,'base64url').length,32);
 assert.notEqual(generateRouteSecret(),generateRouteSecret());
});
test('route key generation fails closed without a secure random source', () => {
 for(const source of [null,{}]) assert.throws(()=>generateRouteSecret(source),/Secure random generation is unavailable/);
});

test('route checks remain distinct from firmware installation', async () => {
 const {otaPreflightPath}=await import('./radioOta.js');
 assert.equal(otaProgress({state:'ready',written:0,total:512}),0);
 assert.match(otaPhase({state:'ready'}),/no firmware transferred/);
 assert.match(otaPhase({state:'running',phase:'releasing_session'}),/65-second/);
 assert.match(otaPhase({state:'running',phase:'releasing_session'}),/Saved firmware progress is preserved/);
 assert.equal(otaPreflightPath('/radio-ota/GENATX',{expected_version:' new ',replace_existing:true}),'/radio-ota/GENATX/preflight?expected_version=new');
});
test('relay chain text keeps order and on-air names', () => {
 assert.deepEqual(parseRelayChain(' f4mlv-11:relayy , F4MLV-12,, '),[{callsign:'F4MLV-11',recipient:'RELAYY'},{callsign:'F4MLV-12'}]);
 assert.deepEqual(parseRelayChain('F4MLV-11:F4MLV-11'),[{callsign:'F4MLV-11'}]);
 assert.deepEqual(parseRelayChain(''),[]);
 assert.equal(formatRelayChain([{callsign:'F4MLV-11',recipient:'RELAYY'},{callsign:'F4MLV-12'}]),'F4MLV-11:RELAYY, F4MLV-12');
 assert.equal(formatRelayChain(null),'');
});

test('signed manifest options and status text', () => {
  const base = '/radio-ota/GENATX';
  assert.equal(new URL(otaStartPath(base,{expected_version:'new',unsigned:true}),'http://localhost').searchParams.get('unsigned'),'true');
  assert.equal(new URL(otaStartPath(base,{expected_version:'new'}),'http://localhost').searchParams.has('unsigned'),false);
  assert.equal(manifestVersionMax, 24);
  assert.match(manifestText({signed_key_id:3, manifest_accepted:true}), /key 3\) verified/);
  assert.match(manifestText({signed_key_id:3, manifest_unsupported:true}), /predates signed manifests/);
  assert.equal(manifestText({}), 'Unsigned image');
});

test('delta creation uploads the base first and explains the size verdict', async () => {
  const {createOtaDelta, deltaManifestBytes, deltaText} = await import('./radioOta.js');
  const original = globalThis.fetch, calls = [];
  globalThis.fetch = async (url, {method, body}) => {
    calls.push([method, url, body]);
    return {ok:true, status:200, json: async () => url.endsWith('/delta-base') ? {base_sha256:'ab'} : {fits:true}};
  };
  try {
    const opts = {expected_version:' new '};
    await createOtaDelta('/radio-ota/DEMO', opts, 'image');
    await createOtaDelta('/radio-ota/DEMO', opts, 'image', 'base');
  } finally { globalThis.fetch = original; }
  assert.deepEqual(calls, [
    ['POST', '/api/radio-ota/DEMO/delta?expected_version=new', 'image'],
    ['POST', '/api/radio-ota/DEMO/delta-base', 'base'],
    ['POST', '/api/radio-ota/DEMO/delta?expected_version=new&base_sha256=ab', 'image'],
  ]);
  const raw = Uint8Array.from({length:168}, (_, i) => (i * 31) & 255);
  assert.deepEqual(new Uint8Array(deltaManifestBytes(Buffer.from(raw).toString('base64url'))), raw);
  const d = {patch_size:200, image_size:1000, room:300, fits:true, needs_p2:true};
  assert.match(deltaText(d), /20%.*table P2/);
  assert.match(deltaText({...d, needs_p2:false}), /depot slot/);
  assert.match(deltaText({...d, fits:false}), /send the complete image/);
});

test('patch creation names what is missing', async () => {
  const {deltaBlocker} = await import('./radioOta.js');
  const ready = {firmware:{}, imageDetails:{}, version:'new', versionTooLong:false, signingKey:true, unsigned:false};
  assert.equal(deltaBlocker(ready), '');
  for (const [change, text] of [[{firmware:null}, /select the new firmware/], [{imageDetails:null}, /not been read/], [{version:' '}, /expected firmware version/],
    [{versionTooLong:true}, /too long/], [{signingKey:false}, /signing key/], [{unsigned:true}, /Untick/]])
    assert.match(deltaBlocker({...ready, ...change}), text);
});

test('a patch that cannot be sent names the option to change', async () => {
  const {deltaSendBlocker} = await import('./radioOta.js');
  const ready = {unsigned:false, depot_slot:0, serve_from:''};
  assert.equal(deltaSendBlocker(ready, true), '');
  assert.match(deltaSendBlocker(ready, false), /signing key/);
  for (const [change, text] of [[{unsigned:true}, /Untick Send unsigned/], [{depot_slot:1}, /Destination/], [{serve_from:'FLGSTF'}, /Served by/]])
    assert.match(deltaSendBlocker({...ready, ...change}, true), text);
});

test('a created patch is sent by its base, with its storage slot on 8 MB boards', async () => {
  const {otaStartPath, otaPhase, manifestText} = await import('./radioOta.js');
  const query = (options, delta) => new URL(`http://x${otaStartPath('/ota', {expected_version:'new', ...options}, delta)}`).searchParams;
  const delta = {base_sha256:'ab', needs_p2:false};
  assert.equal(query({delta_slot:2}, delta).get('delta_base'), 'ab');
  assert.equal(query({delta_slot:2}, delta).get('delta_slot'), '2');
  assert.equal(query({delta_slot:2}, {...delta, needs_p2:true}).get('delta_slot'), '1');
  assert.equal(query({delta_slot:2}, null).get('delta_slot'), null);
  assert.match(otaPhase({state:'running', phase:'applying'}), /rebuilding/);
  const job = {delta_base_sha256:'ab', patch_size:125772, signed_key_id:1};
  assert.match(manifestText(job), /patch of 125772 bytes.*not yet verified/);
  assert.match(manifestText({...job, manifest_accepted:true}), /, verified by the station/);
});

test('a campaign step keeps the options of the update window', async () => {
  const {otaCampaignPath, campaignText, campaignStepText} = await import('./radioOta.js');
  assert.equal(otaCampaignPath('/radio-ota/A', {expected_version:'new', serve_from:'flgstf'}), '/radio-ota/A/campaign?expected_version=new&serve_from=FLGSTF');
  assert.equal(otaCampaignPath('/radio-ota/A', {expected_version:'old', allow_older:true}), '/radio-ota/A/campaign?expected_version=old&allow_older=true');
  assert.match(campaignStepText({target:'C', expected_version:'new', state:'running', served_by:'B', options:{}}), /sent by B/);
  const steps = [{target:'A', expected_version:'new', state:'succeeded', options:{delta_base:'ab'}}, {target:'B', expected_version:'new', state:'failed', error:'no reply', options:{serve_from:'A'}}];
  assert.equal(campaignText({state:'stopped', steps}), 'stopped, 1 of 2 updated');
  assert.equal(campaignStepText(steps[0]), 'A: new (patch), done');
  assert.equal(campaignStepText(steps[1]), 'B: new (complete image, sent by A), failed: no reply');
});

test('the shared transfer names each station and why one left', async () => {
  const {campaignGroupText} = await import('./radioOta.js');
  const members = [{target:'A', written:200}, {target:'B', written:50, error:'no reply'}];
  assert.equal(campaignGroupText({state:'done', total:200, members}), 'Image sent once to A 100 %, B 25 % (left: no reply)');
  assert.equal(campaignGroupText({state:'failed', total:200, members:[members[0]], error:'port busy'}), 'Shared transfer not completed: A 100 %. port busy');
});
