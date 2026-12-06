// Runs the JS unit tests with node's test runner. The file list is built here
// because the npm script runs under cmd.exe on Windows, which does not expand
// globs, and node 20's --test does not expand them either.
import { readdirSync } from 'node:fs';
import { spawnSync } from 'node:child_process';

const dir = 'internal/server/static/js';
const files = readdirSync(dir)
  .filter((f) => f.endsWith('.test.js'))
  .map((f) => `${dir}/${f}`);
const r = spawnSync(process.execPath, ['--test', ...files], { stdio: 'inherit' });
process.exit(r.status ?? 1);
