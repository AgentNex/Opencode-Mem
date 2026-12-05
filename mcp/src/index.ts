#!/usr/bin/env node
import { McpServer } from '@modelcontextprotocol/server';
import { StdioServerTransport } from '@modelcontextprotocol/server/stdio';
import { realpathSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

import { registerTools } from './tools.ts';

/** Builds the Opencode-Mem MCP server. */
export function server(): McpServer {
  const s = new McpServer({ name: 'opencode-mem', version: '1.0.0' });
  registerTools(s);
  return s;
}

/**
 * True when this module is the process entrypoint. Both paths are resolved
 * because npm runs bins through a symlink: process.argv[1] is the link while
 * import.meta.url already points at the real file.
 */
function isEntrypoint(): boolean {
  const entry = process.argv[1];
  if (entry === undefined) return false;
  try {
    return realpathSync(entry) === realpathSync(fileURLToPath(import.meta.url));
  } catch {
    return false;
  }
}

async function main(): Promise<void> {
  const transport = new StdioServerTransport();
  await server().connect(transport);
}

if (isEntrypoint()) {
  main().catch((err: unknown) => {
    console.error(err);
    process.exitCode = 1;
  });
}
