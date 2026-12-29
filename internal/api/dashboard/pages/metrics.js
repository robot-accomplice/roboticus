  Object.assign(App, {
    _metricsTab: 'traces',
    renderMetrics: function() {
      var metricsTab = App._metricsTab || 'traces';
      // C3: Observability adopts the Settings.dc.html four-tab structure (Live Traces ·
      // Performance · Delegation · Errors & Logs). Tab values keep their internal names
      // (traces/overview/delegation/flight) so the existing renderers are reused; the
      // old Model-Selection-Log / Request-Log dump tabs are retired (folded into Live
      // Traces + the per-turn trace drawer).
      var tabBar = '<div class="tabs" style="margin-bottom:1rem">'
        + '<button class="' + (metricsTab === 'traces' ? 'active' : '') + '" data-metrics-tab="traces">Live Traces</button>'
        + '<button class="' + (metricsTab === 'overview' ? 'active' : '') + '" data-metrics-tab="overview">Performance</button>'
        + '<button class="' + (metricsTab === 'delegation' ? 'active' : '') + '" data-metrics-tab="delegation">Delegation</button>'
        + '<button class="' + (metricsTab === 'flight' ? 'active' : '') + '" data-metrics-tab="flight">Errors &amp; Logs</button>'
        + '</div>';
      if (metricsTab === 'traces') { return App.renderMetricsTraces(tabBar); }
      if (metricsTab === 'flight') { return App.renderMetricsFlight(tabBar); }
      if (metricsTab === 'delegation') { return App.renderMetricsDelegation(tabBar); }
      if (!App._wsStatsCache) App._wsSubscribe(['stats']);
      if (!App._recommendationsSnapshot) App._wsSubscribe(['recommendations']);
      return Promise.all([
        Promise.resolve((App._wsStatsCache && App._wsStatsCache.costs) || { costs: [] }),
        Promise.resolve((App._wsStatsCache && App._wsStatsCache.transactions) || { transactions: [] }),
        Promise.resolve((App._wsStatsCache && App._wsStatsCache.capacity) || { providers: {} }),
        Promise.resolve((App._wsStatsCache && App._wsStatsCache.model_selections) || { events: [] })
      ]).then(function(arr) {
        stackedId = 0;
        var costs = arr[0].costs || []; var txs = arr[1].transactions || []; var capacity = arr[2].providers || {};
        var modelSelections = arr[3].events || [];
        var providerCosts = {}; var providerTokens = {};
        var activeProviders = PROVIDERS.slice();
        var now = new Date(); var xLabels = [];
        for (var i = 0; i < 24; i++) { var h = (now.getHours() - 23 + i + 24) % 24; xLabels.push(String(h).padStart(2, '0') + ':00'); }
        // Discover all providers from actual data first
        costs.forEach(function(c) { var p = (c.provider || '').toLowerCase(); if (p && activeProviders.indexOf(p) === -1) activeProviders.push(p); });
        activeProviders.forEach(function(p) { providerCosts[p] = []; providerTokens[p] = []; for (var i = 0; i < 24; i++) { providerCosts[p].push(0); providerTokens[p].push(0); } });
        costs.forEach(function(c) {
          var p = (c.provider || '').toLowerCase();
          if (!p || !providerCosts[p]) p = activeProviders[0] || 'unknown';
          var costVal = Number(c.cost) || 0;
          var tokVal = (Number(c.tokens_in) || 0) + (Number(c.tokens_out) || 0);
          var bucket = 0;
          if (c.created_at) {
            var d = new Date(c.created_at);
            if (!isNaN(d.getTime())) {
              var hoursAgo = (now.getTime() - d.getTime()) / 3600000;
              bucket = Math.max(0, Math.min(23, 23 - Math.floor(hoursAgo)));
            }
          }
          providerCosts[p][bucket] += costVal;
          providerTokens[p][bucket] += tokVal;
        });

        // §01 in-palette fallback hues (resolved to hex for canvas, which can't read
        // CSS vars). Tracks theme reassignment via getComputedStyle.
        var _perfCS = getComputedStyle(document.documentElement);
        function _perfTok(n, fb) { return (_perfCS.getPropertyValue(n).trim() || fb); }
        var FALLBACK_COLORS = [_perfTok('--accent', '#c180ff'), _perfTok('--tertiary', '#7de9ff'), _perfTok('--success', '#22c55e'), _perfTok('--warning', '#eab308'), _perfTok('--error', '#fd6f85'), _perfTok('--outline', '#65759e')];
        function pColor(p) { return PROVIDER_COLORS[p] || FALLBACK_COLORS[activeProviders.indexOf(p) % FALLBACK_COLORS.length] || _perfTok('--outline', '#9baad6'); }
        var providerTotals = {}; var providerTotalTokens = {};
        activeProviders.forEach(function(p) {
          providerTotals[p] = providerCosts[p].reduce(function(a, b) { return a + b; }, 0);
          providerTotalTokens[p] = providerTokens[p].reduce(function(a, b) { return a + b; }, 0);
        });
        // Filter to providers with actual activity for cleaner charts
        var chartProviders = activeProviders.filter(function(p) { return providerTotals[p] > 0 || providerTotalTokens[p] > 0; });
        if (chartProviders.length === 0) chartProviders = activeProviders.slice(0, 3);
        var chartColors = {}; chartProviders.forEach(function(p) { chartColors[p] = pColor(p); });
        var totalCost = activeProviders.reduce(function(s, p) { return s + providerTotals[p]; }, 0);
        var totalTokens = activeProviders.reduce(function(s, p) { return s + providerTotalTokens[p]; }, 0);

        var costChart = '<div class="card" style="margin-bottom:1rem;padding-bottom:0.75rem"><div class="card-title">Cost by Provider (24h)</div><div style="display:flex;align-items:baseline;gap:0.75rem;margin-bottom:0.25rem"><div class="card-value">$' + totalCost.toFixed(2) + '</div><span style="font-size:0.75rem;color:var(--muted)">' + costs.length + ' requests</span></div>' + renderStackedArea(providerCosts, chartProviders, chartColors, { height: 180, yAxis: true, xLabels: xLabels, yFormat: function(v) { return '$' + v.toFixed(3); } }) + '<div class="metrics-legend">';
        chartProviders.forEach(function(p) { var pct = totalCost > 0 ? (providerTotals[p] / totalCost * 100).toFixed(0) : '0'; costChart += '<div class="metrics-legend-item"><div class="metrics-legend-dot" style="background:' + pColor(p) + '"></div>' + p + '<span class="metrics-legend-val">$' + providerTotals[p].toFixed(3) + ' (' + pct + '%)</span></div>'; });
        costChart += '</div></div>';

        var tokenChart = '<div class="card" style="margin-bottom:1rem;padding-bottom:0.75rem"><div class="card-title">Token Volume by Provider (24h)</div><div style="display:flex;align-items:baseline;gap:0.75rem;margin-bottom:0.25rem"><div class="card-value">' + Math.round(totalTokens).toLocaleString() + '</div><span style="font-size:0.75rem;color:var(--muted)">tokens total</span></div>' + renderStackedArea(providerTokens, chartProviders, chartColors, { height: 140, yAxis: true, xLabels: xLabels, yFormat: function(v) { return v >= 1000 ? (v / 1000).toFixed(1) + 'k' : Math.round(v).toString(); } }) + '<div class="metrics-legend">';
        chartProviders.forEach(function(p) { tokenChart += '<div class="metrics-legend-item"><div class="metrics-legend-dot" style="background:' + pColor(p) + '"></div>' + p + '<span class="metrics-legend-val">' + Math.round(providerTotalTokens[p]).toLocaleString() + '</span></div>'; });
        tokenChart += '</div></div>';

        var avgCost = costs.length ? (totalCost / costs.length).toFixed(4) : '0';
        var statGrid = '<div class="metrics-summary-grid"><div class="metrics-stat"><div class="metrics-stat-label">Avg / request</div><div class="metrics-stat-value">$' + avgCost + '</div></div>';
        chartProviders.forEach(function(p) { statGrid += '<div class="metrics-stat"><div class="metrics-stat-label">' + p + ' share</div><div class="metrics-stat-value" style="color:' + pColor(p) + '">' + (totalCost > 0 ? (providerTotals[p] / totalCost * 100).toFixed(0) : '0') + '%</div></div>'; });
        statGrid += '</div>';

        // --- Performance KPIs from real per-request latency (F1) ------------------
        // costs[].latency_ms is the only per-request latency the snapshot carries.
        // Lead with latency/throughput; cost stays as a clearly-labeled section below.
        function pctile(sorted, q) {
          if (!sorted.length) return 0;
          var idx = Math.min(sorted.length - 1, Math.floor(q * (sorted.length - 1)));
          return sorted[idx];
        }
        var lats = costs.map(function(c) { return Number(c.latency_ms) || 0; }).filter(function(v) { return v > 0; }).sort(function(a, b) { return a - b; });
        var hasLat = lats.length > 0;
        var p50 = pctile(lats, 0.5), p95 = pctile(lats, 0.95);
        function fmtMs(ms) { return ms >= 1000 ? (ms / 1000).toFixed(ms >= 10000 ? 0 : 2) + 's' : Math.round(ms) + 'ms'; }
        // Throughput: requests in the last hour from created_at.
        var lastHour = 0;
        costs.forEach(function(c) { var d = c.created_at ? new Date(c.created_at) : null; if (d && !isNaN(d.getTime()) && (now.getTime() - d.getTime()) <= 3600000) lastHour++; });
        var kpiDefs = [
          ['p50 latency', hasLat ? fmtMs(p50) : 'n/a', hasLat ? 'var(--text)' : 'var(--outline)'],
          ['p95 latency', hasLat ? fmtMs(p95) : 'n/a', hasLat ? (p95 > 2800 ? 'var(--error)' : p95 > 1800 ? 'var(--warning)' : 'var(--text)') : 'var(--outline)'],
          ['Throughput', lastHour + '/hr', 'var(--text)'],
          ['Requests (24h)', formatCount(costs.length), 'var(--text)'],
          ['Tokens (24h)', formatCount(totalTokens), 'var(--text)'],
          ['Cost (24h)', '$' + totalCost.toFixed(2), 'var(--text)']
        ];
        var kpiStrip = '<div class="metrics-summary-grid" style="grid-template-columns:repeat(auto-fill,minmax(150px,1fr))">'
          + kpiDefs.map(function(k) { return '<div class="metrics-stat"><div class="metrics-stat-label">' + k[0] + '</div><div class="metrics-stat-value" style="color:' + k[2] + '">' + esc(k[1]) + '</div></div>'; }).join('')
          + '</div>';

        // Per-model breakdown: share / p50 / p95 / cost. Error-rate column is omitted
        // because the costs table records no per-request success/error flag.
        var byModel = {};
        costs.forEach(function(c) {
          var key = (c.model || c.provider || 'unknown');
          var m = byModel[key] || (byModel[key] = { model: key, provider: (c.provider || '').toLowerCase(), count: 0, cost: 0, lats: [] });
          m.count++; m.cost += Number(c.cost) || 0;
          var l = Number(c.latency_ms) || 0; if (l > 0) m.lats.push(l);
        });
        var modelList = Object.keys(byModel).map(function(k) { return byModel[k]; }).sort(function(a, b) { return b.count - a.count; });
        var maxModelCount = modelList.reduce(function(mx, m) { return Math.max(mx, m.count); }, 1);
        var modelRows = modelList.map(function(m) {
          m.lats.sort(function(a, b) { return a - b; });
          var mp50 = pctile(m.lats, 0.5), mp95 = pctile(m.lats, 0.95);
          var loc = (m.provider === 'ollama' || m.provider === 'local' || m.provider === 'localruntime' || m.provider === 'llamacpp') ? 'local' : 'cloud';
          var shareW = Math.round(m.count / maxModelCount * 100);
          var sharePct = costs.length ? Math.round(m.count / costs.length * 100) : 0;
          return '<tr>'
            + '<td><span style="display:inline-flex;align-items:center;gap:7px"><span class="status-dot ' + (loc === 'local' ? 'success' : 'neutral') + '" style="background:' + (loc === 'local' ? 'var(--tertiary)' : 'var(--accent)') + '"></span><span class="dt-mono">' + esc(m.model) + '</span></span></td>'
            + '<td><span style="display:flex;align-items:center;gap:8px"><span style="flex:1;min-width:50px;height:6px;border-radius:3px;background:var(--surface-4);overflow:hidden"><span style="display:block;height:6px;border-radius:3px;width:' + shareW + '%;background:var(--accent)"></span></span><span class="dt-mono" style="color:var(--muted);width:34px;text-align:right">' + sharePct + '%</span></span></td>'
            + '<td style="text-align:right" class="dt-mono">' + (m.lats.length ? fmtMs(mp50) : '—') + '</td>'
            + '<td class="dt-mono" style="text-align:right;color:' + (mp95 > 2800 ? 'var(--error)' : 'var(--muted)') + '">' + (m.lats.length ? fmtMs(mp95) : '—') + '</td>'
            + '<td style="text-align:right" class="dt-mono">$' + m.cost.toFixed(3) + '</td>'
            + '</tr>';
        }).join('');
        var modelBreakdown = '<div class="card" style="margin-bottom:1.25rem"><div class="card-title">Per-model breakdown</div>'
          + '<p style="color:var(--muted);font-size:0.78rem;margin:0.25rem 0 0.75rem">Traffic share, latency and spend by model (24h). Routing order is set on the Models page.</p>'
          + '<div class="table-wrap"><table class="dt"><thead><tr><th>Model</th><th>Share</th><th style="text-align:right">p50</th><th style="text-align:right">p95</th><th style="text-align:right">Cost</th></tr></thead><tbody>'
          + (modelRows || '<tr><td colspan="5">' + emptyState('No request metrics yet.') + '</td></tr>')
          + '</tbody></table></div></div>';

        var txRows = txs.map(function(t) { return '<tr><td class="card-mono">' + esc(t.tx_type || '') + '</td><td>' + esc((t.amount || '') + ' ' + (t.currency || '')) + '</td><td>' + esc(t.counterparty || '') + '</td><td>' + esc(t.created_at || '') + '</td></tr>'; }).join('');
        var costRows = costs.slice(0, 20).map(function(c) { var pColor = PROVIDER_COLORS[(c.provider || '').toLowerCase()] || 'var(--muted)'; return '<tr><td class="card-mono">' + esc(truncate(c.id, 10)) + '</td><td>' + esc(c.model || '') + '</td><td><span style="color:' + pColor + '">' + esc(c.provider || '') + '</span></td><td>' + (c.tokens_in || 0) + '</td><td>' + (c.tokens_out || 0) + '</td><td>$' + Number(c.cost || 0).toFixed(6) + '</td><td>' + esc(c.created_at || '') + '</td></tr>'; }).join('');
        var capNames = Object.keys(capacity).sort();
        var capRows = capNames.map(function(name) {
          var p = capacity[name] || {};
          var headroom = Number(p.headroom || 0);
          var hasLimits = !!(p.tpm_limit || p.rpm_limit);
          var state = String(p.state || '').toLowerCase();
          var healthState = String(p.health_state || '').toLowerCase();
          var pressureLabel = 'unknown';
          var pressureClass = 'muted';
          var pressureTitle = p.reason || 'No configured capacity or availability signal is available for this provider.';
          if (p.credit_tripped) {
            pressureLabel = 'credit exhausted'; pressureClass = 'error'; pressureTitle = 'The provider reported credit exhaustion.';
          } else if (p.configured === false) {
            pressureLabel = 'not configured'; pressureClass = 'muted'; pressureTitle = 'The provider is known but not configured for this runtime.';
          } else if (p.sustained_hot || state === 'open' || healthState === 'unavailable') {
            pressureLabel = 'unavailable'; pressureClass = 'error'; pressureTitle = 'The provider circuit is open or sustained capacity pressure is active.';
          } else if (p.near_capacity || state === 'half-open' || state === 'half_open' || healthState === 'degraded') {
            pressureLabel = 'near limit'; pressureClass = 'warning'; pressureTitle = 'The provider is partially available and should be treated as constrained.';
          } else if (hasLimits) {
            pressureLabel = 'available'; pressureClass = 'success'; pressureTitle = 'The provider has configured limits and no current capacity pressure.';
          }
          var pressure = '<span class="badge ' + pressureClass + '" title="' + esc(pressureTitle) + '">' + esc(pressureLabel) + '</span>';
          var tpm = p.tpm_limit ? (Math.round((p.token_utilization || 0) * 100) + '% (' + (p.tokens_used || 0).toLocaleString() + '/' + (p.tpm_limit || 0).toLocaleString() + ')') : 'n/a';
          var rpm = p.rpm_limit ? (Math.round((p.request_utilization || 0) * 100) + '% (' + (p.requests_used || 0).toLocaleString() + '/' + (p.rpm_limit || 0).toLocaleString() + ')') : 'n/a';
          return '<tr><td class="card-mono">' + esc(name) + '</td><td>' + Math.round(headroom * 100) + '%</td><td>' + pressure + '</td><td>' + esc(tpm) + '</td><td>' + esc(rpm) + '</td></tr>';
        }).join('');
        var capacityTable = '<p style="margin:1.25rem 0 0.5rem;color:var(--muted);font-size:0.75rem;text-transform:uppercase;letter-spacing:0.06em">Capacity & Headroom</p>'
          + '<div class="table-wrap" style="margin-bottom:1.25rem"><table><thead><tr><th>Provider</th><th>Headroom</th><th>State</th><th>TPM Utilization</th><th>RPM Utilization</th></tr></thead><tbody>'
          + (capRows || '<tr><td colspan="5" style="color:var(--muted)">No capacity limits configured.</td></tr>')
          + '</tbody></table></div>';

        var selectionRows = modelSelections.map(function(ms) {
          var strategy = ms.strategy || 'unknown';
          var cands = (ms.candidates || []).length;
          return '<tr>'
            + '<td class="card-mono">' + esc(truncate(ms.turn_id || '', 10)) + '</td>'
            + '<td class="card-mono">' + esc(ms.selected_model || '') + '</td>'
            + '<td>' + esc(strategy) + '</td>'
            + '<td>' + cands + '</td>'
            + '<td>' + esc(ms.complexity || '') + '</td>'
            + '<td>' + esc(ms.created_at || '') + '</td>'
            + '</tr>';
        }).join('');
        var selectionTable = '<p style="margin:1.25rem 0 0.5rem;color:var(--muted);font-size:0.75rem;text-transform:uppercase;letter-spacing:0.06em">Live Model Selection Log</p>'
          + '<div class="table-wrap" style="margin-bottom:1.25rem"><table><thead><tr><th>Turn</th><th>Selected Model</th><th>Strategy</th><th>Candidates</th><th>Complexity</th><th>Time</th></tr></thead><tbody>'
          + (selectionRows || '<tr><td colspan="6" style="color:var(--muted)">No model selection traces yet.</td></tr>')
          + '</tbody></table></div>';

        var tabContent = '';
        if (metricsTab === 'selection') {
          tabContent = selectionTable;
        } else if (metricsTab === 'requests') {
          tabContent = '<p style="margin:1.25rem 0 0.5rem;color:var(--muted);font-size:0.75rem;text-transform:uppercase;letter-spacing:0.06em">Transactions</p><div class="table-wrap" style="margin-bottom:1.25rem"><table><thead><tr><th>Type</th><th>Amount</th><th>Counterparty</th><th>Time</th></tr></thead><tbody>' + txRows + '</tbody></table></div>'
            + '<p style="margin-bottom:0.5rem;color:var(--muted);font-size:0.75rem;text-transform:uppercase;letter-spacing:0.06em">Request log</p><div class="table-wrap"><table><thead><tr><th>ID</th><th>Model</th><th>Provider</th><th>In</th><th>Out</th><th>Cost</th><th>Time</th></tr></thead><tbody>' + costRows + '</tbody></table></div>';
        } else {
          // Advisories — folded from Prompt Performance → Recommendations (C3).
          var recs = ((App._recommendationsSnapshot || {}).recommendations) || [];
          var advFg = function(p) { p = String(p || '').toLowerCase(); return (p === 'high' || p === 'critical') ? 'var(--error)' : p === 'medium' ? 'var(--warning)' : 'var(--muted)'; };
          var advBg = function(p) { p = String(p || '').toLowerCase(); return (p === 'high' || p === 'critical') ? 'color-mix(in srgb, var(--error) 14.000000000000002%, transparent)' : p === 'medium' ? 'rgba(234,179,8,0.14)' : 'rgba(120,130,160,0.14)'; };
          var advItems = recs.length
            ? recs.map(function(r) { return '<div style="padding:8px 0;border-top:1px solid var(--border-ghost);display:flex;gap:10px;align-items:flex-start"><span class="badge" style="font-size:0.55rem;background:' + advBg(r.priority) + ';color:' + advFg(r.priority) + ';flex-shrink:0;text-transform:uppercase">' + esc(r.priority || 'info') + '</span><div style="min-width:0"><div style="font-size:0.82rem;color:var(--text)">' + esc(r.title || '') + '</div>' + (r.action ? '<div style="font-size:0.74rem;color:var(--muted);margin-top:2px">' + esc(r.action) + '</div>' : '') + '</div></div>'; }).join('')
            : '<div style="padding:8px 0;border-top:1px solid var(--border-ghost);color:var(--muted);font-size:0.78rem">No advisories yet. Generate an analysis from current prompt-performance metrics.</div>';
          var advisoriesBlock = '<div class="card" style="margin-bottom:1.25rem"><div class="card-title" style="display:flex;align-items:center;justify-content:space-between;gap:8px">Advisories <button class="btn secondary" data-perf-gen-advisories="1" style="font-size:0.62rem;padding:0.25rem 0.6rem">Generate analysis</button></div>' + advItems + '</div>';
          // Lead with latency/throughput KPIs + per-model latency breakdown (F1).
          // The hero's prompt scorecard has no backend source yet, so it is omitted
          // (see report) rather than faked. Cost/token spend is demoted to a clearly
          // labeled section below — it is real data, just not "performance".
          var spendHeading = '<p style="margin:0.5rem 0 0.5rem;color:var(--muted);font-size:0.7rem;text-transform:uppercase;letter-spacing:0.08em">Spend & tokens</p>';
          tabContent = '<div style="max-width:1120px">' + kpiStrip + modelBreakdown + advisoriesBlock + spendHeading + costChart + tokenChart + statGrid + capacityTable + '</div>';
        }
        return tabBar + tabContent;
      });
    },

    // --- Live Traces helpers (F2/F3) ------------------------------------------
    // Resolve a route (provider/model) for a trace from its inference-stage
    // metadata. The runtime records inference.model / inference.provider on the
    // inference stage (same keys the Decision-Flow detail view reads). Returns
    // {label, loc} where loc is 'local' for ollama/local providers, else 'cloud'.
    _traceRoute: function(trace) {
      var stages = traceStageList(trace);
      for (var i = 0; i < stages.length; i++) {
        var meta = (stages[i] && stages[i].metadata) || {};
        var model = meta['inference.model'] || '';
        if (!model) continue;
        var provider = String(meta['inference.provider'] || '').toLowerCase();
        var loc = (provider === 'ollama' || provider === 'local' || provider === 'localruntime' || provider === 'llamacpp') ? 'local' : 'cloud';
        return { label: (provider ? provider + '/' : '') + model, loc: loc };
      }
      return null;
    },
    // Trace status from recorded stage outcomes (mirrors server HealthFromStages):
    // any failed stage -> error; otherwise slow if over the latency budget; else ok.
    _traceStatus: function(trace) {
      var stages = traceStageList(trace);
      for (var i = 0; i < stages.length; i++) {
        var oc = String((stages[i] && (stages[i].outcome || stages[i].status)) || '').toLowerCase();
        if (oc === 'error' || oc === 'failed' || oc === 'fail' || oc === 'timeout') return 'error';
      }
      var ms = Number(trace && trace.total_ms) || 0;
      return ms > 2800 ? 'slow' : 'ok';
    },

    renderMetricsTraces: function(tabBar) {
      var self = this;
      var selectedSession = App._tracesSessionId || '';
      var filter = App._tracesFilter || 'all';
      if (!App._sessionsSnapshot) App._wsSubscribe(['sessions']);
      if (!App._tracesSnapshot) App._wsSubscribe(['traces']);
      return Promise.resolve(App._sessionsSnapshot || { sessions: [] }).then(function(data) {
        var sessions = data.sessions || [];
        // Index sessions so a trace row can resolve a human topic via sessionTraceLabel (F2).
        var sessionById = {};
        sessions.forEach(function(s) { sessionById[s.id || s.session_id || ''] = s; });
        var sessionOpts = sessions.map(function(s) {
          var sid = s.id || s.session_id || '';
          var label = sessionTraceLabel(s);
          return '<option value="' + esc(sid) + '"' + (selectedSession === sid ? ' selected' : '') + '>' + esc(label) + '</option>';
        }).join('');
        var live = self._tracesLive !== false;
        var liveChip = '<span style="display:inline-flex;align-items:center;gap:7px;padding:5px 11px;background:var(--surface-3);border:1px solid var(--border-ghost);border-radius:3px;font-family:var(--font-headline);font-size:0.58rem;letter-spacing:0.1em;color:' + (live ? 'var(--success)' : 'var(--muted)') + '"><span class="status-dot' + (live ? ' live' : ' neutral') + '"></span>' + (live ? 'LIVE' : 'PAUSED') + '</span>';
        // Hero filter chips (All / OK / Slow / Errors) \u2014 pill row, \u00a708.
        var chipDefs = [['all', 'All'], ['ok', 'OK'], ['slow', 'Slow'], ['error', 'Errors']];
        var chips = chipDefs.map(function(c) {
          var on = filter === c[0];
          return '<button data-traces-filter="' + c[0] + '" style="padding:5px 13px;border-radius:999px;border:1px solid ' + (on ? 'var(--accent)' : 'var(--border-ghost)') + ';background:' + (on ? 'var(--accent-dim)' : 'transparent') + ';color:' + (on ? 'var(--accent)' : 'var(--muted)') + ';font-family:var(--font-headline);font-size:0.62rem;font-weight:' + (on ? '600' : '500') + ';letter-spacing:0.04em;cursor:pointer">' + c[1] + '</button>';
        }).join('');
        return Promise.resolve(App._tracesSnapshot || { traces: [] }).then(function(td) {
          var traces = (td.traces || []).filter(function(t) { return !selectedSession || t.session_id === selectedSession; });
          traces = traces.filter(function(t) { return filter === 'all' || self._traceStatus(t) === filter; }).slice(0, 30);
          var maxLat = 1;
          traces.forEach(function(t) { maxLat = Math.max(maxLat, Number(t.total_ms) || 0); });
          var headerRow = '<div style="display:flex;align-items:center;justify-content:space-between;gap:14px;flex-wrap:wrap;margin-bottom:1rem">'
            + '<div style="display:flex;gap:7px;flex-wrap:wrap;align-items:center">'
            + '<label style="font-size:0.8125rem;color:var(--muted);margin-right:0.25rem">Session:</label>'
            + '<select id="traces-session-select" style="font-size:0.8125rem;padding:0.3rem 0.6rem;border:1px solid var(--border-ghost);border-radius:4px;background:var(--surface);color:var(--text);font-family:var(--font-mono);max-width:22rem"><option value="">All sessions</option>' + sessionOpts + '</select>'
            + chips
            + '</div>'
            + '<div style="display:flex;align-items:center;gap:10px">'
            + '<span style="font-family:var(--font-mono);font-size:0.7rem;color:var(--outline)">' + traces.length + ' traces</span>'
            + '<button class="btn secondary" data-traces-live-toggle="1" style="font-size:0.7rem;padding:0.3rem 0.7rem">' + (live ? 'Pause' : 'Resume') + '</button>'
            + liveChip
            + '</div></div>';
          var rows = traces.map(function(t) {
            var hasDiagnostics = t.has_diagnostics ? '1' : '0';
            var sess = sessionById[t.session_id || ''] || {};
            // Source: human subject (nickname/topic/title/agent) + channel \u00b7 turn.
            var subject = sess.nickname || sess.topic || sess.title || sess.agent_id || (t.channel || 'session');
            var route = self._traceRoute(t);
            var st = self._traceStatus(t);
            var ms = Number(t.total_ms) || 0;
            var latColor = st === 'error' ? 'var(--error)' : (ms > 2800 ? 'var(--error)' : ms > 1800 ? 'var(--warning)' : 'var(--accent)');
            var latW = Math.max(4, Math.round(ms / maxLat * 100));
            var routeCell = route
              ? '<div style="display:flex;align-items:center;gap:7px"><span class="status-dot ' + (route.loc === 'local' ? 'success' : 'neutral') + '" style="background:' + (route.loc === 'local' ? 'var(--tertiary)' : 'var(--accent)') + '"></span><span style="font-family:var(--font-mono);font-size:0.72rem;color:var(--text)">' + esc(route.label) + '</span></div>'
              : '<span style="color:var(--outline);font-size:0.72rem">route n/a</span>';
            routeCell += '<div style="margin-top:5px;height:4px;border-radius:2px;background:var(--surface-4);position:relative;overflow:hidden"><div style="position:absolute;left:0;top:0;height:4px;border-radius:2px;width:' + latW + '%;background:' + latColor + '"></div></div>';
            var badge = statusBadgeHTML(st, st === 'ok' ? 'OK' : st === 'slow' ? 'SLOW' : 'ERROR');
            return '<tr class="traces-turn-row" data-turn-id="' + esc(t.turn_id || '') + '" data-has-diagnostics="' + hasDiagnostics + '" style="cursor:pointer">'
              + '<td style="white-space:nowrap;color:var(--outline);font-family:var(--font-mono)">' + esc(formatRelative(t.created_at)) + '</td>'
              + '<td><div style="font-size:0.82rem;color:var(--text)">' + esc(truncate(String(subject), 32)) + '</div><div style="font-family:var(--font-mono);font-size:0.66rem;color:var(--muted);margin-top:1px">' + esc(t.channel || 'session') + ' \u00b7 ' + esc(truncate(t.turn_id || '', 10)) + '</div></td>'
              + '<td style="min-width:170px">' + routeCell + '</td>'
              + '<td style="text-align:right;font-family:var(--font-mono);color:var(--muted)">' + ms + 'ms</td>'
              + '<td style="text-align:right">' + badge + '</td>'
              + '</tr>'
              + '<tr class="traces-waterfall-row" id="wf-' + esc(t.turn_id || '') + '" data-has-diagnostics="' + hasDiagnostics + '" style="display:none"><td colspan="5" style="padding:0.5rem 1rem 0.75rem;background:var(--surface-alt,var(--surface))"><div class="wf-content" style="color:var(--muted);font-size:0.8125rem">Loading\u2026</div></td></tr>';
          }).join('');
          // Tokens & Cost columns from the hero are intentionally omitted: the traces
          // snapshot has no per-turn token/cost figures (the costs table is not joined
          // to turn_id). The drawer/Performance tab carries the cost story instead.
          var table = '<div class="table-wrap" style="margin-bottom:1.25rem"><table class="dt"><thead><tr><th>When</th><th>Source</th><th>Route / latency</th><th style="text-align:right">Latency</th><th style="text-align:right">Status</th></tr></thead><tbody>'
            + (rows || '<tr><td colspan="5">' + emptyState('No traces recorded yet. Turns appear here as the agent runs.') + '</td></tr>')
            + '</tbody></table></div>';
          return tabBar + headerRow + table;
        });
      });
    },

    // Errors & Logs (F4). Hero shape: left = grouped failures, right = live log tail.
    //
    // Error groups: derived from RECORDED trace stage failures (real data reachable
    // via the traces WS topic). A dedicated error-aggregator source (the in-memory
    // core.RingBufferSubscriber error bus) exists in the runtime but is NOT exposed
    // through any WS topic or SPA-reachable endpoint, so it is not used here.
    //
    // Log tail: streamed from the `logs` WS topic, backed by the in-process
    // LogRingBuffer (internal/api/logbuffer.go) captured from the zerolog pipeline.
    renderMetricsFlight: function(tabBar) {
      var self = this;
      if (!App._tracesSnapshot) App._wsSubscribe(['traces']);
      if (!App._logsSnapshot) App._wsSubscribe(['logs']);
      return Promise.resolve(App._tracesSnapshot || { traces: [] }).then(function(td) {
        var traces = (td.traces || []);
        // Group failing turns by the first failed stage name.
        var groups = {};
        traces.forEach(function(t) {
          var stages = traceStageList(t);
          var failed = null;
          for (var i = 0; i < stages.length; i++) {
            var oc = String((stages[i] && (stages[i].outcome || stages[i].status)) || '').toLowerCase();
            if (oc === 'error' || oc === 'failed' || oc === 'fail' || oc === 'timeout') { failed = stages[i]; break; }
          }
          if (!failed) return;
          var key = (failed.name || failed.step_type || failed.type || 'failure');
          var g = groups[key] || (groups[key] = { title: key, count: 0, lastSeen: '', sample: '', channel: t.channel || '', items: [] });
          g.count++;
          // Capture the real per-failure context the trace records: the failure kind
          // (error/timeout), latency, the turn id, and any stage output. Stages don't
          // persist a rich error string (the RCA fallback notes canonical diagnostics
          // aren't kept), so when there's no output we say so and offer the trace drill-in
          // rather than repeating the stage name (which read as anemic).
          var fdetail = String(failed.output || failed.input || failed.action || '');
          g.items.push({
            time: t.created_at || '',
            channel: t.channel || '',
            turnId: t.turn_id || '',
            sessionId: t.session_id || '',
            outcome: String(failed.outcome || failed.status || '').toLowerCase(),
            durMs: (failed.duration_ms != null ? failed.duration_ms : null),
            detail: fdetail
          });
          if (!g.lastSeen || (t.created_at && t.created_at > g.lastSeen)) {
            g.lastSeen = t.created_at || g.lastSeen;
            g.sample = fdetail || ('outcome: ' + (failed.outcome || failed.status || 'failure'));
          }
        });
        var groupList = Object.keys(groups).map(function(k) { return groups[k]; }).sort(function(a, b) { return b.count - a.count; });
        var _egOpen = App._errGroupOpen || (App._errGroupOpen = {});
        var groupCards = groupList.map(function(g) {
          var isOpen = !!_egOpen[g.title];
          var itemsHtml = '';
          if (isOpen) {
            itemsHtml = '<div style="margin-top:0.6rem;border-top:1px solid var(--border-ghost);padding-top:0.5rem;display:flex;flex-direction:column;gap:0.5rem;max-height:300px;overflow-y:auto">'
              + g.items.slice().reverse().map(function(it) {
                  var meta = [];
                  if (it.outcome) meta.push(it.outcome);
                  if (it.durMs != null) meta.push(it.durMs + 'ms');
                  if (it.turnId) meta.push('turn ' + String(it.turnId).slice(0, 8));
                  var clickable = it.sessionId ? ' data-errjump-session="' + esc(it.sessionId) + '" title="Open this turn in Live Traces"' : '';
                  var cursor = it.sessionId ? 'cursor:pointer;' : '';
                  var body = it.detail
                    ? '<div style="color:var(--text);word-break:break-word;white-space:pre-wrap;margin-top:3px">' + esc(truncate(it.detail, 400)) + '</div>'
                    : '<div style="color:var(--muted);font-style:italic;margin-top:3px">no stage detail recorded — open the turn trace for full RCA</div>';
                  return '<div' + clickable + ' style="' + cursor + 'font-family:var(--font-mono);font-size:0.64rem;line-height:1.4;border-left:2px solid var(--error);padding:1px 0 1px 0.55rem">'
                    + '<div style="display:flex;justify-content:space-between;gap:8px;align-items:baseline">'
                    + '<span style="color:var(--outline)">' + esc(formatRelative(it.time)) + (it.channel ? ' / ' + esc(it.channel) : '') + '</span>'
                    + (meta.length ? '<span style="color:var(--error);font-size:0.6rem;text-transform:uppercase;letter-spacing:0.04em">' + esc(meta.join(' · ')) + '</span>' : '')
                    + '</div>'
                    + body
                    + (it.sessionId ? '<div style="color:var(--accent);font-size:0.6rem;margin-top:2px">open trace →</div>' : '')
                    + '</div>';
                }).join('')
              + '</div>';
          }
          return '<div data-errgroup="' + esc(g.title) + '" title="' + (isOpen ? 'Collapse' : 'Expand') + ' to see the ' + g.count + ' failure(s)" style="padding:0.8rem 0.9rem;background:var(--surface);border:1px solid var(--border-ghost);border-left:2px solid var(--error);border-radius:4px;margin-bottom:0.7rem;cursor:pointer">'
            + '<div style="display:flex;align-items:center;justify-content:space-between;gap:10px"><span style="font-size:0.82rem;color:var(--text);display:flex;align-items:center;gap:0.4rem"><span style="color:var(--muted);font-size:0.7rem;width:0.7rem;display:inline-block">' + (isOpen ? '▾' : '▸') + '</span>' + esc(g.title) + '</span>' + statusBadgeHTML('error', String(g.count)) + '</div>'
            + (!isOpen && g.sample ? '<div style="font-family:var(--font-mono);font-size:0.68rem;color:var(--outline);margin-top:0.45rem;white-space:nowrap;overflow:hidden;text-overflow:ellipsis">' + esc(truncate(g.sample, 110)) + '</div>' : '')
            + '<div style="font-family:var(--font-headline);font-size:0.62rem;color:var(--muted);margin-top:0.4rem">last seen ' + esc(formatRelative(g.lastSeen)) + (g.channel ? ' / ' + esc(g.channel) : '') + '</div>'
            + itemsHtml
            + '</div>';
        }).join('');
        var errorPane = '<div class="card">'
          + '<div class="card-title" style="color:var(--error)">Error groups</div>'
          + '<p style="color:var(--muted);font-size:0.78rem;margin:0.25rem 0 0.85rem">Grouped failures from recorded pipeline traces. Counts reflect the traces currently in the snapshot.</p>'
          + (groupCards || emptyState('No trace failures in the current snapshot. Failing turns are grouped here by the stage that failed.'))
          + '</div>';

        // Live log tail -- streamed from the logs WS topic (LogRingBuffer).
        var logEntries = ((App._logsSnapshot || {}).entries) || [];
        var liveChip = App._logsSnapshot
          ? '<span style="display:inline-flex;align-items:center;gap:7px;font-family:var(--font-headline);font-size:0.56rem;letter-spacing:0.1em;color:var(--muted)"><span class="status-dot live"></span>LIVE</span>'
          : '<span style="display:inline-flex;align-items:center;gap:7px;font-family:var(--font-headline);font-size:0.56rem;letter-spacing:0.1em;color:var(--muted)"><span class="status-dot neutral"></span>CONNECTING</span>';
        var logRows = buildLogRowsHTML(logEntries);
        var logPane = '<div class="card" style="display:flex;flex-direction:column">'
          + '<div style="display:flex;align-items:center;justify-content:space-between"><div class="card-title" style="margin-bottom:0">Log tail</div>' + liveChip + '</div>'
          + '<div id="log-tail-scroll" style="margin-top:0.7rem;max-height:calc(100vh - 280px);min-height:320px;overflow-y:auto">' + (logRows || emptyState('No log entries captured yet.')) + '</div>'
          + '</div>';

        // After the tab paints, pin the log tail to the newest line (a tail opens at the
        // bottom). Live updates thereafter are handled incrementally by logs.snapshot.
        setTimeout(function() { var el = document.getElementById('log-tail-scroll'); if (el) el.scrollTop = el.scrollHeight; }, 0);
        return tabBar + '<div class="grid-2" style="max-width:1120px;gap:1rem;align-items:start">' + errorPane + logPane + '</div>';
      });
    },

    renderMetricsDelegation: function(tabBar) {
      if (!App._tracesSnapshot) App._wsSubscribe(['traces']);
      var delegation = (App._tracesSnapshot && App._tracesSnapshot.delegation) || {};
      return Promise.all([
        Promise.resolve(delegation.outcomes || { outcomes: [] }),
        Promise.resolve(delegation.stats || {})
      ]).then(function(arr) {
        var outcomes = arr[0].outcomes || [];
        var stats = arr[1] || {};
        var totalDels = stats.total_delegations || outcomes.length;

        // Honest empty state: no delegations recorded yet (design §14) — not a fake
        // zero dashboard.
        if (!totalDels && !outcomes.length) {
          return tabBar + '<div style="max-width:1120px">' + emptyState('No delegations recorded yet. When the orchestrator hands a task to a delegate agent, the outcome (completed / failed), per-agent success rate, and the chain appear here.') + '</div>';
        }

        // Outcome bar from each row's real status: completed / failed / pending (planned or
        // in-flight). Pending is its own segment so a planned or running delegation is never
        // mislabeled as failed.
        function dStatus(o) { return String(o.pattern || (o.success ? 'completed' : '')).toLowerCase(); }
        var completed = outcomes.filter(function(o) { return o.success || dStatus(o) === 'completed'; }).length;
        var failed = outcomes.filter(function(o) { return dStatus(o) === 'failed'; }).length;
        var pending = Math.max(0, outcomes.length - completed - failed);
        var barTotal = outcomes.length || 1;
        var sucPct = Math.round(completed / barTotal * 100);
        var failPct = Math.round(failed / barTotal * 100);
        var pendPct = Math.max(0, 100 - sucPct - failPct);
        var outcomeBar = '<div class="card" style="margin-bottom:1rem"><div class="card-title" style="display:flex;align-items:baseline;justify-content:space-between;gap:10px;flex-wrap:wrap"><span>Delegation outcomes</span><span style="font-family:var(--font-mono);font-size:0.7rem;color:var(--outline);font-weight:400">' + outcomes.length + ' delegated</span></div>'
          + '<div style="display:flex;height:14px;border-radius:4px;overflow:hidden;margin-top:0.75rem;background:var(--surface-4)">'
          + (completed ? '<div style="height:14px;width:' + sucPct + '%;background:var(--success)"></div>' : '')
          + (failed ? '<div style="height:14px;width:' + failPct + '%;background:var(--error)"></div>' : '')
          + (pending ? '<div style="height:14px;width:' + pendPct + '%;background:var(--warning)"></div>' : '')
          + '</div>'
          + '<div style="display:flex;gap:22px;margin-top:0.85rem;flex-wrap:wrap">'
          + '<div style="display:flex;align-items:center;gap:8px"><span class="status-dot success"></span><span style="font-size:0.78rem;color:var(--text)">Completed</span><span style="font-family:var(--font-mono);font-size:0.74rem;color:var(--muted)">' + completed + ' · ' + sucPct + '%</span></div>'
          + '<div style="display:flex;align-items:center;gap:8px"><span class="status-dot error"></span><span style="font-size:0.78rem;color:var(--text)">Failed</span><span style="font-family:var(--font-mono);font-size:0.74rem;color:var(--muted)">' + failed + ' · ' + failPct + '%</span></div>'
          + (pending ? '<div style="display:flex;align-items:center;gap:8px"><span class="status-dot" style="background:var(--warning)"></span><span style="font-size:0.78rem;color:var(--text)">Pending</span><span style="font-family:var(--font-mono);font-size:0.74rem;color:var(--muted)">' + pending + ' · ' + pendPct + '%</span></div>' : '')
          + '</div></div>';

        // By delegate agent: success bars aggregated from assigned_agents_json.
        var agentAgg = {};
        outcomes.forEach(function(o) {
          var ags = [];
          try { ags = JSON.parse(o.assigned_agents_json || '[]'); } catch (e) { ags = (o.assigned_agents_json ? [o.assigned_agents_json] : []); }
          if (!ags.length) ags = ['(unassigned)'];
          ags.forEach(function(a) {
            var rec = agentAgg[a] || (agentAgg[a] = { name: a, total: 0, ok: 0 });
            rec.total++; if (o.success) rec.ok++;
          });
        });
        var agentList = Object.keys(agentAgg).map(function(k) { return agentAgg[k]; }).sort(function(a, b) { return b.total - a.total; });
        var agentBars = agentList.map(function(a) {
          var pct = a.total ? Math.round(a.ok / a.total * 100) : 0;
          var color = pct >= 80 ? 'var(--success)' : pct >= 50 ? 'var(--warning)' : 'var(--error)';
          return '<div style="display:grid;grid-template-columns:140px 1fr 120px;gap:14px;align-items:center;margin-bottom:0.7rem">'
            + '<span style="font-size:0.82rem;color:var(--text)">' + esc(truncate(a.name, 18)) + '</span>'
            + '<span style="height:8px;border-radius:4px;background:var(--surface-4);overflow:hidden"><span style="display:block;height:8px;border-radius:4px;width:' + pct + '%;background:' + color + '"></span></span>'
            + '<span style="font-family:var(--font-mono);font-size:0.72rem;color:var(--muted);text-align:right">' + a.total + ' · ' + pct + '% ok</span>'
            + '</div>';
        }).join('');
        var agentCard = agentList.length
          ? '<div class="card" style="margin-bottom:1rem"><div class="card-title">By delegate agent</div><div style="margin-top:0.85rem">' + agentBars + '</div></div>'
          : '';

        // Recent delegations: chain + outcome badge (hero shape). Quality, when
        // recorded, is shown as a secondary mono detail.
        var rows = outcomes.slice(0, 30).map(function(o) {
          var ags = [];
          try { ags = JSON.parse(o.assigned_agents_json || '[]'); } catch (e) { ags = (o.assigned_agents_json ? [o.assigned_agents_json] : []); }
          var chain = ags.length ? ags.join(' → ') : '—';
          var q = (o.quality_score != null) ? Number(o.quality_score).toFixed(2) : '';
          var rowSt = dStatus(o);
          var badge = (rowSt === 'completed' || o.success) ? statusBadgeHTML('success', 'Completed')
            : rowSt === 'failed' ? statusBadgeHTML('error', 'Failed')
            : rowSt === 'planned' ? statusBadgeHTML('neutral', 'Planned')
            : (rowSt === 'running' || rowSt === 'in_progress') ? statusBadgeHTML('warning', 'Running')
            : statusBadgeHTML('neutral', o.pattern || '—');
          return '<tr>'
            + '<td style="white-space:nowrap;color:var(--outline);font-family:var(--font-mono)">' + esc(formatRelative(o.created_at)) + '</td>'
            + '<td class="dt-mono" style="font-size:0.72rem">' + esc(truncate(chain, 36)) + '</td>'
            + '<td>' + esc(truncate(o.task_description || '', 56)) + (q ? '<span style="color:var(--outline);font-size:0.66rem;margin-left:6px">q ' + q + '</span>' : '') + '</td>'
            + '<td style="text-align:right">' + badge + '</td>'
            + '<td style="text-align:right" class="dt-mono">' + (o.duration_ms || 0) + 'ms</td>'
            + '</tr>';
        }).join('');
        var table = '<div class="card" style="margin-bottom:1.25rem"><div class="card-title">Recent delegations</div>'
          + '<div class="table-wrap" style="margin-top:0.5rem"><table class="dt"><thead><tr><th>When</th><th>Chain</th><th>Task</th><th style="text-align:right">Outcome</th><th style="text-align:right">Dur</th></tr></thead><tbody>'
          + (rows || '<tr><td colspan="5">' + emptyState('No delegation outcomes recorded yet.') + '</td></tr>')
          + '</tbody></table></div></div>';
        return tabBar + '<div style="max-width:1120px">' + outcomeBar + agentCard + table + '</div>';
      });
    },

  });
