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

/** Verdicts an agent can reach about how two memories relate. */
const RELATIONS = [
  'related',
  'compatible',
  'scoped',
  'supersedes',
  'conflicts_with',
  'not_conflict',
] as const;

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

  server.registerTool(
    'mem_pin',
    {
      description: 'Pin a memory so it is always included in context.',
      inputSchema: z.object({
        id: z.number().int().positive().describe('Observation id'),
      }),
    },
    async ({ id }) => run('pin', [String(id)]),
  );

  server.registerTool(
    'mem_unpin',
    {
      description: 'Unpin a memory so it stops being forced into context.',
      inputSchema: z.object({
        id: z.number().int().positive().describe('Observation id'),
      }),
    },
    async ({ id }) => run('unpin', [String(id)]),
  );

  server.registerTool(
    'mem_save_prompt',
    {
      description:
        'Capture a user prompt for the current session, so it can be searched later with mem_search_prompts.',
      inputSchema: z.object({
        content: z.string().min(1).describe('The prompt text'),
        session_id: z.string().optional().describe('Session to attribute the prompt to'),
        project: z.string().optional().describe('Project name; resolved from the cwd when omitted'),
      }),
    },
    async ({ content, session_id, project }) =>
      run('prompt', ['save'], { content, session: session_id, project }),
  );

  server.registerTool(
    'mem_search_prompts',
    {
      description: 'Search captured user prompts by text, newest first.',
      inputSchema: z.object({
        query: z.string().optional().describe('Text to search for; omit to list recent prompts'),
        project: z.string().optional().describe('Only this project (global prompts still match)'),
        limit: z.number().int().positive().optional().describe('Maximum number of results'),
      }),
    },
    async ({ query, project, limit }) =>
      run('prompt', ['search', ...(query ? [query] : [])], { project, limit }),
  );

  server.registerTool(
    'mem_session_start',
    {
      description:
        'Start a new explicit session and return its id. Thread the id through later saves and calls to mem_session_end or mem_session_summary.',
      inputSchema: z.object({
        project: z.string().optional().describe('Project name; resolved from the cwd when omitted'),
        directory: z.string().optional().describe('Working directory for the session'),
      }),
    },
    async ({ project, directory }) => run('session', ['start'], { project, directory }),
  );

  server.registerTool(
    'mem_session_end',
    {
      description: 'Mark a session as finished.',
      inputSchema: z.object({
        session_id: z.string().min(1).describe('Session id returned by mem_session_start'),
      }),
    },
    async ({ session_id }) => run('session', ['end'], { session: session_id }),
  );

  server.registerTool(
    'mem_session_summary',
    {
      description: 'Store a summary for a session, typically when handing off or closing it.',
      inputSchema: z.object({
        session_id: z.string().min(1).describe('Session id returned by mem_session_start'),
        summary: z.string().min(1).describe('What happened, what is done and what comes next'),
      }),
    },
    async ({ session_id, summary }) => run('session', ['summary'], { session: session_id, summary }),
  );

  server.registerTool(
    'mem_stats',
    {
      description: 'Counts of saved memories by type, scope and project.',
      inputSchema: z.object({
        project: z.string().optional().describe('Limit the counts to this project'),
      }),
    },
    async ({ project }) => run('stats', [], { project }),
  );

  server.registerTool(
    'mem_list_projects',
    {
      description: 'List the projects that have saved memories.',
      inputSchema: z.object({}),
    },
    async () => run('projects', []),
  );

  server.registerTool(
    'mem_judge',
    {
      description:
        'Record a verdict you already reached about how two memories relate. Persists the relation; no model runs inside Opencode-Mem.',
      inputSchema: z.object({
        source_id: z.number().int().positive().describe('Observation the verdict starts from'),
        target_id: z.number().int().positive().describe('Observation the verdict is about'),
        relation: z.enum(RELATIONS).describe('How source relates to target'),
        confidence: z.number().min(0).max(1).optional().describe('Confidence from 0 to 1'),
      }),
    },
    async ({ source_id, target_id, relation, confidence }) =>
      run('judge', [], { source_id, target_id, relation, confidence }),
  );

  server.registerTool(
    'mem_compare',
    {
      description: 'Compare two memories and persist the verdict you reached about their relation.',
      inputSchema: z.object({
        source_id: z.number().int().positive().describe('First observation'),
        target_id: z.number().int().positive().describe('Second observation'),
        relation: z.enum(RELATIONS).describe('How the two observations relate'),
        confidence: z.number().min(0).max(1).optional().describe('Confidence from 0 to 1'),
      }),
    },
    async ({ source_id, target_id, relation, confidence }) =>
      run('compare', [], { source_id, target_id, relation, confidence }),
  );

  server.registerTool(
    'mem_suggest_topic_key',
    {
      description:
        'Suggest a stable topic key for a memory from its type and title, e.g. architecture/auth-model. Deterministic; use it before saving so later saves update the same topic.',
      inputSchema: z.object({
        type: z.enum(OBSERVATION_TYPES).describe('Kind of memory'),
        title: z.string().min(1).describe('Memory title to slug'),
      }),
    },
    async ({ type, title }) => run('suggest-topic-key', [], { type, title }),
  );

  server.registerTool(
    'mem_doctor',
    {
      description: 'Check the Opencode-Mem store: schema version, integrity, FTS index and orphans.',
      inputSchema: z.object({}),
    },
    async () => run('doctor', []),
  );
}
