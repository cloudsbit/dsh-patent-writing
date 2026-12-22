#!/usr/bin/env node
// mcp:doctor — diagnose the go-patent MCP installation end to end:
//   1. binary present for the host platform (mcp/dist/)
//   2. launcher picks the right binary
//   3. MCP stdio handshake works and both tools are registered
import { spawnSync } from 'node:child_process';
import { existsSync, statSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const packageRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const NL = "\n";
let failures = 0;
const ok = (msg) => console.log('  OK   ' + msg);
const bad = (msg) => { failures++; console.log('  FAIL ' + msg); };
const info = (msg) => console.log('  ..   ' + msg);

const os = process.platform === "win32" ? "windows" : process.platform;
const arch = process.arch === 'x64' ? 'amd64' : process.arch;
const ext = process.platform === 'win32' ? '.exe' : '';
const distBinary = join(packageRoot, 'mcp', 'dist', 'go-patent-mcp-' + os + '-' + arch + ext);
const launcher = process.platform === 'win32'
  ? join(packageRoot, 'mcp', 'launcher', 'go-patent-mcp.cmd')
  : join(packageRoot, 'mcp', 'launcher', 'go-patent-mcp');

console.log('mcp:doctor  host=' + os + '/' + arch);

info('binary: ' + distBinary);
if (existsSync(distBinary)) {
  const st = statSync(distBinary);
  ok('binary exists (' + st.size + ' bytes)');
} else bad('binary missing; run: npm run mcp:build  (or make -C mcp binaries)');

info('launcher: ' + launcher);
if (existsSync(launcher)) {
  ok('launcher exists');
} else bad('launcher missing: ' + launcher);

info('stdio handshake via launcher ...');
const init = JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'initialize', params: { protocolVersion: '2024-11-05', capabilities: {}, clientInfo: { name: 'doctor', version: '0' } } });
const list = JSON.stringify({ jsonrpc: '2.0', id: 2, method: 'tools/list' });
const run = spawnSync(launcher, [], { input: init + NL + list + NL, encoding: "utf8", timeout: 30000, shell: process.platform === "win32" });
if (run.error) {
  bad('launcher failed to start: ' + run.error.message);
} else {
  const out = run.stdout || '';
  if (out.includes('"go-patent-mcp"')) ok('MCP initialize succeeded');
  else bad('no initialize response (rc=' + run.status + ')');
  const hasSearch = out.includes('search_cn_patents');
  const hasDetail = out.includes('get_patent_detail');
  if (hasSearch && hasDetail) ok("tools registered: search_cn_patents, get_patent_detail");
  else bad('tools missing: search=' + hasSearch + ' detail=' + hasDetail);
}

console.log(failures === 0 ? "doctor: all checks passed" : "doctor: " + failures + " check(s) failed");
process.exitCode = failures === 0 ? 0 : 1;