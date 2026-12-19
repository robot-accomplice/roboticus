  Object.assign(App, {
    renderConnections: function() {
      var self = this;
      if (!self._channelsSnapshot) self._wsSubscribe(['channels']);
      if (!self._skillsSnapshot) self._wsSubscribe(['skills']);
      return Promise.resolve().then(function() {
        var chSnap = self._channelsSnapshot || {};
        var channels = Array.isArray(chSnap.channels) ? chSnap.channels : [];
        var skills = (self._skillsSnapshot && self._skillsSnapshot.skills) || [];
        var enabledSkills = skills.filter(function(s) { return s && s.enabled; });

        var catalog = [
          { key: 'telegram', label: 'Telegram', scope: 'Direct operator messaging' },
          { key: 'email', label: 'Email', scope: 'Inbox read + approval-gated send' },
          { key: 'calendar', label: 'Calendar', scope: 'Event read & scheduling' },
          { key: 'slack', label: 'Slack', scope: 'Channel & thread monitoring' },
          { key: 'whatsapp', label: 'WhatsApp', scope: 'Mobile & web messaging' },
          { key: 'discord', label: 'Discord', scope: 'Server & DM messaging' },
          { key: 'signal', label: 'Signal', scope: 'Encrypted messaging' },
          { key: 'voice', label: 'Voice', scope: 'Spoken input & synthesis' }
        ];

        var chMap = {};
        channels.forEach(function(c) {
          if (c && c.name) chMap[String(c.name).toLowerCase()] = c;
        });

        var chRows = catalog.map(function(item) {
          var live = chMap[item.key] || {};
          var connected = !!(live.enabled || live.connected || (live.status && String(live.status).indexOf('enabled') > -1));
          var prompt = connected
            ? ('Review my ' + item.label + ' connection status and configuration.')
            : ('Help me configure and enable ' + item.label + '.');
          return '<tr>'
            + '<td class="ent-cell-title">' + esc(item.label) + '</td>'
            + '<td class="ent-mono ' + (connected ? 'ent-status-ok' : 'ent-muted') + '">' + (connected ? 'CONNECTED' : 'DISABLED') + '</td>'
            + '<td class="ent-muted ent-hide-sm">' + esc(item.scope) + '</td>'
            + '<td class="ent-cell-actions"><button type="button" class="btn ' + (connected ? 'secondary ' : '') + 'ent-btn-xs" data-ask-agent="' + esc(prompt) + '">' + (connected ? 'Manage via Agent' : 'Configure via Agent') + '</button></td>'
            + '</tr>';
        }).join('');

        var skillRows = enabledSkills.length === 0
          ? '<div class="ent-empty-row">No capabilities enabled.</div>'
          : '<div class="ent-cap-list">' + enabledSkills.slice(0, 30).map(function(s) {
              return '<span class="ent-cap-item ent-mono">' + esc(s.name || s.id || '') + '</span>';
            }).join('') + '</div>';

        return '<div class="ent-page">'
          + '<div class="ent-subbar">'
          + '  <div class="ent-subbar-left"><span class="ent-subbar-title">Channels &amp; Capabilities</span></div>'
          + '  <div class="ent-subbar-right"><button type="button" class="btn secondary ent-btn-xs" data-switch-operator="integrations">Operator Settings</button></div>'
          + '</div>'
          + '<div class="ent-page-body ent-stack">'
          + '  <div>'
          + '    <div class="ent-section-label">CHANNELS</div>'
          + '    <div class="ent-table-wrap"><table class="ent-table"><thead><tr><th>Channel</th><th>Status</th><th class="ent-hide-sm">Scope</th><th class="ent-right">Action</th></tr></thead><tbody>' + chRows + '</tbody></table></div>'
          + '  </div>'
          + '  <div>'
          + '    <div class="ent-section-row">'
          + '      <div class="ent-section-label">ENABLED CAPABILITIES (' + enabledSkills.length + ')</div>'
          + '      <button type="button" class="btn secondary ent-btn-xs" data-switch-operator="skills">Manage All Skills</button>'
          + '    </div>'
          + skillRows
          + '  </div>'
          + '</div>'
          + '</div>';
      });
    }
  });
