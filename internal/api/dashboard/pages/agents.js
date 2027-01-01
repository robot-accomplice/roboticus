  Object.assign(App, {
    _agentsTab: 'roster',
    _availableModelsCache: [],
    _availableModelsProvidersReport: {},
    _availableModelsProxyRuntime: {},
    _availableModelsFetchedAt: 0,
    _availableModelsInFlight: null,
    _loadAvailableModels: function(opts) {
      opts = opts || {};
      var self = this;
      var now = Date.now();
      var cacheTtlMs = opts.cacheTtlMs != null ? opts.cacheTtlMs : 300000;
      var timeoutMs = opts.timeoutMs != null ? opts.timeoutMs : 1200;
      var skipFetch = !!opts.skipFetch;
      var validationLevel = (opts.validationLevel || 'zero').toString().toLowerCase();
      var cached = Array.isArray(self._availableModelsCache) ? self._availableModelsCache : [];
      var cacheFresh = self._availableModelsFetchedAt && ((now - self._availableModelsFetchedAt) < cacheTtlMs);

      if (cacheFresh && !opts.forceRefresh) return Promise.resolve(cached);
      if (skipFetch) return Promise.resolve(cached);

      if (!self._availableModelsInFlight) {
        self._wsSubscribe(['models']);
        self._availableModelsInFlight = Promise.resolve({
            models: self._cachedModels || [],
            providers: {},
            proxy: {}
          })
          .then(function(payload) {
            var models = (payload && payload.models) || [];
            self._availableModelsCache = Array.isArray(models) ? models : [];
            self._availableModelsProvidersReport = (payload && payload.providers) || {};
            self._availableModelsProxyRuntime = (payload && payload.proxy) || {};
            self._availableModelsFetchedAt = Date.now();
            return self._availableModelsCache;
          })
          .catch(function() {
            return cached;
          })
          .finally(function() {
            self._availableModelsInFlight = null;
          });
      }

      // For UI paths, prefer responsiveness over waiting on slow provider scans.
      if (opts.nonBlocking) return Promise.resolve(cached);

      return Promise.race([
        self._availableModelsInFlight,
        new Promise(function(resolve) { setTimeout(function() { resolve(cached); }, timeoutMs); })
      ]);
    },
    renderAgents: function() {
      var self = this;
      var tab = self._agentsTab || 'roster';
      var tabs = '<div class="tabs agents-tabs" style="margin-bottom:1rem;flex-shrink:0">'
        + '<button class="' + (tab === 'roster' ? 'active' : '') + '" data-agents-tab="roster">Roster</button>'
        + '<button class="' + (tab === 'list' ? 'active' : '') + '" data-agents-tab="list">Subagents</button>'
        + '<button class="' + (tab === 'workspace' ? 'active' : '') + '" data-agents-tab="workspace">Workspace</button>'
        + '<button class="' + (tab === 'agency' ? 'active' : '') + '" data-agents-tab="agency">Agency</button>'
        + '<button class="' + (tab === 'access' ? 'active' : '') + '" data-agents-tab="access">Access</button>'
        + '</div>';
      var render;
      if (tab === 'access') {
        render = self._renderAccessTab();
      } else if (tab === 'agency') {
        // Agency authority lives here (moved from Settings — it governs agent autonomy). It
        // reads the shared config draft, so subscribe to 'config' and render once present.
        if (!self._configSnapshot) {
          self._wsSubscribe(['config']);
          render = Promise.resolve(renderTopicLoadingCard('config', 'agency authority'));
        } else {
          var agencyDraft = (self._getSettingsDraft && self._getSettingsDraft()) || {};
          render = Promise.resolve(
            self._renderAgencyAuthorityPanel((agencyDraft && agencyDraft.agency) || {})
            + self._renderAgencyDreamingPanels()
          );
        }
      } else {
        render = tab === 'workspace' ? self.renderWorkspace() : (tab === 'list' ? self._renderListTab() : self._renderRosterTab());
      }
      return render.then(function(body) {
        var bodyClass = tab === 'workspace' ? 'agents-workspace-tab' : 'agents-tab-body';
        return tabs + '<div class="' + bodyClass + '">' + body + '</div>';
      });
    },
    _renderAgencyDreamingPanels: function() {
      var self = this;
      if (!self._agencyBoundsSnap && !self._agencyBoundsLoading) {
        self._agencyBoundsLoading = true;
        App._wsControlRequest('agency.bounds.snapshot', {}, 15000).then(function(r) {
          self._agencyBoundsSnap = r || { scenarios: [], bounds: [], proposals: [], stats: {} };
          self._agencyBoundsLoading = false;
          App.navigate('agents');
        }).catch(function(err) {
          self._agencyBoundsSnap = { error: (err && err.message) || String(err), scenarios: [], bounds: [], proposals: [], stats: {} };
          self._agencyBoundsLoading = false;
          App.navigate('agents');
        });
      }
      if (!self._agencyBoundsSnap) {
        return '<div class="card" style="margin-top:1rem;color:var(--muted)">Loading agency bounds and proactive proposals...</div>';
      }
      var snap = self._agencyBoundsSnap;
      var errHtml = snap.error ? '<div class="card" style="margin-top:1rem;color:var(--error)">' + errorDetailsHtml(snap.error, 'Could not load agency bounds: ') + '</div>' : '';

      var stats = snap.stats || {};
      var decided = (stats.accepted || 0) + (stats.rejected || 0);
      var rateLabel = decided > 0 ? Math.round((stats.acceptance_rate || 0) * 100) + '% accepted (' + (stats.accepted || 0) + '/' + decided + ')' : 'No decisions yet';
      var proposals = snap.proposals || [];
      var propList = proposals.length
        ? proposals.map(function(p) {
            var refs = (p.EvidenceRefs || p.evidence_refs || []).map(function(ref) {
              return '<span class="badge muted" style="font-size:0.7rem">' + esc(ref) + '</span>';
            }).join(' ');
            var pid = p.ID || p.id || '';
            return '<div class="card" style="margin-top:0.6rem;background:var(--surface-2)">'
              + '<div style="font-weight:600;font-size:0.86rem">' + esc(p.Title || p.title || '') + '</div>'
              + '<div style="font-size:0.8rem;color:var(--muted);margin-top:0.25rem">' + esc(p.Rationale || p.rationale || '') + '</div>'
              + '<div style="font-size:0.8rem;margin-top:0.35rem"><strong>Proposed next step:</strong> ' + esc(p.NextStep || p.next_step || '') + '</div>'
              + (refs ? '<div style="display:flex;flex-wrap:wrap;gap:0.3rem;margin-top:0.45rem">' + refs + '</div>' : '')
              + '<input type="text" data-agency-idea-reason="' + esc(pid) + '" placeholder="Reason (optional): the next ideas take it into account" style="width:100%;max-width:460px;margin-top:0.6rem;padding:0.3rem 0.5rem;background:var(--surface);border:1px solid var(--border-ghost);border-radius:4px;color:var(--text);font-size:0.78rem">'
              + '<div style="display:flex;gap:0.5rem;margin-top:0.6rem">'
              + '<button class="btn" data-agency-idea-decide="accepted" data-agency-idea-id="' + esc(pid) + '" style="font-size:0.76rem;padding:0.25rem 0.75rem">Accept</button>'
              + '<button class="btn secondary" data-agency-idea-decide="rejected" data-agency-idea-id="' + esc(pid) + '" style="font-size:0.76rem;padding:0.25rem 0.75rem">Reject</button>'
              + '</div></div>';
          }).join('')
        : '<div style="font-size:0.8rem;color:var(--muted);margin-top:0.4rem">No pending proactive proposals. Ideas from idle reflection appear here with their cited evidence.</div>';
      var proposalsCard = '<div class="card" style="margin-top:1rem">'
        + '<div style="display:flex;justify-content:space-between;align-items:center;gap:0.5rem;flex-wrap:wrap">'
        + '<div class="card-title" style="margin:0">Proactive proposals</div>'
        + '<div style="display:flex;align-items:center;gap:0.5rem"><span class="badge muted">' + esc(rateLabel) + '</span><button class="btn secondary" data-agency-bounds-refresh="1" style="font-size:0.72rem;padding:0.2rem 0.6rem">Refresh</button></div>'
        + '</div>'
        + propList + '</div>';

      var savedByScenario = {};
      (snap.bounds || []).forEach(function(b) { savedByScenario[b.scenario_id] = b.posture; });
      var scenarioRows = (snap.scenarios || []).map(function(sc) {
        var current = savedByScenario[sc.id] || sc.default_posture || 'propose_only';
        var opts = (sc.options || []).map(function(o) {
          return '<option value="' + esc(o.posture) + '"' + (current === o.posture ? ' selected' : '') + '>' + esc(o.label) + '</option>';
        }).join('');
        return '<div style="padding:0.65rem 0;border-bottom:1px solid var(--border-ghost)">'
          + '<div style="font-weight:600;font-size:0.84rem">' + esc(sc.title) + (sc.safety_floor ? ' <span class="badge warn" style="font-size:0.65rem">safety floor</span>' : '') + '</div>'
          + '<div style="font-size:0.78rem;color:var(--muted);margin:0.2rem 0 0.45rem">' + esc(sc.prompt) + '</div>'
          + '<select data-agency-scenario="' + esc(sc.id) + '" style="width:100%;max-width:460px;padding:0.35rem 0.55rem;background:var(--surface);border:1px solid var(--border-ghost);border-radius:4px;color:var(--text);font-size:0.8rem">' + opts + '</select>'
          + '</div>';
      }).join('');
      var wizardCard = '<div class="card" style="margin-top:1rem">'
        + '<div class="card-title" style="margin-bottom:0.25rem">Agency scenario questionnaire</div>'
        + '<div style="font-size:0.78rem;color:var(--muted);margin-bottom:0.5rem">Choose how Roboticus should respond in each situation. Saved answers become enforced policy bounds; safety floors always stay fixed.</div>'
        + scenarioRows
        + '<div style="margin-top:0.8rem"><button class="btn" data-agency-bounds-save="1">Save scenario bounds</button></div>'
        + '</div>';

      var btnStyle = 'font-size:0.76rem;padding:0.25rem 0.75rem';
      var confirmations = snap.confirmations || [];
      var confirmCard = '<div class="card" style="margin-top:1rem"><div class="card-title" style="margin:0">Waiting for your confirmation</div>'
        + (confirmations.length ? confirmations.map(function(c) {
            return '<div class="card" style="margin-top:0.6rem;background:var(--surface-2)">'
              + '<div style="font-weight:600;font-size:0.86rem">' + esc(c.summary) + ' <span class="badge muted" style="font-size:0.65rem">' + esc(c.action_class) + '</span></div>'
              + '<div style="font-size:0.78rem;color:var(--muted);margin-top:0.25rem">' + esc(c.reason) + '</div>'
              + '<div style="display:flex;gap:0.5rem;margin-top:0.6rem">'
              + '<button class="btn" data-agency-answer="confirm" data-agency-answer-id="' + esc(c.id) + '" style="' + btnStyle + '">Confirm and run</button>'
              + '<button class="btn secondary" data-agency-answer="decline" data-agency-answer-id="' + esc(c.id) + '" style="' + btnStyle + '">Decline</button>'
              + '</div></div>';
          }).join('') : '<div style="font-size:0.8rem;color:var(--muted);margin-top:0.4rem">Nothing waits for confirmation.</div>')
        + '</div>';
      var requests = snap.grant_requests || [];
      var granted = (snap.bounds || []).filter(function(b) { return b.posture === 'granted'; });
      var grantCard = '<div class="card" style="margin-top:1rem"><div class="card-title" style="margin:0">Tasks the agent does alone</div>'
        + requests.map(function(g) {
            var total = (g.confirmed || 0) + (g.declined || 0);
            return '<div class="card" style="margin-top:0.6rem;background:var(--surface-2)">'
              + '<div style="font-size:0.84rem">You confirmed ' + esc(String(g.confirmed || 0)) + ' of the last ' + esc(String(total)) + ' <strong>' + esc(g.action_class) + '</strong> tasks. May the agent do these alone? Sensitive ones still ask.</div>'
              + '<div style="display:flex;gap:0.5rem;margin-top:0.6rem">'
              + '<button class="btn" data-agency-grant="grant" data-agency-grant-id="' + esc(g.id) + '" style="' + btnStyle + '">Grant</button>'
              + '<button class="btn secondary" data-agency-grant="deny" data-agency-grant-id="' + esc(g.id) + '" style="' + btnStyle + '">Deny</button>'
              + '</div></div>';
          }).join('')
        + (granted.length ? granted.map(function(b) {
            return '<div style="display:flex;justify-content:space-between;align-items:center;margin-top:0.6rem;font-size:0.82rem">'
              + '<span><strong>' + esc(b.action_class) + '</strong>: done alone</span>'
              + '<button class="btn secondary" data-agency-revoke="' + esc(b.action_class) + '" style="' + btnStyle + '">Revoke</button></div>';
          }).join('') : (requests.length ? '' : '<div style="font-size:0.8rem;color:var(--muted);margin-top:0.4rem">No grants. When you often confirm one kind of task, the agent can ask to do it alone (agency.earned_autonomy).</div>'))
        + '</div>';

      var ruleProposals = snap.rule_proposals || [];
      var ruleCard = '<div class="card" style="margin-top:1rem"><div class="card-title" style="margin:0">Proposed standing rules</div>'
        + (ruleProposals.length ? ruleProposals.map(function(rp) {
            var rpid = rp.id || '';
            return '<div class="card" style="margin-top:0.6rem;background:var(--surface-2)">'
              + '<div style="font-weight:600;font-size:0.86rem">' + esc(rp.action_class || '') + ' &rarr; ' + esc(rp.posture || '') + '</div>'
              + (rp.quote ? '<div style="font-size:0.8rem;margin-top:0.25rem;font-style:italic">"' + esc(rp.quote) + '"</div>' : '')
              + (rp.rationale ? '<div style="font-size:0.78rem;color:var(--muted);margin-top:0.25rem">' + esc(rp.rationale) + '</div>' : '')
              + '<input type="text" data-agency-rule-reason="' + esc(rpid) + '" placeholder="Reason (optional)" style="width:100%;max-width:460px;margin-top:0.55rem;padding:0.3rem 0.5rem;background:var(--surface);border:1px solid var(--border-ghost);border-radius:4px;color:var(--text);font-size:0.78rem">'
              + '<div style="display:flex;gap:0.5rem;margin-top:0.6rem">'
              + '<button class="btn" data-agency-rule-answer="confirm" data-agency-rule-id="' + esc(rpid) + '" style="' + btnStyle + '">Confirm rule</button>'
              + '<button class="btn secondary" data-agency-rule-answer="decline" data-agency-rule-id="' + esc(rpid) + '" style="' + btnStyle + '">Decline</button>'
              + '</div></div>';
          }).join('') : '<div style="font-size:0.8rem;color:var(--muted);margin-top:0.4rem">No proposed standing rules. When you state a rule in chat, it appears here for confirmation before taking effect.</div>')
        + '</div>';

      return errHtml + confirmCard + ruleCard + grantCard + proposalsCard + wizardCard;
    },
    _renderAccessTab: function() {
      var self = this;
      // Identity data comes from a one-shot control (not a live topic): fetch once,
      // cache in _rbacSnapshot, re-render. _rbacRefresh() clears the cache after a write.
      if (!self._rbacSnapshot && !self._rbacLoading) {
        self._rbacLoading = true;
        App._wsControlRequest('rbac.access.snapshot', {}, 15000).then(function(r) {
          self._rbacSnapshot = r || { users: [], policies: [], presets: [], roles: [] };
          self._rbacLoading = false; App.navigate('agents');
        }).catch(function(err) {
          self._rbacSnapshot = { users: [], policies: [], presets: [], roles: [], error: (err && err.message) || String(err) };
          self._rbacLoading = false; App.navigate('agents');
        });
      }
      if (!self._rbacSnapshot) {
        return Promise.resolve('<div style="padding:1.5rem;color:var(--muted)">Loading identity…</div>');
      }
      var snap = self._rbacSnapshot;
      var errBanner = snap.error
        ? '<div style="margin-bottom:1rem;padding:12px 16px;background:var(--surface-2);border:1px solid var(--error);border-radius:6px;color:var(--error);font-size:0.82rem">' + errorDetailsHtml(snap.error, 'Could not load identity: ') + '</div>'
        : '';

      // Grant options: base roles + preset names.
      var grantOpts = (snap.roles || []).concat((snap.presets || []).map(function(p) { return p.name; }));
      var grantSelect = '<select id="rbac-grant-role" style="min-width:140px">'
        + grantOpts.map(function(r) { return '<option value="' + esc(r) + '">' + esc(r) + '</option>'; }).join('') + '</select>';
      var grantForm = '<div style="margin-bottom:1.5rem;padding:14px 18px;background:var(--surface-2);border:1px solid var(--border-ghost);border-radius:6px">'
        + '<div style="font-size:0.78rem;font-weight:600;margin-bottom:9px">Grant a role or preset</div>'
        + '<div style="display:flex;gap:8px;flex-wrap:wrap;align-items:center">'
        + '<input id="rbac-grant-channel" placeholder="channel" value="telegram" style="width:110px">'
        + '<input id="rbac-grant-sender" placeholder="sender id" style="width:150px">'
        + grantSelect
        + '<button class="btn" data-rbac-grant="1">Grant</button></div>'
        + '<div style="font-size:0.7rem;color:var(--muted);margin-top:7px">Granting a preset also installs its starting tool policy (unless the role’s policy was already customized).</div></div>';

      // Users table.
      var usersRows = (snap.users || []).map(function(u) {
        var binds = (u.bindings || []).map(function(b) { return esc(b.channel + ':' + b.sender_id); }).join(', ') || '—';
        return '<tr>'
          + '<td style="font-family:var(--font-mono)">' + esc(u.name) + '</td>'
          + '<td>' + esc(u.role || '—') + '</td>'
          + '<td><span class="badge">' + esc(u.authority) + '</span></td>'
          + '<td style="font-family:var(--font-mono);font-size:0.72rem">' + binds + '</td>'
          + '<td><button class="btn secondary" data-rbac-remove-user="' + esc(u.id) + '" style="font-size:0.62rem;padding:2px 9px">Remove</button></td>'
          + '</tr>';
      }).join('');
      var usersTable = '<div style="font-size:0.78rem;font-weight:600;margin-bottom:7px">Managed users (' + (snap.users || []).length + ')</div>'
        + ((snap.users || []).length
          ? '<table class="data-table" style="width:100%;margin-bottom:1.5rem"><thead><tr><th>User</th><th>Role</th><th>Authority</th><th>Bindings</th><th></th></tr></thead><tbody>' + usersRows + '</tbody></table>'
          : '<div style="color:var(--muted);font-size:0.8rem;margin-bottom:1.5rem">No managed users yet. Grant a role above, or use <code>/grant</code> in chat.</div>');

      // Role tool policies (with a compact set form + clear).
      var polRows = (snap.policies || []).map(function(p) {
        return '<tr>'
          + '<td>' + esc(p.role) + '</td>'
          + '<td>' + esc(p.mode) + '</td>'
          + '<td style="font-family:var(--font-mono);font-size:0.72rem">' + esc((p.tools || []).join(', ')) + '</td>'
          + '<td><button class="btn secondary" data-rbac-clear-policy="' + esc(p.role) + '" style="font-size:0.62rem;padding:2px 9px">Clear</button></td>'
          + '</tr>';
      }).join('');
      var polTable = '<details class="settings-advanced" style="margin-top:1rem"><summary>Advanced: Role tool policies (' + (snap.policies || []).length + ')</summary>'
        + '<div style="margin-top:0.65rem">'
        + '<div style="font-size:0.7rem;color:var(--muted);margin-bottom:9px">Purely restrictive: a policy only forbids tools a role’s authority would otherwise allow.</div>'
        + ((snap.policies || []).length
          ? '<table class="data-table" style="width:100%;margin-bottom:1rem"><thead><tr><th>Role</th><th>Mode</th><th>Tools</th><th></th></tr></thead><tbody>' + polRows + '</tbody></table>'
          : '<div style="color:var(--muted);font-size:0.8rem;margin-bottom:1rem">No custom role policies. Authority gating alone applies.</div>')
        + '<div style="display:flex;gap:8px;flex-wrap:wrap;align-items:center">'
        + '<input id="rbac-policy-role" placeholder="role" style="width:120px">'
        + '<select id="rbac-policy-mode"><option value="deny">deny</option><option value="allow">allow</option></select>'
        + '<input id="rbac-policy-tools" placeholder="tool1, tool2" style="width:200px">'
        + '<button class="btn" data-rbac-set-policy="1">Set policy</button></div>'
        + '</div></details>';

      return Promise.resolve(errBanner + grantForm + usersTable + polTable);
    },
    _renderRosterTab: function() {
      if (!this._rosterSnapshot) this._wsSubscribe(['roster']);
      if (!this._rosterSnapshot) {
        return Promise.resolve(renderTopicLoadingCard('roster', 'agent roster'));
      }
      return Promise.resolve(this._rosterSnapshot || { roster: [] }).then(function(data) {
        var roster = data.roster || [];
        if (roster.length === 0) return '<p style="color:var(--muted)">No taskable agents found.</p>';

        var grid = roster.map(function(agent) {
          var isCmd = agent.role === 'orchestrator';
          var borderColor = agent.color || 'var(--accent)';
          // State carries a glyph + label via the shared status primitive, never color
          // alone (§12/§15 A6). Running->success, Error->error, everything else (idle /
          // disabled / unknown) is the neutral ○ — yellow/--warning means caution, not idle.
          var stateKind = agent.state === 'Running' ? 'success' : (agent.state === 'Error' ? 'error' : 'neutral');
          var stateLabel = agent.state === 'Running' ? 'running' : (agent.state === 'Error' ? 'error' : (agent.state === 'Disabled' ? 'disabled' : 'idle'));
          var stateBadge = statusBadgeHTML(stateKind, stateLabel);
          var displayName = agent.display_name || agent.name;
          var model = agent.model || '—';
          var modelShort = model.length > 28 ? model.substring(model.lastIndexOf('/') + 1) : model;
          var sessionCount = agent.session_count != null ? agent.session_count : '\u2014';
          var lastUsedLabel = formatTimestampLabel(agent.last_used_at);

          var roleLabel = isCmd ? 'ORCHESTRATOR' : 'SUBAGENT';
          var roleBg = isCmd ? 'rgba(234,179,8,0.15)' : 'var(--accent-dim)';
          var roleColor = isCmd ? 'var(--warning)' : borderColor;
          // Disabled is conveyed by an explicit neutral badge, not by dimming alone (§15 A6).
          var disabledBadge = !agent.enabled ? statusBadgeHTML('neutral', 'disabled') : '';

          var card = '<div class="card roster-card" data-roster-id="' + esc(agent.name || agent.id) + '" style="cursor:pointer;border-left:3px solid ' + borderColor + ';padding:1rem;transition:transform 0.15s,box-shadow 0.15s' + (!agent.enabled ? ';opacity:0.5' : '') + '">'
            + '<div style="display:flex;align-items:flex-start;justify-content:space-between;gap:0.75rem;margin-bottom:0.5rem">'
            + '<div style="display:flex;align-items:flex-start;gap:0.5rem;flex:1;min-width:0">'
            + '<span style="font-weight:700;font-size:1rem;line-height:1.2;color:var(--text);display:block;min-width:0;overflow-wrap:anywhere;word-break:break-word">' + esc(displayName) + '</span>'
            + '</div>'
            + '<span style="font-size:0.75rem;font-weight:600;letter-spacing:0.05em;padding:2px 8px;border-radius:3px;background:' + roleBg + ';color:' + roleColor + ';flex:0 0 auto;white-space:nowrap;align-self:flex-start">' + roleLabel + '</span>'
            + '</div>'
            + '<div style="display:flex;align-items:center;gap:0.4rem;flex-wrap:wrap;margin-bottom:0.5rem">' + stateBadge + disabledBadge + '</div>'
            + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.4rem;font-family:var(--font-mono)">' + esc(modelShort) + '</div>'
            + '<div style="display:flex;gap:1rem;font-size:0.75rem;color:var(--muted);flex-wrap:wrap">'
            + (function() {
                var sk = agent.skills || [];
                if (sk.length === 0) return '<span>0 skills</span>';
                var maxShow = 3;
                var shown = sk.slice(0, maxShow).map(function(s) {
                  var name = typeof s === 'string' ? s : (s.name || String(s));
                  return '<span class="badge muted" style="font-size:0.75rem">' + esc(name) + '</span>';
                }).join(' ');
                var overflow = sk.length > maxShow ? ' <span style="font-size:0.75rem;color:var(--muted)">+' + (sk.length - maxShow) + '</span>' : '';
                return shown + overflow;
              })()
            + '<span>' + sessionCount + ' sessions</span>'
            + '<span>last used ' + esc(lastUsedLabel) + '</span>'
            + '</div>'
            + (function() {
                var extras = '';
                var v = agent.voice || {};
                if (v.formality || v.proactiveness || v.verbosity || v.humor || v.domain) {
                  var vAttrs = [v.formality, v.proactiveness, v.verbosity, v.humor, v.domain].filter(Boolean);
                  extras += '<div style="display:flex;flex-wrap:wrap;gap:3px;margin-top:0.4rem">';
                  vAttrs.forEach(function(va) {
                    extras += '<span style="font-size:0.75rem;padding:1px 5px;border-radius:3px;background:var(--accent-dim);color:var(--accent);font-family:var(--font-mono)">' + esc(va) + '</span>';
                  });
                  extras += '</div>';
                }
                var badges = [];
                if (agent.missions && agent.missions.length) badges.push('<span style="font-size:0.75rem;color:var(--muted)">' + agent.missions.length + ' mission' + (agent.missions.length > 1 ? 's' : '') + '</span>');
                if (agent.firmware_rules && agent.firmware_rules.length) badges.push('<span style="font-size:0.75rem;color:var(--muted)">' + agent.firmware_rules.length + ' rule' + (agent.firmware_rules.length > 1 ? 's' : '') + '</span>');
                var st = agent.stats;
                if (st && st.total_skills != null) badges.push('<span style="font-size:0.75rem;color:var(--muted)">' + (st.enabled_skills || 0) + '/' + st.total_skills + ' skills</span>');
                if (st && st.subordinate_count) badges.push('<span style="font-size:0.75rem;color:var(--muted)">' + st.subordinate_count + ' subs</span>');
                if (badges.length) extras += '<div style="display:flex;gap:0.5rem;margin-top:0.3rem;flex-wrap:wrap">' + badges.join('') + '</div>';
                return extras;
              })()
            + '</div>';
          return card;
        }).join('');

        var cmdCount = roster.filter(function(a) { return a.role === 'orchestrator'; }).length;
        var specCount = roster.filter(function(a) { return a.role === 'subagent'; }).length;
        var header = '<div style="display:flex;align-items:baseline;gap:1rem;margin-bottom:0.5rem;flex-wrap:wrap">'
          + '<span style="font-size:0.8125rem;color:var(--muted)">' + roster.length + ' taskable agents</span>'
          + statusBadgeHTML('neutral', cmdCount + ' orchestrator')
          + statusBadgeHTML('neutral', specCount + ' subagents')
          + '</div>'
          // State legend so the per-card status glyphs are self-evident (§15 A6).
          + '<div style="display:flex;align-items:center;gap:0.75rem;margin-bottom:1rem;flex-wrap:wrap;font-size:0.75rem;color:var(--muted)">'
          + '<span style="color:var(--outline)">state:</span>'
          + statusBadgeHTML('success', 'running')
          + statusBadgeHTML('neutral', 'idle')
          + statusBadgeHTML('error', 'error')
          + statusBadgeHTML('neutral', 'disabled')
          + '</div>';

        return header
          + '<div style="display:grid;grid-template-columns:repeat(auto-fill,minmax(280px,1fr));gap:0.75rem">' + grid + '</div>'
          + '<div id="roster-modal" style="display:none;position:fixed;inset:0;z-index:1000;background:rgba(0,0,0,0.6);backdrop-filter:blur(4px);padding:2rem;overflow-y:auto"></div>';
      });
    },
    _rosterCache: null,
    _renderListTab: function() {
      var self = this;
      if (!self._skillsSnapshot) self._wsSubscribe(['skills']);
      if (!self._subagentsSnapshot) self._wsSubscribe(['subagents']);
      if (!self._subagentsSnapshot) {
        return Promise.resolve(renderTopicLoadingCard('subagents', 'subagents'));
      }
      return Promise.all([
        Promise.resolve(self._subagentsSnapshot || { agents: [] }),
        self._loadAvailableModels({ nonBlocking: true, skipFetch: true }),
        Promise.resolve({ ok: true, data: self._skillsSnapshot || { skills: [] } })
      ]).then(function(arr) {
        var data = arr[0] || {};
        var discoveredModels = arr[1] || [];
        var skillsData = (arr[2] && arr[2].data) ? arr[2].data : { skills: [] };
        var agents = data.agents || [];
        var skillRecords = (skillsData.skills || []).filter(function(s) { return s && s.name; });
        var skillNameSet = {};
        var allSkillNames = [];
        skillRecords.forEach(function(s) {
          var key = String(s.name).toLowerCase();
          if (!skillNameSet[key]) {
            skillNameSet[key] = true;
            allSkillNames.push(String(s.name));
          }
        });
        allSkillNames.sort();
        var enabledSkillNames = skillRecords
          .filter(function(s) { return !!s.enabled; })
          .map(function(s) { return String(s.name); });
        var enabledSkillCount = enabledSkillNames.length;
        var enabledSkillHint = enabledSkillNames.length
          ? enabledSkillNames.slice(0, 10).join(', ') + (enabledSkillNames.length > 10 ? ' ...' : '')
          : 'No enabled skills found. Enable skills from the Skills page first.';
        var skillOptions = allSkillNames
          .map(function(name) { return '<option value="' + esc(name) + '"></option>'; })
          .join('');
        var specialists = agents.filter(function(a) { return a.role === 'subagent' || a.role === 'specialist'; });
        var proxies = agents.filter(function(a) { return a.role === 'model-proxy'; });
        var enabledCount = specialists.filter(function(a) { return a.enabled; }).length;
        var modelOptions = self._renderModelOptionsHtml({
          discoveredModels: discoveredModels,
          roster: specialists,
          config: _cachedConfig,
          includeControlModes: true
        });

        var html = '<div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:1rem"><div>';
        html += '<span style="font-size:1.5rem;font-weight:700;color:var(--text)">' + specialists.length + ' Sub-Agents</span>';
        html += '<span style="margin-left:0.75rem;font-size:0.8125rem;color:var(--muted)">' + enabledCount + ' enabled</span>';
        html += '<span style="margin-left:0.75rem;font-size:0.8125rem;color:var(--muted)">' + enabledSkillCount + ' shared runtime skills</span>';
        html += '</div>';
        html += '<button class="btn" id="sa-add-btn" style="font-size:0.75rem;padding:0.4rem 1rem">+ Add Agent</button>';
        html += '</div>';
        if (proxies.length > 0) {
          html += '<div class="card" style="margin-bottom:0.75rem;padding:0.75rem 1rem;font-size:0.75rem;color:var(--muted)">'
            + proxies.length + ' model prox' + (proxies.length === 1 ? 'y is' : 'ies are')
            + ' hidden from this taskable sub-agent list.'
            + '</div>';
        }

        function agentCard(a) {
          var c = '';
          var skills = a.skills || [];
          var fixedSkillCount = skills.length;
          var lastUsedLabel = formatTimestampLabel(a.last_used_at);
          var statusBadge = a.enabled
            ? statusBadgeHTML('success', 'enabled')
            : statusBadgeHTML('neutral', 'disabled');
          var roleBadge = '<span class="badge" style="background:var(--accent-dim);color:var(--accent);margin-left:0.25rem">' + esc(a.role) + '</span>';
          c += '<div class="card" data-cmdk-target="' + esc('agent:' + (a.name || a.id || a.agent_id || '')) + '" style="margin-bottom:0.75rem;opacity:' + (a.enabled ? '1' : '0.6') + '">';
          c += '<div style="display:flex;align-items:center;justify-content:space-between">';
          c += '<div style="display:flex;align-items:center;gap:0.5rem">';
          c += robotAvatar(22);
          c += '<div>';
          c += '<div style="font-weight:600;color:var(--text)">' + esc(a.display_name || a.name) + '</div>';
          c += '<div style="font-size:0.75rem;color:var(--muted);font-family:var(--font-mono)">' + esc(a.name) + '</div>';
          c += '</div>';
          c += '</div>';
          c += '<div style="display:flex;align-items:center;gap:0.5rem">' + statusBadge + roleBadge + '</div>';
          c += '</div>';

          c += '<div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(11rem,1fr));gap:0.5rem 1rem;margin-top:0.75rem;font-size:0.75rem;color:var(--muted);align-items:start">';
          if (a.model) c += '<div><span style="color:var(--text-dim)">Model:</span> ' + esc(a.model) + '</div>';
          if (a.fallback_models && a.fallback_models.length) c += '<div><span style="color:var(--text-dim)">Fallbacks:</span> ' + esc(a.fallback_models.join(', ')) + '</div>';
          if (a.model_mode && a.model_mode !== 'fixed') c += '<div><span style="color:var(--text-dim)">Mode:</span> ' + esc(a.model_mode) + '</div>';
          if (a.resolved_model) c += '<div><span style="color:var(--text-dim)">Resolved:</span> ' + esc(a.resolved_model) + '</div>';
          c += '<div><span style="color:var(--text-dim)">Fixed skills:</span> '
            + '<button class="sa-edit-skills"'
            + ' data-name="' + esc(a.name) + '"'
            + ' data-display="' + esc(a.display_name || '') + '"'
            + ' data-model="' + esc(a.model || '') + '"'
            + ' data-fallbacks="' + esc((a.fallback_models || []).join(",")) + '"'
            + ' data-role="' + esc(a.role) + '"'
            + ' data-skills="' + esc((a.skills || []).join(",")) + '"'
            + ' data-desc="' + esc(a.description || '') + '"'
            + ' style="margin-left:0.25rem;background:transparent;border:1px solid var(--border);border-radius:4px;padding:0.05rem 0.35rem;color:var(--text);cursor:pointer;font-size:0.7rem">'
            + fixedSkillCount
            + '</button></div>';
          if (skills.length > 0) {
            c += '<div style="display:flex;flex-wrap:wrap;gap:3px">';
            skills.forEach(function(s) {
              var name = typeof s === 'string' ? s : (s.name || String(s));
              c += '<span class="badge muted" style="font-size:0.75rem">' + esc(name) + '</span>';
            });
            c += '</div>';
          }
          c += '<div><span style="color:var(--text-dim)">Shared skills:</span> ' + enabledSkillCount + '</div>';
          c += '<div><span style="color:var(--text-dim)">Sessions:</span> ' + (a.session_count != null ? a.session_count : '\u2014') + '</div>';
          c += '<div><span style="color:var(--text-dim)">Last used:</span> ' + esc(lastUsedLabel) + '</div>';
          c += '</div>';
          if (a.description) c += '<div style="margin-top:0.75rem;font-size:0.78rem;line-height:1.45;color:var(--muted);max-width:72ch;white-space:normal;overflow-wrap:anywhere">' + esc(a.description) + '</div>';

          c += '<div style="display:flex;gap:0.5rem;margin-top:0.75rem;border-top:1px solid var(--border);padding-top:0.6rem">';
          c += '<button class="btn secondary sa-toggle" data-name="' + esc(a.name) + '" style="font-size:0.6875rem;padding:0.25rem 0.6rem">' + (a.enabled ? 'Disable' : 'Enable') + '</button>';
          c += '<button class="btn secondary sa-edit" data-name="' + esc(a.name) + '" data-display="' + esc(a.display_name || '') + '" data-model="' + esc(a.model || '') + '" data-fallbacks="' + esc((a.fallback_models || []).join(",")) + '" data-role="' + esc(a.role) + '" data-skills="' + esc((a.skills || []).join(",")) + '" data-desc="' + esc(a.description || '') + '" style="font-size:0.6875rem;padding:0.25rem 0.6rem">Edit</button>';
          c += '<button class="btn secondary sa-delete" data-name="' + esc(a.name) + '" style="font-size:0.6875rem;padding:0.25rem 0.6rem;color:var(--error)">Delete</button>';
          c += '</div>';
          c += '</div>';
          return c;
        }

        if (specialists.length > 0) {
          html += '<div style="font-size:0.8125rem;font-weight:600;color:var(--text);margin-bottom:0.5rem;text-transform:uppercase;letter-spacing:0.05em">Subagents</div>';
          specialists.forEach(function(a) { html += agentCard(a); });
        }

        if (specialists.length === 0) {
          html += '<div class="card" style="text-align:center;padding:3rem"><div style="margin-bottom:0.5rem">' + robotAvatar(34) + '</div>';
          html += '<div style="color:var(--muted)">No taskable sub-agents configured</div>';
          html += '<div style="font-size:0.75rem;color:var(--muted);margin-top:0.5rem">Import a prior agent export with <code style="background:var(--surface);padding:0.1rem 0.4rem;border-radius:4px">roboticus migrate import &lt;export-root&gt; --areas agents</code>, or use + Add Agent above.</div>';
          html += '</div>';
        }

        html += '<div id="sa-modal" style="display:none;position:fixed;inset:0;background:rgba(0,0,0,0.6);z-index:100;display:none;align-items:center;justify-content:center">';
        html += '<div style="background:var(--surface);border:1px solid var(--border);border-radius:var(--radius);padding:1.5rem;width:min(440px,90vw)">';
        html += '<div style="font-weight:600;font-size:1rem;margin-bottom:1rem" id="sa-modal-title">Add Sub-Agent</div>';
        html += '<label style="font-size:0.75rem;color:var(--muted);display:block;margin-bottom:0.25rem">Name (kebab-case)</label>';
        html += '<input class="settings-input" id="sa-m-name" placeholder="e.g. data-analyst" style="margin-bottom:0.75rem;font-family:var(--font-mono)">';
        html += '<label style="font-size:0.75rem;color:var(--muted);display:block;margin-bottom:0.25rem">Display Name</label>';
        html += '<input class="settings-input" id="sa-m-display" placeholder="e.g. Data Analyst" style="margin-bottom:0.75rem">';
        html += '<label style="font-size:0.75rem;color:var(--muted);display:block;margin-bottom:0.25rem">Model</label>';
        html += '<input class="settings-input" id="sa-m-model" list="sa-model-options" placeholder="e.g. ollama/qwen3:8b | auto | orchestrator" style="margin-bottom:0.75rem;font-family:var(--font-mono)">';
        html += '<datalist id="sa-model-options">' + modelOptions + '</datalist>';
        html += '<label style="font-size:0.75rem;color:var(--muted);display:block;margin-bottom:0.25rem">Fallback Models (comma-separated)</label>';
        html += '<input class="settings-input" id="sa-m-fallbacks" list="sa-model-options" placeholder="e.g. openrouter/openai/gpt-4o, moonshot/kimi-k2-turbo-preview" style="margin-bottom:0.75rem;font-family:var(--font-mono)">';
        html += '<label style="font-size:0.75rem;color:var(--muted);display:block;margin-bottom:0.25rem">Role</label>';
        html += '<select class="settings-input" id="sa-m-role" style="margin-bottom:0.75rem"><option value="subagent">subagent</option><option value="model-proxy">model-proxy</option></select>';
        html += '<label style="font-size:0.75rem;color:var(--muted);display:block;margin-bottom:0.25rem">Fixed Skills (comma-separated)</label>';
        html += '<input class="settings-input" id="sa-m-skills" list="sa-skill-options" placeholder="e.g. research,summarization" style="margin-bottom:0.35rem">';
        html += '<datalist id="sa-skill-options">' + skillOptions + '</datalist>';
        html += '<div id="sa-m-skills-help" style="font-size:0.6875rem;color:var(--muted);margin-bottom:0.75rem">Available: ' + esc(enabledSkillHint) + '</div>';
        html += '<label style="font-size:0.75rem;color:var(--muted);display:block;margin-bottom:0.25rem">Description</label>';
        html += '<textarea class="settings-input" id="sa-m-desc" rows="2" placeholder="What does this agent do?" style="margin-bottom:1rem;resize:vertical"></textarea>';
        html += '<div style="display:flex;gap:0.5rem;justify-content:flex-end">';
        html += '<button class="btn secondary" id="sa-m-cancel" style="font-size:0.75rem;padding:0.35rem 1rem">Cancel</button>';
        html += '<button class="btn" id="sa-m-save" style="font-size:0.75rem;padding:0.35rem 1rem">Save</button>';
        html += '</div></div></div>';

        setTimeout(function() {
          var modal = document.getElementById('sa-modal');
          var editingName = null;
          var skillsHelpDefault = 'Available: ' + enabledSkillHint;

          function syncRoleSkillsState() {
            var role = ((document.getElementById('sa-m-role') || {}).value || 'subagent').toLowerCase();
            var skillsInput = document.getElementById('sa-m-skills');
            var help = document.getElementById('sa-m-skills-help');
            if (!skillsInput || !help) return;
            if (role === 'model-proxy') {
              skillsInput.disabled = true;
              skillsInput.value = '';
              help.textContent = 'Model proxies cannot own fixed skills. Set role to subagent to assign skills.';
            } else {
              skillsInput.disabled = false;
              help.textContent = skillsHelpDefault;
            }
          }

          function openModal(title, vals) {
            if (!modal) return;
            App._subagentModalOpen = true;
            modal.style.display = 'flex';
            var t = document.getElementById('sa-modal-title'); if (t) t.textContent = title;
            var nameInp = document.getElementById('sa-m-name');
            if (nameInp) { nameInp.value = vals.name || ''; nameInp.disabled = !!vals.editing; }
            var d = document.getElementById('sa-m-display'); if (d) d.value = vals.display || '';
            var m = document.getElementById('sa-m-model'); if (m) m.value = vals.model || '';
            var fb = document.getElementById('sa-m-fallbacks'); if (fb) fb.value = vals.fallbacks || '';
            var r = document.getElementById('sa-m-role'); if (r) r.value = vals.role || 'subagent';
            var sk = document.getElementById('sa-m-skills'); if (sk) sk.value = vals.skills || '';
            var desc = document.getElementById('sa-m-desc'); if (desc) desc.value = vals.desc || '';
            editingName = vals.editing || null;
            syncRoleSkillsState();
          }

          function closeModal() {
            if (modal) modal.style.display = 'none';
            editingName = null;
            App._subagentModalOpen = false;
          }

          var addBtn = document.getElementById('sa-add-btn');
          if (addBtn) addBtn.onclick = function() { openModal('Add Sub-Agent', {}); };

          var cancelBtn = document.getElementById('sa-m-cancel');
          if (cancelBtn) cancelBtn.onclick = closeModal;

          if (modal) modal.onclick = function(e) { if (e.target === modal) closeModal(); };
          var roleSelect = document.getElementById('sa-m-role');
          if (roleSelect) roleSelect.onchange = syncRoleSkillsState;

          var saveBtn = document.getElementById('sa-m-save');
          if (saveBtn) saveBtn.onclick = function() {
            var nameVal = (document.getElementById('sa-m-name') || {}).value || '';
            var displayVal = (document.getElementById('sa-m-display') || {}).value || '';
            var modelVal = (document.getElementById('sa-m-model') || {}).value || '';
            var fallbackVals = (document.getElementById('sa-m-fallbacks') || {}).value || '';
            var roleVal = (document.getElementById('sa-m-role') || {}).value || 'subagent';
            var skillsVal = (document.getElementById('sa-m-skills') || {}).value || '';
            var skills = skillsVal.split(',').map(function(s) { return s.trim(); }).filter(Boolean);
            var fallbacks = fallbackVals.split(',').map(function(s) { return s.trim(); }).filter(Boolean);
            var descVal = (document.getElementById('sa-m-desc') || {}).value || '';
            if (!nameVal && !editingName) { toast('Name is required'); return; }
            saveBtn.disabled = true;
            var command = editingName ? 'subagent.update' : 'subagent.create';
            App._wsControlRequest(command, {
              name: editingName || nameVal,
              display_name: displayVal,
              model: modelVal,
              role: roleVal,
              fixed_skills: skills,
              fallback_models: fallbacks,
              description: descVal
            }, 30000).then(function() {
              toast((editingName ? 'Updated ' : 'Created ') + '"' + (editingName || nameVal) + '"');
              closeModal();
              App._subagentsSnapshot = null;
              App._rosterSnapshot = null;
              App._wsSubscribe(['subagents', 'roster']);
            }).catch(function(err) {
              toast(err.message || (editingName ? 'Sub-agent update failed' : 'Sub-agent creation failed'));
            }).finally(function() {
              saveBtn.disabled = false;
            });
          };

          document.querySelectorAll('.sa-toggle').forEach(function(btn) {
            btn.onclick = function() {
              var n = this.getAttribute('data-name');
              this.disabled = true;
              App._wsControlRequest('subagent.toggle', { name: n }, 30000).then(function() {
                toast('Toggled "' + n + '"');
                App._subagentsSnapshot = null;
                App._rosterSnapshot = null;
                App._wsSubscribe(['subagents', 'roster']);
              }).catch(function(err) {
                toast(err.message || 'Sub-agent toggle failed');
              }).finally(function() {
                btn.disabled = false;
              });
            };
          });

          document.querySelectorAll('.sa-edit').forEach(function(btn) {
            btn.onclick = function() {
              var n = this.getAttribute('data-name');
              openModal('Edit: ' + n, {
                name: n, editing: n,
                display: this.getAttribute('data-display'),
                model: this.getAttribute('data-model'),
                fallbacks: this.getAttribute('data-fallbacks'),
                role: this.getAttribute('data-role'),
                skills: this.getAttribute('data-skills'),
                desc: this.getAttribute('data-desc')
              });
            };
          });

          document.querySelectorAll('.sa-edit-skills').forEach(function(btn) {
            btn.onclick = function() {
              var n = this.getAttribute('data-name');
              openModal('Edit skills: ' + n, {
                name: n, editing: n,
                display: this.getAttribute('data-display'),
                model: this.getAttribute('data-model'),
                fallbacks: this.getAttribute('data-fallbacks'),
                role: this.getAttribute('data-role'),
                skills: this.getAttribute('data-skills'),
                desc: this.getAttribute('data-desc')
              });
              var input = document.getElementById('sa-m-skills');
              if (input && !input.disabled) input.focus();
            };
          });

          document.querySelectorAll('.sa-delete').forEach(function(btn) {
            btn.onclick = function() {
              var n = this.getAttribute('data-name');
              requestDashboardConfirmation('Delete sub-agent "' + n + '"? This cannot be undone.', { confirmLabel: 'Delete' }).then(function(confirmed) {
                if (!confirmed) return;
                btn.disabled = true;
                App._wsControlRequest('subagent.delete', { name: n }, 30000).then(function() {
                  toast('Deleted "' + n + '"');
                  App._subagentsSnapshot = null;
                  App._rosterSnapshot = null;
                  App._wsSubscribe(['subagents', 'roster']);
                }).catch(function(err) {
                  toast(err.message || 'Sub-agent deletion failed');
                }).finally(function() {
                  btn.disabled = false;
                });
              });
            };
          });
          if (self._pendingSubagentEdit) {
            var pending = self._pendingSubagentEdit;
            self._pendingSubagentEdit = null;
            openModal('Edit: ' + pending.name, pending);
          }
        }, 0);

        return html;
      });
    },

  });
