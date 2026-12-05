import assert from 'node:assert/strict';
import test from 'node:test';

import { assetName, detectArch, detectOS, detectTarget, releaseTag } from '../lib/platform.js';

test('detects Termux from PREFIX', () => {
  assert.equal(detectOS({ PREFIX: '/data/data/com.termux/files/usr' }, 'linux'), 'android');
});

test('detects Termux from ANDROID_ROOT', () => {
  assert.equal(detectOS({ ANDROID_ROOT: '/system' }, 'linux'), 'android');
});

test('plain Linux is not Android', () => {
  assert.equal(detectOS({ PREFIX: '/usr' }, 'linux'), 'linux');
});

test('Node on Termux reports platform android', () => {
  assert.equal(detectOS({}, 'android'), 'android');
});

test('macOS and unsupported platforms', () => {
  assert.equal(detectOS({}, 'darwin'), 'darwin');
  assert.equal(detectOS({}, 'win32'), null);
});

test('maps Go architectures', () => {
  assert.equal(detectArch('arm64'), 'arm64');
  assert.equal(detectArch('x64'), 'amd64');
  assert.equal(detectArch('ia32'), null);
});

test('asset names match the release workflow', () => {
  assert.equal(assetName('android', 'arm64'), 'opencode-mem_android_arm64.tar.gz');
  assert.equal(assetName('linux', 'amd64'), 'opencode-mem_linux_amd64.tar.gz');
});

test('detectTarget prefers the Termux android asset', () => {
  const t = detectTarget({ env: { PREFIX: '/data/data/com.termux/files/usr' }, platform: 'linux', arch: 'arm64' });
  assert.deepEqual(t, { os: 'android', arch: 'arm64', asset: 'opencode-mem_android_arm64.tar.gz' });
});

test('detectTarget rejects unsupported targets', () => {
  assert.throws(() => detectTarget({ env: {}, platform: 'win32', arch: 'x64' }), /unsupported platform/);
  assert.throws(() => detectTarget({ env: {}, platform: 'linux', arch: 'ia32' }), /unsupported architecture/);
});

test('releaseTag normalizes a v prefix', () => {
  assert.equal(releaseTag('1.0.1'), 'v1.0.1');
  assert.equal(releaseTag('1.0.1', 'v1.0.0'), 'v1.0.0');
  assert.equal(releaseTag('1.0.1', '2.0.0'), 'v2.0.0');
});
