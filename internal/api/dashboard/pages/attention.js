  Object.assign(App, {
    _attentionCounts: { approvals: 0, proposals: 0, reviews: 0, total: 0 },

    _updateAttentionBadges: function(total) {
      ['nav-attention-badge', 'mobile-attention-badge'].forEach(function(id) {
        var el = document.getElementById(id);
        if (!el) return;
        if (total > 0) {
          el.textContent = total > 99 ? '99+' : String(total);
          el.style.display = 'inline-block';
        } else {
          el.textContent = '';
          el.style.display = 'none';
        }
      });
    },

    refreshAttentionBadge: function() {
      var self = this;
      return Promise.all([
        self._fetchPendingApprovals ? self._fetchPendingApprovals() : Promise.resolve([]),
        self._wsControlRequest ? self._wsControlRequest('agency.bounds.snapshot', {}, 8000).catch(function() { return {}; }) : Promise.resolve({}),
        self._wsControlRequest ? self._wsControlRequest('memory.review.list', { status: 'pending' }, 8000).catch(function() { return {}; }) : Promise.resolve({})
      ]).then(function(res) {
        var approvals = res[0] || [];
        var bounds = res[1] || {};
        var memRev = res[2] || {};
        var pendingDecisions = (bounds.pending_decisions || []).length;
        var pendingIdeas = (bounds.ideas || []).filter(function(i) { return (i.status || '') === 'proposed'; }).length;
        var pendingRules = (bounds.rule_proposals || []).filter(function(r) { return (r.status || '') === 'pending'; }).length;
        var pendingGrants = (bounds.grant_requests || []).filter(function(g) { return (g.status || '') === 'pending'; }).length;
        var proposals = pendingDecisions + pendingIdeas + pendingRules + pendingGrants;
        var reviews = (memRev.candidates || memRev.items || []).length;
        var total = approvals.length + proposals + reviews;
        self._attentionCounts = { approvals: approvals.length, proposals: proposals, reviews: reviews, total: total };
        self._updateAttentionBadges(total);
        return self._attentionCounts;
      }).catch(function() {
        return self._attentionCounts;
      });
    },

    renderAttention: function() {
      var self = this;
      return Promise.all([
        self._fetchPendingApprovals ? self._fetchPendingApprovals() : Promise.resolve([]),
        self._wsControlRequest('agency.bounds.snapshot', {}, 12000).catch(function() { return {}; }),
        self._wsControlRequest('memory.review.list', { status: 'pending' }, 12000).catch(function() { return {}; })
      ]).then(function(res) {
        var approvals = res[0] || [];
        var bounds = res[1] || {};
        var memRev = res[2] || {};
        var pendingDecisions = bounds.pending_decisions || [];
        var pendingGrants = (bounds.grant_requests || []).filter(function(g) { return (g.status || '') === 'pending'; });
        var ideas = (bounds.ideas || []).filter(function(i) { return (i.status || '') === 'proposed'; });
        var rules = (bounds.rule_proposals || []).filter(function(r) { return (r.status || '') === 'pending'; });
        var reviews = memRev.candidates || memRev.items || [];
        var total = approvals.length + pendingDecisions.length + pendingGrants.length + ideas.length + rules.length + reviews.length;
        self._updateAttentionBadges(total);

        var rows = [];
        approvals.forEach(function(ap) {
          var id = ap.id || '';
          var tool = ap.tool_name || ap.tool || 'action';
          var summary = ap.summary || ap.reason || ('Approval required before running ' + tool);
          rows.push('<tr>'
            + '<td class="ent-mono ent-muted">APPROVAL</td>'
            + '<td><div class="ent-cell-title">' + esc(tool) + '</div><div class="ent-cell-sub">' + esc(summary) + '</div></td>'
            + '<td class="ent-hide-sm"><span class="ent-status-tag ent-status-warn">PENDING</span></td>'
            + '<td class="ent-cell-actions">'
            + '  <button type="button" class="btn ent-btn-xs" data-inline-approval-action="approve" data-approval-id="' + esc(id) + '">Approve</button>'
            + '  <button type="button" class="btn secondary ent-btn-xs" data-inline-approval-action="deny" data-approval-id="' + esc(id) + '">Decline</button>'
            + '  <button type="button" class="btn secondary ent-btn-xs ent-hide-sm" data-ask-agent="' + esc('Explain this pending approval before I decide: ' + summary + ' (tool: ' + tool + ')') + '">Discuss</button>'
            + '</td></tr>');
        });

        pendingDecisions.forEach(function(dec) {
          var title = dec.title || dec.summary || dec.action_class || 'Agency action decision';
          var detail = dec.rationale || dec.description || '';
          rows.push('<tr>'
            + '<td class="ent-mono ent-muted">DECISION</td>'
            + '<td><div class="ent-cell-title">' + esc(title) + '</div><div class="ent-cell-sub">' + esc(detail) + '</div></td>'
            + '<td class="ent-hide-sm"><span class="ent-status-tag ent-status-warn">PENDING</span></td>'
            + '<td class="ent-cell-actions">'
            + '  <button type="button" class="btn ent-btn-xs" data-attention-decision="approve" data-decision-id="' + esc(dec.id || '') + '">Approve</button>'
            + '  <button type="button" class="btn secondary ent-btn-xs" data-attention-decision="deny" data-decision-id="' + esc(dec.id || '') + '">Decline</button>'
            + '  <button type="button" class="btn secondary ent-btn-xs ent-hide-sm" data-ask-agent="' + esc('Explain this pending agency decision: ' + title) + '">Discuss</button>'
            + '</td></tr>');
        });

        pendingGrants.forEach(function(gr) {
          var ac = gr.action_class || gr.title || 'Autonomy grant';
          var detail = gr.reason || gr.summary || 'Requesting standing approval for repeated action class';
          rows.push('<tr>'
            + '<td class="ent-mono ent-muted">AUTONOMY</td>'
            + '<td><div class="ent-cell-title">' + esc(ac) + '</div><div class="ent-cell-sub">' + esc(detail) + '</div></td>'
            + '<td class="ent-hide-sm"><span class="ent-status-tag ent-status-info">GRANT</span></td>'
            + '<td class="ent-cell-actions">'
            + '  <button type="button" class="btn ent-btn-xs" data-attention-grant="approve" data-grant-id="' + esc(gr.id || '') + '">Grant</button>'
            + '  <button type="button" class="btn secondary ent-btn-xs" data-attention-grant="deny" data-grant-id="' + esc(gr.id || '') + '">Decline</button>'
            + '  <button type="button" class="btn secondary ent-btn-xs ent-hide-sm" data-ask-agent="' + esc('Explain why you are requesting autonomy for: ' + ac) + '">Discuss</button>'
            + '</td></tr>');
        });

        ideas.forEach(function(idea) {
          var title = idea.title || 'Agent suggestion';
          var body = idea.summary || idea.rationale || '';
          rows.push('<tr>'
            + '<td class="ent-mono ent-muted">PROPOSAL</td>'
            + '<td><div class="ent-cell-title">' + esc(title) + '</div><div class="ent-cell-sub">' + esc(body) + '</div></td>'
            + '<td class="ent-hide-sm"><span class="ent-status-tag ent-status-info">PROPOSED</span></td>'
            + '<td class="ent-cell-actions">'
            + '  <button type="button" class="btn ent-btn-xs" data-attention-idea="accept" data-idea-id="' + esc(idea.id || '') + '">Approve</button>'
            + '  <button type="button" class="btn secondary ent-btn-xs" data-attention-idea="reject" data-idea-id="' + esc(idea.id || '') + '">Decline</button>'
            + '  <button type="button" class="btn secondary ent-btn-xs ent-hide-sm" data-ask-agent="' + esc('Tell me more about your proposal: ' + title) + '">Discuss</button>'
            + '</td></tr>');
        });

        rules.forEach(function(rule) {
          var text = rule.rule_text || rule.summary || 'Proposed rule change';
          rows.push('<tr>'
            + '<td class="ent-mono ent-muted">RULE</td>'
            + '<td><div class="ent-cell-title">Policy Rule Suggestion</div><div class="ent-cell-sub">' + esc(text) + '</div></td>'
            + '<td class="ent-hide-sm"><span class="ent-status-tag ent-status-info">PENDING</span></td>'
            + '<td class="ent-cell-actions">'
            + '  <button type="button" class="btn ent-btn-xs" data-attention-rule="approve" data-rule-id="' + esc(rule.id || '') + '">Approve</button>'
            + '  <button type="button" class="btn secondary ent-btn-xs" data-attention-rule="reject" data-rule-id="' + esc(rule.id || '') + '">Decline</button>'
            + '  <button type="button" class="btn secondary ent-btn-xs ent-hide-sm" data-ask-agent="' + esc('Explain this rule suggestion: ' + text) + '">Discuss</button>'
            + '</td></tr>');
        });

        reviews.slice(0, 25).forEach(function(item) {
          var text = item.content || item.fact || item.summary || '';
          var src = item.source_tool || item.source || 'outside source';
          rows.push('<tr>'
            + '<td class="ent-mono ent-muted">MEMORY</td>'
            + '<td><div class="ent-cell-title">Source: ' + esc(src) + '</div><div class="ent-cell-sub">' + esc(text) + '</div></td>'
            + '<td class="ent-hide-sm"><span class="ent-status-tag">REVIEW</span></td>'
            + '<td class="ent-cell-actions">'
            + '  <button type="button" class="btn ent-btn-xs" data-attention-mem="approve" data-mem-id="' + esc(item.id || '') + '">Confirm</button>'
            + '  <button type="button" class="btn secondary ent-btn-xs" data-attention-mem="reject" data-mem-id="' + esc(item.id || '') + '">Ignore</button>'
            + '  <button type="button" class="btn secondary ent-btn-xs ent-hide-sm" data-ask-agent="' + esc('Where did you learn this and should we keep it: ' + text) + '">Discuss</button>'
            + '</td></tr>');
        });

        var tableBody = rows.length === 0
          ? '<div class="ent-empty-row">No pending approvals, proposals, or memory reviews.</div>'
          : '<div class="ent-table-wrap"><table class="ent-table"><thead><tr><th>Type</th><th>Item</th><th class="ent-hide-sm">Status</th><th class="ent-right">Actions</th></tr></thead><tbody>' + rows.join('') + '</tbody></table></div>';

        return '<div class="ent-page">'
          + '<div class="ent-subbar">'
          + '  <div class="ent-subbar-left"><span class="ent-subbar-title">Approvals &amp; Review Queue</span><span class="ent-mono ent-muted">(' + total + ')</span></div>'
          + '  <div class="ent-subbar-right"><button type="button" class="btn secondary ent-btn-xs" data-nav-page="chat">Return to Workspace</button></div>'
          + '</div>'
          + '<div class="ent-page-body">' + tableBody + '</div>'
          + '</div>';
      });
    }
  });
