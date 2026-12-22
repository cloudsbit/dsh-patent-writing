#!/usr/bin/env node
// Best-effort provisioning of the go-patent-mcp binary for the host platform.
//
// Priority chain:
//   1. prebuilt binary already in mcp/dist (from `make release` before npm pack)
//   2. download from the GitHub release for this package version, verify SHA256
//      against the SHA256SUMS asset (base overridable via PATENT_MCP_DOWNLOAD_BASE)
//   3. build from source with the local Go toolchain (needs Go >= 1.25)
//   4. print manual steps (never fails the install unless PATENT_MCP_REQUIRE_BUILD=1)
//
// Env switches: PATENT_MCP_SKIP_DOWNLOAD=1 skips step 2; PATENT_MCP_SKIP_BUILD=1
// skips steps 2 and 3.
import { createHash } from 'node:crypto';
import { spawnSync } from 'node:child_process';
import fs, { chmodSync, existsSync, unlinkSync } from 'node:fs';
import http from 'node:http';
import https from 'node:https';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const packageRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const pkg = JSON.parse(fs.readFileSync(join(packageRoot, 'package.json'), 'utf8'));
const distDir = join(packageRoot, 'mcp', 'dist');
const log = (m) => console.log('[dsh-plugin-patent-writing] ' + m);
const warn = (m) => console.warn('[dsh-plugin-patent-writing] ' + m);

function hostTriple() {
  const os = process.platform === 'win32' ? 'windows' : process.platform;
  const arch = process.arch === 'x64' ? 'amd64' : process.arch === 'arm64' ? 'arm64' : process.arch;
  const ext = os === 'windows' ? '.exe' : '';
  return { os, arch, ext };
}

const triple = hostTriple();
const target = join(distDir, 'go-patent-mcp-' + triple.os + '-' + triple.arch + triple.ext);
const assetName = 'go-patent-mcp-' + triple.os + '-' + triple.arch + triple.ext;

function downloadTo(urlStr, destFile, redirectsLeft) {
  return new Promise((done, fail) => {
    const get = (u, left) => {
      const mod = u.startsWith("https:") ? https : http;
      const req = mod.get(u, (res) => {
        if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location && left > 0) {
          res.resume();
          return get(new URL(res.headers.location, u).toString(), left - 1);
        }
        if (res.statusCode !== 200) {
          res.resume();
          return fail(new Error("HTTP " + res.statusCode + " for " + u));
        }
        const out = fs.createWriteStream(destFile);
        res.pipe(out);
        out.on('finish', () => done());
        out.on('error', fail);
      });
      req.on('error', fail);
      req.setTimeout(60000, () => req.destroy(new Error("download timeout")));
    };
    get(urlStr, redirectsLeft === undefined ? 5 : redirectsLeft);
  });
}

function sha256File(file) {
  return createHash('sha256').update(fs.readFileSync(file)).digest('hex');
}

async function tryDownload() {
  if (process.env.PATENT_MCP_SKIP_DOWNLOAD === '1') return false;
  try {
    const base = process.env.PATENT_MCP_DOWNLOAD_BASE ||
      'https://github.com/cloudsbit/dsh-patent-writing/releases/download/v' + pkg.version;
    log('Downloading prebuilt binary for ' + triple.os + '/' + triple.arch + ' ...');
    fs.mkdirSync(distDir, { recursive: true });
    const sumsFile = join(distDir, 'SHA256SUMS');
    await downloadTo(base.replace(/\/$/, '') + '/SHA256SUMS', sumsFile);
    const entry = fs.readFileSync(sumsFile, "utf8").split("\n")
      .find((l) => l.trimEnd().endsWith(assetName));
    if (!entry) throw new Error("SHA256SUMS has no entry for " + assetName);
    const expected = entry.trim().split(/\s+/)[0].toLowerCase();
    await downloadTo(base.replace(/\/$/, "") + "/" + assetName, target);
    const actual = sha256File(target);
    if (actual !== expected) {
      try { fs.unlinkSync(target); } catch {}
      throw new Error("sha256 mismatch for " + assetName + " (expected " + expected + ", got " + actual + ")");
    }
    if (!triple.ext) fs.chmodSync(target, 0o755);
    log('MCP binary downloaded and verified: ' + target);
    return true;
  } catch (err) {
    try { fs.unlinkSync(target); } catch {}
    warn('Prebuilt download failed: ' + err.message);
    return false;
  }
}

function tryBuild() {
  if (process.env.PATENT_MCP_SKIP_BUILD === '1') {
    warn('PATENT_MCP_SKIP_BUILD=1; skipping source build.');
    return false;
  }
  const goProbe = spawnSync('go', ['version'], { encoding: 'utf8', shell: process.platform === 'win32' });
  if (goProbe.error || goProbe.status !== 0) {
    warn('Go toolchain not found; skipped building the MCP binary.');
    warn('  Install Go >= 1.25, then run: npm run mcp:build  (or make -C mcp binaries)');
    return false;
  }
  log('Building MCP binary from source for ' + triple.os + '/' + triple.arch + ' ...');
  fs.mkdirSync(distDir, { recursive: true });
  const result = spawnSync('go', ['build', '-trimpath', '-ldflags=-s -w -buildid=', '-o', target, './cmd/patent-mcp'],
    { cwd: join(packageRoot, 'mcp'), stdio: 'inherit', shell: process.platform === 'win32' });
  if (result.status === 0) {
    log('MCP binary built: ' + target);
    return true;
  }
  warn('Source build failed; run manually: make -C mcp binaries');
  return false;
}

async function main() {
  if (existsSync(target)) {
    log('MCP binary found: ' + target);
    return;
  }
  if (await tryDownload()) return;
  if (tryBuild()) return;
  warn('MCP binary unavailable. The patent MCP tools will not start until you provision it:');
  warn('  a) npm run mcp:build            (needs Go >= 1.25 on this machine)');
  warn('  b) download ' + assetName + ' from the release page into mcp/dist/');
  if (process.env.PATENT_MCP_REQUIRE_BUILD === '1') process.exit(1);
}

await main();
