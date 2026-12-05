// Parse a checksums.txt of the form "<sha256>  <file>".
export function parseChecksums(text) {
  const out = new Map();
  for (const line of String(text).split(/\r?\n/)) {
    const match = /^([0-9a-f]{64})\s+\*?(.+)$/i.exec(line.trim());
    if (match) out.set(match[2].trim(), match[1].toLowerCase());
  }
  return out;
}

export function verifyChecksum(actualHex, expectedHex) {
  if (!expectedHex) return { ok: false, reason: 'no expected checksum' };
  const a = String(actualHex).toLowerCase();
  const e = String(expectedHex).toLowerCase();
  if (a.length !== e.length) return { ok: false, reason: 'checksum length mismatch' };
  let diff = 0;
  for (let i = 0; i < a.length; i++) diff |= a.charCodeAt(i) ^ e.charCodeAt(i);
  return diff === 0 ? { ok: true } : { ok: false, reason: 'checksum mismatch' };
}
