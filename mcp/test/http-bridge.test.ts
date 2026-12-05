import test from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import type { IncomingMessage, ServerResponse } from 'node:http';
import type { AddressInfo } from 'node:net';

import { callOpencode-Mem } from '../src/opencode-mem.ts';

interface RecordedRequest {
  method: string;
  path: string;
  auth: string | undefined;
  contentType: string | undefined;
  body: string;
}

interface FakeServer {
  url: string;
  requests: RecordedRequest[];
  close: () => Promise<void>;
}

/** Starts a local HTTP server that records requests and answers with an envelope. */
async function startFakeServer(
  respond: (req: RecordedRequest) => { status?: number; body: unknown } = () => ({
    body: { ok: true, data: { items: [] } },
  }),
): Promise<FakeServer> {
  const requests: RecordedRequest[] = [];

  const handler = (req: IncomingMessage, res: ServerResponse): void => {
    let body = '';
    req.setEncoding('utf8');
    req.on('data', (chunk: string) => {
      body += chunk;
    });
    req.on('end', () => {
      const recorded: RecordedRequest = {
        method: req.method ?? '',
        path: req.url ?? '',
        auth: req.headers.authorization,
        contentType: req.headers['content-type'],
        body,
      };
      requests.push(recorded);
      const { status = 200, body: payload } = respond(recorded);
      res.statusCode = status;
      res.setHeader('content-type', 'application/json');
      res.end(typeof payload === 'string' ? payload : JSON.stringify(payload));
    });
  };

  const srv = createServer(handler);
  await new Promise<void>((resolve) => srv.listen(0, '127.0.0.1', resolve));
  const { port } = srv.address() as AddressInfo;

  return {
    url: `http://127.0.0.1:${port}`,
    requests,
    close: () => new Promise<void>((resolve) => srv.close(() => resolve())),
  };
}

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

test('uses HTTP when OPENCODE_MEM_URL is set', async () => {
  const srv = await startFakeServer();
  try {
    await withEnv({ OPENCODE_MEM_URL: srv.url, OPENCODE_MEM_TOKEN: 't' }, async () => {
      const r = await callOpencode-Mem('search', ['T'], { project: 'x' });
      assert.equal(r.ok, true);
    });
    assert.equal(srv.requests[0]?.path, '/observations?q=T&project=x');
    assert.equal(srv.requests[0]?.auth, 'Bearer t');
  } finally {
    await srv.close();
  }
});

test('omits the bearer header when OPENCODE_MEM_TOKEN is unset', async () => {
  const srv = await startFakeServer();
  try {
    await withEnv({ OPENCODE_MEM_URL: srv.url, OPENCODE_MEM_TOKEN: undefined }, async () => {
      await callOpencode-Mem('projects', []);
    });
    assert.equal(srv.requests[0]?.path, '/projects');
    assert.equal(srv.requests[0]?.auth, undefined);
  } finally {
    await srv.close();
  }
});

test('stats forwards the project as a query parameter', async () => {
  const srv = await startFakeServer();
  try {
    await withEnv({ OPENCODE_MEM_URL: srv.url, OPENCODE_MEM_TOKEN: 't' }, async () => {
      const r = await callOpencode-Mem('stats', [], { project: 'x' });
      assert.equal(r.ok, true);
    });
    assert.equal(srv.requests[0]?.path, '/stats?project=x');
  } finally {
    await srv.close();
  }
});

test('stats without a project has no query string', async () => {
  const srv = await startFakeServer();
  try {
    await withEnv({ OPENCODE_MEM_URL: srv.url, OPENCODE_MEM_TOKEN: 't' }, async () => {
      await callOpencode-Mem('stats', [], {});
    });
    assert.equal(srv.requests[0]?.path, '/stats');
  } finally {
    await srv.close();
  }
});

test('suggest-topic-key maps to GET /suggest-topic-key with type and title', async () => {
  const srv = await startFakeServer();
  try {
    await withEnv({ OPENCODE_MEM_URL: srv.url, OPENCODE_MEM_TOKEN: 't' }, async () => {
      const r = await callOpencode-Mem('suggest-topic-key', [], {
        type: 'decision',
        title: 'Pick a database',
      });
      assert.equal(r.ok, true);
    });
    const request = srv.requests[0];
    assert.equal(request?.method, 'GET');
    const url = new URL(request?.path ?? '', 'http://fake');
    assert.equal(url.pathname, '/suggest-topic-key');
    assert.equal(url.searchParams.get('type'), 'decision');
    assert.equal(url.searchParams.get('title'), 'Pick a database');
  } finally {
    await srv.close();
  }
});

test('prompt search forwards the query, project and limit', async () => {
  const srv = await startFakeServer();
  try {
    await withEnv({ OPENCODE_MEM_URL: srv.url, OPENCODE_MEM_TOKEN: 't' }, async () => {
      await callOpencode-Mem('prompt', ['search', 'hooks'], { project: 'x', limit: 5 });
    });
    assert.equal(srv.requests[0]?.path, '/prompts?q=hooks&project=x&limit=5');
  } finally {
    await srv.close();
  }
});

test('save posts the input as a JSON body', async () => {
  const srv = await startFakeServer();
  try {
    await withEnv({ OPENCODE_MEM_URL: srv.url, OPENCODE_MEM_TOKEN: 't' }, async () => {
      await callOpencode-Mem('save', [], { title: 'T', type: 'decision', content: 'C' });
    });
    const request = srv.requests[0];
    assert.equal(request?.method, 'POST');
    assert.equal(request?.path, '/observations');
    assert.equal(request?.contentType, 'application/json');
    assert.deepEqual(JSON.parse(request?.body ?? ''), {
      title: 'T',
      type: 'decision',
      content: 'C',
    });
  } finally {
    await srv.close();
  }
});

test('returns the backend error envelope unchanged', async () => {
  const srv = await startFakeServer(() => ({
    status: 404,
    body: { ok: false, error: { code: 'not_found', message: 'nope' } },
  }));
  try {
    await withEnv({ OPENCODE_MEM_URL: srv.url, OPENCODE_MEM_TOKEN: 't' }, async () => {
      const r = await callOpencode-Mem('get', ['42']);
      assert.equal(r.ok, false);
      assert.equal(r.error?.code, 'not_found');
      assert.equal(r.error?.message, 'nope');
    });
    assert.equal(srv.requests[0]?.path, '/observations/42');
  } finally {
    await srv.close();
  }
});

test('maps a non-envelope response to an http_error', async () => {
  const srv = await startFakeServer(() => ({ status: 500, body: 'boom' }));
  try {
    await withEnv({ OPENCODE_MEM_URL: srv.url, OPENCODE_MEM_TOKEN: 't' }, async () => {
      const r = await callOpencode-Mem('projects', []);
      assert.equal(r.ok, false);
      assert.equal(r.error?.code, 'http_error');
      assert.match(r.error?.message ?? '', /HTTP 500/);
    });
  } finally {
    await srv.close();
  }
});

test('rejects a command with no HTTP route without a request', async () => {
  const srv = await startFakeServer();
  try {
    await withEnv({ OPENCODE_MEM_URL: srv.url, OPENCODE_MEM_TOKEN: 't' }, async () => {
      const r = await callOpencode-Mem('no-such-command', []);
      assert.equal(r.ok, false);
      assert.equal(r.error?.code, 'unsupported_command');
    });
    assert.equal(srv.requests.length, 0);
  } finally {
    await srv.close();
  }
});
