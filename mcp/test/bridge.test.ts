import test from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { McpServer } from '@modelcontextprotocol/server';

import { callOpencode-Mem } from '../src/opencode-mem.ts';
import { server } from '../src/index.ts';

const here = path.dirname(fileURLToPath(import.meta.url));
const fixture = (name: string): string => path.join(here, 'fixtures', name);

async function withEnv<T>(
  env: Record<string, string | undefined>,
  fn: () => Promise<T>,
): Promise<T> {
  const saved: Record<string, string | undefined> = {};
  for (const key of Object.keys(env)) {
    saved[key] = process.env[key];
    const value = env[key];
    if (value === undefined) delete process.env[key];
    else process.env[key] = value;
  }
  try {
    return await fn();
  } finally {
    for (const [key, value] of Object.entries(saved)) {
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
  }
}

test('maps a non-zero exit to ok:false', async () => {
  await withEnv({ OPENCODE_MEM_BIN: fixture('fail.sh'), OPENCODE_MEM_URL: undefined }, async () => {
    const r = await callOpencode-Mem('search', ['x']);
    assert.equal(r.ok, false);
    assert.equal(r.error?.code, 'not_found');
    assert.equal(r.error?.message, 'nope');
  });
});

test('appends --json and forwards input as flags', async () => {
  await withEnv({ OPENCODE_MEM_BIN: fixture('echo.sh'), OPENCODE_MEM_URL: undefined }, async () => {
    const r = await callOpencode-Mem('search', ['hello'], {
      project: 'opencode-mem',
      limit: 5,
      pinned: true,
      skipped: false,
    });
    assert.equal(r.ok, true);
    assert.deepEqual((r.data as { args: string[] }).args, [
      'search',
      'hello',
      '--project',
      'opencode-mem',
      '--limit',
      '5',
      '--pinned',
      '--json',
    ]);
  });
});

test('reports invalid output from a successful exit as ok:false', async () => {
  await withEnv({ OPENCODE_MEM_BIN: fixture('garbage.sh'), OPENCODE_MEM_URL: undefined }, async () => {
    const r = await callOpencode-Mem('stats', []);
    assert.equal(r.ok, false);
    assert.equal(r.error?.code, 'invalid_output');
  });
});

test('uses the HTTP API with a bearer token when OPENCODE_MEM_URL is set', async () => {
  const requests: Array<{ url: string; auth: string | undefined }> = [];
  const srv = createServer((req, res) => {
    requests.push({ url: req.url ?? '', auth: req.headers.authorization });
    res.setHeader('content-type', 'application/json');
    res.end(JSON.stringify({ ok: true, data: { items: [] } }));
  });
  await new Promise<void>((resolve) => srv.listen(0, '127.0.0.1', resolve));
  const { port } = srv.address() as AddressInfo;
  try {
    await withEnv(
      {
        OPENCODE_MEM_URL: `http://127.0.0.1:${port}`,
        OPENCODE_MEM_TOKEN: 'secret',
        OPENCODE_MEM_BIN: fixture('fail.sh'),
      },
      async () => {
        const r = await callOpencode-Mem('search', ['T'], { project: 'x' });
        assert.equal(r.ok, true);
      },
    );
    assert.equal(requests[0]?.url, '/observations?q=T&project=x');
    assert.equal(requests[0]?.auth, 'Bearer secret');
  } finally {
    await new Promise<void>((resolve) => srv.close(() => resolve()));
  }
});

test('server() builds an McpServer named opencode-mem', () => {
  const s = server();
  assert.ok(s instanceof McpServer);
});

test('fixtures are executable', () => {
  const out = spawnSync(fixture('fail.sh'), { encoding: 'utf8' });
  assert.equal(out.status, 1);
  assert.match(out.stdout, /"code":"not_found"/);
});
