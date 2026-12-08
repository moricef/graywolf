import test from 'node:test';
import assert from 'node:assert/strict';
import { normalizeMessageText, splitMessageText, formatMessagePart, parseMessagePart, messageTextLength } from './messageParts.js';

test('line endings become spaces without losing either line', () => {
  for (const ending of ['\n', '\r', '\r\n']) {
    assert.equal(normalizeMessageText(` First${ending}second `), 'First second');
  }
});

test('multipart frames stay inside 67 bytes without APRS ID delimiters', () => {
  for (const text of ['word '.repeat(30).trim(), 'a'.repeat(183), '\u00e9'.repeat(80), '\ud83d\ude42'.repeat(40)]) {
    const parts = splitMessageText(text, 61);
    for (let i = 0; i < parts.length; i++) {
      const frame = formatMessagePart(parts[i], i, parts.length);
      assert.ok(messageTextLength(frame) <= 67);
      assert.ok(!frame.includes('{'));
      assert.equal(parseMessagePart(frame).body, parts[i]);
      assert.ok(!frame.includes('\ufffd'));
    }
    assert.equal(parts.join('').replace(/\s/g, ''), text.replace(/\s/g, ''));
  }
});

test('fragment rendering also accepts saved legacy labels and multiline text', () => {
  assert.deepEqual(parseMessagePart('{1/2} First\nsecond'), {n:'1', total:'2', body:'First\nsecond'});
  assert.equal(parseMessagePart('ordinary message'), null);
});
