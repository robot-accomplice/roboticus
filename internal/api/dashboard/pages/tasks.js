  Object.assign(App, {
    // ---- Agent Task Tracking Board (kanban / list / timeline) ----
    _tasksViewMode: 'kanban',
    _tasksAgeDays: 7,
    _tasksSourceFilter: {}, // empty = all durable sources
    _tasksSourceMenuOpen: false,
    _tasksLaneState: { agent_work: 'normal', durable: 'normal' }, // normal | minimized | maximized
    _tasksListFilter: '', // List view free-text filter (title/summary/actor) — A3
    _tasksListLimit: 50,   // List view page size — A3, never an unbounded dump

    _setTasksListFilter: function(v) {
      this._tasksListFilter = v || '';
      this._tasksListLimit = 50; // reset paging when the filter changes
      this.navigate('tasks');
    },
    _showMoreTasksList: function() {
      this._tasksListLimit += 50;
      this.navigate('tasks');
    },
    _tasksListSort: { col: 'updated', dir: 'desc' },
    // _setTasksListSort toggles/sets the List-view sort. Clicking the active column flips asc<->desc;
    // clicking a new column sorts it (text ascending, numeric/time descending by default).
    _setTasksListSort: function(col) {
      var s = this._tasksListSort || { col: 'updated', dir: 'desc' };
      if (s.col === col) { s.dir = (s.dir === 'asc') ? 'desc' : 'asc'; }
      else { s.col = col; s.dir = (col === 'updated' || col === 'priority') ? 'desc' : 'asc'; }
      this._tasksListSort = s;
      this.navigate('tasks');
    },
    // _taskSortValue returns a task's comparable value for a column (number for priority/updated,
    // lower-cased string otherwise), using the structured summary where the card does.
    _taskSortValue: function(t, col) {
      switch (col) {
        case 'title': return (this._taskSummary(t).understood || this._taskTitle(t) || '').toLowerCase();
        case 'actor': return (((t && t.agent) || this._taskActor(t)) || '').toLowerCase();
        case 'summary': return (this._taskSummary(t).done || (t && t.description) || '').toLowerCase();
        case 'status': return ((t && t.status) || '').toLowerCase();
        case 'priority': return (t && t.priority) || 0;
        case 'updated': return this._taskParseTime(t && t.updated_at);
        default: return 0;
      }
    },

    _setTasksLaneState: function(key, state) {
      this._tasksLaneState[key] = state;
      if (state === 'maximized') {
        var other = key === 'agent_work' ? 'durable' : 'agent_work';
        this._tasksLaneState[other] = 'minimized';
      }
      this.navigate('tasks');
    },

    _taskColumnLabels: { pending: 'Pending', in_progress: 'In Progress', done: 'Done', failed: 'Failed' },
    _taskTerminalStatuses: { done: 1, completed: 1, finished: 1, failed: 1, error: 1, cancelled: 1, canceled: 1, dismissed: 1 },

    _taskColLabel: function(status) { return this._taskColumnLabels[status] || (status ? status.charAt(0).toUpperCase() + status.slice(1).replace(/_/g, ' ') : 'Unknown'); },

    _toggleTasksSource: function(src) {
      if (this._tasksSourceFilter[src]) { delete this._tasksSourceFilter[src]; }
      else { this._tasksSourceFilter[src] = true; }
      this.navigate('tasks');
    },

    // _tasksFlatten collapses the grouped snapshot into one task array.
    _tasksFlatten: function(snap) {
      var out = [];
      var lanes = (snap && snap.lanes) || [];
      for (var i = 0; i < lanes.length; i++) {
        var cols = lanes[i].columns || [];
        for (var j = 0; j < cols.length; j++) {
          var ts = cols[j].tasks || [];
          for (var k = 0; k < ts.length; k++) {
            var t = ts[k];
            t.lane = t.lane || lanes[i].key;
            t._laneLabel = lanes[i].label;
            out.push(t);
          }
        }
      }
      return out;
    },

    // _tasksApplyFilters applies the client-side source + completed-age filters.
    // Agent Work is always shown; the source filter isolates durable sources.
    // Terminal tasks are hidden past the age window; non-terminal always shown.
    _tasksApplyFilters: function(tasks) {
      var self = this;
      var srcKeys = Object.keys(self._tasksSourceFilter);
      var ageMs = self._tasksAgeDays > 0 ? self._tasksAgeDays * 86400000 : 0;
      var now = Date.now();
      return tasks.filter(function(t) {
        if (srcKeys.length > 0 && t.lane !== 'agent_work' && !self._tasksSourceFilter[t.source]) return false;
        if (ageMs > 0 && self._taskTerminalStatuses[(t.status || '').toLowerCase()]) {
          var up = self._taskParseTime(t.updated_at);
          if (up && (now - up) > ageMs) return false;
        }
        return true;
      });
    },

    _taskParseTime: function(s) {
      if (!s) return 0;
      var d = new Date(s.indexOf('T') >= 0 ? s : s.replace(' ', 'T') + 'Z');
      var ms = d.getTime();
      return isNaN(ms) ? 0 : ms;
    },

    _taskTimeAgo: function(s) {
      var ms = this._taskParseTime(s);
      if (!ms) return '';
      var diff = Math.max(0, Date.now() - ms), m = Math.floor(diff / 60000);
      if (m < 1) return 'just now';
      if (m < 60) return m + 'm ago';
      var h = Math.floor(m / 60); if (h < 24) return h + 'h ago';
      var d = Math.floor(h / 24); return d + 'd ago';
    },

    renderTasks: function() {
      var self = this;
      var loading = !self._tasksSnapshot; // WS topic not yet arrived (A5: loading ≠ empty)
      if (loading) self._wsSubscribe(['tasks']);
      return Promise.resolve(self._tasksSnapshot || { lanes: [], sources: [] }).then(function(snap) {
        // A5: three distinct states — loading (skeleton), error (failed fetch), empty (no tasks).
        if (loading) {
          return '<div class="tasks-wrap"><div class="skeleton" style="height:48px;margin-bottom:1rem"></div><div class="skeleton" style="height:320px"></div></div>';
        }
        if (snap && snap.error) {
          return '<div class="tasks-wrap"><div class="empty-state" style="color:var(--error);border-color:var(--error)">' + errorDetailsHtml(snap.error, 'Could not load tasks: ') + '</div></div>';
        }
        var all = self._tasksFlatten(snap);
        var shown = self._tasksApplyFilters(all);
        var toolbar = self._renderTasksToolbar(snap, shown.length, all.length);
        var body;
        if (self._tasksViewMode === 'list') body = self._renderTasksList(shown);
        else if (self._tasksViewMode === 'timeline') body = self._renderTasksTimeline(shown);
        else if (self._tasksViewMode === 'gantt') body = self._renderTasksGantt(shown);
        else body = self._renderTasksKanban(shown);
        return '<div class="tasks-wrap">' + toolbar + body + '</div>';
      });
    },

    _renderTasksToolbar: function(snap, shownCount, totalCount) {
      var self = this;
      var modes = [['kanban', 'Kanban'], ['list', 'List'], ['timeline', 'Timeline'], ['gantt', 'Gantt']];
      var viewBtns = modes.map(function(m) {
        return '<button class="task-view-btn' + (self._tasksViewMode === m[0] ? ' active' : '') + '" data-tasks-view="' + m[0] + '">' + m[1] + '</button>';
      }).join('');
      var ages = [[1, '1d'], [7, '7d'], [30, '30d'], [0, 'All']];
      var ageBtns = ages.map(function(a) {
        return '<button class="task-age-btn' + (self._tasksAgeDays === a[0] ? ' active' : '') + '" data-tasks-age="' + a[0] + '">' + a[1] + '</button>';
      }).join('');
      var sources = (snap && snap.sources) || [];
      var selectedCount = Object.keys(self._tasksSourceFilter).length;
      var srcItems = sources.map(function(s) {
        var on = self._tasksSourceFilter[s] ? ' checked' : '';
        return '<label class="task-src-item"><input type="checkbox" data-tasks-source="' + esc(s) + '"' + on + '> ' + esc(self._sourceLabel(s)) + '</label>';
      }).join('');
      var srcMenu = self._tasksSourceMenuOpen ? '<div class="task-src-menu">' + (srcItems || '<div class="task-src-empty">No sources</div>') + '</div>' : '';
      var srcSection = sources.length
        ? '<div class="task-filter-group task-src-dd"><button class="task-src-ddbtn' + (selectedCount ? ' active' : '') + '" data-tasks-source-menu>Sources' + (selectedCount ? ' (' + selectedCount + ')' : '') + ' ▾</button>' + srcMenu + '</div>'
        : '';
      return '<div class="tasks-toolbar">'
        + '<div class="task-view-toggle">' + viewBtns + '</div>'
        + '<div class="task-toolbar-spacer"></div>'
        + srcSection
        + '<div class="task-filter-group"><span class="task-filter-label">Show Done/Failed:</span>' + ageBtns + '</div>'
        + '<div class="task-count">' + shownCount + ' of ' + totalCount + '</div>'
        + '</div>';
    },

    _taskStatusDot: function(status) {
      var c = this._normTaskCol(status);
      var cls = c === 'failed' ? 'error' : (c === 'in_progress' ? 'live' : (c === 'done' ? 'success' : 'neutral'));
      return '<span class="status-dot ' + cls + '"></span>';
    },
    // ONE shared task-status primitive (T2/T3): every view (Kanban, List, Timeline,
    // Gantt) renders status through this so a given state looks identical and ALWAYS
    // carries a glyph (never color-only). In-progress gets ONE treatment app-wide —
    // the live pulsing dot (matching the Kanban dot) — never amber caution; amber/!
    // is reserved for genuine caution per §12. Terminal/pending states use the shared
    // .badge primitive (✓ done, ✕ failed, ○ pending).
    _taskStatusBadge: function(status) {
      var c = this._normTaskCol(status);
      var label = this._taskColLabel(c);
      if (c === 'in_progress') {
        return '<span class="badge neutral" style="gap:0.3rem"><span class="status-dot live"></span>' + esc(label) + '</span>';
      }
      var kind = c === 'failed' ? 'error' : (c === 'done' ? 'success' : 'neutral');
      return statusBadgeHTML(kind, label);
    },
    // Geometric status markers (timeline rail node, gantt bar) carry a status COLOR
    // only and cannot host a glyph; the authoritative glyphed status lives in the
    // adjacent shared badge / tooltip. Return a color class that never resolves to
    // amber for in-progress (amber = caution, T3); in-progress falls back to the
    // neutral base color so it never reads as caution.
    _taskStatusMarkerClass: function(status) {
      var c = this._normTaskCol(status);
      if (c === 'failed') return 'task-status-failed';
      if (c === 'done') return 'task-status-done';
      if (c === 'pending') return 'task-status-pending';
      return ''; // in_progress / unknown → neutral base color
    },
    // _taskSummary parses the background-LLM card summary JSON ({understood,done,product,location})
    // attached to a work-output task. Returns {} when absent or unparseable, so the card falls back to
    // the raw title/description.
    _taskSummary: function(t) {
      if (!t || !t.summary) return {};
      try { var s = JSON.parse(t.summary); return (s && typeof s === 'object') ? s : {}; }
      catch (e) { return {}; }
    },

    // _taskLocation renders the product location as a link when it is an http(s) URL, else plain text.
    _taskLocation: function(loc) {
      loc = String(loc || '').trim();
      if (!loc) return '';
      if (/^https?:\/\//i.test(loc)) {
        return '<a href="' + esc(loc) + '" target="_blank" rel="noopener noreferrer">' + esc(loc) + '</a>';
      }
      return esc(loc);
    },

    _taskCard: function(t, count) {
      var sum = this._taskSummary(t);
      var agent = String((t && t.agent) || '').trim() || this._taskActor(t);
      var title = String(sum.understood || '').trim() || this._taskTitle(t);
      var countBadge = (count && count > 1) ? '<span class="task-card-count" title="' + count + ' identical tasks">' + count + '×</span>' : '';

      // "done": what the agent did. Prefer the summary; fall back to the raw description.
      var doneText = String(sum.done || '').trim();
      if (!doneText && t.description) doneText = String(t.description).slice(0, 140);
      var done = doneText ? '<div class="task-card-desc">' + esc(doneText) + '</div>' : '';

      // "product + where it can be found".
      var product = '';
      var prodText = String(sum.product || '').trim();
      var locHTML = this._taskLocation(sum.location);
      if (prodText || locHTML) {
        product = '<div class="task-card-product">' + esc('📦') + ' '
          + (prodText ? '<span class="task-card-product-name">' + esc(prodText) + '</span>' : '')
          + (prodText && locHTML ? ' · ' : '')
          + (locHTML ? '<span class="task-card-product-loc">' + locHTML + '</span>' : '')
          + '</div>';
      }

      return '<div class="task-card task-status-' + esc((t.status || '').toLowerCase()) + '">'
        + '<div class="task-card-title">' + this._taskStatusDot(t.status) + esc(title) + countBadge + '</div>'
        + done
        + product
        + '<div class="task-card-meta"><span class="task-src-badge" title="Performed by">' + esc(agent) + '</span><span class="task-card-time">' + esc(this._taskTimeAgo(t.updated_at)) + '</span></div>'
        + '</div>';
    },

    _normTaskCol: function(status) {
      var c = (status || 'unknown').toLowerCase();
      if (c === 'completed' || c === 'finished') c = 'done';
      if (c === 'error') c = 'failed';
      // Four lifecycle columns only: cancelled/dismissed fold into Failed for now.
      if (c === 'canceled' || c === 'cancelled' || c === 'dismissed') c = 'failed';
      return c;
    },

    // _taskTitle renders a task title gracefully (T1, frontend half): prefer a real
    // title field, fall back to a name/summary if the source carried one, and only
    // then show a calm '(untitled task)' placeholder — never a scary blank or '(untitled)'.
    // The data-contract fix (what counts as a task) is backend-owned; this just keeps
    // the UI calm when the source emits a titleless row.
    _taskTitle: function(t) {
      var title = (t && (t.title || t.name)) || '';
      title = String(title).trim();
      if (title) return title;
      var summary = (t && (t.summary || t.description)) || '';
      summary = String(summary).trim();
      if (summary) return summary.slice(0, 80);
      return '(untitled task)';
    },

    // _taskActor returns who originated the task. Heuristic for now (agent-produced
    // work-output + agency/subagent discovery = Agent; operator-configured durable
    // work = Operator); a real per-task principal field (the multi-user RBAC work)
    // will let this name specific people.
    _taskActor: function(t) {
      if (t.lane === 'agent_work' || t.source === 'work_output') return 'Agent';
      var s = (t.source || '').toLowerCase();
      if (s.indexOf('agency') >= 0 || s.indexOf('subagent') >= 0 || s.indexOf('orchestrate') >= 0) return 'Agent';
      return 'Operator';
    },

    // _sourceLabel prettifies a raw source value for display — JSON-encoded
    // sources ({"type":"revenue_swap"}) collapse to their type, and snake/kebab
    // case becomes Title Case.
    _sourceLabel: function(src) {
      src = src || '';
      if (src.charAt(0) === '{') {
        try { var o = JSON.parse(src); if (o && o.type) src = String(o.type); } catch (e) { /* leave raw */ }
      }
      if (!src) return 'Durable';
      return src.replace(/[_\-]+/g, ' ').replace(/\b\w/g, function(c) { return c.toUpperCase(); });
    },

    _renderTasksKanban: function(tasks) {
      var self = this;
      // Four fixed lifecycle columns, ALWAYS shown — even with zero tasks — so the
      // board shape is stable and the lifecycle frame never disappears. _normTaskCol
      // folds every status into one of these four (cancelled/dismissed → failed for
      // now), so no task falls outside a column.
      var columns = ['pending', 'in_progress', 'done', 'failed'];

      var lanes = [['agent_work', 'Agent Work'], ['durable', 'Durable']];
      var html = lanes.map(function(lane) {
        var laneTasks = tasks.filter(function(t) { return t.lane === lane[0]; });
        var byCol = {};
        laneTasks.forEach(function(t) {
          var c = self._normTaskCol(t.status);
          (byCol[c] = byCol[c] || []).push(t);
        });
        var cols = columns.map(function(c) {
          var list = byCol[c] || [];
          // D3: collapse runs of identical auto-generated tasks into one card with an Nx count.
          var grouped = [], seen = {};
          list.forEach(function(t) {
            var key = (t.title || '') + '|' + (t.description || '');
            if (seen[key] != null) { grouped[seen[key]].count++; }
            else { seen[key] = grouped.length; grouped.push({ task: t, count: 1 }); }
          });
          var cards = grouped.length
            ? grouped.map(function(g) { return self._taskCard(g.task, g.count); }).join('')
            : '<div class="task-col-empty">—</div>';
          var dotCls = c === 'failed' ? 'error' : (c === 'in_progress' ? 'live' : (c === 'done' ? 'success' : 'neutral'));
          return '<div class="task-col task-colstatus-' + c + '"><div class="task-col-head"><span style="display:inline-flex;align-items:center"><span class="status-dot ' + dotCls + '"></span><span class="task-col-name">' + esc(self._taskColLabel(c)) + '</span></span><span class="task-col-count">' + list.length + '</span></div><div class="task-col-body' + (grouped.length ? '' : ' is-empty') + '">' + cards + '</div></div>';
        }).join('');
        var state = (self._tasksLaneState && self._tasksLaneState[lane[0]]) || 'normal';
        var minimized = state === 'minimized';
        var maximized = state === 'maximized';
        // T4: consistent, platform-stable control glyphs (was a mix of ASCII '–' with
        // flaky '▣'/'❐'). Minimize toggles '–' (collapse) / '+' (restore); maximize
        // toggles '□' (expand) / '+' (restore).
        var ctrls = '<span class="task-lane-ctrls">'
          + '<button class="task-lane-ctrl" data-tasks-lane-min="' + lane[0] + '" title="' + (minimized ? 'Restore' : 'Minimize') + '">' + (minimized ? '+' : '–') + '</button>'
          + '<button class="task-lane-ctrl" data-tasks-lane-max="' + lane[0] + '" title="' + (maximized ? 'Restore' : 'Maximize') + '">' + (maximized ? '+' : '□') + '</button>'
          + '</span>';
        var head = '<div class="task-lane-head">' + esc(lane[1]) + ' <span class="task-lane-count">' + laneTasks.length + '</span>' + ctrls + '</div>';
        var body = minimized ? '' : '<div class="task-lane-cols">' + cols + '</div>';
        return '<div class="task-lane task-lane-' + lane[0] + ' task-lane-' + state + '">' + head + body + '</div>';
      }).join('');
      var hint = tasks.length ? '' : '<div style="text-align:center;color:var(--muted);font-size:0.8rem;padding:1rem 0 0.25rem">No tasks yet — durable tasks (cron, revenue, agency) and the agent\'s work-output tasks land in these columns as they are created.</div>';
      return '<div class="task-kanban">' + html + '</div>' + hint;
    },

    _renderTasksList: function(tasks) {
      var self = this;
      // A3 (T5): the List view gets a free-text filter + pagination so it is never an
      // unbounded dump. The filter input mirrors the file's existing filter pattern
      // (mem-filter-input / wallet-tx-filter): inline oninput → state → re-render.
      var q = (self._tasksListFilter || '').toLowerCase().trim();
      var filterBar = '<div class="task-list-filterbar" style="margin-bottom:0.6rem"><input type="text" class="task-list-filter" data-tasks-filter="1" placeholder="Filter tasks…" value="' + esc(self._tasksListFilter || '') + '" style="padding:0.4rem 0.75rem;background:var(--surface);border:1px solid var(--border-ghost);border-radius:4px;color:var(--text);width:100%;max-width:300px;font-family:var(--font);font-size:0.8125rem"></div>';

      var matched = tasks;
      if (q) {
        matched = tasks.filter(function(t) {
          var hay = (self._taskTitle(t) + ' ' + (t.description || '') + ' ' + self._taskActor(t)).toLowerCase();
          return hay.indexOf(q) !== -1;
        });
      }
      var sc = self._tasksListSort || { col: 'updated', dir: 'desc' };
      var sorted = matched.slice().sort(function(a, b) {
        var av = self._taskSortValue(a, sc.col), bv = self._taskSortValue(b, sc.col);
        var cmp = (typeof av === 'number' && typeof bv === 'number') ? (av - bv) : String(av).localeCompare(String(bv));
        return sc.dir === 'asc' ? cmp : -cmp;
      });

      // A5: empty must read distinctly. With a filter active, say so calmly; otherwise
      // fall back to the shared empty state. (Loading/error are handled in renderTasks.)
      if (!sorted.length) {
        var emptyBody = q
          ? '<div class="empty-state">No tasks match “' + esc(self._tasksListFilter) + '”.</div>'
          : self._tasksEmpty();
        return '<div class="task-list-wrap">' + filterBar + emptyBody + '</div>';
      }

      var limit = self._tasksListLimit || 50;
      var page = sorted.slice(0, limit);
      var rows = page.map(function(t) {
        var sum = self._taskSummary(t);
        var actor = (t.agent || self._taskActor(t));
        var title = sum.understood || self._taskTitle(t);
        var summary = sum.done || (t.description ? String(t.description).slice(0, 90) : '');
        return '<tr><td class="task-list-title">' + esc(title) + '</td>'
          + '<td>' + esc(actor) + '</td>'
          + '<td class="task-list-summary">' + esc(summary) + '</td>'
          + '<td>' + self._taskStatusBadge(t.status) + '</td>'
          + '<td class="task-num" style="font-family:var(--font-mono)">' + (t.priority || 0) + '</td>'
          + '<td>' + esc(self._taskTimeAgo(t.updated_at)) + '</td></tr>';
      }).join('');
      var more = sorted.length > limit
        ? '<div class="task-list-more" style="text-align:center;padding:0.6rem 0"><button class="btn secondary" style="font-size:0.7rem;padding:0.3rem 0.7rem" data-tasks-showmore="1">Show more (' + (sorted.length - limit) + ')</button></div>'
        : '';
      var countNote = '<div class="task-list-countnote" style="font-size:0.66rem;color:var(--muted);padding:0.3rem 0 0.4rem">Showing ' + Math.min(limit, sorted.length) + ' of ' + sorted.length + (q ? ' matching' : '') + '</div>';
      // T8: header reads "Actor" to match the cell value (was "Source", a label/value mismatch).
      // Headers are click-to-sort: the active column shows a ▲/▼ direction indicator.
      function sortTh(col, label, cls) {
        var ind = sc.col === col ? ' <span class="task-sort-ind">' + (sc.dir === 'asc' ? '▲' : '▼') + '</span>' : '';
        return '<th class="task-sort-th' + (cls ? ' ' + cls : '') + '" data-tasks-sort="' + col + '" title="Sort by ' + label + '">' + esc(label) + ind + '</th>';
      }
      var thead = '<thead><tr>' + sortTh('title', 'Title') + sortTh('actor', 'Actor') + sortTh('summary', 'Summary') + sortTh('status', 'Status') + sortTh('priority', 'Priority', 'task-num') + sortTh('updated', 'Updated') + '</tr></thead>';
      return '<div class="task-list-wrap">' + filterBar + countNote + '<table class="task-list-table">' + thead + '<tbody>' + rows + '</tbody></table>' + more + '</div>';
    },

    _renderTasksTimeline: function(tasks) {
      var self = this;
      if (!tasks.length) return self._tasksEmpty();
      var sorted = tasks.slice().sort(function(a, b) { return self._taskParseTime(b.updated_at) - self._taskParseTime(a.updated_at); });
      // The timeline's reason to exist (vs the list): PROPORTIONAL spacing. The gap
      // between consecutive events scales the vertical distance + carries an explicit
      // duration label, so bursts of agent activity (tight) and quiet lulls (tall
      // gaps) are visible at a glance — something a uniform-row list cannot show.
      var gaps = [];
      for (var i = 0; i < sorted.length - 1; i++) {
        gaps.push(Math.max(0, self._taskParseTime(sorted[i].updated_at) - self._taskParseTime(sorted[i + 1].updated_at)));
      }
      var maxGap = 1;
      gaps.forEach(function(g) { if (g > maxGap) maxGap = g; });
      function gapPx(ms) { return Math.round(16 + 90 * Math.min(1, ms / maxGap)); }
      function gapText(ms) {
        var m = Math.round(ms / 60000);
        if (m < 1) return 'moments later';
        if (m < 60) return m + ' min gap';
        var h = Math.floor(m / 60); return h + 'h ' + (m % 60) + 'm gap';
      }
      var html = '<div class="task-tl-head"><span class="task-tl-nowdot"></span> now</div>';
      sorted.forEach(function(t, i) {
        // T2/T3: authoritative status = shared glyphed badge; the rail node carries
        // a color only (never amber for in-progress, via _taskStatusMarkerClass).
        var markerCls = self._taskStatusMarkerClass(t.status);
        html += '<div class="task-tl-event">'
          + '<span class="task-tl-node' + (markerCls ? ' ' + markerCls : '') + '"></span>'
          + '<div class="task-tl-card">'
          +   '<div class="task-tl-when">' + esc(self._taskTimeAgo(t.updated_at)) + '</div>'
          +   '<div class="task-tl-title">' + esc(self._taskTitle(t)) + '</div>'
          +   (t.description ? '<div class="task-tl-desc">' + esc(String(t.description).slice(0, 120)) + '</div>' : '')
          +   '<div class="task-tl-tags"><span class="task-tl-actor">' + esc(self._taskActor(t)) + '</span>' + self._taskStatusBadge(t.status) + '</div>'
          + '</div></div>';
        if (i < sorted.length - 1) {
          html += '<div class="task-tl-gap" style="height:' + gapPx(gaps[i]) + 'px"><span class="task-tl-gaplabel">' + esc(gapText(gaps[i])) + '</span></div>';
        }
      });
      return '<div class="task-timeline">' + html + '</div>';
    },

    _renderTasksGantt: function(tasks) {
      var self = this;
      if (!tasks.length) return self._tasksEmpty();
      var times = [];
      tasks.forEach(function(t) {
        var s = self._taskParseTime(t.created_at), u = self._taskParseTime(t.updated_at);
        if (s) times.push(s);
        if (u) times.push(u);
      });
      if (!times.length) return self._tasksEmpty();
      var minT = Math.min.apply(null, times), maxT = Math.max.apply(null, times);
      if (maxT <= minT) maxT = minT + 60000;
      var span = maxT - minT;
      function pct(ms) { return ((ms - minT) / span) * 100; }
      function durText(ms) {
        var s = Math.max(0, Math.round(ms / 1000));
        if (s < 60) return s + 's';
        var m = Math.floor(s / 60);
        if (m < 60) return m + 'm ' + (s % 60) + 's';
        var h = Math.floor(m / 60);
        return h + 'h ' + (m % 60) + 'm';
      }
      var sorted = tasks.slice().sort(function(a, b) { return self._taskParseTime(a.created_at) - self._taskParseTime(b.created_at); });
      var rows = sorted.map(function(t) {
        var st = self._taskParseTime(t.created_at) || minT;
        var en = self._taskParseTime(t.updated_at) || st;
        if (en < st) en = st;
        var left = pct(st), width = Math.max(0.7, pct(en) - left); // min width so instant tasks stay visible
        // T2/T3: the bar carries a status COLOR only (no glyph host); use the shared
        // marker class so the same state colors identically here, in the timeline and
        // in Kanban, and in-progress never reads as amber caution. The glyphed status
        // label lives in the hover tooltip.
        var markerCls = self._taskStatusMarkerClass(t.status);
        var statusLabel = self._taskColLabel(self._normTaskCol(t.status));
        var title = self._taskTitle(t);
        var dur = durText(en - st);
        var tip = title + '\n' + self._taskActor(t) + ' · ' + statusLabel + ' · ' + dur
          + (t.description ? '\n\n' + String(t.description).slice(0, 240) : '');
        // Only print the duration inside the bar when the bar is wide enough to
        // show it in full (≈0.7% per char + padding); otherwise the tooltip carries it.
        var showDur = width >= (dur.length * 0.7 + 1.5);
        return '<div class="task-gantt-row">'
          + '<div class="task-gantt-label" data-tip="' + esc(tip) + '">' + esc(title) + '</div>'
          + '<div class="task-gantt-track">'
          + '<div class="task-gantt-bar' + (markerCls ? ' ' + markerCls : '') + '" style="left:' + left.toFixed(2) + '%;width:' + width.toFixed(2) + '%" data-tip="' + esc(tip) + '">' + (showDur ? '<span class="task-gantt-dur">' + esc(dur) + '</span>' : '') + '</div>'
          + '</div></div>';
      }).join('');
      var header = '<div class="task-gantt-head"><span>' + esc(new Date(minT).toLocaleString()) + '</span>'
        + '<span class="task-gantt-span">span ' + esc(durText(span)) + '</span>'
        + '<span>' + esc(new Date(maxT).toLocaleString()) + '</span></div>';
      return '<div class="task-gantt"><div class="task-gantt-hint">Each bar is a task\'s duration on a shared time axis — hover for details (bars can be tiny).</div>'
        + header + '<div class="task-gantt-rows">' + rows + '</div></div>';
    },

    _tasksEmpty: function() {
      return '<div class="task-empty"><div class="task-empty-title">No tasks to show</div><div class="task-empty-sub">Durable tasks (cron, revenue, agency) and the agent\'s work-output tasks appear here as they are created. Adjust the filters above if you expect to see more.</div></div>';
    },

  });
