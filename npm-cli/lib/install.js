import crypto from 'node:crypto';
import fs from 'node:fs';
import https from 'node:https';
import os from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';

import { parseChecksums, verifyChecksum } from './checksums.js';
import { binaryPath } from './paths.js';
import { detectTarget, releaseTag } from './platform.js';

const REPO = 'AgentNex/Opencode-Mem';

export function packageVersion() {
  return JSON.parse(fs.readFileSync(new URL('../package.json', import.meta.url), 'utf8')).version;
}

function download(url, dest, redirects = 5) {
  return new Promise((resolve, reject) => {
    https
      .get(url, { headers: { 'user-agent': 'opencode-mem-npm-wrapper' } }, (res) => {
        if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
          res.resume();
          if (redirects <= 0) return reject(new Error(`too many redirects for ${url}`));
          return resolve(download(new URL(res.headers.location, url).toString(), dest, redirects - 1));
        }
        if (res.statusCode !== 200) {
          res.resume();
          return reject(new Error(`HTTP ${res.statusCode} for ${url}`));
        }
        const out = fs.createWriteStream(dest);
        res.pipe(out);
        out.on('finish', () => out.close(resolve));
        out.on('error', reject);
        res.on('error', reject);
      })
      .on('error', reject);
  });
}

function sha256File(file) {
  return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex');
}

// Downloads the release binary for this platform into the per-version cache.
// Returns the binary path. Respects OPENCODE_MEM_BIN (skip) and
// OPENCODE_MEM_SKIP_DOWNLOAD, OPENCODE_MEM_VERSION and OPENCODE_MEM_CACHE_DIR.
export async function ensureBinary({ version = packageVersion(), env = process.env, log = console.error } = {}) {
  if (env.OPENCODE_MEM_BIN) return env.OPENCODE_MEM_BIN;
  if (env.OPENCODE_MEM_SKIP_DOWNLOAD) {
    throw new Error('OPENCODE_MEM_SKIP_DOWNLOAD is set and no OPENCODE_MEM_BIN was provided');
  }

  const target = detectTarget({ env });
  const tag = releaseTag(version, env.OPENCODE_MEM_VERSION);
  const dest = binaryPath(version, env);
  if (fs.existsSync(dest)) return dest;

  const base = `https://github.com/${REPO}/releases/download/${tag}`;
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'opencode-mem-npm-'));
  try {
    log(`opencode-mem: downloading ${target.asset} (${tag})`);
    const tarball = path.join(tmp, target.asset);
    await download(`${base}/${target.asset}`, tarball);
    const sums = path.join(tmp, 'checksums.txt');
    await download(`${base}/checksums.txt`, sums);

    const expected = parseChecksums(fs.readFileSync(sums, 'utf8')).get(target.asset);
    const verdict = verifyChecksum(sha256File(tarball), expected);
    if (!verdict.ok) throw new Error(`checksum verification failed for ${target.asset}: ${verdict.reason}`);

    const extracted = spawnSync('tar', ['-xzf', tarball, '-C', tmp], { stdio: 'inherit' });
    if (extracted.error) throw new Error(`tar is required to unpack the release: ${extracted.error.message}`);
    if (extracted.status !== 0) throw new Error('failed to unpack the release tarball');

    const binary = path.join(tmp, 'opencode-mem');
    if (!fs.existsSync(binary)) throw new Error('release tarball did not contain an opencode-mem binary');

    fs.mkdirSync(path.dirname(dest), { recursive: true });
    fs.copyFileSync(binary, dest);
    fs.chmodSync(dest, 0o755);
    return dest;
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
}
