export function normalizeMessageText(text) {
  return (text || '').replace(/\r\n|[\r\n]/g, ' ').trim();
}

export function splitMessageText(body, maxLen) {
  const out = [];
  let rest = body;
  while (messageTextLength(rest) > maxLen) {
    let end = 0;
    let bytes = 0;
    for (const char of rest) {
      bytes += messageTextLength(char);
      if (bytes > maxLen) break;
      end += char.length;
    }
    if (end === 0) throw new RangeError('Message part cannot fit one character');
    let cut = -1;
    for (let i = end; i > 0; i--) {
      if (/\s/.test(rest[i])) { cut = i; break; }
    }
    if (cut === -1) cut = end;
    out.push(rest.slice(0, cut).replace(/\s+$/, ''));
    rest = rest.slice(cut).replace(/^\s+/, '');
  }
  if (rest.length > 0) out.push(rest);
  return out;
}

export function formatMessagePart(text, index, total) {
  // An opening brace is the APRS message-ID delimiter, not a text marker.
  return `(${index + 1}/${total}) ${text}`;
}

export function parseMessagePart(text) {
  const match = /^(?:\((\d+)\/(\d+)\)|\{(\d+)\/(\d+)\})\s*([\s\S]*)$/.exec(text || '');
  if (!match) return null;
  return { n: match[1] || match[3], total: match[2] || match[4], body: match[5] };
}
const encoder = new TextEncoder();

export function messageTextLength(text) {
  return encoder.encode(text).length;
}

