import type { CallToolResult, McpServer } from '@modelcontextprotocol/server';
import { z } from 'zod/v4';

import { callOpencode-Mem } from './opencode-mem.ts';

const OBSERVATION_TYPES = [
  'bugfix',
  'decision',
  'architecture',
  'discovery',
  'pattern',
  'config',
  'preference',
  'policy',
] as const;

const SCOPES = ['project', 'personal', 'global'] as const;

function ok(data: unknown): CallToolResult {
  return { content: [{ type: 'text', text: JSON.stringify(data ?? null) }] };
}

function fail(error: unknown): CallToolResult {
  return {
    content: [{ type: 'text', text: JSON.stringify(error ?? { code: 'error', message: 'opencode-mem failed' }) }],
    isError: true,
  };
}

/** Runs a backend command and turns its envelope into an MCP tool result. */
async function run(cmd: string, args: string[], input?: unknown): Promise<CallToolResult> {
  const result = await callOpencode-Mem(cmd, args, input);
  if (result.ok) return ok(result.data);
  return fail(result.error);
}

/** Registers the batch 1 memory tools on an MCP server. */
export function registerTools(server: McpServer): void {
  server.registerTool(
    'mem_save',
    {
      description:
        'Save a durable memory (observation) in Opencode-Mem: a decision, fix, discovery, pattern, config or preference worth keeping across sessions. Group related conclusions into one observation instead of saving every event.',
      inputSchema: z.object({
        title: z.string().min(1).describe('Short, searchable summary of the memory'),
        type: z.enum(OBSERVATION_TYPES).describe('Kind of memory'),
        content: z.string().describe('The memory itself: what was done, why, where, and what was learned'),
        project: z.string().optional().describe('Project name; resolved from the cwd when omitted'),
        scope: z
          .enum(SCOPES)
          .optional()
          .describe('Visibility: project (default), personal, or global'),
        topic_key: z
          .string()
          .optional()
          .describe('Stable topic key (e.g. architecture/auth-model) so later saves update this memory'),
        session_id: z.string().optional().describe('Session to attribute the memory to'),
      }),
    },
    async ({ title, type, content, project, scope, topic_key, session_id }) =>
      run('save', [], { title, type, content, project, scope, topic_key, session: session_id }),
  );

  server.registerTool(
    'mem_search',
    {
      description:
        'Search saved memories by text. Results are ranked; filter by project, type or scope when you know them.',
      inputSchema: z.object({
        query: z.string().min(1).describe('Text to search for (substring match, any length)'),
        project: z.string().optional().describe('Only this project (global memories still match)'),
        type: z.enum(OBSERVATION_TYPES).optional().describe('Only memories of this kind'),
        scope: z.enum(SCOPES).optional().describe('Only this scope'),
        limit: z.number().int().positive().optional().describe('Maximum number of results'),
        all_scopes: z.boolean().optional().describe('Search every scope, including personal'),
      }),
    },
    async ({ query, project, type, scope, limit, all_scopes }) =>
      run('search', [query], { project, type, scope, limit, all_scopes }),
  );

  server.registerTool(
    'mem_context',
    {
      description:
        'Load the memories worth having in context now: pinned memories first, then the most recent ones for the project.',
      inputSchema: z.object({
        project: z.string().optional().describe('Project name; resolved from the cwd when omitted'),
        limit: z.number().int().positive().optional().describe('Maximum number of memories'),
      }),
    },
    async ({ project, limit }) => run('context', [], { project, limit }),
  );

  server.registerTool(
    'mem_get_observation',
    {
      description: 'Read one memory in full by id, with its versions and relations.',
      inputSchema: z.object({
        id: z.number().int().positive().describe('Observation id'),
      }),
    },
    async ({ id }) => run('get', [String(id)]),
  );

  server.registerTool(
    'mem_update',
    {
      description:
        'Update the title and/or content of a saved memory. The previous revision is kept as a version.',
      inputSchema: z.object({
        id: z.number().int().positive().describe('Observation id'),
        title: z.string().min(1).optional().describe('New title'),
        content: z.string().optional().describe('New content'),
      }),
    },
    async ({ id, title, content }) => run('update', [String(id)], { title, content }),
  );

  server.registerTool(
    'mem_delete',
    {
      description:
        'Delete a memory. Soft by default (it stops resolving but stays for sync); pass hard for permanent removal.',
      inputSchema: z.object({
        id: z.number().int().positive().describe('Observation id'),
        hard: z.boolean().optional().describe('Permanently remove the row instead of soft deleting'),
      }),
    },
    async ({ id, hard }) => run('delete', [String(id)], { hard }),
  );
}
