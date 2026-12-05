import { McpServer } from '@modelcontextprotocol/server';
import { StdioServerTransport } from '@modelcontextprotocol/server/stdio';
import { pathToFileURL } from 'node:url';

/** Builds the Opencode-Mem MCP server. */
export function server(): McpServer {
  return new McpServer({ name: 'opencode-mem', version: '1.0.0' });
}

async function main(): Promise<void> {
  const transport = new StdioServerTransport();
  await server().connect(transport);
}

const entry = process.argv[1];
if (entry !== undefined && import.meta.url === pathToFileURL(entry).href) {
  main().catch((err: unknown) => {
    console.error(err);
    process.exitCode = 1;
  });
}
