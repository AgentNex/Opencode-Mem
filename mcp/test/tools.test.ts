import test from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { InMemoryTransport } from '@modelcontextprotocol/server';
import type { CallToolResult, JSONRPCMessage } from '@modelcontextprotocol/server';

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

interface Harness {
  request(method: string, params?: Record<string, unknown>): Promise<unknown>;
  callTool(name: string, args: Record<string, unknown>): Promise<CallToolResult>;
  close(): Promise<void>;
}

/** Connects the real MCP server to an in-memory transport and speaks JSON-RPC to it. */
async function connect(): Promise<Harness> {
  const s = server();
  const [clientTransport, serverTransport] = InMemoryTransport.createLinkedPair();
  await s.connect(serverTransport);
  await clientTransport.start();

  const pending = new Map<
    number,
    { resolve: (value: unknown) => void; reject: (error: Error) => void }
  >();

  clientTransport.onmessage = (message: JSONRPCMessage) => {
    if (!('id' in message) || message.id === undefined) return;
    const waiter = pending.get(Number(message.id));
    if (!waiter) return;
    pending.delete(Number(message.id));
    if ('error' in message) waiter.reject(new Error(JSON.stringify(message.error)));
    else if ('result' in message) waiter.resolve(message.result);
  };

  let nextId = 0;
  const request = (method: string, params?: Record<string, unknown>): Promise<unknown> => {
    const id = ++nextId;
    return new Promise((resolve, reject) => {
      pending.set(id, { resolve, reject });
      clientTransport
        .send({ jsonrpc: '2.0', id, method, params } as JSONRPCMessage)
        .catch(reject);
    });
  };

  await request('initialize', {
    protocolVersion: '2025-06-18',
    capabilities: {},
    clientInfo: { name: 'test', version: '0' },
  });
  await clientTransport.send({ jsonrpc: '2.0', method: 'notifications/initialized' });

  return {
    request,
    async callTool(name, args) {
      return (await request('tools/call', { name, arguments: args })) as CallToolResult;
    },
    close: () => clientTransport.close(),
  };
}

async function withHarness<T>(
  env: Record<string, string | undefined>,
  fn: (h: Harness) => Promise<T>,
): Promise<T> {
  return withEnv(env, async () => {
    const h = await connect();
    try {
      return await fn(h);
    } finally {
      await h.close();
    }
  });
}

/** First text block of a tool result, or '' when there is none. */
function textOf(result: CallToolResult): string {
  const block = result.content[0];
  return block?.type === 'text' ? block.text : '';
}

/** Runs a tool against the echo fixture and returns the argv the bridge built. */
async function echoedArgs(
  tool: string,
  args: Record<string, unknown>,
): Promise<string[]> {
  return withHarness({ OPENCODE_MEM_BIN: fixture('echo.sh'), OPENCODE_MEM_URL: undefined }, async (h) => {
    const r = await h.callTool(tool, args);
    assert.notEqual(r.isError, true, JSON.stringify(r.content));
    return (JSON.parse(textOf(r) || '{}') as { args: string[] }).args;
  });
}

test('registers the batch 1 tools', async () => {
  await withHarness({ OPENCODE_MEM_BIN: fixture('echo.sh'), OPENCODE_MEM_URL: undefined }, async (h) => {
    const result = (await h.request('tools/list')) as { tools: Array<{ name: string }> };
    const names = result.tools.map((t) => t.name).sort();
    assert.deepEqual(names, [
      'mem_context',
      'mem_delete',
      'mem_get_observation',
      'mem_save',
      'mem_search',
      'mem_update',
    ]);
  });
});

test('mem_save rejects an empty title', async () => {
  await withHarness({ OPENCODE_MEM_BIN: fixture('echo.sh'), OPENCODE_MEM_URL: undefined }, async (h) => {
    const r = await h.callTool('mem_save', { title: '', type: 'bugfix', content: 'x' });
    assert.equal(r.isError, true);
  });
});

test('mem_save forwards the observation fields to opencode-mem save', async () => {
  const args = await echoedArgs('mem_save', {
    title: 'N+1 query',
    type: 'bugfix',
    content: 'batched the loads',
    project: 'opencode-mem',
    scope: 'global',
    topic_key: 'bugfix/n-plus-one',
  });
  assert.deepEqual(args, [
    'save',
    '--title',
    'N+1 query',
    '--type',
    'bugfix',
    '--content',
    'batched the loads',
    '--project',
    'opencode-mem',
    '--scope',
    'global',
    '--topic-key',
    'bugfix/n-plus-one',
    '--json',
  ]);
});

test('mem_search passes the query positionally and filters as flags', async () => {
  const args = await echoedArgs('mem_search', {
    query: 'auth',
    project: 'opencode-mem',
    type: 'bugfix',
    scope: 'project',
    limit: 5,
  });
  assert.deepEqual(args, [
    'search',
    'auth',
    '--project',
    'opencode-mem',
    '--type',
    'bugfix',
    '--scope',
    'project',
    '--limit',
    '5',
    '--json',
  ]);
});

test('mem_context forwards project and limit', async () => {
  const args = await echoedArgs('mem_context', { project: 'opencode-mem', limit: 3 });
  assert.deepEqual(args, ['context', '--project', 'opencode-mem', '--limit', '3', '--json']);
});

test('maps session_id and all_scopes to their CLI flags', async () => {
  assert.deepEqual(
    await echoedArgs('mem_save', { title: 't', type: 'decision', content: 'c', session_id: 's1' }),
    ['save', '--title', 't', '--type', 'decision', '--content', 'c', '--session', 's1', '--json'],
  );
  assert.deepEqual(
    await echoedArgs('mem_search', { query: 'q', all_scopes: true }),
    ['search', 'q', '--all-scopes', '--json'],
  );
});

test('mem_get_observation passes the id positionally', async () => {
  const args = await echoedArgs('mem_get_observation', { id: 42 });
  assert.deepEqual(args, ['get', '42', '--json']);
});

test('mem_update forwards the id and changed fields', async () => {
  const args = await echoedArgs('mem_update', { id: 7, title: 'new', content: 'body' });
  assert.deepEqual(args, ['update', '7', '--title', 'new', '--content', 'body', '--json']);
});

test('mem_delete is soft by default and hard when asked', async () => {
  assert.deepEqual(await echoedArgs('mem_delete', { id: 7 }), ['delete', '7', '--json']);
  assert.deepEqual(await echoedArgs('mem_delete', { id: 7, hard: true }), [
    'delete',
    '7',
    '--hard',
    '--json',
  ]);
});

test('a failing CLI call becomes an MCP error result', async () => {
  await withHarness({ OPENCODE_MEM_BIN: fixture('fail.sh'), OPENCODE_MEM_URL: undefined }, async (h) => {
    const r = await h.callTool('mem_search', { query: 'x' });
    assert.equal(r.isError, true);
    assert.match(textOf(r), /nope/);
  });
});
