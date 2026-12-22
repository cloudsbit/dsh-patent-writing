#!/usr/bin/env node
// Compare: real headed chrome via xvfb-like flags vs headless; and check whether the
// 400 is the WAF rejecting the *headless* fingerprint on the cookie-bearing reload.
import { chromium } from 'playwright-core';
const exe = "/root/.cache/ms-playwright/chromium-1255/chrome-linux64/chrome";
const variants = {
  plain: [],
  stealth: ["--disable-blink-features=AutomationControlled"],
  oldheadless: ["--headless=old"],
  shell: null, // uses chromium_headless_shell instead
};
const which = process.argv[2] || "stealth";
const base = ["--no-sandbox", "--disable-features=HttpsUpgrades,HttpsFirstBalancedModeAutoEnable,HttpsFirstModeV2"];
const launchOpts = { headless: true, args: base.concat(variants[which] ?? []) };
if (which === "shell") launchOpts.executablePath = "/root/.cache/ms-playwright/chromium_headless_shell-1255/chrome-headless-shell-linux64/chrome-headless-shell"; else launchOpts.executablePath = exe;
if (which === "oldheadless") launchOpts.headless = false; // --headless=old passed explicitly
const browser = await chromium.launch(launchOpts);
const context = await browser.newContext({ userAgent: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36", viewport: { width: 1366, height: 900 }, locale: "zh-CN" });
await context.addInitScript(() => { Object.defineProperty(navigator, "webdriver", { get: () => undefined }); });
const page = await context.newPage();
page.on('response', (r) => { if (r.request().isNavigationRequest()) console.log('[nav]', r.status(), r.url().slice(0, 60)); });
const t0 = Date.now();
try {
  await page.goto("http://epub.cnipa.gov.cn/", { waitUntil: "commit", timeout: 40000 });
  for (let i = 0; i < 8; i++) {
    await page.waitForTimeout(2500);
    const s = await page.evaluate(() => ({ title: document.title.slice(0, 40), len: document.documentElement.outerHTML.length })).catch(() => ({ err: 1 }));
    console.log("[" + which + " t+" + (Date.now() - t0) + "ms]", JSON.stringify(s));
    if (s.len > 8000) { console.log("[" + which + "] PASS"); break; }
  }
} catch (e) { console.log("[" + which + " fail]", e.message.slice(0, 120)); }
await browser.close();