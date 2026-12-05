import test from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { existsSync, mkdtempSync, readFileSync, rmSync, symlinkSync } from 'node:fs';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { tmpdir } from 'node:os';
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

test('session end builds the HTTP path from the session input', async () => {
  const requests: string[] = [];
  const srv = createServer((req, res) => {
    requests.push(req.url ?? '');
    res.setHeader('content-type', 'application/json');
    res.end(JSON.stringify({ ok: true, data: {} }));
  });
  await new Promise<void>((resolve) => srv.listen(0, '127.0.0.1', resolve));
  const { port } = srv.address() as AddressInfo;
  try {
    await withEnv(
      { OPENCODE_MEM_URL: `http://127.0.0.1:${port}`, OPENCODE_MEM_TOKEN: 'secret' },
      async () => {
        const r = await callOpencode-Mem('session', ['end'], { session: 's1' });
        assert.equal(r.ok, true);
      },
    );
    assert.equal(requests[0], '/sessions/s1/end');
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

test('the npm bin starts the server when invoked through a symlink', async () => {
  const dist = path.join(here, '..', 'dist', 'src', 'index.js');
  assert.ok(existsSync(dist), `built entry missing: ${dist} (run npm run build)`);
  assert.equal(
    readFileSync(dist, 'utf8').split('\n')[0],
    '#!/usr/bin/env node',
    'the bin entry needs a node shebang',
  );

  const dir = mkdtempSync(path.join(tmpdir(), 'opencode-mem-mcp-bin-'));
  const link = path.join(dir, 'opencode-mem-mcp');
  symlinkSync(dist, link);

  const child = spawn(process.execPath, [link], { stdio: ['pipe', 'pipe', 'pipe'] });
  try {
    const line = await new Promise<string>((resolve, reject) => {
      const timer = setTimeout(
        () => reject(new Error('no MCP response from the bin within 5s')),
        5000,
      );
      let out = '';
      child.stdout.setEncoding('utf8');
      child.stdout.on('data', (chunk: string) => {
        out += chunk;
        const newline = out.indexOf('\n');
        if (newline >= 0) {
          clearTimeout(timer);
          resolve(out.slice(0, newline));
        }
      });
      child.on('exit', () => {
        clearTimeout(timer);
        reject(new Error(`bin exited without responding; stdout: ${JSON.stringify(out)}`));
      });
      child.stdin.write(
        `${JSON.stringify({
          jsonrpc: '2.0',
          id: 1,
          method: 'initialize',
          params: {
            protocolVersion: '2025-06-18',
            capabilities: {},
            clientInfo: { name: 'test', version: '0' },
          },
        })}\n`,
      );
    });

    const response = JSON.parse(line) as { result?: { serverInfo?: { name?: string } } };
    assert.equal(response.result?.serverInfo?.name, 'opencode-mem');
  } finally {
    child.kill();
    rmSync(dir, { recursive: true, force: true });
  }
});
