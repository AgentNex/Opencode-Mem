import assert from 'node:assert/strict';
import test from 'node:test';

import { parseChecksums, verifyChecksum } from '../lib/checksums.js';

const HASH = 'a'.repeat(64);

test('parses checksums.txt lines', () => {
  const sums = parseChecksums(`${HASH}  opencode-mem_android_arm64.tar.gz\n${'b'.repeat(64)} *other.tar.gz\n`);
  assert.equal(sums.get('opencode-mem_android_arm64.tar.gz'), HASH);
  assert.equal(sums.get('other.tar.gz'), 'b'.repeat(64));
  assert.equal(sums.size, 2);
});

test('ignores malformed lines', () => {
  assert.equal(parseChecksums('not a checksum line\n').size, 0);
});

test('verifies a matching checksum', () => {
  assert.equal(verifyChecksum(HASH.toUpperCase(), HASH).ok, true);
});

test('rejects a mismatch or a missing expectation', () => {
  assert.equal(verifyChecksum('b'.repeat(64), HASH).ok, false);
  assert.equal(verifyChecksum(HASH, undefined).ok, false);
});
