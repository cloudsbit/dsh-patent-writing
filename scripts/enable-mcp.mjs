#!/usr/bin/env node
// Renders mcp/patent-mcp.cordis.yml into a DSH overlay that registers the
// go-patent stdio MCP server: replaces __PLUGIN_ROOT__ with this package's
// absolute path and picks the per-OS launcher command.
//
// Usage:
//   node scripts/enable-mcp.mjs                # writes $DSH_HOME/patent-mcp.cordis.yml
//   node scripts/enable-mcp.mjs --profile web  # writes $DSH_HOME/profiles/web/patent-mcp.cordis.yml
//   node scripts/enable-mcp.mjs --out PATH     # write to another path
//   node scripts/enable-mcp.mjs --print        # print the rendered overlay only
// Honors $DSH_HOME for custom DSH homes; falls back to ~/.dsh.
import { existsSync } from 'node:fs';
import { mkdir, readFile, writeFile } from 'node:fs/promises';
import { homedir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const packageRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..');

function launcherCommand() {
  if (process.platform === 'win32') {
    return join(packageRoot, 'mcp', 'launcher', 'go-patent-mcp.cmd');
  }
  return join(packageRoot, 'mcp', 'launcher', 'go-patent-mcp');
}

function distBinaryPath() {
  const os = process.platform === 'win32' ? 'windows' : process.platform;
  const arch = process.arch === 'x64' ? 'amd64' : process.arch;
  const ext = process.platform === 'win32' ? '.exe' : '';
  return join(packageRoot, 'mcp', 'dist', 'go-patent-mcp-' + os + '-' + arch + ext);
}

async function main() {
  const args = process.argv.slice(2);
  const printOnly = args.includes('--print');
  const outIndex = args.indexOf('--out');
  const profileIndex = args.indexOf('--profile');
  const profile = profileIndex >= 0 ? args[profileIndex + 1] : undefined;
  const dshHome = process.env.DSH_HOME || join(homedir(), '.dsh');
  const defaultOut = profile
    ? join(dshHome, 'profiles', profile, 'patent-mcp.cordis.yml')
    : join(dshHome, 'patent-mcp.cordis.yml');
  const outPath = outIndex >= 0 ? resolve(args[outIndex + 1]) : defaultOut;

  const template = await readFile(join(packageRoot, 'mcp', 'patent-mcp.cordis.yml'), 'utf8');
  const text = template.replace('__PLUGIN_ROOT__', launcherCommand());
  const binaryReady = existsSync(distBinaryPath());

  if (args.includes('--print')) {
    console.log(text);
    if (!binaryReady) console.error("NOTE: no prebuilt MCP binary; run 'npm run mcp:build' (needs Go >= 1.25)");
    return;
  }

  await mkdir(dirname(outPath), { recursive: true });
  await writeFile(outPath, text, 'utf8');
  console.log('overlay written: ' + outPath);
  console.log('mcp command:     ' + launcherCommand());
  if (profile) {
    console.log('target profile:  ' + profile + ' (DSH_HOME=' + dshHome + ')');
  }
  if (!binaryReady) {
    console.warn('NOTE: no prebuilt MCP binary found; run "npm run mcp:build" (needs Go >= 1.25)');
  }
  console.log('');
  console.log('Start DSH with the overlay:');
  console.log('  dsh web --patch "' + outPath + '"');
  console.log('To persist for every run, merge the "- id: patent-mcp" row into');
  console.log('  ' + dshHome + '/cordis.patch.yml  (all profiles)' + (profile ? '  or' : ';'));
  if (profile) {
    console.log('  ' + dshHome + '/profiles/' + profile + '/cordis.patch.yml  (this profile),');
  }
  console.log('keeping any rows already present in that file.');
  console.log('After startup verify the tools appear: search_cn_patents, get_patent_detail');
}

await main();