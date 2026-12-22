#!/usr/bin/env node
// PoC: epub.cnipa.gov.cn direct access via headless chromium + local TLS-termination proxy.
// Proven path from the k8sdr project: chrome insists on https (http:80 works, :443 blackholed),
// so we terminate TLS locally with a self-signed cert and forward to http:80, stripping
// browser-fingerprint headers (sec-*, upgrade-insecure-requests) so the RuiShu WAF serves the
// 202 challenge flow to the real browser, whose JS sets the cookie and reloads into the real page.
import http from 'node:http';
import https from 'node:https';
import fs from 'node:fs';
import { chromium } from 'playwright-core';

const UP_HOST = "epub.cnipa.gov.cn";
const UP_PORT = 80;
const LISTEN_PORT = 9443;
// HTTP proxy mode: chromium is launched with --proxy-server pointing here;
// the proxy rewrites the upstream scheme to plain http:80 (which is reachable)
// and strips browser-fingerprint headers so the WAF treats it like curl.

const server = http.createServer(
  (clientReq, clientRes) => {
    console.log("[proxy]", clientReq.method, clientReq.url);
    if (clientReq.method === "CONNECT") {
      // Plain-HTTP CONNECT tunnel cannot reach the blackholed :443; answer 502
      // so the browser falls back. Chrome will not downgrade by itself, so the
      // PoC navigates to http:// directly below instead.
      clientRes.writeHead(502); clientRes.end(); return;
    }
    const headers = { ...clientReq.headers };
    for (const name of Object.keys(headers)) {
      const lower = name.toLowerCase();
      if (lower.startsWith('sec-') || lower === 'upgrade-insecure-requests') delete headers[name];
    }
    headers.host = UP_HOST;
    // Rewrite https://epub... -> http://epub...:80 ; chrome sends absolute URLs to proxies.
    const u = new URL(clientReq.url, "http://" + UP_HOST);
    const upstreamPath = u.pathname + u.search;
    const upstream = http.request({ host: UP_HOST, port: UP_PORT, path: upstreamPath, method: clientReq.method, headers }, (res) => {
      clientRes.writeHead(res.statusCode, res.headers);
      res.pipe(clientRes);
    });
    upstream.on('error', (err) => { clientRes.writeHead(502); clientRes.end('proxy error: ' + err.message); });
    clientReq.pipe(upstream);
  },
);
await new Promise((r) => server.listen(LISTEN_PORT, "127.0.0.1", r));
console.log('[poc] HTTP proxy on http://127.0.0.1:' + LISTEN_PORT);

const exe = "/root/.cache/ms-playwright/chromium-1255/chrome-linux64/chrome";
const browser = await chromium.launch({ executablePath: exe, headless: true, args: [
  "--no-sandbox",
  "--proxy-server=http://127.0.0.1:9443",
  "--proxy-bypass-list=<-loopback>",
] });
const context = await browser.newContext({ userAgent: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36" });
const page = await context.newPage();
const t0 = Date.now();
function status(label) {
  return page.evaluate(() => ({ url: location.href, title: document.title, len: document.documentElement.outerHTML.length, challenge: !!document.querySelector("meta[id][content][r]") })).catch(() => null);
}
async function waitRealPage(label, deadlineMs) {
  while (Date.now() - t0 < deadlineMs) {
    const s = await status(label);
    if (s) console.log("[poc]", label, JSON.stringify(s), (Date.now() - t0) + "ms");
    if (s && !s.challenge && s.len > 8000) return s;
    await page.waitForTimeout(2500);
  }
  return null;
}
try {
  await page.goto("http://epub.cnipa.gov.cn/", { waitUntil: "domcontentloaded", timeout: 60000 });
  const home = await waitRealPage("home", 90000);
  if (!home) throw new Error("home page stuck in challenge");
  console.log("[poc] HOME_OK", home.title);

  await page.goto("http://epub.cnipa.gov.cn/Dxb/IndexQuery", { waitUntil: "domcontentloaded", timeout: 60000 });
  const adv = await waitRealPage("adv", 150000);
  if (!adv) throw new Error("advanced query page stuck in challenge");
  const form = await page.evaluate(() => {
    const inputs = [...document.querySelectorAll("input,select,textarea")].slice(0, 30).map(el => ({ tag: el.tagName, type: el.type || "", name: el.name || el.id || "" }));
    const token = !!document.querySelector("input[name=__RequestVerificationToken], input[name='_token']");
    return { inputs, token, forms: document.forms.length };
  });
  console.log("[poc] ADV_OK", JSON.stringify(form).slice(0, 1200));
  console.log("[poc] RESULT=SUCCESS elapsed=" + (Date.now() - t0) + "ms");
} catch (err) {
  console.log("[poc] RESULT=FAIL", err.message);
  process.exitCode = 1;
} finally {
  await browser.close().catch(() => {});
  server.close();
}