  Object.assign(App, {
    _memoryCategory: '',
    _memoryFilter: '',
    _memoryPage: 0,
    _reviewStatus: 'pending',
    _reviewSnapshot: null,
    _reviewPendingCount: null,
    _reviewLoading: false,
    _reviewError: '',
    _reviewBusyId: '',
    _loadMemoryReview: function(status) {
      var self = this;
      var target = status || self._reviewStatus || 'pending';
      self._reviewStatus = target;
      self._reviewLoading = true;
      self._reviewError = '';
      App._wsControlRequest('memory.review.list', { status: target }, 15000).then(function(r) {
        self._reviewSnapshot = (r && r.candidates) || [];
        if (r && typeof r.pending_count === 'number') self._reviewPendingCount = r.pending_count;
        self._reviewLoading = false;
        App.navigate('memory');
      }).catch(function(err) {
        self._reviewError = (err && err.message) || String(err);
        self._reviewSnapshot = [];
        self._reviewLoading = false;
        App.navigate('memory');
      });
    },
    _decideMemoryReview: function(id, action, reason) {
      var self = this;
      if (!id || self._reviewBusyId) return;
      self._reviewBusyId = id;
      App.navigate('memory');
      var cmd = action === 'approve' ? 'memory.review.approve' : 'memory.review.reject';
      var patch = action === 'approve' ? { id: id } : { id: id, reason: reason || '' };
      App._wsControlRequest(cmd, patch, 15000).then(function() {
        self._reviewBusyId = '';
        self._reviewSnapshot = null;
        toast(action === 'approve' ? 'Candidate approved and saved to memory' : 'Candidate rejected', 'success');
        self._loadMemoryReview(self._reviewStatus);
      }).catch(function(err) {
        self._reviewBusyId = '';
        toast((err && err.message) || ('Failed to ' + action + ' candidate'), 'error');
        App.navigate('memory');
      });
    },
    _renderMemoryReviewTab: function(tabButtons) {
      var self = this;
      if (!self._reviewSnapshot && !self._reviewLoading) {
        self._loadMemoryReview(self._reviewStatus);
      }
      var status = self._reviewStatus || 'pending';
      var statuses = [
        { id: 'pending', label: 'Pending' },
        { id: 'approved', label: 'Approved' },
        { id: 'rejected', label: 'Rejected' },
        { id: 'expired', label: 'Expired' },
        { id: 'all', label: 'All' }
      ];
      var controls = '<div style="display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:0.5rem;margin:0.6rem 0 0.75rem">'
        + '<div style="display:flex;flex-wrap:wrap;gap:0.35rem">'
        + statuses.map(function(s) {
          var active = status === s.id;
          return '<button class="btn ' + (active ? '' : 'secondary') + '" data-review-status="' + s.id + '" style="font-size:0.75rem;padding:0.25rem 0.65rem">' + s.label + '</button>';
        }).join('')
        + '</div>'
        + '<button class="btn secondary" data-review-refresh="1" style="font-size:0.75rem;padding:0.25rem 0.65rem">Refresh</button>'
        + '</div>';
      var intro = '<div style="font-size:0.78rem;color:var(--muted);margin-bottom:0.75rem">Items extracted from outside-author text (email, web, external tools) wait here until you decide. Approving promotes an item into permanent memory; rejecting discards it.</div>';
      if (!self._reviewSnapshot) {
        return Promise.resolve(tabButtons + controls + intro + '<div style="padding:1.25rem;color:var(--muted)">Loading review queue\u2026</div>');
      }
      var errHtml = self._reviewError ? '<div class="card" style="margin-bottom:0.75rem;color:var(--error)">Could not load review queue: ' + esc(self._reviewError) + '</div>' : '';
      var items = self._reviewSnapshot;
      function fmtEpoch(ms) {
        if (!ms) return '';
        try { return new Date(ms).toISOString().substring(0, 16).replace('T', ' ') + ' UTC'; } catch (_) { return ''; }
      }
      var listHtml;
      if (!items.length) {
        listHtml = '<div class="card" style="color:var(--muted);font-size:0.85rem">'
          + (status === 'pending' ? 'No pending memory candidates waiting for review.' : 'No ' + esc(status) + ' memory review candidates.')
          + '</div>';
      } else {
        listHtml = items.map(function(c) {
          var busy = self._reviewBusyId === c.id;
          var layerMeta = c.category ? (c.layer + ' \u00b7 ' + c.category) : (c.layer || 'memory');
          var statusKind = c.status === 'approved' ? 'ok' : (c.status === 'rejected' || c.status === 'expired' ? 'muted' : 'warn');
          var created = fmtEpoch(c.created_at);
          var decided = fmtEpoch(c.decided_at);
          var footerHtml = '';
          if (c.status === 'pending') {
            footerHtml = '<div style="display:flex;flex-wrap:wrap;align-items:center;gap:0.5rem;margin-top:0.75rem;padding-top:0.65rem;border-top:1px solid var(--border-ghost)">'
              + '<button class="btn" data-review-approve="' + esc(c.id) + '" style="font-size:0.78rem;padding:0.3rem 0.8rem"' + (busy ? ' disabled' : '') + '>' + (busy ? 'Working\u2026' : 'Approve') + '</button>'
              + '<input type="text" data-review-reason-for="' + esc(c.id) + '" placeholder="Optional rejection reason\u2026" style="flex:1;min-width:160px;padding:0.3rem 0.6rem;background:var(--surface);border:1px solid var(--border-ghost);border-radius:4px;color:var(--text);font-size:0.78rem"' + (busy ? ' disabled' : '') + '>'
              + '<button class="btn secondary" data-review-reject="' + esc(c.id) + '" style="font-size:0.78rem;padding:0.3rem 0.8rem"' + (busy ? ' disabled' : '') + '>Reject</button>'
              + '</div>';
          } else {
            footerHtml = '<div style="margin-top:0.6rem;font-size:0.75rem;color:var(--muted)">'
              + 'Decided by <strong style="color:var(--text)">' + esc(c.decided_by || '\u2014') + '</strong>'
              + (decided ? ' on ' + esc(decided) : '')
              + (c.decision_reason ? ' \u2014 ' + esc(c.decision_reason) : '')
              + '</div>';
          }
          return '<div class="card" style="margin-bottom:0.65rem">'
            + '<div style="display:flex;flex-wrap:wrap;justify-content:space-between;align-items:center;gap:0.4rem;margin-bottom:0.45rem">'
            + '<div style="display:flex;flex-wrap:wrap;align-items:center;gap:0.35rem">'
            + '<span class="badge active" title="Source tool">' + esc(c.untrusted_source || 'outside') + '</span>'
            + '<span class="badge muted">' + esc(layerMeta) + '</span>'
            + (c.origin ? '<span class="badge muted">' + esc(c.origin) + '</span>' : '')
            + statusBadgeHTML(statusKind, c.status || 'pending')
            + '</div>'
            + (created ? '<span style="font-size:0.72rem;color:var(--muted)">' + esc(created) + '</span>' : '')
            + '</div>'
            + (c.key ? '<div style="font-family:var(--font-mono);font-size:0.8rem;font-weight:600;color:var(--text);margin-bottom:0.3rem">' + esc(c.key) + '</div>' : '')
            + '<div style="font-size:0.86rem;line-height:1.45;color:var(--text)">' + formatMemContent(c.value || '') + '</div>'
            + footerHtml
            + '</div>';
        }).join('');
      }
      return Promise.resolve(tabButtons + controls + intro + errHtml + listHtml);
    },
    _renderMemoryClustersTab: function(tabButtons) {
      var self = this;
      // One-shot fetch, cached; cleared on tab entry elsewhere isn't needed for a browse view.
      if (!self._clustersSnapshot && !self._clustersLoading) {
        self._clustersLoading = true;
        App._wsControlRequest('memory.clusters.list', {}, 15000).then(function(r) {
          self._clustersSnapshot = (r && r.clusters) || [];
          self._clustersLoading = false; App.navigate('memory');
        }).catch(function(err) {
          self._clustersError = (err && err.message) || String(err);
          self._clustersSnapshot = [];
          self._clustersLoading = false; App.navigate('memory');
        });
      }
      if (!self._clustersSnapshot) {
        return Promise.resolve(tabButtons + '<div style="padding:1.5rem;color:var(--muted)">Loading clusters…</div>');
      }
      var clusters = self._clustersSnapshot;
      var header = '<div style="font-size:0.78rem;color:var(--muted);margin:0.6rem 0 0.4rem">What the agent knows, grouped by topic (embedding similarity). Bar = relative cluster size.</div>';
      var body;
      if (!clusters.length) {
        body = '<div style="color:var(--muted);font-size:0.85rem;padding:0.5rem 0">No topic clusters yet — they form automatically during idle memory curation once enough memories are embedded.</div>';
      } else {
        var maxSize = clusters.reduce(function(m, c) { return Math.max(m, c.size || 0); }, 1);
        body = '<div style="display:flex;flex-direction:column;gap:8px;padding-top:0.3rem">'
          + clusters.map(function(c) {
            var w = Math.round(((c.size || 0) / maxSize) * 100);
            return '<div style="display:flex;align-items:center;gap:10px">'
              + '<div style="min-width:150px;font-family:var(--font-mono);font-size:0.8rem;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">' + esc(c.label || '(unlabeled)') + '</div>'
              + '<div style="flex:1;height:14px;background:var(--surface);border-radius:3px;overflow:hidden"><div style="height:100%;width:' + w + '%;background:var(--accent);transition:width 0.3s"></div></div>'
              + '<div style="min-width:44px;text-align:right;color:var(--muted);font-size:0.75rem">' + (c.size || 0) + '</div></div>';
          }).join('')
          + '</div>';
      }
      return Promise.resolve(tabButtons + header + body);
    },
    renderMemory: function() {
      if (!this._memorySnapshot) this._wsSubscribe(['memory']);
      var tab = this._memoryTab;
      var sessionId = this._memorySessionId || '';
      var cat = this._memoryCategory || '';
      // Plain tab names; the memory tier each one shows is in its tooltip.
      var tabButtons = '<div class="tabs">'
        + '<button class="' + (tab === 'working' ? 'active' : '') + '" data-tab="working" title="Working memory: context for the current session">Short-term</button>'
        + '<button class="' + (tab === 'episodic' ? 'active' : '') + '" data-tab="episodic" title="Episodic memory: what happened in past sessions">History</button>'
        + '<button class="' + (tab === 'semantic' ? 'active' : '') + '" data-tab="semantic" title="Semantic memory: facts and knowledge, by category">Facts</button>'
        + '<button class="' + (tab === 'review' ? 'active' : '') + '" data-tab="review" title="Held memory candidates from outside-author text waiting for your approval">Review Queue' + (this._reviewPendingCount > 0 ? ' <span class="badge active" style="margin-left:4px">' + this._reviewPendingCount + '</span>' : '') + '</button>'
        + '<button class="' + (tab === 'clusters' ? 'active' : '') + '" data-tab="clusters" title="Knowledge-graph clusters">Topic clusters</button>'
        + '<button class="' + (tab === 'search' ? 'active' : '') + '" data-tab="search">Search</button>'
        + '</div>';
      if (tab === 'review') {
        return this._renderMemoryReviewTab(tabButtons);
      }
      // Knowledge-graph clusters come from a one-shot control (not the memory topic snapshot).
      if (tab === 'clusters') {
        return this._renderMemoryClustersTab(tabButtons);
      }
      if (!this._memorySnapshot) {
        return Promise.resolve(tabButtons + renderTopicLoadingCard('memory', 'memory data'));
      }
      var snapshot = this._memorySnapshot || {};
      var analyticsPromise = Promise.resolve(snapshot.analytics || null);
      var promises;
      if (tab === 'search') {
        promises = Promise.resolve({ entries: [], _mode: 'search' });
      } else if (tab === 'working') {
        var workingEntries = ((snapshot.working || {}).entries || []).filter(function(e) {
          return !sessionId || String(e.session_id || '') === String(sessionId);
        });
        promises = Promise.resolve({ entries: workingEntries, _mode: 'working' });
      } else if (tab === 'semantic') {
        var semanticEntries = ((snapshot.semantic || {}).entries || []).filter(function(e) {
          return !cat || String(e.category || '') === String(cat);
        });
        promises = Promise.resolve({ categories: snapshot.categories || [], entries: semanticEntries, _mode: 'semantic' });
      } else {
        promises = Promise.resolve({ entries: ((snapshot.episodic || {}).entries || []), _mode: 'episodic' });
      }
      var self = this;
      return Promise.all([promises, analyticsPromise]).then(function(pair) {
        var data = pair[0];
        var analytics = pair[1] || {};
        var allEntries = data.entries || data.results || [];
        if (tab === 'search') {
          allEntries = []
            .concat(((snapshot.working || {}).entries || []).map(function(e) { e.tier = e.tier || 'working'; return e; }))
            .concat(((snapshot.episodic || {}).entries || []).map(function(e) { e.tier = e.tier || 'episodic'; return e; }))
            .concat(((snapshot.semantic || {}).entries || []).map(function(e) { e.tier = e.tier || 'semantic'; return e; }));
        }
        var mode = data._mode || tab;
        var MEM_PAGE_SIZE = 25;
        var filterQ = (self._memoryFilter || '').toLowerCase();
        var entries = filterQ ? allEntries.filter(function(e) { var txt = (e.content || e.value || e.key || '').toLowerCase(); return txt.indexOf(filterQ) >= 0; }) : allEntries;
        var memPage = self._memoryPage || 0;
        var memTotalPages = Math.ceil(entries.length / MEM_PAGE_SIZE) || 1;
        if (memPage >= memTotalPages) memPage = 0;
        var memPaged = entries.slice(memPage * MEM_PAGE_SIZE, (memPage + 1) * MEM_PAGE_SIZE);
        function memFilterBar() { return '<div style="margin-bottom:0.75rem"><input type="text" id="mem-filter-input" placeholder="Filter entries\u2026" value="' + esc(self._memoryFilter || '') + '" style="padding:0.4rem 0.75rem;background:var(--surface);border:1px solid var(--border-ghost);border-radius:4px;color:var(--text);width:100%;max-width:300px;font-family:var(--font);font-size:0.8125rem"></div>'; }
        // M-4: confidence/importance are floats; format present values to fixed precision,
        // keep "—" for null/missing (A5). Non-numeric values pass through escaped.
        function memNumOrDash(v) {
          if (v == null || v === '') return '—';
          var n = Number(v);
          return isNaN(n) ? esc(String(v)) : n.toFixed(2);
        }
        function memPager() { if (memTotalPages <= 1) return ''; return '<div style="display:flex;gap:0.5rem;align-items:center;margin-top:0.75rem;justify-content:center"><button class="btn secondary" id="mem-prev" style="font-size:0.75rem;padding:0.2rem 0.6rem"' + (memPage === 0 ? ' disabled' : '') + '>\u2190 Prev</button><span style="font-size:0.75rem;color:var(--muted)">Page ' + (memPage + 1) + ' of ' + memTotalPages + ' (' + entries.length + ' entries)</span><button class="btn secondary" id="mem-next" style="font-size:0.75rem;padding:0.2rem 0.6rem"' + (memPage >= memTotalPages - 1 ? ' disabled' : '') + '>Next \u2192</button></div>'; }

        var snapshotErrors = ['analytics_error', 'working_error', 'episodic_error', 'semantic_error', 'categories_error'].filter(function(k) { return snapshot[k]; });
        var snapshotErrorHtml = snapshotErrors.length ? '<div class="card" style="margin-bottom:0.75rem;color:var(--error)">Memory data is degraded: ' + esc(snapshotErrors.map(function(k) { return snapshot[k]; }).join(' | ')) + '</div>' : '';

        // ── Retrieval Health strip ────────────────────────────────────────────
        // M-6: when the snapshot-error card is shown, suppress the health strip so the
        // blocking error + tab bar don't stack a third persistent band (\u00a713 B3).
        var healthStripHtml = '';
        if (!snapshotErrorHtml && analytics && (analytics.total_turns != null)) {
          var hitRatePct = analytics.hit_rate != null ? (analytics.hit_rate * 100).toFixed(1) + '%' : '\u2014';
          var avgSim = analytics.avg_similarity != null ? Number(analytics.avg_similarity).toFixed(3) : '\u2014';
          var budgetPct = analytics.avg_budget_utilization != null ? (analytics.avg_budget_utilization * 100).toFixed(1) + '%' : '\u2014';
          var tierDist = analytics.tier_distribution || {};
          var tierKeys = ['episodic', 'semantic', 'procedural', 'relationship', 'working'];
          var tierItems = tierKeys.map(function(k) {
            var v = tierDist[k];
            return v != null ? '<span style="font-size:0.6875rem;color:var(--muted)">' + k + ': <strong style="color:var(--text)">' + v + '</strong></span>' : null;
          }).filter(Boolean).join('<span style="color:var(--border-ghost);margin:0 0.25rem">/</span>');
          // M-3: render the three rates as KPI stat blocks (uppercase --muted eyebrow above a
          // large headline value). M-2: Budget Util uses --accent (was off-system --secondary).
          var memKpi = function(value, label, valColor) {
            return '<div style="display:flex;flex-direction:column;gap:0.15rem">'
              + '<span style="font-family:var(--font-headline);font-size:0.6rem;font-weight:700;letter-spacing:0.12em;text-transform:uppercase;color:var(--muted)">' + label + '</span>'
              + '<span style="font-family:var(--font-headline);font-size:1.25rem;font-weight:700;line-height:1;color:' + valColor + '">' + value + '</span>'
              + '</div>';
          };
          // Recall statistics are diagnostics: a closed Advanced expander (P3 disclosure).
          healthStripHtml = '<details class="settings-advanced" style="margin-top:0;margin-bottom:0.85rem"><summary title="Retrieval health: hit rate, similarity, budget use, tier breakdown">Recall diagnostics</summary>'
            + '<div style="display:flex;flex-wrap:wrap;align-items:center;gap:1.5rem;padding:0.75rem 0.95rem;background:var(--surface-2);border:1px solid var(--border-ghost);border-radius:var(--radius)">'
            + '<div style="display:flex;flex-wrap:wrap;gap:1.75rem;align-items:flex-end">'
            + memKpi(hitRatePct, 'Hit Rate', 'var(--accent)')
            + memKpi(avgSim, 'Avg Similarity', 'var(--tertiary)')
            + memKpi(budgetPct, 'Budget Util', 'var(--accent)')
            + (tierItems ? '<div style="display:flex;flex-direction:column;gap:0.2rem"><span style="font-family:var(--font-headline);font-size:0.6rem;font-weight:700;color:var(--muted);text-transform:uppercase;letter-spacing:0.12em">Tier Breakdown</span><div style="display:flex;flex-wrap:wrap;gap:0.4rem;align-items:center">' + tierItems + '</div></div>' : '')
            + '</div></div></details>';
        }

        var filterHtml = '';
        var semanticNavHtml = '';
        if (mode === 'semantic' && data.categories && data.categories.length > 0) {
          var cats = data.categories;
          var totalEntries = cats.reduce(function(s, c) { return s + c.count; }, 0);
          var navRows = '<div data-mem-cat="" style="cursor:pointer;padding:0.65rem 0.8rem;border:1px solid ' + (!cat ? 'var(--accent)' : 'var(--border-ghost)') + ';border-radius:6px;background:' + (!cat ? 'var(--accent-dim)' : 'var(--surface-2)') + ';display:flex;justify-content:space-between;align-items:center;gap:0.75rem">'
            + '<div><div style="font-size:0.78rem;font-weight:600;color:var(--text)">All Categories</div><div style="font-size:0.68rem;color:var(--muted)">Browse the full semantic memory set</div></div>'
            + '<span class="badge ' + (!cat ? 'active' : 'muted') + '" style="white-space:nowrap">' + totalEntries + '</span>'
            + '</div>';
          cats.forEach(function(c) {
            var active = cat === c.category;
            navRows += '<div data-mem-cat="' + esc(c.category) + '" style="cursor:pointer;padding:0.65rem 0.8rem;border:1px solid ' + (active ? 'var(--accent)' : 'var(--border-ghost)') + ';border-radius:6px;background:' + (active ? 'var(--accent-dim)' : 'var(--surface-2)') + ';display:flex;justify-content:space-between;align-items:center;gap:0.75rem">'
              + '<div><div style="font-size:0.78rem;font-weight:600;color:var(--text)">' + esc(c.category) + '</div><div style="font-size:0.68rem;color:var(--muted)">Semantic category</div></div>'
              + '<span class="badge ' + (active ? 'active' : 'muted') + '" style="white-space:nowrap">' + c.count + '</span>'
              + '</div>';
          });
          semanticNavHtml = '<div class="card" style="padding:0.85rem">'
            + '<div class="card-title" style="margin-bottom:0.25rem">Categories</div>'
            + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.75rem">Navigate semantic memory by category.</div>'
            + '<div style="display:flex;flex-direction:column;gap:0.45rem">' + navRows + '</div>'
            + '</div>';
        }

        if (mode === 'semantic') {
          var list = memPaged.map(function(e) {
            return '<div class="card" style="margin-bottom:0.5rem">'
              + '<div style="display:flex;justify-content:space-between;align-items:baseline">'
              + '<strong style="color:var(--text);font-size:0.875rem;font-family:var(--font-mono)">' + esc(e.key || '') + '</strong>'
              + '<span class="badge muted" style="font-size:0.7rem">' + esc(e.category || '') + '</span>'
              + '</div>'
              + '<div style="margin-top:4px">' + formatMemContent(e.value || e.content || '') + '</div>'
              + '<div style="margin-top:6px">' + statusBadgeHTML('neutral', 'conf ' + memNumOrDash(e.confidence)) + '</div>'
              + '</div>';
          }).join('') || (cat ? '<p style="color:var(--muted)">No entries in "' + esc(cat) + '". Choose another category.</p>' : '<p style="color:var(--muted)">No semantic memory entries yet.</p>');
          var contentHtml = '<div>'
            + (cat ? '<div style="margin-bottom:0.75rem;font-size:0.78rem;color:var(--muted)">Showing category: <strong style="color:var(--text)">' + esc(cat) + '</strong></div>' : '')
            + memFilterBar()
            + '<div id="memory-list">' + list + '</div>'
            + memPager()
            + '</div>';
          if (semanticNavHtml) {
            return snapshotErrorHtml + healthStripHtml + tabButtons + '<div style="display:grid;grid-template-columns:minmax(240px,280px) minmax(0,1fr);gap:1rem;align-items:start">' + semanticNavHtml + contentHtml + '</div>';
          }
          return snapshotErrorHtml + healthStripHtml + tabButtons + filterHtml + memFilterBar() + '<div id="memory-list">' + list + '</div>' + memPager();
        }

        if (mode === 'working') {
          var sessionIds = [];
          entries.forEach(function(e) { if (e.session_id && sessionIds.indexOf(e.session_id) === -1) sessionIds.push(e.session_id); });
          if (sessionIds.length > 1 || (sessionIds.length === 1 && !sessionId)) {
            filterHtml = '<div style="margin-bottom:1rem;display:flex;align-items:center;gap:0.5rem">'
              + '<label style="font-size:0.8rem;color:var(--muted)">Session:</label>'
              + '<select id="mem-session-select" style="flex:1;max-width:400px;padding:0.4rem;border:1px solid var(--border);border-radius:4px;background:var(--surface);color:var(--text);font-family:var(--font-mono);font-size:0.8rem">'
              + '<option value="">All sessions (' + sessionIds.length + ')</option>';
            sessionIds.forEach(function(sid) {
              var firstEntry = entries.find(function(e) { return e.session_id === sid; });
              var dateLabel = firstEntry && firstEntry.created_at ? firstEntry.created_at.substring(0, 16).replace('T', ' ') : '';
              var label = dateLabel + ' (' + sid.substring(0, 8) + '\u2026)';
              var sel = sessionId === sid ? ' selected' : '';
              filterHtml += '<option value="' + esc(sid) + '"' + sel + '>' + esc(label) + '</option>';
            });
            filterHtml += '</select></div>';
          }
          var list = memPaged.map(function(e) {
            var ts = e.created_at ? e.created_at.substring(0, 16).replace('T', ' ') : '';
            return '<div class="card" style="margin-bottom:0.5rem">'
              + '<div>' + formatMemContent(e.content || '') + '</div>'
              + '<div style="margin-top:6px">'
              + '<span class="badge muted">' + esc(e.entry_type || '—') + '</span> '
              + statusBadgeHTML('neutral', 'imp ' + memNumOrDash(e.importance)) + ' '
              + '<span style="font-size:0.7rem;color:var(--muted);font-family:var(--font-mono)">' + esc((e.session_id || '').substring(0, 8)) + '</span>'
              + (ts ? ' <span style="font-size:0.7rem;color:var(--muted)">' + esc(ts) + '</span>' : '')
              + '</div></div>';
          }).join('') || '<p style="color:var(--muted)">No working memory entries. Open a session and send a message to populate this view.</p>';
          return snapshotErrorHtml + healthStripHtml + tabButtons + filterHtml + memFilterBar() + '<div id="memory-list">' + list + '</div>' + memPager();
        }

        if (mode === 'search') {
          var searchHtml = '<div style="margin-bottom:1rem"><input type="text" id="memory-search-q" placeholder="Search across all memory\u2026" style="padding:0.5rem 1rem;background:var(--surface);border:1px solid var(--border);border-radius:4px;color:var(--text);width:100%;max-width:400px;font-family:var(--font)"><button class="btn secondary" style="margin-left:8px" id="memory-search-btn">' + uiBtnLabel('search', 'Search') + '</button></div>';
          return snapshotErrorHtml + healthStripHtml + tabButtons + searchHtml + '<div id="memory-search-results"><p style="color:var(--muted)">Enter a query and click Search (example: <code>token budget</code>).</p></div>';
        }

        var list = memPaged.map(function(e) {
          var type = e.entry_type || e.classification || e.category || '\u2014';
          var imp = e.importance != null ? e.importance : (e.confidence != null ? e.confidence : null);
          // M-1: never String(obj) (yields [object Object]). Prefer a string content field and
          // format it via formatMemContent; otherwise render the remaining fields as a structured
          // table via formatMemValue. Only when there is truly nothing do we show "(no content)".
          var contentHtml;
          var strContent = e.content || e.value || '';
          if (!strContent && e.key) strContent = e.key + ': ' + (e.summary || '');
          if (strContent) {
            contentHtml = formatMemContent(strContent);
          } else {
            var rest = {};
            Object.keys(e).forEach(function(k) {
              if (k === 'id' || k === 'created_at' || k === 'updated_at' || k === 'tier' || k === 'entry_type' || k === 'importance' || k === 'confidence') return;
              if (e[k] != null && e[k] !== '') rest[k] = e[k];
            });
            contentHtml = Object.keys(rest).length ? formatMemValue(rest, 0) : '<span style="color:var(--muted)">(no content)</span>';
          }
          var ts = e.created_at ? e.created_at.substring(0, 16).replace('T', ' ') : (e.updated_at ? e.updated_at.substring(0, 16).replace('T', ' ') : '');
          return '<div class="card" style="margin-bottom:0.5rem"><div>' + contentHtml + '</div><div style="margin-top:6px"><span class="badge muted">' + esc(type) + '</span> ' + statusBadgeHTML('neutral', 'imp ' + memNumOrDash(imp)) + (ts ? ' <span style="font-size:0.7rem;color:var(--muted)">' + esc(ts) + '</span>' : '') + '</div></div>';
        }).join('') || '<p style="color:var(--muted)">No entries found for this memory view yet.</p>';
        return snapshotErrorHtml + healthStripHtml + tabButtons + memFilterBar() + '<div id="memory-list">' + list + '</div>' + memPager();
      });
    },

  });
