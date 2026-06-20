// Announcement-grade screenshots: clean chrome (hints dismissed), viewport-framed,
// retina (deviceScaleFactor 2). Drives the real dashboard on a ~/.roboticus-dev clone.
// Usage: NODE_PATH=<playwright> node tmp-announce-shots.js <baseUrl> <outDir>
const { chromium } = require('playwright');
const fs = require('fs');
const BASE = process.argv[2];
const OUT = process.argv[3] || 'tmp-announce-shots';
fs.mkdirSync(OUT, { recursive: true });
const EXE = '/Users/jmachen/Library/Caches/ms-playwright/chromium_headless_shell-1223/chrome-headless-shell-mac-arm64/chrome-headless-shell';

(async () => {
  const browser = await chromium.launch({ executablePath: EXE });
  const ctx = await browser.newContext({ viewport: { width: 1500, height: 1000 }, deviceScaleFactor: 2 });
  const page = await ctx.newPage();
  await page.goto(BASE + '/dashboard', { waitUntil: 'load', timeout: 45000 }).catch(e => console.log('goto:', e.message));
  await page.waitForTimeout(3000);
  // Clean chrome: disable hints (clears the "Show hints?" prompt AND the per-page hint strips).
  await page.evaluate(() => { var b = document.getElementById('hint-pref-no'); if (b) b.click(); }).catch(() => {});
  await page.waitForTimeout(700);

  const nav = (p) => page.evaluate((pg) => { var a = document.querySelector('a[data-page="' + pg + '"]'); if (a) a.click(); }, p);
  const shot = (name) => page.screenshot({ path: OUT + '/' + name + '.png' });

  // 1. Models — the new top-level page (local-first AI: bundled sidecar + hardware fit)
  await nav('models'); await page.waitForTimeout(2600); await shot('01-models');

  // 2. Models -> Routing (6-axis metascore weights + the live routing chain)
  await page.click('[data-models-tab="routing"]').catch(() => {}); await page.waitForTimeout(1900); await shot('02-routing');

  // 3. Models -> Comparison (measured per-model grades)
  await page.click('[data-models-tab="comparison"]').catch(() => {}); await page.waitForTimeout(1800); await shot('03-comparison');

  // 4. Observability -> Performance (advisories + cost/throughput)
  await nav('metrics'); await page.waitForTimeout(2000);
  await page.evaluate(() => { var b = document.querySelector('[data-metrics-tab="overview"]'); if (b) b.click(); }).catch(() => {});
  await page.waitForTimeout(1600); await shot('04-observability');

  // 5. Observability -> Live Traces (the LIVE/PAUSED stream)
  await page.evaluate(() => { var b = document.querySelector('[data-metrics-tab="traces"]'); if (b) b.click(); }).catch(() => {});
  await page.waitForTimeout(1300); await shot('05-live-traces');

  // 6. Command palette (Cmd-K) — open empty to show the breadth
  await page.keyboard.press('Meta+k').catch(() => {});
  await page.waitForTimeout(400);
  if (!(await page.evaluate(() => !!document.getElementById('cmdk-overlay')).catch(() => false))) {
    await page.evaluate(() => { var b = document.getElementById('cmdk-open'); if (b) b.click(); }).catch(() => {});
    await page.waitForTimeout(400);
  }
  await page.waitForTimeout(400); await shot('06-command-palette');
  await page.keyboard.press('Escape').catch(() => {});

  // 7. Wallet (balances + caps lead; revenue collapsed; paginated ledger)
  await nav('wallet'); await page.waitForTimeout(2400); await shot('07-wallet');

  // 8. Tasks (system kanban + collapsed identical tasks)
  await nav('tasks'); await page.waitForTimeout(2300); await shot('08-tasks');

  // 9. Settings -> Configuration master-detail
  await nav('settings'); await page.waitForTimeout(2200); await shot('09-settings');

  console.log('SHOTS_DONE', fs.readdirSync(OUT).filter(f => f.endsWith('.png')).length);
  await browser.close();
})();
