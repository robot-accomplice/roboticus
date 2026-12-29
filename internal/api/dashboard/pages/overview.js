  Object.assign(App, {
    refreshOverview: function() {
      if (this.page !== 'overview') return;
      var content = document.getElementById('content');
      if (!content) return;
      var self = this;
      this.renderOverview().then(function(cards) {
        self._applyOverviewCards(cards);
      }).catch(function(e) {
        toast(e.message || 'Overview refresh failed');
      });
    },
    _renderOverviewShell: function() {
      return ''
        + '<div class="card overview-status">'
        + '  <div class="overview-meta" id="ov-meta"></div>'
        + '</div>'
        + '<div class="card overview-attention" id="ov-attention" style="display:none"></div>'
        + '<div class="card overview-onboarding" id="ov-onboarding" style="display:none"></div>'
        + '<div class="overview-grid" id="overview-grid">'
        + '  <div id="ov-card-cost"></div>'
        + '  <div id="ov-card-tokens"></div>'
        + '  <div id="ov-card-cache"></div>'
        + '  <div id="ov-card-wallet"></div>'
        + '  <div id="ov-card-latency"></div>'
        + '  <div id="ov-card-sessions"></div>'
        + '  <div id="ov-card-system"></div>'
        + '  <div id="ov-card-errors"></div>'
        + '  <div id="ov-card-fleet" class="overview-fleet-slot" style="display:none"></div>'
        + '</div>'
        + '<div class="card" id="ov-integrations" style="margin-top:1rem"></div>'
        + '<div class="card" id="ov-throttle" style="margin-top:1rem"></div>';
    },
    _applyOverviewCards: function(cards) {
      var self = this;
      var slotMap = {
        cost: 'ov-card-cost',
        tokens: 'ov-card-tokens',
        cache: 'ov-card-cache',
        wallet: 'ov-card-wallet',
        latency: 'ov-card-latency',
        sessions: 'ov-card-sessions',
        system: 'ov-card-system',
        errors: 'ov-card-errors',
        fleet: 'ov-card-fleet'
      };
      var meta = cards && cards.__meta ? cards.__meta : {};
      var attention = cards && cards.__attention ? cards.__attention : [];
      var failures = cards && cards.__failures ? cards.__failures : [];
      var ovMeta = document.getElementById('ov-meta');
      if (ovMeta) {
        var staleBadge = failures.length > 0
          ? '<span class="badge warning">Partial data (' + failures.length + ' source' + (failures.length > 1 ? 's' : '') + ' unavailable)</span>'
          : '<span class="badge success">All data sources loaded</span>';
        // §15/A2: relative time on the badge, absolute (YYYY-MM-DD HH:MM:SS) as the title.
        var updated = meta.updated_at ? esc(formatRelative(meta.updated_at)) : 'unknown';
        var updatedAbs = meta.updated_at ? esc(formatTime(meta.updated_at)) : '';
        setHtml(ovMeta, staleBadge + '<span class="badge muted" title="' + updatedAbs + '">Last updated: ' + updated + '</span>');
      }
      var ovAttention = document.getElementById('ov-attention');
      if (ovAttention) {
        if (attention.length > 0) {
          var items = attention.map(function(item) {
            // Tolerate legacy plain-string items, but each item should carry one
            // affordance: an in-app action, a deep-link (nav), or a plain note.
            if (typeof item === 'string') item = { text: item };
            var action = '';
            if (item.embedProvision) action = ' <button class="btn secondary" data-embed-provision="1" style="font-size:0.75rem;padding:0.15rem 0.5rem;margin-left:0.4rem">Download &amp; enable</button>';
            else if (item.nav) action = ' <button class="btn secondary" data-page-nav="' + esc(item.nav) + '" style="font-size:0.75rem;padding:0.15rem 0.5rem;margin-left:0.4rem">' + esc(item.navLabel || 'Open') + '</button>';
            else if (item.note) action = ' <span style="color:var(--muted)">' + esc(item.note) + '</span>';
            var detailHtml = item.detail ? '<details class="err-details"><summary>Technical details</summary><code>' + esc(item.detail) + '</code></details>' : '';
            return '<li style="margin-bottom:0.25rem">' + esc(item.text) + action + detailHtml + '</li>';
          }).join('');
          // §12/§13/§14: priority alert, not a plain card — ⚠ glyph + warning fill/border
          // + spaced-uppercase eyebrow (§03).
          ovAttention.style.borderColor = 'var(--warning)';
          ovAttention.style.background = 'rgba(234, 179, 8, 0.10)';
          setHtml(ovAttention, '<div style="display:flex;align-items:center;gap:0.5rem"><span style="color:var(--warning);font-size:1.1rem" aria-hidden="true">⚠</span><span style="text-transform:uppercase;letter-spacing:0.08em;font-size:0.75rem;font-weight:700;color:var(--warning)">Attention needed</span></div><ul style="margin:0.5rem 0 0 1rem">' + items + '</ul>');
          ovAttention.style.display = '';
        } else {
          ovAttention.style.display = 'none';
        }
        // B3: re-apply guidance priority now that the attention state is known —
        // suppress the hints prompt while the attention banner is up, restore it otherwise.
        maybePromptHintPreference();
      }
      var ovOnboarding = document.getElementById('ov-onboarding');
      var setupSteps = overviewSetupSteps(self._agentStatus, self._sessionsSnapshot, self._channelsSnapshot);
      var setupOpen = setupSteps && setupSteps.some(function(s) { return !s.optional && !s.done; });
      if (ovOnboarding && setupOpen && !window.localStorage.getItem('ic_dash_onboarding_dismissed')) {
        var stepItems = setupSteps.map(function(s, i) {
          var mark = s.done
            ? '<span style="color:var(--success)" aria-label="Done">✓</span>'
            : '<span style="color:var(--muted)" aria-label="Not done">' + (i + 1) + '.</span>';
          var action = s.done ? '' : ' <button class="btn secondary" data-page-nav="' + esc(s.nav) + '" style="font-size:0.75rem;padding:0.15rem 0.5rem;margin-left:0.4rem">' + esc(s.navLabel) + '</button>';
          return '<li style="display:flex;align-items:center;gap:0.5rem;margin-bottom:0.35rem">' + mark
            + '<span' + (s.done ? ' style="color:var(--muted)"' : '') + '>' + esc(s.text) + (s.optional ? ' <span style="color:var(--muted)">(optional)</span>' : '') + '</span>' + action + '</li>';
        }).join('');
        setHtml(
          ovOnboarding,
          '<div style="display:flex;justify-content:space-between;gap:1rem;align-items:flex-start">'
            + '<div><strong>Get started</strong><ul style="list-style:none;margin:0.5rem 0 0;padding:0;font-size:0.875rem">' + stepItems + '</ul></div>'
            + '<button class="btn secondary" id="dismiss-onboarding" title="Hide the setup checklist" aria-label="Hide the setup checklist">✕</button>'
            + '</div>'
        );
        ovOnboarding.style.display = '';
      } else if (ovOnboarding) {
        ovOnboarding.style.display = 'none';
      }
      Object.keys(slotMap).forEach(function(key) {
        var el = document.getElementById(slotMap[key]);
        if (!el) return;
        var html = cards && cards[key] ? cards[key] : '';
        if (html) {
          setHtml(el, html);
          el.style.display = '';
        } else {
          setHtml(el, '');
          if (key === 'fleet') el.style.display = 'none';
        }
      });
      // Render integrations panel
      var intEl = document.getElementById('ov-integrations');
      if (intEl) {
        var chStatuses = cards && cards.__channelStatuses ? cards.__channelStatuses : [];
        var intHtml = '<div class="card-title">Integrations</div>';
        if (Array.isArray(chStatuses) && chStatuses.length > 0) {
          intHtml += '<div style="display:grid;grid-template-columns:repeat(auto-fill,minmax(200px,1fr));gap:0.75rem">';
          chStatuses.forEach(function(ch) {
            // Single source of truth: same channel status the Integrations page uses,
            // so the two surfaces can never disagree (B1). Glyph+color via the shared
            // badge primitive, never a color-only dot.
            var st = channelStatus(ch);
            var stats = '';
            if (ch.messages_received != null) stats += '<div style="font-size:0.75rem;color:var(--muted);font-family:var(--font-mono)">In: ' + (ch.messages_received || 0) + ' / Out: ' + (ch.messages_sent || 0) + '</div>';
            var errLine = ch.last_error ? '<div style="font-size:0.75rem;color:var(--error)">' + errorDetailsHtml(ch.last_error) + '</div>' : '';
            intHtml += '<div style="padding:0.65rem;border:1px solid var(--border);border-radius:6px">'
              + '<div style="display:flex;align-items:center;justify-content:space-between;gap:0.4rem;margin-bottom:0.3rem">'
              + '<span style="font-weight:600;font-size:0.8rem">' + esc(ch.name || 'unknown') + '</span>'
              + statusBadgeHTML(st.kind, st.label)
              + '</div>'
              + errLine
              + stats
              + '<button class="btn secondary channel-test-btn" data-test-channel="' + esc(ch.name || '') + '" style="font-size:0.75rem;padding:0.25rem 0.6rem;margin-top:0.35rem">Test</button>'
              + '</div>';
          });
          intHtml += '</div>';
        } else {
          intHtml += '<div style="font-size:0.75rem;color:var(--muted)">No integrations configured. Add channels in Settings.</div>';
        }
        setHtml(intEl, intHtml);
      }
      // Render throttle / rate-limit panel
      var thrEl = document.getElementById('ov-throttle');
      if (thrEl) {
        var thr = cards && cards.__throttle ? cards.__throttle : {};
        var thrHtml = '<div class="card-title">Rate Limiting</div>';
        var gCount = Number(thr.global_count) || 0;
        var gCap = Number(thr.global_capacity) || 1;
        var pct = Math.min(100, Math.round((gCount / gCap) * 100));
        var barColor = pct >= 90 ? 'var(--error)' : (pct >= 70 ? 'var(--warning)' : 'var(--success)');
        thrHtml += '<div style="margin-bottom:0.75rem">'
          + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.25rem">Window utilization (' + esc(String(gCount)) + ' / ' + esc(String(gCap)) + ')</div>'
          + '<div style="background:var(--border);border-radius:4px;height:8px;overflow:hidden">'
          + '<div style="width:' + pct + '%;height:100%;background:' + barColor + ';border-radius:4px;transition:width 0.3s"></div>'
          + '</div>'
          + '</div>';
        var activeIps = Number(thr.active_ips) || 0;
        var activeActors = Number(thr.active_actors) || 0;
        var throttledGlobal = Number(thr.throttled_global) || 0;
        var windowSecs = Number(thr.window_secs) || 60;
        thrHtml += '<div style="display:flex;gap:1.5rem;margin-bottom:0.75rem;font-size:0.75rem">'
          + '<div><span style="color:var(--muted)">Active IPs:</span> <span style="font-family:var(--font-mono)">' + esc(String(activeIps)) + '</span></div>'
          + '<div><span style="color:var(--muted)">Active Actors:</span> <span style="font-family:var(--font-mono)">' + esc(String(activeActors)) + '</span></div>'
          + '<div><span style="color:var(--muted)">Throttled (global):</span> <span style="font-family:var(--font-mono)">' + esc(String(throttledGlobal)) + '</span></div>'
          + '<div><span style="color:var(--muted)">Window:</span> <span style="font-family:var(--font-mono)">' + esc(String(windowSecs)) + 's</span></div>'
          + '</div>';
        var topIps = Array.isArray(thr.top_throttled_ips) ? thr.top_throttled_ips : [];
        var topActors = Array.isArray(thr.top_throttled_actors) ? thr.top_throttled_actors : [];
        thrHtml += '<div class="grid-2" style="gap:1rem">';
        thrHtml += '<div>';
        thrHtml += '<div style="font-size:0.75rem;font-weight:600;margin-bottom:0.35rem">Top Throttled IPs</div>';
        if (topIps.length > 0) {
          thrHtml += '<table style="width:100%;font-size:0.75rem;border-collapse:collapse">';
          thrHtml += '<tr style="color:var(--muted)"><td style="padding:0.15rem 0.5rem 0.15rem 0">IP</td><td style="padding:0.15rem 0;text-align:right">Count</td></tr>';
          topIps.forEach(function(entry) {
            thrHtml += '<tr><td style="padding:0.15rem 0.5rem 0.15rem 0;font-family:var(--font-mono)">' + esc(String(entry[0])) + '</td><td style="padding:0.15rem 0;text-align:right;font-family:var(--font-mono)">' + esc(String(entry[1])) + '</td></tr>';
          });
          thrHtml += '</table>';
        } else {
          thrHtml += '<div style="font-size:0.75rem;color:var(--muted)">No throttled IPs</div>';
        }
        thrHtml += '</div>';
        thrHtml += '<div>';
        thrHtml += '<div style="font-size:0.75rem;font-weight:600;margin-bottom:0.35rem">Top Throttled Actors</div>';
        if (topActors.length > 0) {
          thrHtml += '<table style="width:100%;font-size:0.75rem;border-collapse:collapse">';
          thrHtml += '<tr style="color:var(--muted)"><td style="padding:0.15rem 0.5rem 0.15rem 0">Actor</td><td style="padding:0.15rem 0;text-align:right">Count</td></tr>';
          topActors.forEach(function(entry) {
            thrHtml += '<tr><td style="padding:0.15rem 0.5rem 0.15rem 0;font-family:var(--font-mono)">' + esc(String(entry[0])) + '</td><td style="padding:0.15rem 0;text-align:right;font-family:var(--font-mono)">' + esc(String(entry[1])) + '</td></tr>';
          });
          thrHtml += '</table>';
        } else {
          thrHtml += '<div style="font-size:0.75rem;color:var(--muted)">No throttled actors</div>';
        }
        thrHtml += '</div>';
        thrHtml += '</div>';
        setHtml(thrEl, thrHtml);
      }
    },
    renderOverview: function() {
      if (!this._cronSnapshot) this._wsSubscribe(['cron']);
      if (!this._skillsSnapshot) this._wsSubscribe(['skills']);
      if (!this._channelsSnapshot) this._wsSubscribe(['channels']);
      if (!this._walletSnapshot) this._wsSubscribe(['wallet']);
      if (!this._sessionsSnapshot) this._wsSubscribe(['sessions']);
      if (!this._wsStatsCache) this._wsSubscribe(['stats']);
      if (!this._breakersSnapshot) this._wsSubscribe(['breakers']);
      return Promise.all([
        Promise.resolve({ ok: true, data: this._agentStatus || {} }),
        Promise.resolve({ ok: true, data: this._agentStatus || { status: 'unknown' } }),
        Promise.resolve({ ok: true, data: this._sessionsSnapshot || { sessions: [] } }),
        Promise.resolve({ ok: true, data: this._skillsSnapshot || { skills: [] } }),
        Promise.resolve({ ok: true, data: this._cronSnapshot || { jobs: [] } }),
        Promise.resolve({ ok: true, data: (this._wsStatsCache && this._wsStatsCache.cache) || { hit_rate: 0 } }),
        Promise.resolve({ ok: true, data: (this._wsStatsCache && this._wsStatsCache.timeseries) || { series: {}, labels: [] } }),
        Promise.resolve({ ok: true, data: (this._walletSnapshot && this._walletSnapshot.balance) || {} }),
        Promise.resolve({ ok: true, data: this._breakersSnapshot || { note: 'closed', breakers: [] } }),
        Promise.resolve({ ok: true, data: _cachedWorkspace || { agents: [] } }),
        Promise.resolve({ ok: true, data: (this._wsStatsCache && this._wsStatsCache.costs) || { costs: [] } }),
        Promise.resolve({ ok: true, data: (this._channelsSnapshot && this._channelsSnapshot.channels) || [] }),
        Promise.resolve({ ok: true, data: (this._wsStatsCache && this._wsStatsCache.throttle) || {} })
      ]).then(function(arr) {
        sparklineId = 0; stackedId = 0;
        // Sparklines draw to <canvas> (renderSparkCanvas does hex math on the color for
        // its gradient), so CSS vars cannot resolve there. Resolve the §01 tokens to
        // their computed hex once per render so the charts still track theme reassignment
        // (§02). Multi-series uses in-palette hues only: accent, tertiary, success.
        var _cs = getComputedStyle(document.documentElement);
        function tok(name, fallback) { return (_cs.getPropertyValue(name).trim() || fallback); }
        var TOK = {
          accent: tok('--accent', '#c180ff'),
          tertiary: tok('--tertiary', '#7de9ff'),
          success: tok('--success', '#22c55e'),
          warning: tok('--warning', '#eab308'),
          error: tok('--error', '#fd6f85')
        };
        var failures = arr.filter(function(r) { return !r.ok; });
        var agent = arr[0].data, health = arr[1].data, sessions = arr[2].data, skills = arr[3].data;
        var cron = arr[4].data, cache = arr[5].data, timeseries = arr[6].data, wallet = arr[7].data, breaker = arr[8].data;
        var wsState = arr[9].data, costData = arr[10].data, channelStatuses = arr[11].data || [];
        var throttleData = arr[12].data || {};
        _cachedWorkspace = wsState;

        var state = (agent.state || 'unknown').toLowerCase();
        applySidebarIdentity(agent, health);
        if (agent.agent_id) App._activeAgentId = String(agent.agent_id);

        var sessionCount = (sessions.sessions || []).length;
        var skillList = skills.skills || [];
        var skillCount = skillList.length;
        var enabledSkills = skillList.filter(function(s) { return s.enabled; }).length;
        var jobCount = (cron.jobs || []).length;
        var hitRate = cache.hit_rate != null ? cache.hit_rate : 0;
        var balance = Number(wallet.balance) || 0;
        var costs = costData.costs || [];
        var totalCost = costs.reduce(function(s, c) { return s + (Number(c.cost) || 0); }, 0);
        var totalTokens = costs.reduce(function(s, c) { return s + (Number(c.tokens_in) || 0) + (Number(c.tokens_out) || 0); }, 0);
        var cronErrors = (cron.jobs || []).reduce(function(s, j) { return s + (j.consecutive_errors || 0); }, 0);
        var agents = wsState.agents || [];
        function agentActivityScore(a) {
          var activity = (a.activity || '').toString().toLowerCase();
          var state = (a.state || '').toString().toLowerCase();
          if (activity === 'idle' || activity === 'standby') return 0;
          if (activity === 'inference' || activity === 'working' || activity === 'tool_execution' || activity === 'tooling') return 1;
          if (activity === 'walking' || activity === 'moving' || activity === 'talking') return 0.5;
          if (state === 'running' && activity) return 0.6;
          return 0;
        }
        var agentRunning = agents.filter(function(a) { return (a.state || '').toLowerCase() === 'running'; });
        var agentActivity = {};
        agents.forEach(function(a) { agentActivity[a.name || a.id] = agentActivityScore(a); });
        var agentActiveNow = Object.keys(agentActivity).filter(function(k) { return (agentActivity[k] || 0) > 0; }).length;

        var costPerHr = totalCost > 0 ? totalCost / 24 : 0;
        var tokPerHr = totalTokens > 0 ? totalTokens / 24 : 0;
        var agentLoadVal = agents.length > 0
          ? agents.reduce(function(sum, a) { return sum + agentActivityScore(a); }, 0) / agents.length
          : 0;
        var s = (timeseries && timeseries.series) || {};
        // Only series the server recorded are charted. Cache rate, wallet balance and error
        // rate have no recorded history, and the others may be missing; the cards used to
        // repeat one current value across 24 buckets and report 24h lows, highs and peaks
        // computed from that invented line.
        var nums = function(k) { return (s[k] || []).map(Number); };
        var TS = {
          costPerHour: nums('cost_per_hour'),
          tokensPerHour: nums('tokens_per_hour'),
          requestLatency: nums('latency_p50_ms'),
          sessionsPerHour: nums('sessions_per_hour'),
          cronSuccess: nums('cron_success_rate'),
        };
        var hasTS = function(k) { return TS[k].length > 0; };
        // Error Rate reflects real inference activity (errors / requests) over the 24h cost
        // window. With no requests it is unknown — rendered "—", never a computed 100% that
        // implies a healthy idle system is failing (remediation A5).
        var totalRequests = costs.length;
        var totalInferenceErrors = costs.filter(function(c) { return c.error; }).length;
        var hasErrReq = totalRequests > 0;
        var errRateVal = hasErrReq ? totalInferenceErrors / totalRequests : 0;
        pushFleetSnapshot(agents, agentActivity);
        TS.agentLoadByAgent = {};
        var agentCount = agents.length;
        agents.forEach(function(a) {
          var k = a.name || a.id;
          var history = (_fleetHistory.byAgent[k] || []).slice();
          if (history.length === 0) history = [agentActivity[k] || 0];
          // Normalize: each agent contributes at most 1/agentCount to the
          // stacked total so that 100% = all agents active simultaneously.
          TS.agentLoadByAgent[k] = history.map(function(v) { return v / agentCount; });
        });
        TS.agentLoadLabels = _fleetHistory.labels.slice();

        var costLast = hasTS('costPerHour') ? seriesLast(TS.costPerHour) : costPerHr;
        var tokLast = hasTS('tokensPerHour') ? seriesLast(TS.tokensPerHour) : tokPerHr;
        var hitLast = hitRate || 0;
        var balLast = balance || 0;
        var latLast = hasTS('requestLatency') ? seriesLast(TS.requestLatency) : null;
        var trendHtml = function(k, invert) {
          if (!hasTS(k) || TS[k].length < 2) return '';
          return invert ? deltaHtml(seriesPrev(TS[k]), seriesLast(TS[k])) : deltaHtml(seriesLast(TS[k]), seriesPrev(TS[k]));
        };
        var statOrDash = function(k, fn) { return hasTS(k) ? fn(TS[k]) : '—'; };

        var cardCost = '<div class="card composite-card"><div class="cc-header"><div class="cc-left"><div class="cc-label">Inference Cost (24h)</div><div class="cc-value">' + formatMoney(totalCost, true) + '</div><div class="cc-sub">' + formatMoney(costLast, false) + (hasTS('costPerHour') ? '/hr current' : '/hr, 24h average') + '</div></div><div class="cc-right">' + trendHtml('costPerHour') + '</div></div>' + renderSparkCanvas(TS.costPerHour, { color: TOK.accent }) + '<div class="cc-footer"><div class="cc-stat"><div class="cc-stat-label">Avg / hr</div><div class="cc-stat-value">' + formatMoney(hasTS('costPerHour') ? seriesAvg(TS.costPerHour) : costPerHr, false) + '</div></div><div class="cc-stat"><div class="cc-stat-label">Peak</div><div class="cc-stat-value">' + statOrDash('costPerHour', function(v) { return formatMoney(seriesMax(v), false); }) + '</div></div><div class="cc-stat"><div class="cc-stat-label">Requests</div><div class="cc-stat-value">' + formatCount(costs.length) + '</div></div></div></div>';
        var cardTokens = '<div class="card composite-card"><div class="cc-header"><div class="cc-left"><div class="cc-label">Token Throughput</div><div class="cc-value">' + formatCount(tokLast) + '</div><div class="cc-sub">' + (hasTS('tokensPerHour') ? 'tokens/hr current' : 'tokens/hr, 24h average') + '</div></div><div class="cc-right">' + trendHtml('tokensPerHour') + '</div></div>' + renderSparkCanvas(TS.tokensPerHour, { color: TOK.tertiary }) + '<div class="cc-footer"><div class="cc-stat"><div class="cc-stat-label">Avg / hr</div><div class="cc-stat-value">' + formatCount(hasTS('tokensPerHour') ? seriesAvg(TS.tokensPerHour) : tokPerHr) + '</div></div><div class="cc-stat"><div class="cc-stat-label">Peak</div><div class="cc-stat-value">' + statOrDash('tokensPerHour', function(v) { return formatCount(seriesMax(v)); }) + '</div></div><div class="cc-stat"><div class="cc-stat-label">Total (24h)</div><div class="cc-stat-value">' + formatCount(totalTokens) + '</div></div></div></div>';
        var hasCacheData = cache.hit_rate != null && hasErrReq;
        var hitValDisp = hasCacheData ? (hitLast * 100).toFixed(1) + '%' : '—';
        var hitAvgDisp = hasCacheData ? 'current rate' : 'no cache activity';
        var cardCache = '<div class="card composite-card"><div class="cc-header"><div class="cc-left"><div class="cc-label">Cache Hit Rate</div><div class="cc-value">' + hitValDisp + '</div><div class="cc-sub">' + hitAvgDisp + '</div></div><div class="cc-right"></div></div>' + renderSparkCanvas(null) + '</div>';
        var cardWallet = '<div class="card composite-card"><div class="cc-header"><div class="cc-left"><div class="cc-label">Wallet Balance</div><div class="cc-value">' + balLast.toFixed(3) + ' ' + esc(wallet.currency || 'USDC') + '</div><div class="cc-sub">managed wallet</div></div><div class="cc-right"></div></div>' + renderSparkCanvas(null) + '</div>';
        var cardLatency = '<div class="card composite-card"><div class="cc-header"><div class="cc-left"><div class="cc-label">Request Latency</div><div class="cc-value">' + (latLast == null ? '—' : Math.round(latLast) + 'ms') + '</div><div class="cc-sub">p50 current</div></div><div class="cc-right">' + trendHtml('requestLatency', true) + '</div></div>' + renderSparkCanvas(TS.requestLatency, { color: TOK.tertiary }) + '<div class="cc-footer"><div class="cc-stat"><div class="cc-stat-label">Avg</div><div class="cc-stat-value">' + statOrDash('requestLatency', function(v) { return Math.round(seriesAvg(v)) + 'ms'; }) + '</div></div><div class="cc-stat"><div class="cc-stat-label">Max p50</div><div class="cc-stat-value">' + statOrDash('requestLatency', function(v) { return Math.round(seriesMax(v)) + 'ms'; }) + '</div></div></div></div>';
        var cardSessions = '<div class="card composite-card"><div class="cc-header"><div class="cc-left"><div class="cc-label">Sessions</div><div class="cc-value">' + sessionCount + ' active</div></div><div class="cc-right"><span class="cc-delta flat">' + sessionCount + ' open</span></div></div>' + renderSparkCanvas(TS.sessionsPerHour, { color: TOK.accent }) + '<div class="cc-footer"><div class="cc-stat"><div class="cc-stat-label">Skills</div><div class="cc-stat-value">' + enabledSkills + '/' + skillCount + '</div></div><div class="cc-stat"><div class="cc-stat-label">Cron jobs</div><div class="cc-stat-value">' + jobCount + '</div></div></div></div>';
        var healthStatus = String(health.status || 'unknown').toLowerCase();
        // "unknown" / unprobed health is NEUTRAL, not an error — a cold or idle
        // system has not failed (remediation A1 status vocabulary + A5 empty state).
        var healthClass = (healthStatus === 'ok' || healthStatus === 'healthy') ? 'success'
          : (healthStatus === 'warning' || healthStatus === 'degraded') ? 'warning'
          : (healthStatus === 'error' || healthStatus === 'down' || healthStatus === 'unhealthy' || healthStatus === 'critical') ? 'error'
          : 'neutral';
        var breakerState = String(breaker.note || 'closed').toLowerCase();
        var breakerClass = breakerState.indexOf('open') >= 0 ? 'error' : (breakerState.indexOf('half') >= 0 ? 'warning' : 'success');
        var embed = agent.embedding || {};
        var embedMode = String(embed.mode || '').toLowerCase();
        var embedSemantic = embedMode === 'semantic';
        var embedClass = embedSemantic ? 'success' : 'warning';
        var embedLabel = embedSemantic ? 'semantic' : (embedMode ? 'n-gram fallback' : 'unknown');
        var embedDetail = embed.detail ? String(embed.detail) : '';
        var embedTitle = embedSemantic && embed.model ? esc(String(embed.model)) : esc(embedDetail || 'no embedding model configured — behavioral correction runs on the n-gram floor');
        var cardSystem ='<div class="card composite-card"><div class="cc-header"><div class="cc-left"><div class="cc-label">System Health</div><div class="cc-value"><span class="badge ' + healthClass + '">' + esc(health.status || 'unknown') + '</span></div><div class="cc-sub">uptime ' + formatUptime(health.uptime_seconds) + '</div></div><div class="cc-right"><span class="cc-delta flat">' + (hasTS('cronSuccess') ? (seriesLast(TS.cronSuccess) * 100).toFixed(0) + '% cron' : (jobCount === 0 ? 'no cron jobs' : cronErrors + ' cron errors')) + '</span></div></div>' + renderSparkCanvas(TS.cronSuccess, { color: TOK.success }) + '<div class="cc-footer"><div class="cc-stat"><div class="cc-stat-label">Breaker</div><div class="cc-stat-value"><span class="badge ' + breakerClass + '" style="font-size:0.6875rem">' + esc(breaker.note || 'closed') + '</span></div></div><div class="cc-stat"><div class="cc-stat-label">Correction</div><div class="cc-stat-value"><span class="badge ' + embedClass + '" style="font-size:0.6875rem" title="' + embedTitle + '">' + embedLabel + '</span></div></div><div class="cc-stat"><div class="cc-stat-label">Cron errors</div><div class="cc-stat-value">' + cronErrors + '</div></div></div></div>';
        var errValDisp = hasErrReq ? (errRateVal * 100).toFixed(1) + '%' : '—';
        var errAvgDisp = hasErrReq ? 'over the last 24h' : 'no requests in 24h';
        var cardErrors = '<div class="card composite-card"><div class="cc-header"><div class="cc-left"><div class="cc-label">Error Rate</div><div class="cc-value">' + errValDisp + '</div><div class="cc-sub">' + errAvgDisp + '</div></div><div class="cc-right"></div></div>' + renderSparkCanvas(null) + '<div class="cc-footer"><div class="cc-stat"><div class="cc-stat-label">Requests</div><div class="cc-stat-value">' + totalRequests + '</div></div><div class="cc-stat"><div class="cc-stat-label">Inference errs</div><div class="cc-stat-value">' + totalInferenceErrors + '</div></div><div class="cc-stat"><div class="cc-stat-label">Cron errs</div><div class="cc-stat-value">' + cronErrors + '</div></div></div></div>';
        var cardFleet = '';

        if (agents.length > 0) {
          var fleetColors = {};
          var fleetLegend = agents.map(function(a) {
            var k = a.name || a.id;
            var isRunning = (a.state || '').toLowerCase() === 'running';
            var lastVal = agentActivity[k] || 0;
            var stateLabel = (a.activity || a.state || 'idle').toString().toLowerCase();
            var color = a.color || themeColor('--accent');
            fleetColors[k] = color;
            return '<div class="fleet-legend-item">' +
              '<div class="fleet-legend-swatch" style="background:' + color + '"></div>' +
              '<span class="fleet-legend-name">' + esc(k) + '</span>' +
              '<span class="fleet-legend-state ' + (isRunning ? 'running' : 'idle') + '">' + esc(stateLabel) + '</span>' +
              '<span class="fleet-legend-pct">' + (lastVal * 100).toFixed(0) + '%</span>' +
            '</div>';
          }).join('');
          var fleetKeys = agents.map(function(a) { return a.name || a.id; });
          var fleetChart = renderStackedArea(
            TS.agentLoadByAgent,
            fleetKeys,
            fleetColors,
            {
              height: 190,
              labels: TS.agentLoadLabels.length > 1,
              xLabels: TS.agentLoadLabels,
              yAxis: true,
              fixedMax: 1.0,
              yFormat: function(v) { return (v * 100).toFixed(0) + '%'; }
            }
          );
          cardFleet = '<div class="card composite-card"><div class="cc-header"><div class="cc-left"><div class="cc-label">Agent Fleet Activity</div><div class="cc-value">' + (agentLoadVal * 100).toFixed(0) + '% active load</div><div class="cc-sub">' + agentActiveNow + ' / ' + agents.length + ' agents active now</div></div><div class="cc-right">' + '' + '</div></div>' + fleetChart + '<div class="fleet-legend-grid">' + fleetLegend + '</div></div>';
        }

        // Each attention item carries a consistent next-step affordance: a deep-link
        // to the page that resolves it (nav), an exact command to run (cmd), or a plain
        // note when no in-app action exists — never a bare condition (§14 actionable).
        var attention = [];
        if (failures.length > 0) attention.push({ text: failures.length + ' data source(s) unavailable: ' + failures.map(function(f) { return f.label; }).join(', '), note: 'Retries automatically on the next refresh.' });
        if (cronErrors > 0) attention.push({ text: 'Cron has ' + cronErrors + ' consecutive error(s)', nav: 'scheduler', navLabel: 'Open Scheduler' });
        if (breakerClass !== 'success') attention.push({ text: 'Circuit breaker is ' + (breaker.note || 'not closed'), nav: 'metrics', navLabel: 'View Observability' });
        if (healthClass === 'error' || healthClass === 'warning') attention.push({ text: 'System health reports "' + (health.status || 'unknown') + '"', nav: 'metrics', navLabel: 'View Observability' });
        if (embedMode && !embedSemantic) attention.push({ text: 'Memory uses basic keyword matching. Download the local embedding model to find memories by meaning.', detail: embedDetail || '', embedProvision: true });

        return {
          cost: cardCost,
          tokens: cardTokens,
          cache: cardCache,
          wallet: cardWallet,
          latency: cardLatency,
          sessions: cardSessions,
          system: cardSystem,
          errors: cardErrors,
          fleet: cardFleet,
          __attention: attention,
          __failures: failures,
          __meta: { updated_at: new Date().toISOString() },
          __channelStatuses: channelStatuses,
          __throttle: throttleData
        };
      });
    },

  });
