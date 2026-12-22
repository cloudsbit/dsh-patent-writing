#!/usr/bin/env node
// Does a curl request that replays the browser-earned WAF cookies get the real page?
// If yes, the architecture can be: chromium only for the challenge handshake,
// then a cookie jar + plain HTTP for searches (no per-request browser).
import { chromium } from 'playwright-core';
import { spawnSync } from 'node:child_process';
const exe = "/root/.cache/ms-playwright/chromium-1255/chrome-linux64/chrome";
const browser = await chromium.launch({ executablePath: exe, headless: true, args: ["--no-sandbox", "--disable-features=HttpsUpgrades,HttpsFirstBalancedModeAutoEnable,HttpsFirstModeV2"] });
const context = await browser.newContext({ userAgent: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36" });
const page = await context.newPage();
await page.goto("http://epub.cnipa.gov.cn/", { waitUntil: "commit", timeout: 40000 });
await page.waitForTimeout(6000);
const cookies = await context.cookies();
const cookieHeader = cookies.map((c) => c.name + "=" + c.value).join("; ");
const firstReload = [];
page.on("request", (r) => { if (r.isNavigationRequest() && r.url() === "http://epub.cnipa.gov.cn/") firstReload.push(r.headers()); });
console.log("[handshake] cookies:", cookies.map((c) => c.name).join(","), "len=" + cookieHeader.length);
// Also: try to fetch the real page from INSIDE the page context (same cookies, same fingerprint) via XHR.
const inPage = await page.evaluate(async () => {
  try {
    const r = await fetch("/Dxb/IndexQuery", { credentials: "include" });
    const t = await r.text();
    return { status: r.status, len: t.length, head: t.slice(0, 80).replace(/\s+/g, " ") };
  } catch (e) { return { err: e.message }; }
});
console.log("[inpage-fetch] /Dxb/IndexQuery ->", JSON.stringify(inPage));
console.log("[reload-headers]", firstReload.length, JSON.stringify(firstReload[0] ?? {}).slice(0, 400));
await browser.close();

const curl = (url, extra = []) => spawnSync("curl", ["-sS", "-m", "20", "-o", "/dev/null", "-w", "%{http_code} %{size_download}B %{redirect_url}", "-H", "Accept: text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", "-H", "User-Agent: Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36", "-H", "Cookie: " + cookieHeader, ...extra, url], { encoding: "utf8" });
console.log('[replay] GET /            ->', curl('http://epub.cnipa.gov.cn/').stdout);
console.log('[replay] GET /Dxb/IndexQuery ->', curl('http://epub.cnipa.gov.cn/Dxb/IndexQuery').stdout);
console.log('[replay] GET /?nocache     ->', curl('http://epub.cnipa.gov.cn/?_=' + Date.now()).stdout);