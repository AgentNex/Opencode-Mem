// Copies the built MCP server into this package before publish, so
// @agentnex/opencode-mem ships both the CLI and the MCP server.
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const root = path.dirname(path.dirname(fileURLToPath(import.meta.url)));
const mcp = path.resolve(root, '..', 'mcp');
const source = path.join(mcp, 'dist', 'src');
const target = path.join(root, 'vendor', 'mcp');

if (!fs.existsSync(source)) {
  console.error('vendor-mcp: building the MCP server first');
  const built = spawnSync('npm', ['--prefix', mcp, 'run', 'build'], { stdio: 'inherit' });
  if (built.status !== 0) {
    console.error('vendor-mcp: MCP build failed (run "cd mcp && npm ci && npm run build")');
    process.exit(1);
  }
}

fs.rmSync(target, { recursive: true, force: true });
fs.mkdirSync(target, { recursive: true });
fs.cpSync(source, target, { recursive: true });
console.error(`vendor-mcp: copied ${fs.readdirSync(target).length} file(s) into vendor/mcp`);
