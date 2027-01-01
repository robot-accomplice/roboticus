  Object.assign(App, {
    _chatDrawerOpen: true,
    _chatInspectMode: false,
    _chatSearchQuery: '',
    _chatPendingPrompt: '',
    _pendingApprovalsCache: [],

    _fetchPendingApprovals: function() {
      var self = this;
      if (!self._approvalsSnapshot && self._wsSubscribe) self._wsSubscribe(['approvals']);
      var snap = self._approvalsSnapshot || {};
      var raw = Array.isArray(snap.pending) ? snap.pending
        : (Array.isArray(snap.approvals) ? snap.approvals : []);
      var list = raw.filter(function(a) {
        if (!a) return false;
        var st = String(a.status || 'pending').toLowerCase();
        return st === 'pending' || st === '';
      });
      self._pendingApprovalsCache = list;
      return Promise.resolve(list);
    },

    _resolveApprovalAction: function(id, approve) {
      var self = this;
      return self._wsControlRequest('approvals.decide', {
        id: id,
        decision: approve ? 'approve' : 'deny',
        reason: approve ? '' : 'Declined in dashboard'
      }, 15000).then(function(res) {
        if (self._wsSubscribe) self._wsSubscribe(['approvals']);
        return res;
      });
    },

    askAgentInChat: function(promptText) {
      var self = this;
      self._chatPendingPrompt = String(promptText || '').trim();
      if (window.location.hash !== '#chat') {
        window.location.hash = 'chat';
      } else {
        self.navigate('chat');
      }
    },

    _formatSessionMessageForDisplay: formatSessionMessageForDisplay,
    _formatSessionLabel: formatSessionLabel,

    _isWorkspaceSession: function(s, rootAgentId) {
      if (!s || s.status === 'archived' || s.non_interactive) return false;
      var sidAgent = String(s.agent_id || '').toLowerCase().trim();
      var scope = String(s.scope || s.scope_key || '').toLowerCase().trim();
      if (sidAgent === 'agency' || sidAgent.indexOf(':') > -1) return false;
      // Sessions with a leading ":" scope_key (":<id>") are machine/scheduler sessions
      // (see db.machineScopePattern) and belong in Console -> Sessions, not Workspace chat.
      if (scope.indexOf(':') === 0 || scope.indexOf('agency:') === 0 || scope.indexOf('subagent:') === 0 || scope.indexOf('cron:') === 0 || scope.indexOf('heartbeat:') === 0) return false;
      if (!sidAgent || sidAgent === 'default' || sidAgent === 'roboticus-default') return true;
      return !rootAgentId || sidAgent === rootAgentId;
    },

    _ensureChatSession: function() {
      var self = this;
      if (self._activeSession && self._activeSession.id) {
        return Promise.resolve(self._activeSession);
      }
      if (!self._sessionsSnapshot) {
        return Promise.resolve(null);
      }
      var data = self._sessionsSnapshot || { sessions: [] };
      var agentStatus = self._agentStatus || {};
      var rootAgentId = (agentStatus.agent_id || agentStatus.id || '').toLowerCase();
      var interactive = (data.sessions || []).filter(function(s) {
        return self._isWorkspaceSession(s, rootAgentId);
      });
      if (interactive.length > 0) {
        self._activeSession = interactive[0];
        return Promise.resolve(self._activeSession);
      }
      return self._resolveActiveAgentId().then(function(agentId) {
        return self._wsControlRequest('sessions.create', { agent_id: agentId, scope: 'dashboard' }).then(function(r) {
          var sid = r.session_id || r.id;
          self._activeSession = { id: sid, agent_id: agentId, nickname: 'New Session' };
          self._wsSubscribe(['sessions']);
          return self._activeSession;
        });
      }).catch(function() {
        return null;
      });
    },

    _renderInlineApprovalBars: function(approvals) {
      if (!approvals || !approvals.length) return '';
      return approvals.map(function(ap) {
        var id = ap.id || '';
        var tool = ap.tool_name || ap.tool || 'action';
        var summary = ap.summary || ap.reason || ('Approval required before executing ' + tool);
        var argsStr = typeof ap.arguments === 'string' ? ap.arguments : JSON.stringify(ap.arguments || {}, null, 2);
        return '<div class="ent-approval-bar" data-approval-id="' + esc(id) + '">'
          + '<div class="ent-approval-head">'
          + '  <div class="ent-approval-title-group">'
          + '    <span class="ent-approval-label">APPROVAL REQUIRED</span>'
          + '    <span class="ent-mono ent-muted">tool: ' + esc(tool) + '</span>'
          + '  </div>'
          + '  <span class="ent-mono ent-status-warn">STATUS: PENDING</span>'
          + '</div>'
          + '<div class="ent-kv-grid">'
          + '  <div><div class="ent-kv-k">ACTION</div><div class="ent-kv-v ent-mono">' + esc(tool) + '</div></div>'
          + '  <div class="ent-kv-span2"><div class="ent-kv-k">SUMMARY</div><div class="ent-kv-v">' + esc(summary) + '</div></div>'
          + '</div>'
          + '<details class="err-details"><summary>Raw Payload</summary><pre>' + esc(argsStr) + '</pre></details>'
          + '<div class="ent-btn-row">'
          + '  <button type="button" class="btn ent-btn-sm" data-inline-approval-action="approve" data-approval-id="' + esc(id) + '">Approve &amp; Execute</button>'
          + '  <button type="button" class="btn secondary ent-btn-sm" data-inline-approval-action="deny" data-approval-id="' + esc(id) + '">Decline</button>'
          + '</div>'
          + '</div>';
      }).join('');
    },

    _workspaceDirectives: function() {
      var self = this;
      var agency = (self._configSnapshot && self._configSnapshot.config && self._configSnapshot.config.agency) || {};
      var qhStart = String(agency.quiet_hours_start || '').trim();
      var qhEnd = String(agency.quiet_hours_end || '').trim();
      var quietHoursDone = !!(qhStart && qhEnd);

      var channels = (self._channelsSnapshot && Array.isArray(self._channelsSnapshot.channels))
        ? self._channelsSnapshot.channels : [];
      var chConnected = {};
      channels.forEach(function(c) {
        if (!c || !c.name) return;
        var ok = !!(c.enabled || c.connected || (c.status && String(c.status).toLowerCase().indexOf('enabled') > -1));
        if (ok) chConnected[String(c.name).toLowerCase()] = true;
      });
      var channelsDone = !!(chConnected.email && chConnected.telegram);

      return [
        { cat: 'STATUS', text: 'Summarize active tasks, open schedules, and items awaiting approval.', executeOnce: false, completed: false },
        {
          cat: 'POLICY',
          text: quietHoursDone
            ? ('Quiet hours configured (' + qhStart + ' to ' + qhEnd + ').')
            : 'Set quiet hours from 22:00 to 07:00 so no proactive messages are sent overnight.',
          executeOnce: true,
          completed: quietHoursDone,
          doneLabel: 'Configured'
        },
        {
          cat: 'CHANNELS',
          text: channelsDone
            ? 'Email and Telegram integrations are configured.'
            : 'Help me configure email or Telegram integration.',
          executeOnce: true,
          completed: channelsDone,
          doneLabel: 'Configured'
        },
        { cat: 'REVIEW', text: 'Walk me through all pending proposals and memory confirmations.', executeOnce: false, completed: false }
      ];
    },

    _renderDirectivesTable: function(agentName) {
      var directives = this._workspaceDirectives();
      return '<div class="ent-empty-pane" data-session-empty-prompt="1">'
        + '<div class="ent-pane-intro">'
        + '  <h3 class="ent-heading">Agent Workspace</h3>'
        + '  <p class="ent-subcopy">Issue directives, delegate work, or modify configuration directly through ' + esc(agentName) + '.</p>'
        + '</div>'
        + '<div class="ent-directives-box">'
        + '  <div class="ent-box-header">COMMON DIRECTIVES</div>'
        + '  <div class="ent-directives-list">'
        + directives.map(function(d) {
            if (d.executeOnce && d.completed) {
              return '<div class="ent-directive-row completed" data-directive-completed="1">'
                + '<span class="ent-directive-cat ent-mono">' + esc(d.cat) + '</span>'
                + '<span class="ent-directive-text">' + esc(d.text) + '</span>'
                + '<span class="ent-directive-done">' + esc(d.doneLabel || 'Done') + '</span>'
                + '</div>';
            }
            return '<button type="button" class="ent-directive-row" data-starter-prompt="' + esc(d.text) + '">'
              + '<span class="ent-directive-cat ent-mono">' + esc(d.cat) + '</span>'
              + '<span class="ent-directive-text">' + esc(d.text) + '</span>'
              + '<span class="ent-directive-cta">Run</span>'
              + '</button>';
          }).join('')
        + '  </div>'
        + '</div>'
        + '</div>';
    },

    renderChat: function() {
      var self = this;
      if (!self._sessionsSnapshot) self._wsSubscribe(['sessions']);
      if (!self._configSnapshot) self._wsSubscribe(['config']);
      if (!self._channelsSnapshot) self._wsSubscribe(['channels']);
      return Promise.all([
        self._ensureChatSession(),
        self._fetchPendingApprovals()
      ]).then(function(pair) {
        var active = pair[0];
        var approvals = pair[1] || [];
        var agentStatus = self._agentStatus || {};
        if (agentStatus.name) setAgentDisplayName(agentStatus.name);
        var agentName = agentStatus.name || getAgentDisplayName() || 'Duncan';
        var rootAgentId = (agentStatus.agent_id || agentStatus.id || '').toLowerCase();

        var data = self._sessionsSnapshot || { sessions: [] };
        var query = (self._chatSearchQuery || '').toLowerCase().trim();
        var convList = (data.sessions || []).filter(function(s) {
          if (!self._isWorkspaceSession(s, rootAgentId)) return false;
          if (!query) return true;
          return (formatSessionLabel(s) + ' ' + (s.nickname || '') + ' ' + (s.preview || '') + ' ' + (s.id || '') + ' ' + (s.scope || s.scope_key || '')).toLowerCase().indexOf(query) > -1;
        });

        var convRows = convList.slice(0, 40).map(function(s) {
          var isCur = active && active.id === s.id;
          var title = formatSessionLabel(s);
          var channelLabel = sessionChannelLabel(s);
          return '<button type="button" class="ent-conv-item' + (isCur ? ' active' : '') + '" data-chat-open-session="' + esc(s.id) + '" data-session-context-id="' + esc(s.id) + '" title="Right-click to copy session ID">'
            + '<div class="ent-conv-title">' + esc(title) + '</div>'
            + '<div class="ent-conv-meta"><span>' + esc(channelLabel) + '</span><span>' + esc(formatRelative(s.updated_at || s.created_at)) + '</span></div>'
            + '</button>';
        }).join('') || '<div class="ent-conv-empty">No sessions yet.</div>';

        var detailPromise = active && active.id
          ? self._wsControlRequest('sessions.detail', { session_id: active.id }).catch(function() { return { messages: [], turns: [], feedback: [] }; })
          : Promise.resolve({ messages: [], turns: [], feedback: [] });

        return detailPromise.then(function(detail) {
          self._sessionMessages = detail.messages || [];
          var turns = detail.turns || [];
          var feedbackByTurn = {};
          (detail.feedback || []).forEach(function(fb) { feedbackByTurn[fb.turn_id] = fb; });
          var turnsById = {};
          turns.forEach(function(t) { turnsById[t.id] = t; });
          var inspect = !!self._chatInspectMode;

          var msgsHtml = self._sessionMessages.map(function(m, idx) {
            var side = m.role === 'user' ? 'user' : 'assistant';
            var formatted = formatSessionMessageForDisplay(m);
            var roleLabel = side === 'assistant' ? agentName.toUpperCase() : (formatted.isScheduledTask ? 'SCHEDULED TASK' : 'YOU');
            var timeStr = '';
            if (m.created_at) {
              var d = new Date(m.created_at);
              timeStr = formatRelative(m.created_at);
            }
            var inspectBar = '';
            if (side === 'assistant' && inspect) {
              var turnForMsg = (m.turn_id && turnsById[m.turn_id]) || null;
              var gradeHtml = '';
              if (turnForMsg) {
                var existingFb = feedbackByTurn[turnForMsg.id];
                var existingGrade = existingFb ? existingFb.grade : 0;
                gradeHtml = '<span class="grade-stars" data-turn-id="' + esc(turnForMsg.id) + '">';
                for (var g = 1; g <= 5; g++) {
                  gradeHtml += '<span class="star' + (g <= existingGrade ? ' filled' : '') + '" data-grade="' + g + '">\u2605</span>';
                }
                gradeHtml += '<button class="grade-comment-toggle" data-turn-id="' + esc(turnForMsg.id) + '">comment</button></span>';
              }
              inspectBar = '<div class="ent-inspect-strip">'
                + '<button class="ctx-expand-btn" data-msg-idx="' + idx + '" data-session-id="' + esc(active.id) + '" title="Toggle inline context details">&gt; Context</button>'
                + gradeHtml
                + '</div>';
            }
            return '<div class="ent-msg-row ' + side + '" id="msg-' + idx + '">'
              + '<div class="ent-msg-meta">'
              + '  <span class="ent-msg-sender ' + side + '">' + esc(roleLabel) + '</span>'
              + '  <span class="ent-mono ent-muted">' + esc(timeStr) + '</span>'
              + '</div>'
              + '<div class="ent-msg-body">' + renderSafeMarkdown(formatted.content) + '</div>'
              + inspectBar
              + '<div class="ctx-detail" id="ctx-detail-' + idx + '" style="display:none"></div>'
              + '</div>';
          }).join('');

          if (!msgsHtml) {
            msgsHtml = self._renderDirectivesTable(agentName);
          }

          var approvalHtml = self._renderInlineApprovalBars(approvals);
          var draftText = self._chatPendingPrompt || (self._restoreActiveSessionDraft ? self._restoreActiveSessionDraft() : '');
          if (self._chatPendingPrompt) {
            self._chatPendingPrompt = '';
            if (self._saveActiveSessionDraft) self._saveActiveSessionDraft(draftText);
          }
          var chatTitle = active ? formatSessionLabel(active) : 'New conversation';
          var sendDisabled = (String(draftText || '').trim() || (self._pendingSessionMedia || []).length) ? '' : ' disabled';

          return '<div class="ent-workspace' + (self._chatDrawerOpen ? ' rail-open' : '') + '">'
            + '<aside class="ent-conv-rail" aria-label="Sessions">'
            + '  <div class="ent-rail-head">'
            + '    <span class="ent-rail-label">SESSIONS</span>'
            + '    <button type="button" class="btn ent-btn-xs" id="btn-chat-new">+ New</button>'
            + '  </div>'
            + '  <div class="ent-rail-search-wrap"><input type="text" id="chat-conv-search" class="ent-rail-search" placeholder="Filter sessions\u2026" value="' + esc(self._chatSearchQuery || '') + '"></div>'
            + '  <div class="ent-conv-list">' + convRows + '</div>'
            + '</aside>'
            + '<section class="ent-main-pane">'
            + '  <div class="ent-subbar">'
            + '    <div class="ent-subbar-left">'
            + '      <button type="button" class="btn secondary ent-btn-xs" id="btn-chat-drawer-toggle" aria-expanded="' + (self._chatDrawerOpen ? 'true' : 'false') + '">Sessions</button>'
            + '      <span class="ent-subbar-title"' + (active && active.id ? ' data-session-context-id="' + esc(active.id) + '" title="Right-click to copy session ID"' : '') + '>' + esc(chatTitle) + '</span>'
            + '    </div>'
            + '    <div class="ent-subbar-right">'
            + '      <button type="button" class="btn secondary ent-btn-xs' + (inspect ? ' ent-btn-active' : '') + '" id="btn-chat-inspect-toggle" aria-pressed="' + (inspect ? 'true' : 'false') + '">' + (inspect ? 'Inspect: ON' : 'Inspect') + '</button>'
            + '      <button type="button" class="btn secondary ent-btn-xs" id="btn-chat-new-top">New Session</button>'
            + '    </div>'
            + '  </div>'
            + '  <div class="message-thread ent-transcript">' + msgsHtml + approvalHtml + '</div>'
            + '  <div class="session-media-chips" id="session-media-chips"></div>'
            + '  <div class="session-chat-input ent-composer">'
            + '    <input id="session-media-file" type="file" accept="image/*,audio/*,video/*,.pdf,.txt,.md" style="display:none" multiple>'
            + '    <button type="button" class="btn secondary composer-icon-btn" id="btn-session-attach" title="Attach" aria-label="Attach">' + composerIconSvg('attach') + '</button>'
            + '    <button type="button" class="btn secondary composer-icon-btn ent-hide-sm" id="btn-session-camera" title="Camera" aria-label="Camera">' + composerIconSvg('camera') + '</button>'
            + '    <button type="button" class="btn secondary composer-icon-btn ent-hide-sm" id="btn-session-mic" title="Mic" aria-label="Mic">' + composerIconSvg('mic') + '</button>'
            + '    <textarea id="session-msg-input" placeholder="Enter instruction or question for ' + esc(agentName) + '\u2026" rows="1" autocomplete="off">' + esc(draftText) + '</textarea>'
            + '    <button type="button" class="btn composer-icon-btn" id="btn-send-msg" title="Send" aria-label="Send"' + sendDisabled + '>' + composerIconSvg('send') + '</button>'
            + '  </div>'
            + '</section>'
            + '</div>';
        });
      });
    }
  });
