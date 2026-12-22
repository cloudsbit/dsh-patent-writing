#!/usr/bin/env node
// Best-effort build of the go-patent-mcp binary for the host platform.
//
// Priority: prebuilt dist binary (from make release before npm pack) >
// direct `go build` for the host (requires Go >= 1.25) > printed manual steps.
// Never fails the install unless PATENT_MCP_REQUIRE_BUILD=1 is set; set
// PATENT_MCP_SKIP_BUILD=1 to skip building entirely.
import { spawnSync } from 'node:child_process';
import { existsSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const packageRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const distDir = join(packageRoot, 'mcp', 'dist');

function hostTriple() {
  const os = process.platform === 'win32' ? 'windows' : process.platform; // darwin | linux
  const arch = process.arch === 'x64' ? 'amd64' : process.arch === 'arm64' ? 'arm64' : process.arch;
  const ext = os === 'windows' ? '.exe' : '';
  return { os, arch, ext };
}

function binaryPath({ os, arch, ext }) {
  return join(distDir, 'go-patent-mcp-' + os + '-' + arch + ext);
}

const triple = hostTriple();
const target = binaryPath(triple);

if (existsSync(target)) {
  console.log('[dsh-plugin-patent-writing] MCP binary found: ' + target);
  process.exit(0);
}

if (process.env.PATENT_MCP_SKIP_BUILD === '1') {
  console.warn('[dsh-plugin-patent-writing] PATENT_MCP_SKIP_BUILD=1; skipping MCP binary build.');
  console.warn('  The patent MCP tools stay unavailable until: make -C mcp binaries');
  process.exit(0);
}

function run(cmd, args, opts = {}) {
  const result = spawnSync(cmd, args, { stdio: 'inherit', shell: process.platform === 'win32', ...opts });
  return result.status === 0;
}

const goProbe = spawnSync('go', ['version'], { encoding: 'utf8', shell: process.platform === 'win32' });
if (goProbe.error || goProbe.status !== 0) {
  console.warn('[dsh-plugin-patent-writing] Go toolchain not found; skipped building the patent MCP binary.');
  console.warn('  Install Go >= 1.25, then run one of:');
  console.warn('    npm run mcp:build            (in the plugin package)');
  console.warn('    make -C mcp binaries');
  if (process.env.PATENT_MCP_REQUIRE_BUILD === '1') process.exit(1);
  process.exit(0);
}

console.log('[dsh-plugin-patent-writing] Building MCP binary for ' + triple.os + '/' + triple.arch + ' ...');
const ok = run('go', ['build', '-trimpath', '-ldflags=-s -w -buildid=', '-o', target, './cmd/patent-mcp'], { cwd: join(packageRoot, 'mcp') });

if (ok) {
  console.log('[dsh-plugin-patent-writing] MCP binary built: ' + target);
  process.exit(0);
}
console.warn('[dsh-plugin-patent-writing] MCP binary build failed; run: make -C mcp binaries');
if (process.env.PATENT_MCP_REQUIRE_BUILD === '1') process.exit(1);