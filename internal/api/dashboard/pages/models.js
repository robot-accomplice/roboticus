  Object.assign(App, {
    _modelsRoutingChain: function() {
      if (this._routingOrderPending) return this._routingOrderPending.slice();
      var rs = this._routingSnapshot;
      var rconf = (rs && rs.diagnostics && rs.diagnostics.config) || {};
      var chain = [];
      if (rconf.primary) chain.push(rconf.primary);
      (rconf.fallbacks || []).forEach(function(m) { if (m) chain.push(m); });
      return chain;
    },
    _applyRoutingOrder: function(chain) {
      this._routingOrderPending = chain.slice();
      this.navigate('models');
      App._wsControlRequest('models.routing.set_order', { primary: chain[0], fallbacks: chain.slice(1) }, 30000).then(function() {
        toast('Routing order saved — restart to apply', 'success');
      }).catch(function(err) {
        toast('Save failed: ' + ((err && err.message) || err), 'error');
      });
    },
    _renderModelsRouting: function() {
      var self = this;
      var rs = self._routingSnapshot;
      if (!rs || !rs.diagnostics) return '<div class="skeleton" style="height:80px;margin-bottom:1rem"></div><div class="skeleton" style="height:240px"></div>';
      var rconf = (rs.diagnostics && rs.diagnostics.config) || {};
      var brk = (rs.breakers && rs.breakers.breakers) || {};
      var roleElig = rconf.role_eligibility || {};
      var snapChain = [];
      if (rconf.primary) snapChain.push(rconf.primary);
      (rconf.fallbacks || []).forEach(function(m) { if (m) snapChain.push(m); });
      // A saved reorder is restart-applied; show it as the pending chain until the
      // live snapshot catches up (post-restart), then drop the pending state.
      if (self._routingOrderPending && self._routingOrderPending.join('') === snapChain.join('')) self._routingOrderPending = null;
      var pending = !!self._routingOrderPending;
      var chain = pending ? self._routingOrderPending.slice() : snapChain;

      function brkBadge(model) {
        var b = brk[model];
        if (!b) return '<span class="badge neutral" style="font-size:0.6rem">no data</span>';
        var st = String(b.state || '').toLowerCase();
        if (st.indexOf('half') >= 0) return '<span class="badge warning" style="font-size:0.6rem">half-open</span>';
        if (st.indexOf('open') >= 0) return '<span class="badge error" style="font-size:0.6rem">open</span>';
        return '<span class="badge success" style="font-size:0.6rem">healthy</span>';
      }
      var rows = chain.length === 0
        ? '<div class="card" style="color:var(--muted)">No routing chain configured.</div>'
        : chain.map(function(model, idx) {
            var re = roleElig[model], chips = [];
            if (re) { if (re.orchestrator) chips.push('orchestrator'); if (re.subagent) chips.push('subagent'); }
            var roleHtml = chips.map(function(c) { return '<span style="padding:2px 9px;border-radius:999px;border:1px solid var(--border-ghost);font-size:0.6rem;color:var(--muted)">' + esc(c) + '</span>'; }).join(' ');
            var rank = idx === 0 ? '<span class="badge" style="font-size:0.55rem;background:var(--accent-dim);color:var(--accent)">PRIMARY</span>' : '<span style="font-family:var(--font-headline);font-weight:700;font-size:0.66rem;color:var(--muted)">#' + (idx + 1) + '</span>';
            var actions = '<span style="display:flex;gap:5px;justify-content:flex-end;align-items:center">'
              + (idx !== 0 ? '<button class="model-order-btn" data-models-route-primary="' + idx + '" title="Make primary" style="font-size:0.55rem;text-transform:uppercase;letter-spacing:0.05em">Primary</button>' : '')
              + '<button class="model-order-btn" data-models-route-move="1" data-idx="' + idx + '" data-dir="up" title="Move up"' + (idx === 0 ? ' disabled' : '') + '>▲</button>'
              + '<button class="model-order-btn" data-models-route-move="1" data-idx="' + idx + '" data-dir="down" title="Move down"' + (idx === chain.length - 1 ? ' disabled' : '') + '>▼</button>'
              + (chain.length > 1 ? '<button class="model-order-btn" data-models-route-remove="' + idx + '" title="Remove from chain">✕</button>' : '')
              + '</span>';
            return '<div style="display:grid;grid-template-columns:74px minmax(150px,1fr) auto auto 170px;gap:14px;align-items:center;padding:13px 16px;border:1px solid var(--border-ghost);border-radius:5px;background:var(--surface-2);margin-bottom:9px">'
              + '<span>' + rank + '</span>'
              + '<span style="font-family:var(--font-mono);font-size:0.82rem">' + esc(model) + '</span>'
              + '<span style="display:flex;gap:6px;flex-wrap:wrap">' + roleHtml + '</span>'
              + '<span style="text-align:right">' + brkBadge(model) + '</span>'
              + actions + '</div>';
          }).join('');
      var pendingBanner = pending ? '<div style="padding:10px 14px;border:1px solid var(--warning);border-radius:5px;background:rgba(234,179,8,0.12);color:var(--warning);font-size:0.74rem;margin-bottom:12px;display:flex;align-items:center;gap:7px"><span>↻</span>Routing order saved — restart to apply. The chain below is the saved (pending) order.</div>' : '';

      var policyCard = '<div class="card" style="padding:18px;margin-top:1.25rem"><div style="font-family:var(--font-headline);font-size:0.62rem;letter-spacing:0.12em;color:var(--muted);text-transform:uppercase;margin-bottom:12px">Routing policy</div>'
        + '<div style="display:flex;justify-content:space-between;padding:7px 0;font-size:0.8rem;border-bottom:1px solid var(--border-ghost)"><span style="color:var(--muted)">Mode</span><b style="font-family:var(--font-mono);font-size:0.76rem">' + esc(rconf.routing_mode || '—') + '</b></div>'
        + '<div style="display:flex;justify-content:space-between;padding:7px 0;font-size:0.8rem;border-bottom:1px solid var(--border-ghost)"><span style="color:var(--muted)">Cost-aware</span><b style="font-family:var(--font-mono);font-size:0.76rem">' + (rconf.cost_aware ? 'enabled' : 'off') + '</b></div>'
        + '<div style="display:flex;justify-content:space-between;padding:7px 0;font-size:0.8rem;border-bottom:1px solid var(--border-ghost)"><span style="color:var(--muted)">Fallbacks</span><b style="font-family:var(--font-mono);font-size:0.76rem">' + Math.max(0, chain.length - 1) + '</b></div>'
        + '<div style="display:flex;justify-content:space-between;padding:7px 0;font-size:0.8rem"><span style="color:var(--muted)">Sources available</span><b style="font-family:var(--font-mono);font-size:0.76rem">' + ((self._cachedModels || []).length) + ' <span style="color:var(--muted);font-weight:400">(see Providers)</span></b></div></div>';

      // Metascore weights (6-axis profile) — migrated from Prompt Performance → Tuning.
      var persistedProfile = rconf.profile;
      var routingProfile = (persistedProfile && typeof persistedProfile === 'object' && persistedProfile.efficacy != null) ? normalizeRoutingProfile(persistedProfile) : deriveRoutingProfile(rconf);
      self._routingProfileDefaults = normalizeRoutingProfile(routingProfile);
      if (!self._routingProfileDraft) self._routingProfileDraft = normalizeRoutingProfile(routingProfile);
      self._routingProfileDraft = normalizeRoutingProfile(self._routingProfileDraft);
      var rpd = self._routingProfileDraft || routingProfile;
      function rpSlider(id, label) {
        var val = round2(rpd[id] || 0).toFixed(2);
        return '<div class="routing-slider-row"><label for="routing-slider-' + id + '"><span>' + label + '</span><span id="routing-slider-' + id + '-val">' + val + '</span></label><input id="routing-slider-' + id + '" data-routing-slider="' + id + '" type="range" min="0" max="1" step="0.01" value="' + val + '"></div>';
      }
      // The weights are tuning, not setup: they sit in a closed Advanced drawer (P3 disclosure).
      var metaCard = '<details class="settings-advanced card" style="margin-top:1.25rem;padding-bottom:0.75rem"><summary title="Metascore weights (6-axis routing profile)">Custom routing weights (Advanced)</summary>'
        + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.65rem">When Roboticus chooses among models, it scores each one on six factors. Each slider sets how much one factor counts. Saving scales the weights so they add up to 1.0.</div>'
        + '<div class="routing-profile-grid"><div id="routing-profile-spider-host">' + renderRoutingSpiderSvg(rpd) + '</div><div>'
        + rpSlider('efficacy', 'Efficacy') + rpSlider('cost', 'Cost') + rpSlider('availability', 'Availability') + rpSlider('locality', 'Locality') + rpSlider('confidence', 'Confidence') + rpSlider('speed', 'Speed')
        + '<div style="font-size:0.72rem;color:var(--muted);margin-top:0.35rem">Sum: <span id="routing-slider-total">' + routingProfileTotal(rpd).toFixed(2) + '</span> (saving scales it to 1.00)</div>'
        + '<div class="routing-profile-actions"><button class="btn" id="routing-profile-apply" style="font-size:0.6875rem;padding:0.3rem 0.7rem">Apply profile</button><button class="btn secondary" id="routing-profile-reset" style="font-size:0.6875rem;padding:0.3rem 0.7rem">Reset</button></div>'
        + '</div></div></details>';
      var knownOpts = (self._cachedModels || []).map(function(p) { return '<option value="' + esc(p.name || '') + '">'; }).join('');
      var addRow = '<div class="model-order-add" style="margin-top:0.6rem"><input id="models-route-add" class="settings-input" list="models-route-known" type="text" placeholder="Add model (provider/name)" style="font-family:var(--font-mono)"><datalist id="models-route-known">' + knownOpts + '</datalist><button class="btn secondary" id="models-route-add-btn">Add model</button></div>';
      var info = '<div style="font-size:0.74rem;color:var(--muted);margin-bottom:14px;display:flex;align-items:center;gap:7px"><span style="color:var(--accent)">ℹ</span>Reorder with the arrows, make a model primary, or add/remove models; the local floor always answers, even offline. Order changes apply on restart.</div>';
      var head = '<div style="display:flex;align-items:baseline;gap:10px;margin-bottom:6px"><span style="font-family:var(--font-headline);font-size:1rem;font-weight:600">Routing chain</span><span style="color:var(--muted);font-size:0.78rem">primary + ordered fallbacks · mode: ' + esc(rconf.routing_mode || '—') + '</span></div>';
      return head + info + pendingBanner + rows + addRow + policyCard + metaCard;
    },
    _renderModelsProviders: function() {
      var self = this;
      var models = self._cachedModels;
      if (!models) return '<div class="skeleton" style="height:80px;margin-bottom:1rem"></div><div class="skeleton" style="height:200px"></div>';
      function brkBadge(state) {
        var st = String(state || '').toLowerCase();
        if (st.indexOf('half') >= 0) return '<span class="badge warning" style="font-size:0.6rem">half-open</span>';
        if (st.indexOf('open') >= 0) return '<span class="badge error" style="font-size:0.6rem">open</span>';
        // Not open or half-open => closed. There is no "unknown" breaker state.
        return '<span class="badge success" style="font-size:0.6rem">healthy</span>';
      }
      var headRow = '<div style="display:grid;grid-template-columns:2fr 0.8fr 1fr 1.4fr;gap:12px;padding:11px 18px;background:var(--surface);font-family:var(--font-headline);font-size:0.58rem;letter-spacing:0.12em;color:var(--muted);text-transform:uppercase"><span>Provider</span><span>Type</span><span>Breaker</span><span style="text-align:right">Health</span></div>';
      var rows = (models.length === 0)
        ? '<div style="padding:18px;color:var(--muted);font-size:0.8rem">No providers configured.</div>'
        : models.map(function(p) {
            var health = p.health_state || (p.credit_tripped ? 'credit-paused' : '');
            var resettable = String(p.state || '').toLowerCase().indexOf('open') >= 0; // open or half-open
            var healthCell = '<span style="display:flex;gap:8px;justify-content:flex-end;align-items:center">'
              + (resettable ? '<button class="model-order-btn" data-models-breaker-reset="' + esc(p.name || '') + '" title="Reset circuit breaker" style="font-size:0.55rem;text-transform:uppercase;letter-spacing:0.05em">Reset</button>' : '')
              + '<span style="color:var(--muted);font-size:0.74rem">' + esc(health || '—') + '</span></span>';
            return '<div data-cmdk-target="' + esc('model:' + (p.name || '')) + '" style="display:grid;grid-template-columns:2fr 0.8fr 1fr 1.4fr;gap:12px;padding:13px 18px;border-top:1px solid var(--border-ghost);align-items:center;font-size:0.8rem">'
              + '<span style="font-family:var(--font-mono);font-size:0.78rem">' + esc(p.name || '') + '</span>'
              + '<span style="color:var(--muted)">' + (p.is_local ? 'local' : 'cloud') + '</span>'
              + '<span>' + brkBadge(p.state) + '</span>'
              + healthCell + '</div>';
          }).join('');
      var table = '<div class="card" style="padding:0;overflow:hidden">' + headRow + rows + '</div>';
      var info = '<div style="font-size:0.74rem;color:var(--muted);margin-top:12px;display:flex;align-items:center;gap:7px"><span style="color:var(--accent)">ℹ</span>This tab shows live provider health and circuit-breaker state, then the editable provider configuration below. Keys live in the encrypted keystore, never the config file. BYO wallet / self-custody is supported for x402 paid routes.</div>';
      var head = '<div style="display:flex;align-items:baseline;gap:10px;margin-bottom:16px"><span style="font-family:var(--font-headline);font-size:1rem;font-weight:600">Providers &amp; health</span><span style="color:var(--muted);font-size:0.78rem">live health &amp; circuit breakers</span></div>';
      // Editable provider config now lives here too (operator IA: everything model-
      // related, including configuration, belongs on Models). Both health and config
      // read the same shared draft; the save-bar persists edits without leaving Models.
      var configEditor = (typeof _cachedConfig !== 'undefined' && _cachedConfig)
        ? '<div style="margin-top:1.5rem">' + self._renderProviderConfigEditor() + '</div>' + self._renderSettingsSaveBar()
        : '<div style="margin-top:1.5rem"><div class="skeleton" style="height:120px"></div></div>';
      return head + table + info + configEditor;
    },
    // §12 grade cells: A→success/green, B→tertiary/cyan, C→warning/amber, D→error/red.
    // Returns a filled, tokened grade chip (never a hardcoded off-palette color).
    _gradeChip: function(g) {
      if (!g) return '<span style="display:inline-block;min-width:1.6rem;text-align:center;padding:2px 7px;border-radius:3px;font-family:var(--font-mono);font-size:0.66rem;font-weight:600;background:var(--surface-3);color:var(--outline)">—</span>';
      var L = String(g).charAt(0);
      var palette = { A: ['var(--success)', 'rgba(34,197,94,0.16)'], B: ['var(--tertiary)', 'color-mix(in srgb, var(--tertiary) 14.000000000000002%, transparent)'], C: ['var(--warning)', 'rgba(234,179,8,0.16)'], D: ['var(--error)', 'color-mix(in srgb, var(--error) 16%, transparent)'] };
      var c = palette[L] || ['var(--muted)', 'var(--surface-3)'];
      return '<span style="display:inline-block;min-width:1.6rem;text-align:center;padding:2px 7px;border-radius:3px;font-family:var(--font-mono);font-size:0.66rem;font-weight:600;color:' + c[0] + ';background:' + c[1] + '">' + esc(g) + '</span>';
    },
    _renderModelsComparison: function() {
      var self = this;
      var c = self._comparisonSnapshot;
      if (!c) return '<div class="skeleton" style="height:80px;margin-bottom:1rem"></div><div class="skeleton" style="height:200px"></div>';
      var measured = c.models || [];
      // c.running carries per-model run state {model, done, total, status, error}:
      // status "running" drives the progress bar, "failed" surfaces the reason.
      var runByModel = {};
      (c.running || []).forEach(function(r) { if (r && r.model) runByModel[r.model] = r; });

      // The backend comparison snapshot is measured-only: it carries every model that
      // has exercise evidence, with per-intent grades. Models that have never been
      // exercised through the real pipeline are absent by design. To answer "where are
      // the other models?", merge in known routing-chain models that have no measured
      // row yet so they are visible and individually exercisable.
      var measuredNames = {};
      measured.forEach(function(m) { measuredNames[m.model] = true; });
      // Candidate source: the backend's routable list (router targets — includes the
      // bundled local chat host + any newly-added model), falling back to the configured
      // routing chain. Anything without a measured row is shown as "not yet measured" +
      // exercisable, so a new model is visible immediately, never hidden until benchmarked.
      var routable = (c.candidates && c.candidates.length) ? c.candidates : self._modelsRoutingChain();
      var unmeasured = (routable || []).filter(function(name) { return name && !measuredNames[name]; });

      var head = '<div style="display:flex;align-items:baseline;gap:10px;margin-bottom:6px"><span style="font-family:var(--font-headline);font-size:1rem;font-weight:600">Comparison &amp; recommendations</span><span style="color:var(--muted);font-size:0.78rem">measured through-framework evidence</span></div>';
      var warn = '<div style="font-size:0.74rem;color:var(--warning);margin-bottom:16px;display:flex;align-items:center;gap:7px"><span>⚠</span>Measured-only. Uncalibrated cold-start priors were purged: a model shows no grade until it is exercised through the real pipeline.</div>';

      // Per-use-case recommendation: for each intent class, the highest-grade measured
      // model on that axis. Derived from real axis grades, never invented.
      function gradeRank(g) { if (!g) return -1; var ord = { A: 4, B: 3, C: 2, D: 1, F: 0 }; return (ord[String(g).charAt(0)] != null ? ord[String(g).charAt(0)] : 0) + (String(g).indexOf('+') >= 0 ? 0.3 : String(g).indexOf('-') >= 0 ? -0.3 : 0); }
      // The local recommendation is DERIVED, never a literal. It used to read
      // a hardcoded retired placeholder rather than a model: it could not be
      // attributed, compared, or acted on, and it stayed wrong no matter which
      // weights were actually pinned.
      function bestLocal() {
        var best = null, bestR = -1;
        measured.forEach(function(m) {
          if (!m || typeof m.model !== 'string') { return; }
          if (m.model.indexOf('bundled-llama.cpp/') !== 0 && m.model.indexOf('ollama/') !== 0) { return; }
          var r = gradeRank(m.grade);
          if (r > bestR) { bestR = r; best = m; }
        });
        return best;
      }
      function bestFor(intent) {
        var best = null, bestR = -1;
        measured.forEach(function(m) {
          (m.axes || []).forEach(function(a) {
            if (a.intent === intent && a.grade != null) {
              var r = gradeRank(a.grade);
              if (r > bestR) { bestR = r; best = { model: m.model, grade: a.grade }; }
            }
          });
        });
        return best;
      }
      function useRow(label, intent) {
        var b = bestFor(intent);
        var val = b ? ('<span style="font-family:var(--font-mono);font-size:0.74rem">' + esc(b.model) + '</span> ' + self._gradeChip(b.grade)) : '<span style="color:var(--outline);font-size:0.74rem">not measured yet</span>';
        return '<div style="display:flex;justify-content:space-between;align-items:center;gap:10px;padding:7px 0;font-size:0.8rem;border-bottom:1px solid var(--border-ghost)"><span style="color:var(--muted)">' + label + '</span><span style="display:flex;align-items:center;gap:7px">' + val + '</span></div>';
      }
      var anyRunning = (c.running || []).some(function(r) { return r && r.status === 'running'; });
      var recCard = '<div class="card" style="padding:18px"><div style="font-family:var(--font-headline);font-size:0.62rem;letter-spacing:0.12em;color:var(--muted);text-transform:uppercase;margin-bottom:12px">Recommended per use case</div>'
        + useRow('Coding', 'CODING') + useRow('Tool use', 'TOOL_USE') + useRow('Conversation', 'CONVERSATION')
        + (function() {
            var bl = bestLocal();
            var val = bl
              ? '<span style="font-family:var(--font-mono);font-size:0.74rem">' + esc(bl.model) + '</span> ' + self._gradeChip(bl.grade)
              : '<span style="color:var(--outline);font-size:0.74rem">no local model measured yet</span>';
            return '<div style="display:flex;justify-content:space-between;align-items:center;gap:10px;padding:7px 0;font-size:0.8rem"><span style="color:var(--muted)">Local / offline</span><span style="display:flex;align-items:center;gap:7px">' + val + '</span></div>';
          })() + '</div>';
      var refreshCard = '<div class="card" style="padding:18px;display:flex;flex-direction:column;gap:9px;justify-content:center"><div style="font-family:var(--font-headline);font-size:0.62rem;letter-spacing:0.12em;color:var(--muted);text-transform:uppercase">Refresh evidence</div>'
        + '<p style="font-size:0.8rem;color:var(--muted);margin:0">Exercise the routing-chain models through the real pipeline to regenerate measured grades. Host-disruptive and inference-costly: it runs in the background and grades update when each finishes.</p>'
        + '<button class="btn" id="models-exercise-all" style="align-self:flex-start;margin-top:4px;font-size:0.64rem;letter-spacing:0.08em;text-transform:uppercase"' + (anyRunning ? ' disabled' : '') + '>' + (anyRunning ? '<span class="mini-spin"></span> Exercising…' : 'Run exercise') + '</button></div>';
      var summary = '<div class="grid-2" style="gap:16px;margin-top:20px">' + recCard + refreshCard + '</div>';

      function modelCard(name, m) {
        var star = (m && m.recommended) ? '<span style="color:var(--accent)">★</span> ' : '';
        var oq = (m && m.avg_quality != null) ? (Math.round(m.avg_quality * 100) + '%') : '—';
        var run = runByModel[name];
        var action;
        if (run && run.status === 'running') {
          var total = run.total || 0, done = run.done || 0;
          var pct = total > 0 ? Math.min(100, Math.round(done / total * 100)) : 0;
          var lbl = total > 0 ? ('exercising… ' + done + '/' + total) : 'starting…';
          action = '<div style="flex:1;min-width:180px">'
            + '<div style="font-size:0.62rem;color:var(--accent);margin-bottom:3px;display:flex;align-items:center;gap:5px"><span class="mini-spin"></span>' + lbl + '</div>'
            + '<div style="height:5px;background:var(--surface-2);border-radius:3px;overflow:hidden"><div style="height:100%;width:' + pct + '%;background:var(--accent);transition:width 0.3s ease"></div></div></div>';
        } else if (run && run.status === 'failed') {
          action = '<div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;flex:1">'
            + statusBadgeHTML('error', '✕ exercise failed')
            + '<span style="font-size:0.6rem;color:var(--muted);word-break:break-word;flex:1;min-width:140px" title="' + esc(run.error || '') + '">' + esc((run.error || '').slice(0, 160)) + '</span>'
            + '<button class="model-order-btn" data-models-exercise="' + esc(name) + '" style="font-size:0.55rem;text-transform:uppercase;letter-spacing:0.05em">Retry</button></div>';
        } else {
          action = '<button class="model-order-btn" data-models-exercise="' + esc(name) + '" style="font-size:0.55rem;text-transform:uppercase;letter-spacing:0.05em">Exercise</button>';
        }
        // The action (progress bar, retry block, or Exercise button) gets its OWN
        // row beneath the metrics. Inlined beside overall/quality/evidence/latency
        // it crowded them on every card and squeezed a running model's progress bar
        // and a failed model's error text into whatever space was left over.
        var actionRow = '<div style="margin-top:10px;display:flex;align-items:center;gap:8px;flex-wrap:wrap">' + action + '</div>';
        if (!m) {
          return '<div class="card" style="padding:14px 16px;margin-bottom:0.6rem">'
            + '<div style="display:flex;justify-content:space-between;align-items:center;gap:12px;flex-wrap:wrap">'
            + '<span style="font-family:var(--font-mono);font-size:0.82rem">' + esc(name) + '</span>'
            + '<span style="display:flex;gap:1.1rem;align-items:center;font-size:0.74rem;color:var(--outline)"><span>not measured yet</span></span></div>'
            + actionRow + '</div>';
        }
        var axisChips = (m.axes || []).map(function(a) {
          return '<span style="display:inline-flex;align-items:center;gap:5px;font-size:0.64rem;color:var(--muted);white-space:nowrap">' + esc(a.intent) + ' ' + self._gradeChip(a.grade) + '</span>';
        }).join('');
        return '<div class="card" style="padding:14px 16px;margin-bottom:0.6rem">'
          + '<div style="display:flex;justify-content:space-between;align-items:center;gap:12px;flex-wrap:wrap">'
          + '<span style="font-family:var(--font-mono);font-size:0.82rem">' + star + esc(name) + '</span>'
          + '<span style="display:flex;gap:1.1rem;align-items:center;font-size:0.74rem;color:var(--muted)">'
          + '<span>overall ' + self._gradeChip(m.grade) + '</span>'
          + '<span>quality <b style="font-family:var(--font-mono);color:var(--text)">' + oq + '</b></span>'
          + '<span>evidence <b style="font-family:var(--font-mono);color:var(--text)">' + (m.evidence || 0) + '</b></span>'
          + '<span>latency <b style="font-family:var(--font-mono);color:var(--text)">' + self._fmtDuration(m.avg_latency_ms) + '</b></span>'
          + '</span></div>'
          + actionRow
          + (axisChips ? '<div style="margin-top:10px;display:flex;gap:8px;flex-wrap:wrap;align-items:center">' + axisChips + '</div>' : '')
          + '</div>';
      }

      var rows = measured.map(function(m) { return modelCard(m.model, m); }).join('');
      var unmeasuredRows = unmeasured.map(function(name) { return modelCard(name, null); }).join('');
      var body;
      if (measured.length === 0 && unmeasured.length === 0) {
        body = '<div class="card" style="color:var(--muted)">No models to compare yet. Add models to the routing chain or run an exercise to populate the scorecard.</div>';
      } else {
        body = rows + (unmeasuredRows ? '<div style="font-family:var(--font-headline);font-size:0.58rem;letter-spacing:0.12em;color:var(--muted);text-transform:uppercase;margin:14px 0 8px">Not yet measured</div>' + unmeasuredRows : '');
      }
      return head + warn + body + summary;
    },
    // Estimate the params billions from a HF repo name (e.g. "...-14B-..." -> 14). HF
    // search results carry no size/params/RAM fields (only repo/downloads/likes), so a
    // per-result hardware fit is ESTIMATED from the params token in the repo name. It is
    // labeled "est." and never presented as a verified size; the real GGUF size + SHA are
    // resolved at install time. Returns null when no params token is present.
    _ggufSizeGb: function(sizeBytes) {
      var n = Number(sizeBytes) || 0;
      return n > 0 ? (n / 1e9) : null;
    },
    // Adaptive duration label: sub-second in ms, seconds up to a minute, then
    // minutes+seconds — so a "104459ms" reads as "1m 44s" instead of a wall of digits.
    _fmtDuration: function(ms) {
      ms = Number(ms) || 0;
      if (ms <= 0) return '0ms';
      if (ms < 1000) return Math.round(ms) + 'ms';
      var s = ms / 1000;
      if (s < 60) return (s < 10 ? s.toFixed(1) : String(Math.round(s))) + 's';
      var m = Math.floor(s / 60);
      var rem = Math.round(s - m * 60);
      return rem > 0 ? (m + 'm ' + rem + 's') : (m + 'm');
    },
    // Min-RAM from the REAL GGUF download size (not a guess from the model name):
    // weights ≈ file size, plus KV-cache + runtime overhead. The ~3.6x factor is
    // calibrated to the bundled catalog's own size→RAM tiers (0.99GB→4, 4.7GB→16,
    // 9.0GB→32). Floored at 4 GB.
    _renderModelsCatalog: function() {
      var self = this;
      var q = self._catalogQuery || '';
      var lr = self._localRuntimeSnapshot || {};
      var hw = lr.hardware || {};
      var ramGb = hw.ram_detected ? parseInt(hw.ram_total_gb, 10) : null;
      var hwLabel = ramGb != null ? (ramGb + ' GB') : 'RAM undetected';
      var fitsOnly = !!self._catalogFitsOnly;

      // Header with the search input ON THE SAME LINE (item 4).
      var fitsBtn = '<button class="btn secondary" id="catalog-fits-toggle" style="font-size:0.7rem;white-space:nowrap"' + (ramGb == null ? ' disabled title="Hardware RAM not detected"' : '') + '>'
        + (fitsOnly ? '☑' : '☐') + ' Fits my hardware (' + esc(hwLabel) + ')</button>';
      var head = '<div style="display:flex;align-items:center;gap:12px;margin-bottom:14px;flex-wrap:wrap">'
        + '<span style="font-family:var(--font-headline);font-size:1rem;font-weight:600;white-space:nowrap">HuggingFace catalog</span>'
        + '<input type="text" id="catalog-search-q" placeholder="Search HuggingFace GGUF models" value="' + esc(q) + '" style="flex:1;min-width:200px;max-width:360px;background:var(--surface);border:1px solid var(--border-ghost);border-radius:4px;color:var(--text);padding:0.5rem 0.85rem;font-size:0.84rem">'
        + '<button class="btn" id="catalog-search-btn" style="font-size:0.7rem">' + uiBtnLabel('search', 'Search') + '</button>'
        + fitsBtn + '</div>';
      var sha = '<div style="font-size:0.74rem;color:var(--muted);margin-top:14px;display:flex;align-items:flex-start;gap:7px"><span style="color:var(--accent)">ℹ</span><span>Every install is SHA256-verified (HF lfs.oid + commit revision) before it joins the bundled runtime, the same provenance pin as the shipped models. The bundled runtime downloads &amp; verifies it on the next restart, then it binds. View a repo&#39;s GGUF files to install any quant; the hardware-fit is computed from the real download size.</span></div>';
      var body;
      if (self._catalogSearching) {
        body = '<div class="card" style="color:var(--muted);display:flex;align-items:center;gap:8px"><span class="mini-spin"></span>Searching HuggingFace…</div>';
      } else if (!self._catalogResults) {
        body = '<div class="card" style="color:var(--muted)">Search HuggingFace for GGUF models to install into the bundled runtime.</div>';
      } else if (self._catalogResults.length === 0) {
        body = emptyState('No GGUF models match “' + q + '”.');
      } else {
        var cards = self._catalogResults.map(function(m) {
          var repo = m.repo;
          var files = (self._catalogFiles || {})[repo];
          var filesHtml;
          if (self._catalogFilesLoading === repo) {
            filesHtml = '<div style="margin-top:11px;color:var(--muted);font-size:0.74rem;display:flex;align-items:center;gap:7px"><span class="mini-spin"></span>Listing GGUF files…</div>';
          } else if (files) {
            var rows = files.map(function(f) {
              var minRam = (f.min_ram_gb != null) ? f.min_ram_gb : null;
              var fits = (ramGb != null && minRam != null) ? (minRam <= ramGb) : null;
              var sizeGb = self._ggufSizeGb(f.size);
              var chip;
              if (fits === true) chip = statusBadgeHTML('success', 'needs ~' + minRam + ' GB');
              else if (fits === false) chip = statusBadgeHTML('warning', 'needs ~' + minRam + ' GB');
              else chip = statusBadgeHTML('neutral', minRam != null ? ('~' + minRam + ' GB') : 'size unknown');
              return { file: f.file, quant: f.quant || '', sizeGb: sizeGb, fits: fits, chip: chip };
            });
            var shownRows = fitsOnly ? rows.filter(function(r) { return r.fits !== false; }) : rows;
            if (shownRows.length === 0) {
              filesHtml = '<div style="margin-top:11px;color:var(--muted);font-size:0.74rem">No GGUF files here fit your hardware (' + esc(hwLabel) + ').</div>';
            } else {
              filesHtml = '<div style="margin-top:11px;display:flex;flex-direction:column;gap:7px">' + shownRows.map(function(r) {
                var dim = (r.fits === false) ? 'opacity:0.6;' : '';
                return '<div style="display:flex;align-items:center;justify-content:space-between;gap:8px;padding:7px 9px;background:var(--surface);border:1px solid var(--border-ghost);border-radius:4px;' + dim + '">'
                  + '<div style="min-width:0"><div style="font-family:var(--font-mono);font-size:0.68rem;color:var(--text);word-break:break-all">' + esc(r.quant || r.file) + '</div>'
                  + '<div style="font-size:0.64rem;color:var(--muted);margin-top:2px">' + (r.sizeGb != null ? r.sizeGb.toFixed(1) + ' GB download' : 'size unknown') + ' · <span style="font-size:0.95em">' + r.chip + '</span></div></div>'
                  + '<button class="model-order-btn" data-mif-repo="' + esc(repo) + '" data-mif-file="' + esc(r.file) + '" style="font-size:0.55rem;text-transform:uppercase;letter-spacing:0.05em;flex-shrink:0">Install</button>'
                  + '</div>';
              }).join('') + '</div>';
            }
            filesHtml += '<div style="margin-top:9px"><button class="model-order-btn" data-models-files-hide="' + esc(repo) + '" style="font-size:0.55rem;text-transform:uppercase;letter-spacing:0.05em">Hide GGUF files</button></div>';
          } else {
            filesHtml = '<div style="margin-top:13px"><button class="model-order-btn" data-models-files="' + esc(repo) + '" style="font-size:0.55rem;text-transform:uppercase;letter-spacing:0.05em">View GGUF files</button></div>';
          }
          return '<div class="card" style="padding:16px;display:flex;flex-direction:column">'
            + '<a href="https://huggingface.co/' + esc(repo) + '" target="_blank" rel="noopener" style="font-family:var(--font-mono);font-size:0.74rem;margin-bottom:11px;line-height:1.45;color:var(--accent);text-decoration:none;word-break:break-all">' + esc(repo) + '</a>'
            + '<div style="display:flex;justify-content:space-between;padding:4px 0;font-size:0.76rem;color:var(--muted)"><span>downloads</span><b style="font-family:var(--font-mono);font-size:0.72rem;color:var(--text);font-weight:500">' + formatCount(m.downloads || 0) + '</b></div>'
            + '<div style="display:flex;justify-content:space-between;padding:4px 0;font-size:0.76rem;color:var(--muted)"><span>likes</span><b style="font-family:var(--font-mono);font-size:0.72rem;color:var(--text);font-weight:500">' + formatCount(m.likes || 0) + '</b></div>'
            + filesHtml
            + '</div>';
        }).join('');
        body = '<div style="display:grid;grid-template-columns:repeat(auto-fill,minmax(260px,1fr));gap:16px">' + cards + '</div>';
      }
      return head + body + sha;
    },
    _conciergePriority: 'balanced',
    _openConcierge: function() {
      var self = this;
      var d = self._localRuntimeSnapshot;
      if (!d || !(d.tiers || []).length) { toast('Local runtime not loaded yet'); return; }
      var tiers = d.tiers || [];
      var hw = d.hardware || {};
      function recommend(priority) {
        var fitting = tiers.filter(function(t) { return t.fits; });
        if (fitting.length === 0) fitting = tiers.slice(0, 1);
        if (priority === 'speed') return { pick: fitting[0], why: 'Smallest model — lowest latency, always runnable even on light hardware.' };
        if (priority === 'quality') return { pick: fitting[fitting.length - 1], why: 'Largest model your RAM supports — highest quality, more latency.' };
        if (priority === 'local') return { pick: fitting[fitting.length - 1], why: 'Runs fully offline on the bundled runtime — no cloud, no Ollama.' };
        var r = null; tiers.forEach(function(t) { if (t.recommended) r = t; });
        return { pick: r || fitting[fitting.length - 1], why: 'Best fit for your hardware — the strongest model that runs comfortably.' };
      }
      var overlay = document.createElement('div');
      overlay.id = 'concierge-overlay';
      // Standard modal treatment (§11 / Models hero): surface-2 panel, accent-glow
      // border, deep shadow, blurred dark scrim.
      overlay.style.cssText = 'position:fixed;inset:0;z-index:10000;background:rgba(4,9,20,0.72);backdrop-filter:blur(3px);display:flex;align-items:center;justify-content:center;padding:1.5rem';
      var panel = document.createElement('div');
      panel.style.cssText = 'max-width:30rem;width:min(30rem,100%);background:var(--surface-2);border:1px solid var(--accent-glow);box-shadow:0 24px 70px color-mix(in srgb, var(--shadow-ink) 60%, transparent);border-radius:8px;padding:1.5rem;color:var(--text)';
      function rec() {
        var r = recommend(self._conciergePriority);
        var name = r.pick ? (r.pick.label || r.pick.id) : '—';
        var opts = [['balanced', 'Balanced — quality and speed'], ['quality', 'Best quality'], ['speed', 'Lowest latency'], ['local', 'Local-only / fully offline']];
        return '<div style="font-family:var(--font-headline);font-size:1rem;font-weight:600;margin-bottom:6px">Help me choose a model</div>'
          + '<p style="font-size:0.84rem;color:var(--muted);margin:0 0 14px">Tuned to your hardware (' + esc(hw.ram_detected ? hw.ram_total_gb + ' GB RAM' : 'hardware undetected') + '). What matters most?</p>'
          + '<select id="concierge-priority" style="width:100%;background:var(--surface);border:1px solid var(--border-ghost);color:var(--text);border-radius:3px;padding:10px 12px;font-size:0.84rem;margin-bottom:16px">'
          + opts.map(function(o) { return '<option value="' + o[0] + '"' + (self._conciergePriority === o[0] ? ' selected' : '') + '>' + esc(o[1]) + '</option>'; }).join('')
          + '</select>'
          + '<div style="background:var(--surface);border:1px solid var(--accent-glow);border-radius:4px;padding:14px 16px;margin-bottom:18px"><div style="font-family:var(--font-headline);font-size:0.58rem;letter-spacing:0.12em;color:var(--muted);text-transform:uppercase;margin-bottom:6px">Recommendation</div>'
          + '<div style="font-family:var(--font-mono);font-size:0.88rem;color:var(--accent);font-weight:600">' + esc(name) + '</div>'
          + '<div style="font-size:0.78rem;color:var(--muted);margin-top:6px">' + esc(r.why) + '</div>'
          + '<div style="font-size:0.7rem;color:var(--outline);margin-top:8px">Use its Enable button on the Local runtime tab.</div></div>'
          + '<div style="display:flex;gap:10px;justify-content:flex-end"><button class="btn secondary" id="concierge-close" style="font-size:0.66rem">Close</button></div>';
      }
      panel.innerHTML = rec();
      overlay.appendChild(panel);
      document.body.appendChild(overlay);
      function close() { if (overlay.parentNode) overlay.parentNode.removeChild(overlay); }
      overlay.addEventListener('click', function(e) { if (e.target === overlay) close(); });
      panel.addEventListener('change', function(e) { if (e.target.id === 'concierge-priority') { self._conciergePriority = e.target.value; panel.innerHTML = rec(); } });
      panel.addEventListener('click', function(e) { if (e.target.id === 'concierge-close') close(); });
    },
    renderModels: function() {
      var self = this;
      if (!self._localRuntimeSnapshot) self._wsSubscribe(['local_runtime']);
      if (!self._routingSnapshot) self._wsSubscribe(['routing']);
      if (!self._cachedModels) self._wsSubscribe(['models']);
      if (!self._comparisonSnapshot) self._wsSubscribe(['comparison']);
      // Provider + embedding config now render on Models, so the page needs the
      // config snapshot (draft source, schema, keystore status) like Settings does.
      if (!self._configSnapshot) self._wsSubscribe(['config']);
      var tab = self._modelsTab || 'local';
      var d = self._localRuntimeSnapshot;

      // C1 build: Local runtime tab is live (read-only this increment; Enable/download
      // actions + the other tabs land in following increments). The nav entry is
      // withheld until the whole page is real, so users never see a partial page.
      var tabs = [['local', 'Local runtime'], ['routing', 'Routing'], ['comparison', 'Comparison'], ['providers', 'Providers'], ['catalog', 'Catalog']];
      var tabNav = '<div class="tabs" style="margin-bottom:1.25rem">' + tabs.map(function(t) {
        return '<button class="' + (tab === t[0] ? 'active' : '') + '" data-models-tab="' + t[0] + '">' + esc(t[1]) + '</button>';
      }).join('') + '</div>';

      function dotFor(stateStr) {
        var s = String(stateStr || '').toLowerCase();
        var live = /run|ready|healthy|ok|bound|serv/.test(s);
        var cls = live ? ' live' : (s && /stop|down|fail|error|unhealthy/.test(s) ? ' error' : ' neutral');
        return '<span class="status-dot' + cls + '"></span>';
      }

      // The shell header breadcrumb already says MODELS, so the page does not repeat a
      // large in-content title (it would render "MODELS" twice). It opens with a single
      // dismissible info strip + the live sidecar status row, per the Models hero.
      var header = '<div style="display:flex;justify-content:space-between;align-items:center;gap:12px;margin-bottom:1.25rem;flex-wrap:wrap">'
        + '<div style="display:flex;align-items:center;gap:11px;font-size:0.82rem;color:var(--muted);flex:1;min-width:240px"><span style="width:18px;height:18px;border-radius:50%;border:1.4px solid var(--accent);color:var(--accent);display:flex;align-items:center;justify-content:center;font-size:0.7rem;flex-shrink:0">i</span>Local runtime, routing, measured comparison, providers, and the live model catalog: all model management, in one place.</div>'
        + (d && d.sidecar ? '<div style="display:flex;align-items:center;gap:1rem;font-family:var(--font-headline);font-size:0.625rem;letter-spacing:0.1em;text-transform:uppercase;color:var(--muted)">'
            + '<span style="display:inline-flex;align-items:center;gap:0.4rem">' + dotFor(d.sidecar.chat) + 'Chat host</span>'
            + '<span style="display:inline-flex;align-items:center;gap:0.4rem">' + dotFor(d.sidecar.embedder) + 'Embedder</span>'
            + '<span style="display:inline-flex;align-items:center;gap:0.4rem" title="LittleLamb constrained tool-caller (rides the chat sidecar; enable with models.local_chat_host.enable_constrained_caller)">' + dotFor(d.sidecar.tool_caller) + 'Tool caller</span></div>' : '')
        + '</div>';

      var body;
      if (tab === 'routing') {
        body = self._renderModelsRouting();
      } else if (tab === 'providers') {
        body = self._renderModelsProviders();
      } else if (tab === 'comparison') {
        body = self._renderModelsComparison();
      } else if (tab === 'catalog') {
        body = self._renderModelsCatalog();
      } else if (tab !== 'local') {
        body = '<div class="card" style="color:var(--muted)">This tab is being built for v1.3.0.</div>';
      } else if (!d) {
        body = '<div class="skeleton" style="height:120px;margin-bottom:1rem"></div><div class="skeleton" style="height:200px"></div>';
      } else {
        var host = d.chat_host || {};
        var hw = d.hardware || {};
        var tiers = d.tiers || [];
        var engine = d.embedding_engine || '—';

        // restrained hero banner
        // The hero states what runs now, from the runtime snapshot. It used to say "Runs on the
        // bundled sidecar" and "Uninstall Ollama and Roboticus still serves locally" whatever the
        // chat host and embedder were doing.
        var embBundled = engine === 'bundled-llama.cpp' || engine === 'bundled';
        var heroTitle, heroText;
        // Plain words for the operator; the engine names are in the title tooltip.
        if (host.serving && embBundled) {
          heroTitle = 'On-device AI is on';
          heroText = 'Chat and memory search can run on this computer, so Roboticus can answer without an internet connection. Cloud models are optional.';
        } else if (host.serving) {
          heroTitle = 'On-device chat is on';
          heroText = 'Chat can run on this computer. Memory search uses ' + engine + '.';
        } else {
          heroTitle = host.enabled ? 'On-device chat is not running' : 'On-device chat is off';
          heroText = 'Roboticus can run a chat model on this computer, with no other software to install. '
            + (host.enabled ? 'It is turned on, but the model is not running.' : 'Pick a model below and click Enable to turn it on.');
        }
        var hero = '<div style="display:flex;justify-content:space-between;align-items:center;gap:20px;padding:18px 22px;background:var(--surface-2);border:1px solid var(--border-ghost);border-left:3px solid var(--accent);border-radius:6px;margin-bottom:1.5rem">'
          + '<div><div style="display:flex;align-items:center;gap:12px;flex-wrap:wrap"><span style="font-family:var(--font-headline);font-size:1.05rem;font-weight:600" title="Bundled llama.cpp chat host and embedder (sidecar)">' + esc(heroTitle) + '</span>'
          + (host.serving && embBundled ? '<span class="badge success" style="font-size:0.6rem">no Ollama required</span>' : '') + '</div>'
          + '<div style="color:var(--muted);font-size:0.82rem;margin-top:5px;max-width:60ch">' + esc(heroText) + '</div></div><button class="btn" id="concierge-open" style="white-space:nowrap;font-size:0.64rem;align-self:center">Help me choose</button></div>';

        // chat host + embedder + hardware cards
        function kv(k, v) { return '<div style="display:flex;justify-content:space-between;padding:5px 0;font-size:0.78rem;color:var(--muted)"><span>' + esc(k) + '</span><b style="font-family:var(--font-mono);color:var(--text);font-weight:500;font-size:0.76rem">' + esc(v) + '</b></div>'; }
        // Honest state, not config theater: "active" (green) only when the sidecar is
        // actually serving; enabled-but-not-yet-serving shows the live supervisor state
        // (e.g. "starting"/"degraded") in amber; disabled shows "off".
        var chatBadge = host.serving
          ? '<span class="badge success" style="font-size:0.6rem">active</span>'
          : (host.enabled
              ? '<span class="badge neutral" style="font-size:0.6rem;color:var(--warning)">' + esc((d.sidecar && d.sidecar.chat) || 'starting') + '</span>'
              : '<span class="badge neutral" style="font-size:0.6rem">off</span>');
        var chatCard = '<div class="card" style="padding:18px"><div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:12px"><span style="font-family:var(--font-headline);font-weight:600;font-size:0.86rem" title="Bundled llama.cpp chat host">On-device chat</span>' + chatBadge + '</div>'
          + kv('model', host.current_id || (host.enabled ? (host.current_repo || 'custom') : 'not set'))
          + (d.sidecar ? kv('process', d.sidecar.chat || '—') : '')
          + (host.enabled ? '<div style="margin-top:12px;display:flex;justify-content:flex-end"><button class="btn secondary" id="chat-host-disable" style="font-size:0.58rem;text-transform:uppercase;letter-spacing:0.05em">Disable</button></div>' : '')
          + '</div>';
        var embCard = '<div class="card" style="padding:18px"><div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:12px"><span style="font-family:var(--font-headline);font-weight:600;font-size:0.86rem" title="Embedder">Memory search</span><span class="badge ' + (engine === 'bundled-llama.cpp' || engine === 'bundled' ? 'success' : 'neutral') + '" style="font-size:0.6rem">' + esc(engine) + '</span></div>'
          + kv('engine', engine)
          + (d.sidecar ? kv('process', d.sidecar.embedder || '—') : '')
          + '</div>';
        var recTier = null;
        tiers.forEach(function(t) { if (t.recommended) recTier = t; });
        var hwLabel = hw.ram_detected ? (hw.ram_total_gb + ' GB RAM · ' + hw.cpu_count + ' CPU') : 'hardware not detected';
        // On split-memory systems (a discrete GPU) VRAM, not system RAM, is usually
        // the binding constraint, so the RAM-based pick is only a starting point — say
        // so instead of presenting it as definitive. Apple Silicon shares one pool, so
        // there the RAM-based recommendation is accurate.
        var splitMemory = hw.unified_memory === false;
        var recLabel = splitMemory ? 'recommended by system RAM' : 'recommended for your hardware';
        var vramCaveat = splitMemory
          ? '<div style="font-size:0.66rem;color:var(--warning);margin-top:7px;line-height:1.4">On a discrete GPU, VRAM is the limit, not system RAM. Use this as a starting point and pick a tier that fits your GPU’s VRAM.</div>'
          : '';
        var hwCard = '<div class="card" style="padding:18px;border-color:var(--accent-glow);background:linear-gradient(150deg,var(--accent-dim),transparent);display:flex;flex-direction:column">'
          + '<div style="font-family:var(--font-headline);font-size:0.62rem;letter-spacing:0.13em;color:var(--muted);text-transform:uppercase;margin-bottom:6px">Your hardware</div>'
          + '<div style="font-size:1.05rem;font-weight:600">' + esc(hwLabel) + '</div>'
          + (recTier ? '<div style="display:flex;align-items:center;gap:6px;font-size:0.74rem;color:var(--muted);margin-top:10px"><span style="color:var(--accent)">↳</span> ' + recLabel + '</div>'
              + '<div style="font-family:var(--font-mono);font-size:0.9rem;color:var(--accent);font-weight:600;margin-top:3px">' + esc(recTier.label || recTier.id) + '</div>'
              + ((d && d.recommended_reason) ? '<div style="font-size:0.68rem;color:var(--muted);margin-top:5px;line-height:1.4">' + esc(d.recommended_reason) + '</div>' : '')
              + vramCaveat : '')
          + (recTier && !recTier.current ? '<div style="margin-top:14px"><button class="btn" data-models-enable="' + esc(recTier.id) + '" style="font-size:0.62rem;letter-spacing:0.08em;text-transform:uppercase">Enable &amp; download</button></div>' : '')
          + '</div>';

        var cards = '<div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:16px;margin-bottom:18px">' + chatCard + embCard + hwCard + '</div>';

        // catalog table
        var headRow = '<div style="display:grid;grid-template-columns:2fr 0.9fr 0.9fr 1.4fr;gap:12px;padding:11px 18px;background:var(--surface);font-family:var(--font-headline);font-size:0.58rem;letter-spacing:0.12em;color:var(--muted);text-transform:uppercase"><span>Local model</span><span>RAM tier</span><span>Size</span><span style="text-align:right">Status</span></div>';
        var rows = tiers.map(function(m) {
          var status;
          if (m.serving) status = '<span class="badge success" style="font-size:0.6rem">active</span>';
          else if (m.current) status = '<span class="badge neutral" style="font-size:0.6rem;color:var(--warning)">' + esc((d.sidecar && d.sidecar.chat) || 'starting') + '</span>';
          else if (!m.fits) status = '<span class="badge neutral" style="font-size:0.6rem">needs ' + esc(m.min_ram_gb) + 'GB</span>';
          else status = (m.recommended ? '<span class="badge" style="font-size:0.6rem;background:var(--accent-dim);color:var(--accent);margin-right:0.4rem">recommended</span>' : '')
            + '<button class="btn secondary" data-models-enable="' + esc(m.id) + '" style="font-size:0.6rem;padding:0.25rem 0.6rem;text-transform:uppercase;letter-spacing:0.05em">Enable</button>';
          return '<div style="display:grid;grid-template-columns:2fr 0.9fr 0.9fr 1.4fr;gap:12px;padding:13px 18px;border-top:1px solid var(--border-ghost);align-items:center;font-size:0.8rem">'
            + '<span style="font-family:var(--font-mono);font-size:0.78rem">' + esc(m.label || m.id) + '</span>'
            + '<span style="color:var(--muted)">' + esc(m.min_ram_gb) + ' GB</span>'
            + '<span style="color:var(--muted)">' + esc(m.size_gb) + ' GB</span>'
            + '<span style="text-align:right">' + status + '</span></div>';
        }).join('');
        var table = '<div class="card" style="padding:0;overflow:hidden">' + headRow + rows + '</div>';
        var info = '<div style="font-size:0.74rem;color:var(--muted);margin-top:12px;display:flex;align-items:center;gap:7px"><span style="color:var(--accent)">ℹ</span><span title="Enable downloads the GGUF weights into the bundled runtime and activates them live.">Pick a model size for on-device chat. A bigger model gives better answers but needs more memory. Enable downloads the model, with a progress bar, and turns it on at once, with no restart. Memory search settings are below.</span></div>';

        // Embedding config now lives on Models too (operator IA). It reads/writes the
        // same shared draft as Settings did; the save-bar persists edits in place.
        var embedSection = (typeof _cachedConfig !== 'undefined' && _cachedConfig)
          ? '<div style="margin-top:1.5rem">' + self._renderEmbeddingConfigCard() + '</div>' + self._renderSettingsSaveBar()
          : '<div style="margin-top:1.5rem"><div class="skeleton" style="height:120px"></div></div>';

        body = hero + cards + table + info + embedSection;
      }

      var cd = (d && d.chat_download) || null;
      var dlBanner = '';
      if (cd && cd.status === 'downloading') {
        dlBanner = '<div style="margin-bottom:1.25rem;padding:14px 18px;background:var(--surface-2);border:1px solid var(--accent-glow);border-radius:6px">'
          + '<div style="display:flex;justify-content:space-between;align-items:center;font-size:0.8rem;color:var(--text);margin-bottom:9px"><span>Downloading <b style="font-family:var(--font-mono)">' + esc(cd.file || cd.repo || 'model') + '</b></span><span style="display:flex;align-items:center;gap:10px"><span id="chat-dl-elapsed" style="font-family:var(--font-mono);color:var(--text-dim)">' + (cd.started_at ? fmtDlElapsed(cd.started_at) : '0:00') + '</span><span id="chat-dl-pct" style="font-family:var(--font-mono);color:var(--accent)">' + (cd.pct || 0) + '%</span><button type="button" data-chat-dl-cancel="1" class="btn secondary" style="font-size:0.62rem;padding:2px 9px;line-height:1.25">Cancel</button></span></div>'
          + '<div style="height:8px;background:var(--surface);border-radius:4px;overflow:hidden"><div id="chat-dl-bar" style="height:100%;width:' + (cd.pct || 0) + '%;background:var(--accent);transition:width 0.3s"></div></div>'
          + ((cd.queued && cd.queued.length) ? '<div style="margin-top:9px;font-size:0.72rem;color:var(--muted)">Queued: ' + cd.queued.map(function(q) { return '<span style="font-family:var(--font-mono)">' + esc(q.file || q.repo) + '</span>'; }).join(', ') + '</div>' : '')
          + '</div>';
      } else if (cd && cd.status === 'done') {
        dlBanner = '<div style="margin-bottom:1.25rem;padding:14px 18px;background:var(--surface-2);border:1px solid var(--border-ghost);border-left:3px solid var(--accent);border-radius:6px;font-size:0.82rem;color:var(--text)"><span class="badge success" style="font-size:0.6rem;margin-right:8px">downloaded</span><b style="font-family:var(--font-mono)">' + esc(cd.file || cd.repo || 'model') + '</b> is downloaded and pinned. The local runtime is bringing it up; confirm it is serving in Local runtime health above before relying on it (a degraded supervisor means it is not active yet).</div>';
      } else if (cd && cd.status === 'cancelled') {
        dlBanner = '<div style="margin-bottom:1.25rem;padding:14px 18px;background:var(--surface-2);border:1px solid var(--border-ghost);border-radius:6px;font-size:0.82rem;color:var(--text)"><span class="badge warn" style="font-size:0.6rem;margin-right:8px">download cancelled</span><b style="font-family:var(--font-mono)">' + esc(cd.file || cd.repo || 'model') + '</b> download was cancelled. Click Install on the Catalog tab to start again.</div>';
      } else if (cd && cd.status === 'failed') {
        dlBanner = '<div style="margin-bottom:1.25rem;padding:14px 18px;background:var(--surface-2);border:1px solid var(--error);border-radius:6px">'
          + '<div style="font-size:0.82rem;color:var(--error)"><span class="badge error" style="font-size:0.6rem;margin-right:8px">download failed</span>' + esc(cd.file || cd.repo || 'model') + '</div>'
          + (cd.error ? '<div style="font-size:0.78rem;color:var(--muted);margin-top:6px">' + errorDetailsHtml(cd.error) + '</div>' : '')
          + '<div style="font-size:0.72rem;color:var(--muted);margin-top:6px">Click Install again on the Catalog tab to retry.</div></div>';
      }
      return Promise.resolve(header + tabNav + dlBanner + body);
    },
  });
