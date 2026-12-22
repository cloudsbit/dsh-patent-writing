#!/usr/bin/env node
import { chromium } from 'playwright-core';
const exe = "/root/.cache/ms-playwright/chromium-1255/chrome-linux64/chrome";
const mode = process.argv[2] || "plain";
const args = ["--no-sandbox", "--disable-features=HttpsUpgrades,HttpsFirstBalancedModeAutoEnable,HttpsFirstModeV2"];
if (mode === "proxy") args.push("--proxy-server=http://127.0.0.1:9443", "--proxy-bypass-list=<-loopback>");
if (mode === "headless") args.push("--headless=new");
const browser = await chromium.launch({ executablePath: exe, headless: true, args });
// Stripping Upgrade-Insecure-Requests at the browser level: the WAF 301s to
// https (unreachable :443) when it sees UIR=1 on the reload after the challenge.
// Same root cause found in the k8sdr session ("用 CDP Fetch 拦截剥离该头").
const context = await browser.newContext({ userAgent: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36" });
await context.route("**/*", async (route) => {
  const req = route.request();
  if (req.url().startsWith("http://epub.cnipa.gov.cn")) {
    const headers = { ...req.headers() };
    delete headers["upgrade-insecure-requests"];
    for (const k of Object.keys(headers)) if (k.startsWith("sec-")) delete headers[k];
    try { await route.continue({ headers }); return; } catch { /* fallthrough */ }
  }
  await route.continue();
});
const page = await context.newPage();
page.on('console', (m) => { if (m.type() === 'error') console.log('[console]', m.text().slice(0, 160)); });
page.on('response', async (r) => {
  const u = r.url();
  const line = '[resp] ' + r.status() + ' ' + u.slice(0, 100);
  if (r.status() === 400) {
    const req = r.request();
    const hdrs = req.headers();
    console.log(line + '  <- ' + req.method() + ' ' + JSON.stringify(hdrs).slice(0, 700));
    console.log('[resp400-body]', (await r.text().catch(() => '')).replace(/\s+/g, ' ').slice(0, 200));
  } else if (r.status() === 202) {
    console.log(line + '  ct=' + (r.headers()['content-type'] ?? ''));
  } else console.log(line);
});
page.on('requestfailed', (r) => console.log('[reqfail]', r.failure()?.errorText, r.url().slice(0, 100)));
const t0 = Date.now();
try {
  await page.goto("http://epub.cnipa.gov.cn/", { waitUntil: "commit", timeout: 40000 });
  for (let i = 0; i < 12; i++) {
    await page.waitForTimeout(2500);
    const s = await page.evaluate(() => ({ url: location.href.slice(0, 80), title: document.title.slice(0, 30), len: document.documentElement.outerHTML.length, cookie: document.cookie.length })).catch((e) => ({ err: e.message.slice(0, 60) }));
    console.log("[t+" + (Date.now() - t0) + "ms]", JSON.stringify(s));
    if (s.len > 8000) break;
    if (i === 3) {
      const cookies = await context.cookies();
      console.log('[cookies]', cookies.map(c => c.name + '=' + c.value.slice(0, 20) + '…(' + c.domain + ')').join(' | '));
    }
  }
} catch (e) { console.log("[fail]", e.message.slice(0, 200)); }
await browser.close();