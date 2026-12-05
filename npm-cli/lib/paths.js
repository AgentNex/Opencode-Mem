import os from 'node:os';
import path from 'node:path';

export function cacheRoot(env = process.env) {
  return env.OPENCODE_MEM_CACHE_DIR || path.join(os.homedir(), '.cache', 'opencode-mem');
}

// One binary per wrapper version, so upgrading the npm package never
// silently runs a stale CLI.
export function binaryPath(version, env = process.env) {
  return path.join(cacheRoot(env), 'bin', `opencode-mem-${version}`);
}
