import { chromium } from 'playwright';
import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';

const base = process.env.GW_TEST_BASE || 'http://127.0.0.1:5187';
const browser = await chromium.launch({headless:true, executablePath:'/usr/bin/chromium', args:['--no-sandbox']});
const errors = [];
const sent = [];
const now = Date.now();
const rows = Array.from({length:35}, (_, i) => ({id:i+1, direction:'in', from_call:'W1ABC', to_call:'NET', thread_kind:'tactical', thread_key:'NET', text:`Message ${i+1}: this is a received group message.`, received_at:new Date(now+i*1000).toISOString(), status:'received', source:'rf', unread:false}));
rows.push({...rows.at(-1), id:36, text:'(2/2) Last message stays visible', received_at:new Date(now+36000).toISOString()});

try {
  await mkdir('scratch/message-thread', {recursive:true});
  for (const [name, width, height] of [['desktop',1150,850], ['mobile',390,844]]) {
    for (const kind of ['tactical', 'dm']) {
      const page = await browser.newPage({viewport:{width,height}});
      page.on('pageerror', e => errors.push(e.message));
      await page.route(url => url.pathname.startsWith('/api/'), async route => {
        const path = new URL(route.request().url()).pathname;
        let data = {};
        if (path === '/api/messages') data = {changes:rows.map(message=>({message}))};
        else if (path === '/api/messages/preferences') data = {max_message_text_override:0};
        else if (path === '/api/channels') data = [{id:1,name:'LoRa',mode:'aprs'}];
        else if (path.endsWith('/participants')) data = {participants:[]};
        else if (path.includes('/remote-command')) data = [];
        else if (path === '/api/test-send') sent.push(route.request().postDataJSON());
        await route.fulfill({json:data});
      });
      await page.goto(`${base}/tests/message-thread.html?kind=${kind}`);
      const last = page.getByTestId('message-bubble').last();
      await last.waitFor();
      await page.waitForTimeout(500);
      const assertVisible = async () => {
        const bounds = await page.evaluate(() => {
          const bubble = [...document.querySelectorAll('[data-testid="message-bubble"]')].at(-1).getBoundingClientRect();
          const compose = document.querySelector('[data-testid="compose-bar"]').getBoundingClientRect();
          const scroll = document.querySelector('[data-scroll-viewport]').getBoundingClientRect();
          return {bubbleBottom:bubble.bottom, bubbleTop:bubble.top, composeTop:compose.top, composeBottom:compose.bottom, scrollBottom:scroll.bottom, width:document.documentElement.scrollWidth};
        });
        assert.ok(bounds.bubbleBottom <= bounds.composeTop + 1, JSON.stringify(bounds));
        assert.ok(bounds.bubbleTop >= 0, JSON.stringify(bounds));
        assert.ok(bounds.scrollBottom <= bounds.composeTop + 1, JSON.stringify(bounds));
        assert.ok(bounds.composeBottom <= height + 1, JSON.stringify(bounds));
        assert.ok(bounds.width <= width);
      };
      await assertVisible();
      const input = page.getByTestId('compose-textarea');
      await input.fill('First line\nSecond line\nThird line');
      await page.waitForTimeout(200);
      await assertVisible();
      if (kind === 'tactical') {
        await page.getByRole('button', {name:'Dismiss broadcast notice'}).click();
        await page.waitForTimeout(150);
        await assertVisible();
      }
      await page.getByTestId('compose-send').click();
      await page.waitForTimeout(200);
      assert.equal(sent.at(-1).text, 'First line Second line Third line');
      const start = sent.length;
      await input.fill('x'.repeat(100));
      await page.getByTestId('compose-send').click();
      await page.waitForTimeout(200);
      assert.deepEqual(sent.slice(start).map(m => m.text), ['(1/2) '+ 'x'.repeat(61), '(2/2) '+ 'x'.repeat(39)]);
      await input.fill('x'.repeat(184));
      assert.equal(await page.getByTestId('compose-send').isDisabled(), true);
      await page.screenshot({path:`scratch/message-thread/${name}-${kind}.png`, fullPage:true});
      await page.close();
    }
  }
  assert.deepEqual(errors, []);
  console.log('Desktop/mobile tactical and DM: latest bubble visible, composer growth, banner dismissal, multiline normalization, multipart sends and length guard passed.');
} finally {
  await browser.close();
}
