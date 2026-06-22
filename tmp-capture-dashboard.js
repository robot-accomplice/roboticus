// C1 verification: drive the new #models page (nav-gated; reached via hash).
// Confirms the Local-runtime tab binds real local_runtime topic data (catalog
// tiers, hardware recommendation, sidecar status), the 5-tab nav switches, and
// no JS errors fire. Usage: NODE_PATH=<playwright> node tmp-capture-dashboard.js <baseUrl> <outDir>
const { chromium } = require('playwright');
const fs = require('fs');
const BASE = process.argv[2];
const OUT = process.argv[3] || 'tmp-ui-screens';
fs.mkdirSync(OUT, { recursive: true });
const EXE = '/Users/jmachen/Library/Caches/ms-playwright/chromium_headless_shell-1223/chrome-headless-shell-mac-arm64/chrome-headless-shell';

(async () => {
  const browser = await chromium.launch({ executablePath: EXE });
  const ctx = await browser.newContext({ viewport: { width: 1480, height: 1000 }, deviceScaleFactor: 2 });
  const page = await ctx.newPage();
  const errors = [];
  page.on('pageerror', e => errors.push('PAGEERROR: ' + e.message));
  page.on('console', m => { if (m.type() === 'error') { var t = m.text(); if (!/WebSocket|Failed to load|ERR_|net::|favicon/i.test(t)) errors.push('CONSOLE: ' + t); } });

  await page.goto(BASE + '/dashboard', { waitUntil: 'load', timeout: 45000 }).catch(e => console.log('goto:', e.message));
  await page.waitForTimeout(3000);
  // Navigate via the real nav link (verifies the nav entry ships + routes), not hash.
  const navOk = await page.evaluate(() => {
    var a = document.querySelector('.sidebar-nav a[data-page="models"]') || document.querySelector('a[data-page="models"]');
    if (!a) return false;
    a.click();
    return true;
  }).catch(() => false);
  await page.waitForTimeout(3000);
  await page.screenshot({ path: OUT + '/c1-models-local.png', fullPage: true }).catch(() => {});

  const local = await page.evaluate(() => {
    var body = document.body.innerText || '';
    return {
      hasModelsTitle: /\bModels\b/.test(body),
      tabCount: document.querySelectorAll('[data-models-tab]').length,
      hasHero: /bundled sidecar/i.test(body),
      hasChatHostCard: /Chat host/i.test(body),
      hasEmbedderCard: /Embedder/i.test(body),
      hasHardwareCard: /Your hardware/i.test(body),
      hasCatalogHeader: /Local model/i.test(body),
      tierRows: document.querySelectorAll('.card span').length > 0,
      snapshot: !!(window.App && window.App._localRuntimeSnapshot),
      tierCount: (window.App && window.App._localRuntimeSnapshot && (window.App._localRuntimeSnapshot.tiers || []).length) || 0,
      engine: (window.App && window.App._localRuntimeSnapshot && window.App._localRuntimeSnapshot.embedding_engine) || null
    };
  }).catch(e => ({ err: e.message }));

  // READ-ONLY: count Enable buttons; never click (the set_model write escapes the
  // clone to production config — see the clone-isolation memory).
  const enable = await page.evaluate(() => ({ enableButtons: document.querySelectorAll('[data-models-enable]').length })).catch(e => ({ err: e.message }));

  // Concierge modal — fully client-side (advisory), safe to drive end-to-end.
  let concierge = {};
  const cBtn = await page.$('#concierge-open');
  if (cBtn) {
    await cBtn.click().catch(() => {});
    await page.waitForTimeout(400);
    const balanced = await page.evaluate(() => { var p = document.getElementById('concierge-priority'); var rec = document.querySelector('#concierge-overlay [style*="font-mono"]'); return { shown: !!document.getElementById('concierge-overlay'), priority: p ? p.value : null, rec: rec ? rec.textContent : '' }; }).catch(() => ({}));
    await page.selectOption('#concierge-priority', 'quality').catch(() => {});
    await page.waitForTimeout(300);
    const quality = await page.evaluate(() => { var rec = document.querySelector('#concierge-overlay [style*="font-mono"]'); return rec ? rec.textContent : ''; }).catch(() => '');
    concierge = { shown: balanced.shown, balancedRec: balanced.rec, qualityRec: quality, recomputed: balanced.rec !== quality };
    await page.evaluate(() => { var b = document.getElementById('concierge-close'); if (b) b.click(); }).catch(() => {});
    await page.waitForTimeout(200);
  }

  // switch to the Routing tab — read-only, renders the live chain
  await page.click('[data-models-tab="routing"]').catch(() => {});
  await page.waitForTimeout(1600);
  await page.screenshot({ path: OUT + '/c1-models-routing.png', fullPage: true }).catch(() => {});
  const routing = await page.evaluate(() => {
    var body = document.body.innerText || '';
    return {
      hasChainHeader: /Routing chain/i.test(body),
      hasPolicy: /Routing policy/i.test(body),
      hasMode: /\bMode\b/.test(body),
      hasMetascore: /Metascore weights/i.test(body),
      sliders: document.querySelectorAll('[data-routing-slider]').length,
      removeBtns: document.querySelectorAll('[data-models-route-remove]').length,
      hasAddRow: !!document.getElementById('models-route-add-btn'),
      notPlaceholder: !/being built/i.test(body),
      chainRows: document.querySelectorAll('[data-models-tab]').length
    };
  }).catch(e => ({ err: e.message }));
  // Providers tab — read-only
  await page.click('[data-models-tab="providers"]').catch(() => {});
  await page.waitForTimeout(1400);
  await page.screenshot({ path: OUT + '/c1-models-providers.png', fullPage: true }).catch(() => {});
  const providers = await page.evaluate(() => {
    var body = document.body.innerText || '';
    return { hasProvidersHeader: /Providers & health/i.test(body), hasKeystoreNote: /encrypted keystore/i.test(body), notPlaceholder: !/being built/i.test(body) };
  }).catch(e => ({ err: e.message }));

  // Comparison tab — read-only
  await page.click('[data-models-tab="comparison"]').catch(() => {});
  await page.waitForTimeout(1500);
  await page.screenshot({ path: OUT + '/c1-models-comparison.png', fullPage: true }).catch(() => {});
  const comparison = await page.evaluate(() => {
    var body = document.body.innerText || '';
    return { hasCompHeader: /Comparison & recommendations/i.test(body), hasMeasuredOnly: /Measured-only/i.test(body), notPlaceholder: !/being built/i.test(body), exerciseBtns: document.querySelectorAll('[data-models-exercise]').length };
  }).catch(e => ({ err: e.message }));

  // Open the run-exercise confirm modal, verify the quiescence warning, then CANCEL
  // (never confirm — a real exercise is host-disruptive + inference-costly).
  let exerciseModal = {};
  const exBtn = await page.$('[data-models-exercise]');
  if (exBtn) {
    await exBtn.click().catch(() => {});
    await page.waitForTimeout(600);
    exerciseModal = await page.evaluate(() => {
      var ov = document.getElementById('dashboard-confirm-overlay');
      return { shown: !!ov, warnsHostDisruptive: ov ? /host-disruptive/i.test(ov.innerText || '') : false };
    }).catch(e => ({ err: e.message }));
    await page.evaluate(() => {
      var ov = document.getElementById('dashboard-confirm-overlay');
      if (!ov) return;
      var btns = ov.querySelectorAll('button');
      for (var i = 0; i < btns.length; i++) { if (/cancel/i.test(btns[i].textContent)) { btns[i].click(); return; } }
    }).catch(() => {});
    await page.waitForTimeout(400);
  }

  // Catalog tab — live HuggingFace search (read-only, public API)
  await page.click('[data-models-tab="catalog"]').catch(() => {});
  await page.waitForTimeout(1000);
  let catalog = {};
  const catInput = await page.$('#catalog-search-q');
  if (catInput) {
    await page.fill('#catalog-search-q', 'qwen2.5 gguf').catch(() => {});
    await page.click('#catalog-search-btn').catch(() => {});
    await page.waitForTimeout(6000); // live HF API round-trip
    await page.screenshot({ path: OUT + '/c1-models-catalog.png', fullPage: true }).catch(() => {});
    catalog = await page.evaluate(() => {
      var body = document.body.innerText || '';
      return {
        hasCatalogHeader: /HuggingFace catalog/i.test(body),
        hasShaNote: /SHA256-verified/i.test(body),
        repoLinks: document.querySelectorAll('a[href^="https://huggingface.co/"]').length,
        installBtns: document.querySelectorAll('[data-models-install]').length
      };
    }).catch(e => ({ err: e.message }));
    // Open the install confirm modal, verify it, then CANCEL (install is a config
    // write that escapes the clone to production — never confirm).
    const instBtn = await page.$('[data-models-install]');
    if (instBtn) {
      await instBtn.click().catch(() => {});
      await page.waitForTimeout(500);
      catalog.installModal = await page.evaluate(() => {
        var ov = document.getElementById('dashboard-confirm-overlay');
        return { shown: !!ov, warnsProvenance: ov ? /SHA256-verifies|provenance pin|HuggingFace/i.test(ov.innerText || '') : false };
      }).catch(() => ({}));
      await page.evaluate(() => {
        var ov = document.getElementById('dashboard-confirm-overlay');
        if (!ov) return;
        var btns = ov.querySelectorAll('button');
        for (var i = 0; i < btns.length; i++) { if (/cancel/i.test(btns[i].textContent)) { btns[i].click(); return; } }
      }).catch(() => {});
      await page.waitForTimeout(300);
    }
  } else {
    catalog = { noInput: true };
  }

  await page.click('[data-models-tab="local"]').catch(() => {});
  await page.waitForTimeout(600);
  const backToLocal = await page.evaluate(() => /Your hardware/i.test(document.body.innerText || '')).catch(() => false);

  // Settings retirement check (read-only): Model Order tab gone; Form/Access/Agency remain.
  await page.evaluate(() => { var a = document.querySelector('a[data-page="settings"]'); if (a) a.click(); }).catch(() => {});
  await page.waitForTimeout(2000);
  const settings = await page.evaluate(() => {
    var modes = Array.prototype.map.call(document.querySelectorAll('[data-settings-mode]'), function(b) { return b.textContent.trim(); });
    return { modes: modes, hasModelOrderTab: modes.indexOf('Model Order') !== -1 };
  }).catch(e => ({ err: e.message }));
  // Configuration master-detail: section-nav + switching (read-only, don't save).
  await page.screenshot({ path: OUT + '/c2-settings-config.png', fullPage: true }).catch(() => {});
  const config = await page.evaluate(() => {
    var navBtns = Array.prototype.map.call(document.querySelectorAll('[data-settings-section]'), function(b) { return b.querySelector('span') ? b.querySelector('span').textContent.trim() : b.textContent.trim(); });
    var firstContent = (document.querySelector('.settings-config-content') || {}).innerText || '';
    return { navSections: navBtns, navCount: navBtns.length, firstContentLen: firstContent.length };
  }).catch(e => ({ err: e.message }));
  let configSwitch = {};
  const secBtns = await page.$$('[data-settings-section]');
  if (secBtns.length > 2) {
    var before = await page.evaluate(() => (document.querySelector('.settings-config-content') || {}).innerText || '').catch(() => '');
    await secBtns[2].click().catch(() => {});
    await page.waitForTimeout(900);
    var after = await page.evaluate(() => ({ active: (document.querySelector('.settings-section-nav button.active span') || {}).textContent, content: (document.querySelector('.settings-config-content') || {}).innerText || '' })).catch(() => ({}));
    configSwitch = { switched: (after.content || '') !== before && (after.content || '').length > 0, activeAfter: after.active };
  }
  // Access Control + Agency tabs (read-only render check).
  await page.evaluate(() => { var b = document.querySelector('[data-settings-mode="access"]'); if (b) b.click(); }).catch(() => {});
  await page.waitForTimeout(1200);
  const accessTab = await page.evaluate(() => { var b = document.body.innerText || ''; return { authorityMatrix: /Authority Matrix/i.test(b), securityPolicy: /Security Policy/i.test(b) }; }).catch(() => ({}));
  await page.evaluate(() => { var b = document.querySelector('[data-settings-mode="agency"]'); if (b) b.click(); }).catch(() => {});
  await page.waitForTimeout(1200);
  const agencyTab = await page.evaluate(() => { var b = document.body.innerText || ''; return { authorityBearing: /authority-bearing/i.test(b), typedConfirm: /CONFIRM AGENCY AUTHORITY CHANGE/i.test(b) }; }).catch(() => ({}));

  // C3 Observability 4-tab restructure (read-only).
  await page.evaluate(() => { var a = document.querySelector('a[data-page="metrics"]'); if (a) a.click(); }).catch(() => {});
  await page.waitForTimeout(2000);
  await page.screenshot({ path: OUT + '/c3-observability-live.png', fullPage: true }).catch(() => {});
  const obs = await page.evaluate(() => {
    var tabs = Array.prototype.map.call(document.querySelectorAll('[data-metrics-tab]'), function(b) { return b.textContent.trim(); });
    var body = document.body.innerText || '';
    return { tabs: tabs, liveChip: /\bLIVE\b/.test(body), hasPauseBtn: !!document.querySelector('[data-traces-live-toggle]') };
  }).catch(e => ({ err: e.message }));
  // Toggle the live stream (client-side state, safe).
  await page.evaluate(() => { var b = document.querySelector('[data-traces-live-toggle]'); if (b) b.click(); }).catch(() => {});
  await page.waitForTimeout(900);
  const obsPaused = await page.evaluate(() => /\bPAUSED\b/.test(document.body.innerText || '')).catch(() => false);
  // Prompt Performance retired (C3): nav item gone, legacy route redirects to
  // Observability → Performance, advisories + Generate-analysis live there.
  const effNavGone = await page.evaluate(() => !document.querySelector('a[data-page="efficiency"]')).catch(() => false);
  // Performance tab hosts the rehomed Generate-analysis action (recommendations.generate).
  await page.evaluate(() => { var b = document.querySelector('[data-metrics-tab="overview"]'); if (b) b.click(); }).catch(() => {});
  await page.waitForTimeout(1500);
  await page.screenshot({ path: OUT + '/c3-performance-advisories.png', fullPage: true }).catch(() => {});
  const effGenBtn = await page.evaluate(() => !!document.querySelector('[data-perf-gen-advisories]')).catch(() => false);
  // Legacy #efficiency hash redirects to Observability (metrics tabs visible, no efficiency-only DOM).
  await page.evaluate(() => { location.hash = '#efficiency'; }).catch(() => {});
  await page.waitForTimeout(1500);
  const effRedirect = await page.evaluate(() => {
    var onMetrics = document.querySelectorAll('[data-metrics-tab]').length === 4;
    var effDom = !!document.querySelector('[data-eff-tab]');
    return { onObservability: onMetrics, effDomPresent: effDom };
  }).catch(() => ({}));
  const obsPerf = await page.evaluate(() => { var t = document.querySelector('.tabs button.active'); return { active: t ? t.textContent.trim() : null, hasContent: (document.getElementById('content') || {}).innerText.length > 200 }; }).catch(() => ({}));

  // D1: Scheduler calendar — compact dots, no repeated labels, error days flagged.
  await page.evaluate(() => { var a = document.querySelector('a[data-page="scheduler"]'); if (a) a.click(); }).catch(() => {});
  await page.waitForTimeout(2500);
  await page.screenshot({ path: OUT + '/d1-scheduler.png', fullPage: true }).catch(() => {});
  const scheduler = await page.evaluate(() => ({
    hasCalendar: !!document.querySelector('.cal-grid'),
    dots: document.querySelectorAll('.cal-dot').length,
    oldLabels: document.querySelectorAll('.cal-evt').length,
    errorDays: document.querySelectorAll('.cal-day.has-error').length,
    jobsListed: document.querySelectorAll('.cal-legend-item').length
  })).catch(e => ({ err: e.message }));

  // D3: Tasks — system card/chip/dot language + collapsed identical tasks.
  await page.evaluate(() => { var a = document.querySelector('a[data-page="tasks"]'); if (a) a.click(); }).catch(() => {});
  await page.waitForTimeout(2200);
  await page.screenshot({ path: OUT + '/d3-tasks.png', fullPage: true }).catch(() => {});
  const tasks = await page.evaluate(() => ({
    hasKanban: !!document.querySelector('.task-kanban, .task-lane, .task-col'),
    colDots: document.querySelectorAll('.task-col-head .status-dot').length,
    cardDots: document.querySelectorAll('.task-card-title .status-dot').length,
    collapsedCards: document.querySelectorAll('.task-card-count').length,
    cards: document.querySelectorAll('.task-card').length
  })).catch(e => ({ err: e.message }));

  // D5: Agents — workspace collision-free labels + differentiated tabs (Subagents).
  await page.evaluate(() => { var a = document.querySelector('a[data-page="agents"]'); if (a) a.click(); }).catch(() => {});
  await page.waitForTimeout(1500);
  const agentTabs = await page.evaluate(() => Array.prototype.map.call(document.querySelectorAll('[data-agents-tab]'), function(b) { return b.textContent.trim(); })).catch(() => []);
  await page.evaluate(() => { var b = document.querySelector('[data-agents-tab="workspace"]'); if (b) b.click(); }).catch(() => {});
  await page.waitForTimeout(3000); // let the canvas engine animate several frames
  await page.screenshot({ path: OUT + '/d5-workspace.png', fullPage: true }).catch(() => {});
  const workspace = await page.evaluate(() => {
    var c = document.getElementById('ws-canvas');
    // The greedy label engine tracks drawn-label rects per frame; pull the live engine.
    var eng = window.workspace || (window.App && window.App._workspace);
    var labelRects = (eng && eng._labelRects) ? eng._labelRects.length : -1;
    // verify no two tracked label rects overlap (collision-free invariant)
    var overlap = false;
    if (eng && eng._labelRects) { var r = eng._labelRects; for (var i = 0; i < r.length; i++) for (var j = i + 1; j < r.length; j++) { var a = r[i], b = r[j]; if (a.x < b.x + b.w && a.x + a.w > b.x && a.y < b.y + b.h && a.y + a.h > b.y) overlap = true; } }
    return { hasCanvas: !!c, labelRects: labelRects, anyOverlap: overlap };
  }).catch(e => ({ err: e.message }));

  // D4: Themes — text scrim for legibility over artwork (Skills → Catalog).
  await page.evaluate(() => { var a = document.querySelector('a[data-page="skills"]'); if (a) a.click(); }).catch(() => {});
  await page.waitForTimeout(1500);
  await page.evaluate(() => { var b = document.querySelector('[data-skills-tab="catalog"]'); if (b) b.click(); }).catch(() => {});
  await page.waitForTimeout(3500);
  await page.screenshot({ path: OUT + '/d4-themes.png', fullPage: true }).catch(() => {});
  const themes = await page.evaluate(() => {
    var cards = document.querySelectorAll('[data-theme-install],[data-theme-uninstall]');
    // a theme card whose text sits on an rgba scrim div
    var scrims = 0;
    document.querySelectorAll('div').forEach(function(d) { var bg = d.getAttribute('style') || ''; if (/background:\s*rgba\(/.test(bg) && /border-radius:6px/.test(bg)) scrims++; });
    return { themeButtons: cards.length, scrimPanels: scrims };
  }).catch(e => ({ err: e.message }));

  // B3: guidance priority — on overview, never 3 stacked guidance elements.
  await page.evaluate(() => { var a = document.querySelector('a[data-page="overview"]'); if (a) a.click(); }).catch(() => {});
  await page.waitForTimeout(2000);
  const b3 = await page.evaluate(() => {
    var att = document.getElementById('ov-attention');
    var attVisible = !!(att && att.style.display !== 'none' && (att.innerHTML || '').trim());
    var slot = document.getElementById('hint-pref-slot');
    var hintsVisible = !!(slot && slot.querySelector('.hint-pref-inline'));
    var strip = !!document.querySelector('.info-banner, [class*="info-strip"], .page-info-strip') || /Hints call out useful|Manage |Track |Inspect /.test((document.querySelector('.content')||{}).innerText || document.body.innerText || '');
    // B3 invariant: at most one of {attention, hints}
    return { attVisible: attVisible, hintsVisible: hintsVisible, bothHighPriority: attVisible && hintsVisible };
  }).catch(e => ({ err: e.message }));

  // E1: command palette — open via ⌘K, search, navigate.
  await page.keyboard.press('Meta+k').catch(() => {});
  await page.waitForTimeout(600);
  let palette = await page.evaluate(() => ({ open: !!document.getElementById('cmdk-overlay'), items: document.querySelectorAll('.cmdk-item').length })).catch(() => ({}));
  if (!palette.open) { await page.evaluate(() => { var b = document.getElementById('cmdk-open'); if (b) b.click(); }).catch(() => {}); await page.waitForTimeout(500); palette = await page.evaluate(() => ({ open: !!document.getElementById('cmdk-overlay'), items: document.querySelectorAll('.cmdk-item').length })).catch(() => ({})); }
  await page.fill('#cmdk-input', 'wallet').catch(() => {});
  await page.waitForTimeout(500);
  await page.screenshot({ path: OUT + '/e1-command-palette.png', fullPage: true }).catch(() => {});
  const paletteFiltered = await page.evaluate(() => {
    var items = Array.prototype.map.call(document.querySelectorAll('.cmdk-item .cmdk-label'), function(e) { return e.textContent; });
    return { count: items.length, hasWallet: items.some(function(t) { return /wallet/i.test(t); }) };
  }).catch(() => ({}));
  await page.keyboard.press('Enter').catch(() => {});
  await page.waitForTimeout(1200);
  const paletteNav = await page.evaluate(() => ({ closed: !document.getElementById('cmdk-overlay'), onWallet: /Transaction history/i.test(document.body.innerText || '') })).catch(() => ({}));

  // D2: Wallet — balances/caps lead, revenue panels collapsed, ledger filter+paginate.
  await page.evaluate(() => { var a = document.querySelector('a[data-page="wallet"]'); if (a) a.click(); }).catch(() => {});
  await page.waitForTimeout(2500);
  await page.screenshot({ path: OUT + '/d2-wallet.png', fullPage: true }).catch(() => {});
  const wallet = await page.evaluate(() => {
    var body = document.body.innerText || '';
    return {
      hasBalances: /Balances/i.test(body),
      hasTreasury: /Treasury Policy/i.test(body),
      revenueNotConfigured: /Revenue automation[\s\S]{0,40}Not configured/i.test(body),
      hasTxFilter: !!document.getElementById('wallet-tx-filter'),
      hasLedger: /Transaction history/i.test(body),
      seedPanelsInline: (body.match(/Seed Exercise|Revenue Strategy Summary|Revenue Feedback/gi) || []).length
    };
  }).catch(e => ({ err: e.message }));

  console.log('NAV_OK', navOk);
  console.log('LOCAL', JSON.stringify(local));
  console.log('ENABLE', JSON.stringify(enable));
  console.log('CONCIERGE', JSON.stringify(concierge));
  console.log('ROUTING', JSON.stringify(routing));
  console.log("PROVIDERS", JSON.stringify(providers));
  console.log("COMPARISON", JSON.stringify(comparison));
  console.log("EXERCISE_MODAL", JSON.stringify(exerciseModal));
  console.log("CATALOG", JSON.stringify(catalog));
  console.log('BACK_TO_LOCAL', backToLocal);
  console.log('SETTINGS', JSON.stringify(settings));
  console.log('CONFIG', JSON.stringify(config));
  console.log('CONFIG_SWITCH', JSON.stringify(configSwitch));
  console.log('ACCESS_TAB', JSON.stringify(accessTab));
  console.log('AGENCY_TAB', JSON.stringify(agencyTab));
  console.log('OBS', JSON.stringify(obs));
  console.log('OBS_PAUSED', obsPaused);
  console.log('EFF_NAV_GONE', effNavGone);
  console.log('EFF_REDIRECT', JSON.stringify(effRedirect));
  console.log('EFF_GEN_BTN', effGenBtn);
  console.log('SCHEDULER', JSON.stringify(scheduler));
  console.log('TASKS', JSON.stringify(tasks));
  console.log('THEMES', JSON.stringify(themes));
  console.log('AGENT_TABS', JSON.stringify(agentTabs));
  console.log('WORKSPACE', JSON.stringify(workspace));
  console.log('B3', JSON.stringify(b3));
  console.log('PALETTE', JSON.stringify(palette));
  console.log('PALETTE_FILTERED', JSON.stringify(paletteFiltered));
  console.log('PALETTE_NAV', JSON.stringify(paletteNav));
  console.log('WALLET', JSON.stringify(wallet));
  console.log('OBS_PERF', JSON.stringify(obsPerf));
  console.log('ERRORS', errors.length ? JSON.stringify(errors.slice(0, 8)) : 'none');
  await browser.close();
})().catch(e => { console.log('FATAL', e.message); process.exit(1); });
