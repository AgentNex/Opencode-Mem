import { ensureBinary } from './install.js';

try {
  await ensureBinary();
} catch (err) {
  console.error(`opencode-mem: install failed: ${err.message}`);
  console.error('opencode-mem: you can install the CLI manually from https://github.com/AgentNex/Opencode-Mem');
  process.exitCode = 1;
}
