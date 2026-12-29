  Object.assign(App, {
    _TOKEN_ICONS: { ETH: '\u039e', MATIC: '\u25c6', USDC: '\u0024', USDT: '\u0024', DAI: '\u25c7', WETH: '\u039e', WBTC: '\u20bf', cbBTC: '\u20bf' },
    _renderRevenueSwapSummaryCard: function(revenueSwap) {
      var cfg = revenueSwap || {};
      var enabled = cfg.enabled !== false;
      var target = cfg.target_symbol || 'USDC';
      var chain = cfg.default_chain || 'ETH';
      var chains = Array.isArray(cfg.chains) ? cfg.chains : [];
      var chainRows = chains.map(function(entry) {
        var swapContract = entry.swap_contract_address
          ? '<div style="font-size:0.625rem;color:var(--muted);margin-top:0.2rem">Swap contract: <span class="card-mono">' + esc(entry.swap_contract_address) + '</span></div>'
          : '<div style="font-size:0.625rem;color:var(--muted);margin-top:0.2rem">Swap contract: <span class="card-mono">custom/no override</span></div>';
        return '<div class="settings-nested" style="margin-top:0.6rem">'
          + '<div class="settings-row"><div class="settings-label">' + esc(entry.chain || 'UNSPECIFIED') + '</div><div class="card-mono" style="font-size:0.7rem;word-break:break-all">' + esc(entry.target_contract_address || '\u2014') + '</div></div>'
          + swapContract
          + '</div>';
      }).join('');
      if (!chainRows) chainRows = '<div style="font-size:0.75rem;color:var(--muted);padding-top:0.35rem">No chain targets configured.</div>';
      return '<div class="card" style="margin-bottom:1rem"><div class="card-title">Revenue Swap Policy</div>'
        + '<div class="settings-row"><div class="settings-label">Auto-swap</div><div style="font-family:var(--font-mono)">' + (enabled ? 'enabled' : 'disabled') + '</div></div>'
        + '<div class="settings-row"><div class="settings-label">Default target</div><div style="font-family:var(--font-mono)">' + esc(target) + '</div></div>'
        + '<div class="settings-row"><div class="settings-label">Default chain</div><div style="font-family:var(--font-mono)">' + esc(chain) + '</div></div>'
        + chainRows
        + '</div>';
    },
    _renderRevenueStrategySummaryCard: function(rows) {
      var items = Array.isArray(rows) ? rows : [];
      var body = items.length
        ? items.map(function(row) {
            return '<div class="settings-row">'
              + '<div><div style="font-weight:600;font-size:0.8125rem">' + esc(row.strategy || 'unknown') + '</div><div style="font-size:0.625rem;color:var(--muted)">' + esc(String(row.settled_jobs || 0)) + ' settled / ' + esc(String(row.total_jobs || 0)) + ' total</div></div>'
              + '<div style="text-align:right;font-family:var(--font-mono)"><div>$' + Number(row.net_profit_usdc || 0).toFixed(2) + '</div><div style="font-size:0.625rem;color:var(--muted)">priority ' + Number(row.avg_priority_score || 0).toFixed(1) + '</div></div>'
              + '</div>';
          }).join('')
        : '<div style="font-size:0.75rem;color:var(--muted)">No settled strategy data yet.</div>';
      return '<div class="card" style="margin-bottom:1rem"><div class="card-title">Revenue Strategy Summary</div>' + body + '</div>';
    },
    _renderRevenueFeedbackSummaryCard: function(rows) {
      var items = Array.isArray(rows) ? rows : [];
      var body = items.length
        ? items.map(function(row) {
            return '<div class="settings-row">'
              + '<div><div style="font-weight:600;font-size:0.8125rem">' + esc(row.strategy || 'unknown') + '</div><div style="font-size:0.625rem;color:var(--muted)">' + esc(String(row.feedback_count || 0)) + ' feedback signals</div></div>'
              + '<div style="text-align:right;font-family:var(--font-mono)"><div>' + Number(row.avg_grade || 0).toFixed(2) + ' / 5.00</div><div style="font-size:0.625rem;color:var(--muted)">' + esc((row.latest_feedback_at || '').replace('T', ' ').slice(0, 19) || '\u2014') + '</div></div>'
              + '</div>';
          }).join('')
        : '<div style="font-size:0.75rem;color:var(--muted)">No feedback recorded yet.</div>';
      return '<div class="card" style="margin-bottom:1rem"><div class="card-title">Revenue Feedback Summary</div>' + body + '</div>';
    },
    _renderSeedExerciseReadinessCard: function(readiness) {
      var r = readiness || {};
      var ready = !!r.meets_seed_target;
      var reserve = !!r.minimum_reserve_configured;
      var swapEnabled = !!r.swap_enabled;
      var targetOk = !!r.default_chain_has_target_contract;
      var swapOk = !!r.default_chain_has_swap_contract;
      var target = Number(r.seed_target_usdc || 50);
      var stable = Number(r.stable_balance_usdc || 0);
      var defaultChain = r.default_chain || 'ETH';
      var checks = [
        ['Stable balance', stable.toFixed(2) + ' / ' + target.toFixed(2) + ' USDC', ready],
        ['Minimum reserve', reserve ? 'configured' : 'missing', reserve],
        ['Auto-swap', swapEnabled ? 'enabled' : 'disabled', swapEnabled],
        ['Target contract', targetOk ? 'configured' : 'missing', targetOk],
        ['Swap contract', swapOk ? 'configured' : 'missing', swapOk]
      ];
      var rows = checks.map(function(check) {
        return '<div class="settings-row">'
          + '<div class="settings-label">' + esc(check[0]) + '</div>'
          + '<div style="display:flex;align-items:center;gap:0.5rem"><span class="badge ' + (check[2] ? 'success' : 'warn') + '">' + esc(check[1]) + '</span></div>'
          + '</div>';
      }).join('');
      return '<div class="card" style="margin-bottom:1rem"><div class="card-title">$50 Seed Readiness</div>'
        + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.75rem">Default chain: <span class="card-mono">' + esc(defaultChain) + '</span></div>'
        + rows
        + '</div>';
    },
    _renderSeedExerciseProgressCard: function(progress) {
      var p = progress || {};
      var phases = [
        ['Phase 1: seeded + visible', !!p.phase_1_seeded_and_visible],
        ['Phase 1: target met', !!p.phase_1_meets_target],
        ['Phase 2: revenue cycle complete', !!p.phase_2_revenue_cycle_complete],
        ['Phase 3: swap submitted', !!p.phase_3_swap_submitted],
        ['Phase 3: swap reconciled', !!p.phase_3_swap_reconciled],
        ['Phase 3: tax submitted', !!p.phase_3_tax_submitted],
        ['Phase 3: tax reconciled', !!p.phase_3_tax_reconciled],
        ['Phase 4: mechanic clear', !!p.phase_4_mechanic_clear]
      ];
      var rows = phases.map(function(phase) {
        return '<div class="settings-row">'
          + '<div class="settings-label">' + esc(phase[0]) + '</div>'
          + '<div><span class="badge ' + (phase[1] ? 'success' : 'warn') + '">' + (phase[1] ? 'done' : 'pending') + '</span></div>'
          + '</div>';
      }).join('');
      return '<div class="card" style="margin-bottom:1rem"><div class="card-title">Seed Exercise Progress</div>'
        + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.75rem">Next action: ' + esc(p.next_action || 'no action available') + '</div>'
        + rows
        + '</div>';
    },
    _renderSeedExercisePlanCard: function(plan) {
      var p = plan || {};
      var phases = Array.isArray(p.phases) ? p.phases : [];
      var phaseRows = phases.length
        ? phases.map(function(phase) {
            return '<div class="settings-nested" style="margin-top:0.6rem">'
              + '<div class="settings-row"><div class="settings-label">' + esc(phase.label || phase.id || 'phase') + '</div><div><span class="badge">' + esc(String(Number(phase.max_spend_usdc || 0).toFixed(2))) + ' USDC cap</span></div></div>'
              + '<div style="font-size:0.75rem;color:var(--muted);margin-top:0.35rem">' + esc(phase.goal || '') + '</div>'
              + '<div style="font-size:0.6875rem;color:var(--muted);margin-top:0.35rem">Success signal: ' + esc(phase.success_signal || '') + '</div>'
              + '</div>';
          }).join('')
        : '<div style="font-size:0.75rem;color:var(--muted)">No seed exercise plan is available.</div>';
      var aborts = Array.isArray(p.abort_conditions) ? p.abort_conditions : [];
      var guidance = Array.isArray(p.operator_guidance) ? p.operator_guidance : [];
      return '<div class="card" style="margin-bottom:1rem"><div class="card-title">$50 Seed Exercise Plan</div>'
        + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.75rem">Constrained live-funds validation plan for treasury, settlement, routing, and repair.</div>'
        + phaseRows
        + '<div style="margin-top:0.9rem;font-size:0.75rem;color:var(--muted)">Abort conditions</div>'
        + (aborts.length ? '<ul style="margin:0.35rem 0 0 1rem;padding:0;color:var(--text)">' + aborts.map(function(item) { return '<li style="margin:0.3rem 0">' + esc(item) + '</li>'; }).join('') + '</ul>' : '<div style="font-size:0.75rem;color:var(--muted)">No abort conditions defined.</div>')
        + '<div style="margin-top:0.9rem;font-size:0.75rem;color:var(--muted)">Operator guidance</div>'
        + (guidance.length ? '<ul style="margin:0.35rem 0 0 1rem;padding:0;color:var(--text)">' + guidance.map(function(item) { return '<li style="margin:0.3rem 0">' + esc(item) + '</li>'; }).join('') + '</ul>' : '<div style="font-size:0.75rem;color:var(--muted)">No operator guidance defined.</div>')
        + '</div>';
    },
    _renderRevenueSwapTasksCard: function(rows) {
      var items = Array.isArray(rows) ? rows : [];
      var body = items.length
        ? '<div class="table-wrap"><table><thead><tr><th>Opportunity</th><th>Status</th><th>Target</th><th>Tx</th><th>Updated</th><th>Actions</th></tr></thead><tbody>'
          + items.map(function(row) {
              var source = row.source || {};
              var target = (source.target_asset || 'unknown') + ' on ' + (source.target_chain || 'unknown');
              var txHash = source.swap_tx_hash
                ? '<span class="card-mono" style="font-size:0.625rem">' + esc(String(source.swap_tx_hash).slice(0, 18)) + '\u2026</span>'
                : '<span style="color:var(--muted)">\u2014</span>';
              var updated = row.updated_at ? String(row.updated_at).replace('T', ' ').slice(0, 19) : '\u2014';
              var actions = [];
              var taskID = row.id || row.opportunity_id || '';
              if (row.status === 'pending') {
                actions.push('<button class="btn secondary" style="font-size:0.625rem;padding:0.18rem 0.45rem" data-revenue-task-kind="swap" data-revenue-task-action="start" data-service-request-id="' + esc(taskID) + '">Start</button>');
                actions.push('<button class="btn secondary" style="font-size:0.625rem;padding:0.18rem 0.45rem" data-revenue-task-kind="swap" data-revenue-task-action="submit" data-service-request-id="' + esc(taskID) + '">Submit</button>');
              } else if (row.status === 'in_progress') {
                actions.push('<button class="btn secondary" style="font-size:0.625rem;padding:0.18rem 0.45rem" data-revenue-task-kind="swap" data-revenue-task-action="reconcile" data-service-request-id="' + esc(taskID) + '">Reconcile</button>');
                actions.push('<button class="btn secondary" style="font-size:0.625rem;padding:0.18rem 0.45rem" data-revenue-task-kind="swap" data-revenue-task-action="confirm" data-service-request-id="' + esc(taskID) + '">Confirm</button>');
                actions.push('<button class="btn secondary" style="font-size:0.625rem;padding:0.18rem 0.45rem" data-revenue-task-kind="swap" data-revenue-task-action="fail" data-service-request-id="' + esc(taskID) + '">Fail</button>');
              }
              return '<tr>'
                + '<td><div style="font-weight:600">' + esc(row.opportunity_id || row.id || 'unknown') + '</div><div style="font-size:0.625rem;color:var(--muted)">' + esc(row.title || '') + '</div></td>'
                + '<td>' + esc(row.status || 'unknown') + '</td>'
                + '<td>' + esc(target) + '</td>'
                + '<td>' + txHash + '</td>'
                + '<td style="color:var(--muted)">' + esc(updated) + '</td>'
                + '<td><div style="display:flex;flex-wrap:wrap;gap:0.25rem">' + (actions.join('') || '<span style="color:var(--muted)">—</span>') + '</div></td>'
                + '</tr>';
            }).join('')
          + '</tbody></table></div>'
        : '<div style="font-size:0.75rem;color:var(--muted)">No revenue swap tasks yet.</div>';
      return '<div class="card" style="margin-bottom:1rem"><div class="card-title">Revenue Swap Tasks</div>' + body + '</div>';
    },
    _renderRevenueTaxTasksCard: function(rows) {
      var items = Array.isArray(rows) ? rows : [];
      var body = items.length
        ? '<div class="table-wrap"><table><thead><tr><th>Opportunity</th><th>Status</th><th>Destination</th><th>Tx</th><th>Updated</th><th>Actions</th></tr></thead><tbody>'
          + items.map(function(row) {
              var source = row.source || {};
              var dest = (source.destination_wallet || 'unknown') + ' on ' + (source.target_chain || 'unknown');
              var txHash = source.tax_tx_hash
                ? '<span class="card-mono" style="font-size:0.625rem">' + esc(String(source.tax_tx_hash).slice(0, 18)) + '…</span>'
                : '<span style="color:var(--muted)">—</span>';
              var updated = row.updated_at ? String(row.updated_at).replace('T', ' ').slice(0, 19) : '—';
              var actions = [];
              var taskID = row.id || row.opportunity_id || '';
              if (row.status === 'pending') {
                actions.push('<button class="btn secondary" style="font-size:0.625rem;padding:0.18rem 0.45rem" data-revenue-task-kind="tax" data-revenue-task-action="start" data-service-request-id="' + esc(taskID) + '">Start</button>');
                actions.push('<button class="btn secondary" style="font-size:0.625rem;padding:0.18rem 0.45rem" data-revenue-task-kind="tax" data-revenue-task-action="submit" data-service-request-id="' + esc(taskID) + '">Submit</button>');
              } else if (row.status === 'in_progress') {
                actions.push('<button class="btn secondary" style="font-size:0.625rem;padding:0.18rem 0.45rem" data-revenue-task-kind="tax" data-revenue-task-action="reconcile" data-service-request-id="' + esc(taskID) + '">Reconcile</button>');
                actions.push('<button class="btn secondary" style="font-size:0.625rem;padding:0.18rem 0.45rem" data-revenue-task-kind="tax" data-revenue-task-action="confirm" data-service-request-id="' + esc(taskID) + '">Confirm</button>');
                actions.push('<button class="btn secondary" style="font-size:0.625rem;padding:0.18rem 0.45rem" data-revenue-task-kind="tax" data-revenue-task-action="fail" data-service-request-id="' + esc(taskID) + '">Fail</button>');
              }
              return '<tr>'
                + '<td><div style="font-weight:600">' + esc(row.opportunity_id || row.id || 'unknown') + '</div><div style="font-size:0.625rem;color:var(--muted)">' + esc(row.title || '') + '</div></td>'
                + '<td>' + esc(row.status || 'unknown') + '</td>'
                + '<td>' + esc(dest) + '</td>'
                + '<td>' + txHash + '</td>'
                + '<td style="color:var(--muted)">' + esc(updated) + '</td>'
                + '<td><div style="display:flex;flex-wrap:wrap;gap:0.25rem">' + (actions.join('') || '<span style="color:var(--muted)">—</span>') + '</div></td>'
                + '</tr>';
            }).join('')
          + '</tbody></table></div>'
        : '<div style="font-size:0.75rem;color:var(--muted)">No revenue tax tasks yet.</div>';
      return '<div class="card" style="margin-bottom:1rem"><div class="card-title">Revenue Tax Tasks</div>' + body + '</div>';
    },
    _renderRevenueSwapSettings: function(revenueSwap) {
      var cfg = revenueSwap || {};
      var chains = Array.isArray(cfg.chains) ? cfg.chains : [];
      var rows = chains.map(function(entry, idx) {
        return '<div class="settings-nested" style="margin-top:0.6rem">'
          + '<div class="settings-row"><div class="settings-label">Chain</div><input class="settings-input" type="text" data-revenue-swap-chain-field="chain" data-revenue-swap-chain-index="' + idx + '" value="' + esc(entry.chain || '') + '" placeholder="ETH"></div>'
          + '<div class="settings-row"><div class="settings-label">Target contract</div><input class="settings-input" type="text" data-revenue-swap-chain-field="target_contract_address" data-revenue-swap-chain-index="' + idx + '" value="' + esc(entry.target_contract_address || '') + '" placeholder="0x... or program id"></div>'
          + '<div class="settings-row"><div class="settings-label">Swap contract</div><input class="settings-input" type="text" data-revenue-swap-chain-field="swap_contract_address" data-revenue-swap-chain-index="' + idx + '" value="' + esc(entry.swap_contract_address || '') + '" placeholder="optional"></div>'
          + '<div style="display:flex;justify-content:flex-end"><button class="btn secondary" data-revenue-swap-remove-chain="' + idx + '">Remove chain</button></div>'
          + '</div>';
      }).join('');
      if (!rows) rows = '<div style="font-size:0.75rem;color:var(--muted)">No chain targets configured yet. Add one below.</div>';
      return '<div class="settings-section"><div class="settings-section-title">Revenue Swap</div>'
        + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.75rem">Default post-settlement conversion policy. Users can disable auto-swap, change the target asset, or configure any chain so long as the contract addresses are supplied.</div>'
        + '<div class="settings-row"><div class="settings-label">Auto-swap by default</div><div class="settings-toggle-wrap"><label class="toggle"><input type="checkbox" data-settings-path="treasury.revenue_swap.enabled"' + (cfg.enabled !== false ? ' checked' : '') + '><span class="toggle-track"></span></label><span class="settings-toggle-label">' + (cfg.enabled !== false ? 'On' : 'Off') + '</span></div></div>'
        + '<div class="settings-row"><div class="settings-label">Target symbol</div><input class="settings-input" type="text" data-settings-path="treasury.revenue_swap.target_symbol" value="' + esc(cfg.target_symbol || 'USDC') + '" placeholder="USDC"></div>'
        + '<div class="settings-row"><div class="settings-label">Default chain</div><input class="settings-input" type="text" data-settings-path="treasury.revenue_swap.default_chain" value="' + esc(cfg.default_chain || 'ETH') + '" placeholder="ETH"></div>'
        + '<div class="settings-row"><div class="settings-label">Configured chains</div><div style="width:100%">' + rows + '</div></div>'
        + '<div class="model-order-add" style="margin-top:0.5rem"><input id="revenue-swap-chain-add" class="settings-input" type="text" placeholder="Add chain (e.g. ETH, SOLANA, BSC, ARBITRUM)"><button class="btn secondary" id="revenue-swap-chain-add-btn">Add chain</button></div>'
        + '</div>';
    },
    // ── Reusable editable wallet + treasury config ────────────────────────────
    // Extracted from the renderSettings wallet + treasury sections so the Wallet
    // page shows live runtime state AND editable config in one place (operator IA:
    // "wallet and treasury should be combined"). Reads/writes the shared draft
    // (draft.wallet.* / draft.treasury.*) via data-settings-path; the chain-preset,
    // self-custody key-import, and revenue-swap chain add/remove hooks are the same
    // global delegated handlers. A self-contained field renderer (returns strings)
    // replaces the closure-bound _renderSettingsField/tooltipSpan so this stands
    // alone outside renderSettings. Treasury limits are money → mono.
    _renderWalletTreasuryConfigEditor: function() {
      var self = this;
      var draft = self._getSettingsDraft() || {};
      var walletData = (draft && draft.wallet) || {};
      var treasuryData = (draft && draft.treasury) || {};
      var ERR_FILL = 'color-mix(in srgb, var(--error) 10%, transparent)';
      var ERR_BORDER = 'color-mix(in srgb, var(--error) 35%, transparent)';
      var WARN_FILL = 'rgba(234,179,8,0.1)';
      var WARN_BORDER = 'rgba(234,179,8,0.4)';
      var schemaIdx = self._schemaIndex || {};
      var prettyLabel = function(key) {
        var k = String(key == null ? '' : key);
        if (!k) return k;
        return k.replace(/[_\-.]+/g, ' ').replace(/\s+/g, ' ').trim().replace(/\b([a-z])/g, function(m, c) { return c.toUpperCase(); });
      };
      var fieldLabelCell = function(displayKey, configPath, tooltipHtml, badges) {
        return settingsLabelCell(prettyLabel(displayKey), configPath, tooltipHtml, badges);
      };
      // String-returning twin of the renderSettings closure field renderer. Drives
      // the same data-settings-path inputs → shared draft. Treasury money leaves run
      // as numeric inputs (mono via .settings-input) so values stay editable.
      var fieldHtml = function(key, val, path, tooltipHtml) {
        var sf = schemaIdx[path];
        if (sf && sf.description && !tooltipHtml) {
          tooltipHtml = ' <span class="settings-help-trigger" data-tooltip-text="' + esc(sf.description) + '">(?)</span>';
        }
        var immutableHint = (sf && sf.immutable) ? ' <span class="badge muted" style="font-size:0.55rem;vertical-align:middle">restart</span>' : '';
        if (sf && sf.critical) {
          immutableHint += ' <span class="badge" style="background:' + ERR_FILL + ';color:var(--error);border:1px solid ' + ERR_BORDER + ';font-size:0.55rem;vertical-align:middle" title="Foundational setting — a correct value is critical to behavioral correctness">critical</span>';
        }
        var labelCell = fieldLabelCell(key, path, tooltipHtml, immutableHint);
        var enumValues = (sf && sf['enum'] && sf['enum'].length) ? sf['enum'] : null;
        if (typeof val === 'boolean') {
          return '<div class="settings-row">' + labelCell + '<div class="settings-toggle-wrap"><label class="toggle"><input type="checkbox" data-settings-path="' + esc(path) + '"' + (val ? ' checked' : '') + '><span class="toggle-track"></span></label><span class="settings-toggle-label">' + (val ? 'On' : 'Off') + '</span></div></div>';
        } else if (enumValues) {
          var selHtml = '<select class="settings-input" data-settings-path="' + esc(path) + '" style="min-width:160px">';
          enumValues.forEach(function(o) { selHtml += '<option value="' + esc(o) + '"' + (String(val) === o ? ' selected' : '') + '>' + esc(o) + '</option>'; });
          selHtml += '</select>';
          return '<div class="settings-row">' + labelCell + selHtml + '</div>';
        }
        var type = (sf && (sf.type === 'integer' || sf.type === 'float')) ? 'number' : (typeof val === 'number' ? 'number' : 'text');
        var step = (sf && sf.type === 'float') ? ' step="any"' : '';
        var sv = (val == null || val === '') ? '' : esc(String(val));
        return '<div class="settings-row">' + labelCell + '<input class="settings-input" type="' + type + '" data-settings-path="' + esc(path) + '" value="' + sv + '" placeholder="none"' + step + '></div>';
      };
      var warnBanner = function(text) {
        return '<div style="background:' + WARN_FILL + ';border:1px solid ' + WARN_BORDER + ';border-radius:var(--radius);padding:0.55rem 0.8rem;margin-bottom:0.75rem;font-size:0.78rem;color:var(--warning);display:flex;align-items:center;gap:0.5rem">'
          + '<span aria-hidden="true">⚠</span><span>' + esc(text) + '</span></div>';
      };

      var html = '<div class="settings-form" style="max-width:1080px">';

      // ── Wallet section: chain presets, chain/RPC/USDC fields, BYO key import ──
      html += '<div class="settings-section"><div class="settings-section-title">Wallet configuration</div>';
      html += warnBanner('Changes here affect system security. Review carefully before you Save to disk or Apply to runtime.');
      var chainPresetBtns = '<div style="display:flex;gap:0.375rem;flex-wrap:wrap;margin-bottom:0.75rem">';
      Object.keys(self._CHAIN_PRESETS).forEach(function(name) {
        var preset = self._CHAIN_PRESETS[name];
        var isActive = String(walletData.chain_id) === String(preset.chain_id);
        chainPresetBtns += '<button class="chain-preset-btn' + (isActive ? ' active' : '') + '" data-chain-preset="' + esc(name) + '">' + esc(name) + '</button>';
      });
      chainPresetBtns += '</div>';
      html += '<div class="settings-row"><div class="settings-label">Chain</div><div style="width:100%">' + chainPresetBtns + '</div></div>';
      Object.keys(walletData).forEach(function(key) {
        if (key === 'private_key' || key === 'mnemonic') return;
        html += fieldHtml(key, walletData[key], 'wallet.' + key, self._settingsTooltipSpan(key, 'wallet.' + key));
      });
      // BYO / self-custody: import your own private key. The key goes straight to
      // the encrypted keystore via wallet.key.import — never the draft/config/topic.
      html += '<div class="settings-row"><div class="settings-label">Self-custody key</div><div style="width:100%">'
        + '<input type="password" id="wallet-key-import-input" class="settings-input" autocomplete="off" spellcheck="false" placeholder="0x… private key (stored encrypted; shown once)" style="width:100%;font-family:var(--font-mono);font-size:0.75rem">'
        + '<div style="display:flex;gap:0.5rem;align-items:center;margin-top:0.4rem"><button class="btn secondary" id="wallet-key-import-btn" style="font-size:0.75rem;padding:0.3rem 0.75rem">Import key</button>'
        + '<span style="font-size:0.6875rem;color:var(--muted)">Bring your own wallet. Stored encrypted at wallet.path; refuses to overwrite an existing wallet.</span></div></div></div>';
      html += '</div>';

      // ── Treasury section: spending limits (money) ──
      html += '<div class="settings-section"><div class="settings-section-title">Treasury policy</div>';
      Object.keys(treasuryData).forEach(function(key) {
        if (key === 'revenue_swap') return;
        html += fieldHtml(key, treasuryData[key], 'treasury.' + key, self._settingsTooltipSpan(key, 'treasury.' + key));
      });
      html += '</div>';

      // ── Revenue Swap section (reuses the shared App-level renderer) ──
      html += self._renderRevenueSwapSettings(treasuryData.revenue_swap || {});

      html += '</div>';
      return html;
    },
    renderWallet: function() {
      var self = this;
      if (!self._walletSnapshot) self._wsSubscribe(['wallet']);
      // Wallet + treasury CONFIG now lives on this page alongside the live runtime
      // snapshot (operator IA: "wallet and treasury should be combined"). Subscribe
      // to 'config' so draft.wallet.* / draft.treasury.* and the schema are present
      // for the relocated editor + save-bar.
      if (!self._configSnapshot) self._wsSubscribe(['config']);
      // Loading is not empty: before the first wallet snapshot the page said "No wallet
      // configured". wallet.snapshot repaints the page when it arrives.
      if (!self._walletSnapshot) return Promise.resolve(renderTopicLoadingCard('wallet', 'wallet'));
      return Promise.all([
        Promise.resolve((self._walletSnapshot && self._walletSnapshot.balance) || { balance: '0', currency: 'ETH', tokens: [], network: 'Unknown' }),
        Promise.resolve((self._walletSnapshot && self._walletSnapshot.address) || { address: '', chain_id: null, network: 'Unknown' }),
        Promise.resolve((App._wsStatsCache && App._wsStatsCache.transactions) || { transactions: [] }),
        Promise.resolve((self._servicesSnapshot && self._servicesSnapshot.swaps) || { swap_tasks: [] }),
        Promise.resolve((self._servicesSnapshot && self._servicesSnapshot.tax_payouts) || { tax_tasks: [] })
      ]).then(function(arr) {
        var bal = arr[0], addr = arr[1], txs = (arr[2].transactions || []), swaps = (arr[3].swap_tasks || []), taxTasks = (arr[4].tax_tasks || []);
        var hasAddress = (addr.address != null && String(addr.address).trim() !== '');
        var addrStr = hasAddress ? addr.address : (addr.note || '');
        var network = bal.network || addr.network || 'Unknown';
        // Unknown is shown as unknown: the old fallback of 1 labelled every wallet without a
        // reported chain as Ethereum mainnet, while the default chain is Base (8453).
        var chainId = addr.chain_id || bal.chain_id || (_cachedConfig && _cachedConfig.wallet && _cachedConfig.wallet.chain_id) || null;
        var tokens = bal.tokens || [];

        txs = txs.filter(function(t) { return t.amount && t.amount !== 0; });
        // D2: client-side filter + pagination (A3) so the ledger is not an unbounded dump.
        var txFilter = (self._walletTxFilter || '').toLowerCase();
        var filteredTxs = !txFilter ? txs : txs.filter(function(t) {
          var meta = {}; try { if (t.metadata_json) meta = JSON.parse(t.metadata_json); } catch(e) {}
          return ((t.tx_type || '') + ' ' + (meta.category || '') + ' ' + (t.counterparty || '') + ' ' + (t.currency || '')).toLowerCase().indexOf(txFilter) !== -1;
        });
        var TX_PAGE_SIZE = 25;
        var txPageCount = Math.max(1, Math.ceil(filteredTxs.length / TX_PAGE_SIZE));
        var txPage = Math.min(self._walletTxPage || 0, txPageCount - 1);
        var pagedTxs = filteredTxs.slice(txPage * TX_PAGE_SIZE, (txPage + 1) * TX_PAGE_SIZE);
        var txRows = pagedTxs.map(function(t) {
          var meta = {};
          try { if (t.metadata_json) meta = JSON.parse(t.metadata_json); } catch(e) {}
          var label = t.tx_type || '';
          if (meta.category) label += ' \u00b7 ' + meta.category;
          var amtStr = (typeof t.amount === 'number' ? t.amount.toFixed(2) : t.amount) + ' ' + (t.currency || '');
          var dateStr = t.created_at || '';
          if (dateStr.length > 19) dateStr = dateStr.substring(0, 19).replace('T', ' ');
          return '<tr><td>' + esc(label) + '</td><td style="font-family:var(--font-mono)">' + esc(amtStr) + '</td><td>' + esc(t.counterparty || '') + '</td><td style="color:var(--muted)">' + esc(dateStr) + '</td></tr>';
        }).join('');

        // Network & address card
        var networkKnown = network && String(network).toLowerCase() !== 'unknown';
        var networkBadge = '<span style="font-size:0.625rem;vertical-align:middle">' + statusBadgeHTML(networkKnown ? 'success' : 'neutral', network) + '</span>';
        var addrBody = hasAddress
          ? '<div class="card-mono" style="word-break:break-all" id="wallet-addr">' + esc(addrStr) + '</div><div style="display:flex;gap:0.5rem;margin-top:8px"><button class="btn secondary" id="copy-address" style="font-size:0.75rem;padding:0.3rem 0.75rem">Copy</button></div>'
          : emptyState('No wallet configured');
        var addrSection = '<div class="card" style="margin-bottom:1rem"><div class="card-title">Wallet ' + networkBadge + '</div><div style="font-size:0.6875rem;color:var(--muted);margin-bottom:0.5rem">Chain ID: ' + (chainId ? esc(String(chainId)) : 'unknown') + '</div>' + addrBody + '<p style="font-size:0.6875rem;color:var(--muted);margin-top:0.5rem">Chain, RPC, and USDC settings are editable below (restart required to apply). The address is derived from the imported wallet key.</p></div>';

        // Token balances card
        var tokenRows = '';
        if (tokens.length > 0) {
          tokens.forEach(function(t) {
            var icon = self._TOKEN_ICONS[t.symbol] || '\u25cb';
            var bal = t.balance || 0;
            var formatted = t.formatted || (bal === 0 ? '0' : String(bal));
            var nativeBadge = t.is_native ? ' <span class="badge" style="font-size:0.5rem;padding:1px 4px;opacity:0.6">gas</span>' : '';
            var contractLink = '';
            if (t.contract) {
              var explorerUrl = self._explorerUrl(chainId, t.contract);
              contractLink = ' <a href="' + explorerUrl + '" target="_blank" rel="noopener" style="font-size:0.5625rem;color:var(--accent);text-decoration:none" title="' + esc(t.contract) + '">\u2197</a>';
            }
            var dimClass = bal === 0 ? ' style="color:var(--muted)"' : '';
            tokenRows += '<div class="settings-row"' + dimClass + '><div style="display:flex;align-items:center;gap:0.5rem;min-width:120px"><span style="font-size:1.1rem;width:1.5rem;text-align:center">' + icon + '</span><div><div style="font-weight:600;font-size:0.8125rem">' + esc(t.symbol) + nativeBadge + contractLink + '</div><div style="font-size:0.625rem;color:var(--muted)">' + esc(t.name) + '</div></div></div><div style="text-align:right;font-family:var(--font-mono);font-size:0.875rem;font-weight:500">' + esc(formatted) + '</div></div>';
          });
        } else {
          tokenRows = '<div style="color:var(--muted);font-size:0.75rem;padding:0.5rem 0">No token data available</div>';
        }
        var balancesCard = '<div class="card" style="margin-bottom:1rem"><div class="card-title">Balances</div>' + tokenRows + '</div>';

        // Treasury (live runtime snapshot, used for the revenue-active heuristic below).
        var treasury = bal.treasury || {};
        // ── Relocated wallet + treasury configuration editor (operator IA) ──
        // Replaces the former read-only Treasury Policy card. Editable wallet
        // chain/RPC/USDC + treasury limits + revenue-swap config moved here from
        // Settings; reads/writes the same shared draft and the save-bar persists
        // edits in place so the user never has to leave the Wallet page. Render only
        // once the config snapshot is present (the editor reads the shared draft +
        // schema); otherwise a skeleton, like Integrations/Models do.
        var treasuryCard;
        if (typeof _cachedConfig !== 'undefined' && _cachedConfig) {
          treasuryCard = '<div style="margin-bottom:1rem">' + self._renderWalletTreasuryConfigEditor() + self._renderSettingsSaveBar() + '</div>';
        } else {
          treasuryCard = '<div style="margin-bottom:1rem"><div class="skeleton" style="height:200px"></div></div>';
        }
        var revenueSwapCard = self._renderRevenueSwapSummaryCard(treasury.revenue_swap || {});
        var seedReadinessCard = self._renderSeedExerciseReadinessCard(bal.seed_exercise_readiness || {});
        var seedProgressCard = self._renderSeedExerciseProgressCard(bal.seed_exercise_progress || {});
        var seedPlanCard = self._renderSeedExercisePlanCard(bal.seed_exercise_plan || {});
        var strategySummaryCard = self._renderRevenueStrategySummaryCard(bal.revenue_strategy_summary || []);
        var feedbackSummaryCard = self._renderRevenueFeedbackSummaryCard(bal.revenue_feedback_summary || []);
        var swapTasksCard = self._renderRevenueSwapTasksCard(swaps);
        var taxTasksCard = self._renderRevenueTaxTasksCard(taxTasks);

        var guidanceBanner = '<div class="card" style="margin-bottom:1rem;background:linear-gradient(135deg,var(--surface) 0%,var(--accent-dim) 100%);border-left:3px solid var(--accent)">'
            + '<div style="font-weight:600;margin-bottom:0.5rem">Wallet Overview</div>'
            + '<div style="font-size:0.8125rem;color:var(--muted);line-height:1.5">'
            + 'This page shows your agent\'s treasury balance and transaction history. '
            + 'The wallet is used for on-chain operations and service payments. '
            + '<strong>Balance</strong> reflects current holdings across configured networks. '
            + '<strong>Transactions</strong> show recent on-chain activity. '
            + 'Wallet, treasury, and revenue-swap configuration are editable below.'
            + '</div></div>';
        // D2: collapse the revenue-automation / seed-exercise panels into one section
        // so eight mostly-empty cards don't each take a full panel. Inactive → a single
        // "not configured" card; active → a collapsible group (collapsed by default).
        var revenueActive = swaps.length || taxTasks.length
          || (Array.isArray(bal.revenue_strategy_summary) && bal.revenue_strategy_summary.length)
          || (Array.isArray(bal.revenue_feedback_summary) && bal.revenue_feedback_summary.length)
          || (treasury.revenue_swap && Array.isArray(treasury.revenue_swap.chains) && treasury.revenue_swap.chains.length)
          || (bal.seed_exercise_plan && Array.isArray(bal.seed_exercise_plan.phases) && bal.seed_exercise_plan.phases.length)
          || (bal.seed_exercise_progress && Object.keys(bal.seed_exercise_progress).some(function(k) { return bal.seed_exercise_progress[k] === true; }));
        var revenueSection;
        if (!revenueActive) {
          revenueSection = '<div class="card" style="margin-bottom:1rem;border-style:dashed"><div class="card-title">Revenue automation</div><div style="font-size:0.8rem;color:var(--muted)">Not configured. Revenue swaps, the $50 seed exercise, and tax payouts appear here once enabled in the Treasury policy &amp; Revenue Swap configuration above.</div></div>';
        } else {
          var revExpanded = !!self._walletRevenueExpanded;
          var revInner = revExpanded ? (revenueSwapCard + seedReadinessCard + seedProgressCard + seedPlanCard + strategySummaryCard + feedbackSummaryCard + swapTasksCard + taxTasksCard) : '';
          revenueSection = '<div style="margin-bottom:1rem"><div style="display:flex;justify-content:space-between;align-items:center;padding:0.4rem 0"><div style="font-family:var(--font-headline);font-weight:600;font-size:0.95rem">Revenue automation <span class="badge success" style="font-size:0.55rem;vertical-align:middle">active</span></div><button class="btn secondary" data-wallet-revenue-toggle style="font-size:0.72rem;padding:0.25rem 0.7rem">' + (revExpanded ? 'Hide details' : 'Show details') + '</button></div>' + revInner + '</div>';
        }

        var ledgerControls = '<div style="display:flex;justify-content:space-between;align-items:center;gap:0.75rem;flex-wrap:wrap;margin-bottom:0.6rem"><div class="card-title" style="margin:0">Transaction history</div><input id="wallet-tx-filter" placeholder="Filter type, category, counterparty…" value="' + esc(self._walletTxFilter || '') + '" style="font-size:0.8rem;padding:0.3rem 0.6rem;border:1px solid var(--border);border-radius:4px;background:var(--surface);color:var(--text);min-width:240px"></div>';
        var ledgerBody = txRows || ('<tr><td colspan="4" style="color:var(--muted)">No transactions' + (txFilter ? ' match the filter' : ' yet') + '.</td></tr>');
        var pager = txPageCount > 1 ? '<div style="display:flex;justify-content:space-between;align-items:center;margin-top:0.6rem;font-size:0.78rem;color:var(--muted)"><span>' + (txPage * TX_PAGE_SIZE + 1) + '–' + Math.min((txPage + 1) * TX_PAGE_SIZE, filteredTxs.length) + ' of ' + filteredTxs.length + '</span><span style="display:flex;gap:0.4rem"><button class="btn secondary" data-wallet-tx-page="prev"' + (txPage === 0 ? ' disabled' : '') + ' style="font-size:0.7rem;padding:0.2rem 0.6rem">Prev</button><button class="btn secondary" data-wallet-tx-page="next"' + (txPage >= txPageCount - 1 ? ' disabled' : '') + ' style="font-size:0.7rem;padding:0.2rem 0.6rem">Next</button></span></div>' : '';
        var ledger = ledgerControls + '<div class="table-wrap"><table><thead><tr><th>Type</th><th>Amount</th><th>Counterparty</th><th>Date</th></tr></thead><tbody>' + ledgerBody + '</tbody></table></div>' + pager;

        return guidanceBanner + addrSection + balancesCard + treasuryCard + revenueSection + ledger;
      });
    },
    _explorerUrl: function(chainId, contract) {
      var base = { 1: 'https://etherscan.io', 8453: 'https://basescan.org', 42161: 'https://arbiscan.io', 10: 'https://optimistic.etherscan.io', 137: 'https://polygonscan.com' };
      return (base[chainId] || 'https://basescan.org') + '/token/' + contract;
    },

  });
