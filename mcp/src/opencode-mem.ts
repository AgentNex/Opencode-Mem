import { spawn } from 'node:child_process';

/** Error payload from the CLI/HTTP JSON envelope. */
export interface Opencode-MemError {
  code: string;
  message: string;
}

/** Parsed `{ok,data}` / `{ok,error}` envelope returned by the bridge. */
export interface Opencode-MemResult {
  ok: boolean;
  data?: unknown;
  error?: Opencode-MemError;
}

const DEFAULT_BIN = 'opencode-mem';

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

/**
 * Parses one JSON envelope. Returns undefined when the text is not a valid
 * envelope, so callers can distinguish "the tool said no" from "the tool
 * printed garbage".
 */
export function parseEnvelope(text: string): Opencode-MemResult | undefined {
  const trimmed = text.trim();
  if (trimmed === '') return undefined;

  let value: unknown;
  try {
    value = JSON.parse(trimmed);
  } catch {
    return undefined;
  }

  if (!isRecord(value) || typeof value.ok !== 'boolean') return undefined;

  if (value.ok) return { ok: true, data: value.data };

  const error = value.error;
  if (
    !isRecord(error) ||
    typeof error.code !== 'string' ||
    typeof error.message !== 'string'
  ) {
    return undefined;
  }
  return { ok: false, error: { code: error.code, message: error.message } };
}

/**
 * Builds the CLI argv for a command: `cmd`, the positional args, one
 * `--flag value` pair per input entry, and a trailing `--json`.
 *
 * Booleans become bare flags when true and are omitted when false. Arrays of
 * scalars repeat the flag. Nested objects (and arrays of objects) cannot be
 * expressed as flags, so they are sent as a JSON document on stdin.
 */
export function buildInvocation(
  cmd: string,
  args: string[],
  input?: unknown,
): { args: string[]; stdin?: string } {
  const argv = [cmd, ...args];
  const stdin: Record<string, unknown> = {};

  if (isRecord(input)) {
    for (const [key, value] of Object.entries(input)) {
      if (value === undefined || value === null || value === false) continue;

      const flag = `--${key.replace(/_/g, '-')}`;

      if (value === true) {
        argv.push(flag);
      } else if (Array.isArray(value)) {
        if (value.some(isRecord)) {
          stdin[key] = value;
        } else {
          for (const item of value) argv.push(flag, String(item));
        }
      } else if (isRecord(value)) {
        stdin[key] = value;
      } else {
        argv.push(flag, String(value));
      }
    }
  }

  argv.push('--json');

  return {
    args: argv,
    stdin: Object.keys(stdin).length > 0 ? JSON.stringify(stdin) : undefined,
  };
}

function callCli(cmd: string, args: string[], input?: unknown): Promise<Opencode-MemResult> {
  const { args: argv, stdin } = buildInvocation(cmd, args, input);
  const bin = process.env.OPENCODE_MEM_BIN || DEFAULT_BIN;

  return new Promise((resolve) => {
    const child = spawn(bin, argv, { stdio: ['pipe', 'pipe', 'pipe'] });
    let stdout = '';
    let stderr = '';

    // The child can exit before reading stdin (a failing command that prints
    // its error envelope and quits). The exit code and output already carry
    // the outcome, so a broken pipe on the write is not an error here.
    child.stdin.on('error', () => {});

    child.stdout.setEncoding('utf8');
    child.stderr.setEncoding('utf8');
    child.stdout.on('data', (chunk: string) => {
      stdout += chunk;
    });
    child.stderr.on('data', (chunk: string) => {
      stderr += chunk;
    });

    child.on('error', (err) => {
      resolve({
        ok: false,
        error: { code: 'spawn_error', message: `cannot run ${bin}: ${err.message}` },
      });
    });

    child.on('close', (code) => {
      const envelope = parseEnvelope(stdout);

      // A valid negative envelope wins even on a non-zero exit: it carries the
      // CLI's own error code. A positive envelope on a failed exit does not.
      if (envelope && (code === 0 || !envelope.ok)) {
        resolve(envelope);
        return;
      }
      if (envelope) {
        resolve({
          ok: false,
          error: {
            code: 'exit_error',
            message: stderr.trim() || `opencode-mem exited with code ${code}`,
          },
        });
        return;
      }
      if (code === 0) {
        resolve({
          ok: false,
          error: {
            code: 'invalid_output',
            message: `opencode-mem printed invalid JSON: ${stdout.trim()}`,
          },
        });
        return;
      }
      resolve({
        ok: false,
        error: {
          code: 'exit_error',
          message: stderr.trim() || `opencode-mem exited with code ${code}`,
        },
      });
    });

    child.stdin.end(stdin ?? '');
  });
}

interface HttpRoute {
  method: string;
  path: string;
  body?: unknown;
}

function appendQuery(params: URLSearchParams, input: unknown): void {
  if (!isRecord(input)) return;
  for (const [key, value] of Object.entries(input)) {
    if (value === undefined || value === null || value === false) continue;
    if (typeof value === 'object') continue;
    params.set(key, String(value));
  }
}

function pathSegment(value: string): string {
  return encodeURIComponent(value);
}

/** Maps a CLI command to the local HTTP API route (see the design spec). */
export function httpRouteFor(cmd: string, args: string[], input?: unknown): HttpRoute | undefined {
  const id = args[0];
  const item = pathSegment(id ?? '');

  switch (cmd) {
    case 'save':
      return { method: 'POST', path: '/observations', body: input };
    case 'search': {
      const params = new URLSearchParams();
      if (id !== undefined) params.set('q', id);
      appendQuery(params, input);
      const query = params.toString();
      return { method: 'GET', path: `/observations${query ? `?${query}` : ''}` };
    }
    case 'get':
      return { method: 'GET', path: `/observations/${item}` };
    case 'update':
      return { method: 'PATCH', path: `/observations/${item}`, body: input };
    case 'delete': {
      const hard = isRecord(input) && input.hard === true;
      return { method: 'DELETE', path: `/observations/${item}${hard ? '?hard=true' : ''}` };
    }
    case 'pin':
      return { method: 'POST', path: `/observations/${item}/pin` };
    case 'unpin':
      return { method: 'POST', path: `/observations/${item}/unpin` };
    case 'context': {
      const params = new URLSearchParams();
      appendQuery(params, input);
      const query = params.toString();
      return { method: 'GET', path: `/context${query ? `?${query}` : ''}` };
    }
    case 'timeline':
      return { method: 'GET', path: `/timeline/${item}` };
    case 'projects':
      return { method: 'GET', path: '/projects' };
    case 'stats': {
      const params = new URLSearchParams();
      appendQuery(params, input);
      const query = params.toString();
      return { method: 'GET', path: `/stats${query ? `?${query}` : ''}` };
    }
    case 'suggest-topic-key': {
      const params = new URLSearchParams();
      appendQuery(params, input);
      const query = params.toString();
      return { method: 'GET', path: `/suggest-topic-key${query ? `?${query}` : ''}` };
    }
    case 'doctor':
      return { method: 'GET', path: '/doctor' };
    case 'judge':
    case 'compare':
      return { method: 'POST', path: '/relations', body: input };
    case 'prompt': {
      if (id === 'save') return { method: 'POST', path: '/prompts', body: input };
      const params = new URLSearchParams();
      if (args[1] !== undefined) params.set('q', args[1]);
      appendQuery(params, input);
      const query = params.toString();
      return { method: 'GET', path: `/prompts${query ? `?${query}` : ''}` };
    }
    case 'session': {
      const sessionId = isRecord(input)
        ? typeof input.session === 'string'
          ? input.session
          : typeof input.session_id === 'string'
            ? input.session_id
            : ''
        : '';
      if (id === 'start') return { method: 'POST', path: '/sessions', body: input };
      if (id === 'end') {
        return {
          method: 'POST',
          path: `/sessions/${pathSegment(sessionId)}/end`,
          body: input,
        };
      }
      if (id === 'summary') {
        return {
          method: 'POST',
          path: `/sessions/${pathSegment(sessionId)}/summary`,
          body: input,
        };
      }
      return undefined;
    }
    default:
      return undefined;
  }
}

async function callHttp(cmd: string, args: string[], input?: unknown): Promise<Opencode-MemResult> {
  const base = (process.env.OPENCODE_MEM_URL ?? '').replace(/\/+$/, '');
  const route = httpRouteFor(cmd, args, input);
  if (route === undefined) {
    return {
      ok: false,
      error: { code: 'unsupported_command', message: `no HTTP route for "${cmd}"` },
    };
  }

  const headers: Record<string, string> = { accept: 'application/json' };
  const token = process.env.OPENCODE_MEM_TOKEN;
  if (token) headers.authorization = `Bearer ${token}`;

  const init: RequestInit = { method: route.method, headers };
  if (route.body !== undefined) {
    headers['content-type'] = 'application/json';
    init.body = JSON.stringify(route.body);
  }

  try {
    const response = await fetch(`${base}${route.path}`, init);
    const text = await response.text();
    const envelope = parseEnvelope(text);
    if (envelope) return envelope;
    return {
      ok: false,
      error: {
        code: 'http_error',
        message: `HTTP ${response.status}: ${text.trim() || response.statusText}`,
      },
    };
  } catch (err) {
    return {
      ok: false,
      error: { code: 'http_error', message: err instanceof Error ? err.message : String(err) },
    };
  }
}

/**
 * Calls the Opencode-Mem backend: the CLI via OPENCODE_MEM_BIN (default `opencode-mem`) with
 * `--json`, or the HTTP API when OPENCODE_MEM_URL is set.
 */
export async function callOpencode-Mem(
  cmd: string,
  args: string[],
  input?: unknown,
): Promise<Opencode-MemResult> {
  if (process.env.OPENCODE_MEM_URL) return callHttp(cmd, args, input);
  return callCli(cmd, args, input);
}
