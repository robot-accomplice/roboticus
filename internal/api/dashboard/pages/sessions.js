  Object.assign(App, {
    _activeSession: null,
    _cmdkTarget: null, // { page, key }: the record a command-palette hit names; see focusCmdkTarget
    _sessionsTab: 'list',
    _sessionMessages: [],
    _sessionDraftKey: function(sessionID) {
      return 'roboticus.sessionDraft.' + String(sessionID || '');
    },
    _saveActiveSessionDraft: function(value) {
      if (!this._activeSession || !this._activeSession.id) return;
      try {
        var key = this._sessionDraftKey(this._activeSession.id);
        if (String(value || '').length > 0) window.localStorage.setItem(key, String(value || ''));
        else window.localStorage.removeItem(key);
      } catch (_) {}
    },
    _restoreActiveSessionDraft: function() {
      if (!this._activeSession || !this._activeSession.id) return '';
      try {
        return window.localStorage.getItem(this._sessionDraftKey(this._activeSession.id)) || '';
      } catch (_) {
        return '';
      }
    },
    _clearActiveSessionDraft: function() {
      if (!this._activeSession || !this._activeSession.id) return;
      try { window.localStorage.removeItem(this._sessionDraftKey(this._activeSession.id)); } catch (_) {}
    },
    renderSessions: function() {
      var self = this;
      if (!self._sessionsSnapshot) self._wsSubscribe(['sessions']);
      var sessionsTab = self._sessionsTab || 'list';
      var sessionTabs = '<div class="tabs" style="margin-bottom:1rem">'
        + '<button class="' + (sessionsTab === 'list' ? 'active' : '') + '" data-sessions-tab="list">List</button>'
        + '<button class="' + (sessionsTab === 'context' ? 'active' : '') + '" data-sessions-tab="context">Context</button>'
        + '</div>';
      if (sessionsTab === 'context' && !self._activeSession) {
        return self.renderContext().then(function(body) { return sessionTabs + body; });
      }
      return Promise.resolve().then(function() {
        var data = self._sessionsSnapshot || { sessions: [] };
        var agentStatus = self._agentStatus || {};
        if (agentStatus.name) setAgentDisplayName(agentStatus.name);
        var rootAgentId = (agentStatus.agent_id || agentStatus.id || '').toLowerCase();
        var sessions = data.sessions || [];
        if (sessions.length > 0) {
          dismissHint('sessions-helper');
          try { window.localStorage.setItem('ic_sessions_helper_dismissed', '1'); } catch (_) {}
        }

        if (self._activeSession) {
          return self._wsControlRequest('sessions.detail', { session_id: self._activeSession.id }).catch(function(err) {
            toast(err.message || 'Failed to load session detail', 'error');
            return { messages: [], turns: [], feedback: [] };
          }).then(function(detail) {
            self._sessionMessages = detail.messages || [];
            var turns = detail.turns || [];
            var feedbackByTurn = {};
            (detail.feedback || []).forEach(function(fb) { feedbackByTurn[fb.turn_id] = fb; });
            // The server pairs each reply with its turn (m.turn_id); pairing by position put a
            // rating on the wrong turn whenever a turn produced no reply.
            var turnsById = {};
            turns.forEach(function(t) { turnsById[t.id] = t; });
            var msgs = self._sessionMessages.map(function(m, idx) {
              var side = m.role === 'user' ? 'user' : 'assistant';
              var formatted = formatSessionMessageForDisplay(m);
              var roleLabel = side === 'assistant'
                ? sessionAssistantLabel(self._activeSession, m.role || 'assistant')
                : (formatted.isScheduledTask ? 'Scheduled task' : (m.role || 'user'));
              var expandBtn = side === 'assistant' ? '<button class="ctx-expand-btn" data-msg-idx="' + idx + '" data-session-id="' + esc(self._activeSession.id) + '" title="Toggle inline context details">&gt; Context</button>' : '';
              var gradeHtml = '';
              if (side === 'assistant') {
                var turnForMsg = (m.turn_id && turnsById[m.turn_id]) || null;
                if (turnForMsg) {
                  var existingFb = feedbackByTurn[turnForMsg.id];
                  var existingGrade = existingFb ? existingFb.grade : 0;
                  gradeHtml = '<div class="grade-stars" data-turn-id="' + esc(turnForMsg.id) + '">';
                  for (var g = 1; g <= 5; g++) {
                    gradeHtml += '<span class="star' + (g <= existingGrade ? ' filled' : '') + '" data-grade="' + g + '">\u2605</span>';
                  }
                  gradeHtml += '<button class="grade-comment-toggle" data-turn-id="' + esc(turnForMsg.id) + '">comment</button>';
                  gradeHtml += '</div>';
                  if (existingFb && existingFb.comment) {
                    gradeHtml += '<div style="font-size:0.625rem;color:var(--muted);margin-top:0.125rem">\u201c' + esc(existingFb.comment) + '\u201d</div>';
                  }
                }
              }
              var timeHtml = '';
              if (m.created_at) {
                var d = new Date(m.created_at);
                var now = new Date();
                var diffMs = now - d;
                var diffMin = Math.floor(diffMs / 60000);
                var relative = diffMin < 1 ? 'just now'
                  : diffMin < 60 ? diffMin + 'm ago'
                  : diffMin < 1440 ? Math.floor(diffMin / 60) + 'h ago'
                  : Math.floor(diffMin / 1440) + 'd ago';
                timeHtml = '<div class="msg-time" title="' + esc(d.toISOString()) + '" style="font-size:0.625rem;color:var(--muted);text-align:right;margin-top:0.25rem">' + relative + '</div>';
              }
              return '<div class="message ' + side + '" id="msg-' + idx + '"><div class="message-role">' + esc(roleLabel) + expandBtn + '</div><div>' + renderSafeMarkdown(formatted.content) + '</div>' + gradeHtml + timeHtml + '<div class="ctx-detail" id="ctx-detail-' + idx + '" style="display:none"></div></div>';
            }).join('') || '<p data-session-empty-prompt="1" style="color:var(--muted);padding:1rem">Send a message to begin the conversation.</p>';
            var chatLabel = formatSessionLabel(self._activeSession);
            var sessionAgentId = (self._activeSession.agent_id || '').toLowerCase();
            // A session belongs to the orchestrator when agent IDs match exactly,
            // or we can't determine the root agent (graceful degradation).
            // Composite IDs like "root:automation_scripting" are non-orchestrator.
            var isOrchestratorSession = !rootAgentId || sessionAgentId === rootAgentId;
            var isReadOnly = self._activeSession.non_interactive || !isOrchestratorSession;
            // Non-orchestrator sessions show their own agent name, not the orchestrator's
            var chatAgentLabel = isOrchestratorSession
              ? sessionAssistantLabel(self._activeSession, self._activeSession.agent_id || 'default')
              : (self._activeSession.agent_id || 'subagent');
            var readOnlyReason = self._activeSession.non_interactive
              ? 'cron/subagent session'
              : (!isOrchestratorSession ? 'subagent session' : '');
            var draftText = self._restoreActiveSessionDraft ? self._restoreActiveSessionDraft() : '';
            var inputArea = isReadOnly
              ? '<div style="padding:0.75rem 1rem;background:rgba(245,158,11,0.08);border-top:1px solid var(--border-ghost);font-size:0.8125rem;color:var(--muted);text-align:center"><span style="color:var(--outline)">\u25cb</span> Read-only (' + readOnlyReason + ')</div>'
              : '<div class="session-media-chips" id="session-media-chips"></div><div class="session-chat-input"><input id="session-media-file" type="file" accept="image/*,audio/*,video/*,.pdf,.txt,.md" style="display:none" multiple><button type="button" class="btn secondary composer-icon-btn" id="btn-session-attach" title="Attach" aria-label="Attach">' + composerIconSvg('attach') + '</button><button type="button" class="btn secondary composer-icon-btn" id="btn-session-camera" title="Camera" aria-label="Camera">' + composerIconSvg('camera') + '</button><button type="button" class="btn secondary composer-icon-btn" id="btn-session-mic" title="Mic" aria-label="Mic">' + composerIconSvg('mic') + '</button><textarea id="session-msg-input" placeholder="Type a message\u2026" rows="1" autocomplete="off">' + esc(draftText) + '</textarea><button type="button" class="btn composer-icon-btn" id="btn-send-msg" title="Send" aria-label="Send"' + (String(draftText || '').trim() || (self._pendingSessionMedia || []).length ? '' : ' disabled') + '>' + composerIconSvg('send') + '</button></div>';
            return '<div class="session-chat-wrap"><div class="session-chat-header"><button class="btn secondary" style="font-size:0.75rem;padding:0.3rem 0.75rem" id="btn-back-sessions">' + uiBtnLabel('back', 'Back') + '</button><span style="font-weight:600">' + esc(chatAgentLabel) + '</span><span class="session-nick" data-session-context-id="' + esc(self._activeSession.id) + '" title="Right-click to copy session ID" style="color:var(--muted);font-size:0.75rem">' + esc(chatLabel) + '</span>' + copyIdBtn(self._activeSession.id) + (isReadOnly ? ' ' + statusBadgeHTML('warning', 'AUTO') : '') + '</div><div class="message-thread">' + msgs + '</div>' + inputArea + '</div>';
          });
        }

        // Separate active/closed from archived
        var showArchived = self._showArchivedSessions || false;
        var activeSessions = sessions.filter(function(s) { return s.status !== 'archived'; });
        var archivedSessions = sessions.filter(function(s) { return s.status === 'archived'; });
        var displaySessions = showArchived ? sessions : activeSessions;

        // A3: search across topic/agent/id/status, then paginate the matches.
        var sessQuery = (self._sessionsQuery || '').toLowerCase().trim();
        if (sessQuery) {
          displaySessions = displaySessions.filter(function(s) {
            return ((s.nickname || '') + ' ' + (s.agent_id || '') + ' ' + (s.id || '') + ' ' + (s.status || '')).toLowerCase().indexOf(sessQuery) > -1;
          });
        }

        var PAGE_SIZE = 25;
        var page = self._sessionsPage || 0;
        var totalPages = Math.ceil(displaySessions.length / PAGE_SIZE) || 1;
        if (page >= totalPages) page = totalPages - 1;
        var paged = displaySessions.slice(page * PAGE_SIZE, (page + 1) * PAGE_SIZE);
        var rows = paged.map(function(s) {
          // Fallback label: nickname -> agent name for subagents -> truncated ID
          var sAgentLower = (s.agent_id || '').toLowerCase();
          var isSubagent = rootAgentId && sAgentLower !== rootAgentId;
          // For composite IDs like "root:automation_scripting", show the subagent part
          var subagentLabel = s.agent_id || '';
          if (subagentLabel.indexOf(':') > -1) subagentLabel = subagentLabel.split(':').slice(1).join(':');
          var label = formatSessionLabel(s);
          if (isSubagent && !s.nickname && !s.preview && subagentLabel) label = subagentLabel;
          var st = s.status || 'active';
          var isNonInteractive = s.non_interactive;
          var openLabel = isNonInteractive ? 'View' : 'Open';
          var archiveBtn = st === 'archived'
            ? '<button class="btn secondary" style="font-size:0.65rem;padding:0.2rem 0.5rem" disabled>Archived</button>'
            : '<button class="btn secondary session-archive-btn" data-archive-session="' + esc(s.id || '') + '" style="font-size:0.65rem;padding:0.2rem 0.5rem" title="Archive">Archive</button>';
          var selectCell = '<td style="width:1.5rem"><input type="checkbox" class="sess-select" data-id="' + esc(s.id || '') + '" data-status="' + esc(st) + '"></td>';
          var deleteBtn = '<button class="btn secondary danger session-delete-btn" aria-label="Delete session" data-delete-session="' + esc(s.id || '') + '" style="min-width:32px;min-height:32px;padding:0.25rem 0.5rem;border:1px solid var(--error);color:var(--error);background:transparent" title="Delete">\u2715</button>';
          return '<tr data-id="' + esc(s.id || '') + '" data-session-context-id="' + esc(s.id || '') + '" data-non-interactive="' + (isNonInteractive ? '1' : '') + '" data-status="' + esc(st) + '" style="cursor:pointer" title="Right-click to copy session ID">' + selectCell + '<td><span class="session-nick">' + esc(label) + '</span>' + copyIdBtn(s.id || '') + '</td><td data-agent-cell="1" data-agent-id="' + esc(s.agent_id || '') + '" style="font-family:var(--font-mono)">' + esc(sessionAgentLabel(s.agent_id, '')) + '</td><td>' + statusBadgeHTML(st, st) + '</td><td style="font-family:var(--font-mono)" title="' + esc(formatTime(s.created_at)) + '">' + esc(formatRelative(s.created_at)) + '</td><td style="font-family:var(--font-mono)" title="' + esc(formatTime(s.updated_at)) + '">' + esc(formatRelative(s.updated_at)) + '</td><td style="display:flex;gap:0.25rem"><button class="btn secondary" style="font-size:0.65rem;padding:0.2rem 0.5rem">' + openLabel + '</button>' + archiveBtn + deleteBtn + '</td></tr>';
        }).join('');
        var emptyHint = displaySessions.length === 0 ? '<div class="card" style="margin-top:1rem;color:var(--muted)">No sessions yet. Click <strong>New session</strong> to start one.</div>' : '';
        var pager = totalPages > 1 ? '<div style="display:flex;gap:0.5rem;align-items:center;margin-top:0.75rem;justify-content:center"><button class="btn secondary" id="sess-prev" style="font-size:0.75rem;padding:0.2rem 0.6rem"' + (page === 0 ? ' disabled' : '') + '>\u2190 Prev</button><span style="font-size:0.75rem;color:var(--muted)">Page ' + (page + 1) + ' of ' + totalPages + '</span><button class="btn secondary" id="sess-next" style="font-size:0.75rem;padding:0.2rem 0.6rem"' + (page >= totalPages - 1 ? ' disabled' : '') + '>Next \u2192</button></div>' : '';
        var archiveToggle = archivedSessions.length > 0
          ? '<button class="btn secondary" id="toggle-archived" style="font-size:0.7rem;padding:0.25rem 0.6rem">' + (showArchived ? 'Hide archived (' + archivedSessions.length + ')' : 'Show archived (' + archivedSessions.length + ')') + '</button>'
          : '';
        var searchControls = '<input type="text" id="sess-search-q" placeholder="Search sessions…" value="' + esc(self._sessionsQuery || '') + '" style="padding:0.4rem 0.75rem;background:var(--surface);border:1px solid var(--border-ghost);border-radius:4px;color:var(--text);width:100%;max-width:320px;font-family:var(--font);font-size:0.8125rem"><button class="btn secondary" id="sess-search-btn" style="font-size:0.75rem;padding:0.3rem 0.7rem">' + uiBtnLabel('search', 'Search') + '</button>' + (sessQuery ? '<button class="btn secondary" id="sess-search-clear" style="font-size:0.75rem;padding:0.3rem 0.7rem">Clear</button><span style="font-size:0.75rem;color:var(--muted)">' + displaySessions.length + ' match' + (displaySessions.length === 1 ? '' : 'es') + '</span>' : '');
        var controlsRow = '<div style="display:flex;gap:0.75rem;align-items:center;flex-wrap:wrap"><button class="btn" id="btn-new-session">' + uiBtnLabel('plus', 'New session') + '</button><span style="font-size:0.8125rem;color:var(--muted)">' + activeSessions.length + ' active</span>' + archiveToggle + searchControls + '</div>';
        var bulkBar = '<div id="sess-bulk-bar" style="display:none;margin-top:0.5rem;gap:0.5rem;align-items:center;flex-wrap:wrap"><span id="sess-bulk-count" style="font-size:0.75rem;color:var(--muted)"></span><button class="btn secondary" id="sess-bulk-archive" style="font-size:0.7rem;padding:0.25rem 0.6rem">Archive selected</button><button class="btn secondary danger" id="sess-bulk-delete" style="font-size:0.7rem;padding:0.25rem 0.6rem;border:1px solid var(--error);color:var(--error);background:transparent">Delete selected</button></div>';
        var searchEmptyHint = (sessQuery && displaySessions.length === 0) ? '<div class="card" style="margin-top:1rem;color:var(--muted)">No sessions match “' + esc(self._sessionsQuery || '') + '”.</div>' : '';
        return sessionTabs + controlsRow + bulkBar + '<div class="table-wrap" style="margin-top:0.75rem;max-height:calc(100vh - 56px - 11rem);overflow-y:auto"><table><thead><tr><th style="width:1.5rem"><input type="checkbox" id="sess-select-all" title="Select all"></th><th>Topic</th><th>Agent</th><th>Status</th><th>Created</th><th>Last active</th><th>Action</th></tr></thead><tbody>' + rows + '</tbody></table></div>' + pager + (searchEmptyHint || emptyHint);
      });
    },

    _selectedSessionIds: function() {
      return Array.prototype.slice.call(document.querySelectorAll('.sess-select:checked')).map(function(cb) {
        return { id: cb.getAttribute('data-id') || '', status: cb.getAttribute('data-status') || '' };
      }).filter(function(it) { return it.id; });
    },
    _refreshSessBulkBar: function() {
      var n = document.querySelectorAll('.sess-select:checked').length;
      var bar = document.getElementById('sess-bulk-bar');
      var count = document.getElementById('sess-bulk-count');
      if (count) count.textContent = n + ' selected';
      if (bar) bar.style.display = n > 0 ? 'flex' : 'none';
    },

  });
