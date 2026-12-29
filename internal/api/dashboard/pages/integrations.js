  Object.assign(App, {
    renderIntegrations: function() {
      var self = this;
      if (!this._channelsSnapshot) this._wsSubscribe(['channels']);
      // Channel CONFIG now lives on Integrations alongside live health (operator IA),
      // so the page needs the config snapshot (shared draft source + schema) like
      // Settings does. Subscribe to 'config' so draft.channels.* and the schema are
      // present for the relocated editor + save-bar.
      if (!this._configSnapshot) this._wsSubscribe(['config']);
      return Promise.resolve(this._channelsSnapshot || { channels: [], dead_letters: [] }).then(function(res) {
        var channels = res.channels || [];
        var pendingTests = res.pending_tests || {};
        var html = '<h3>Integrations</h3><p style="color:var(--muted);font-size:0.875rem;margin-bottom:1rem">Channel adapters, health status, and message statistics.</p>';
        if (!channels.length) {
          html += '<div class="card"><p style="color:var(--muted)">No channel integrations configured.</p></div>';
        } else {
          // Compact one-line rows (name + status + Received/Sent + inline TEST),
          // replacing the oversized cards with a stranded TEST button.
          html += '<div style="display:flex;flex-direction:column;gap:0.4rem">';
          channels.forEach(function(ch) {
            var st = channelStatus(ch);
            var badge = statusBadgeHTML(st.kind, st.label);
            html += '<div class="card" style="display:flex;align-items:center;gap:0.9rem;padding:0.55rem 0.85rem;flex-wrap:wrap">';
            html += '<strong style="font-size:0.95rem;text-transform:capitalize;min-width:7rem">' + esc(ch.name) + '</strong>';
            html += badge;
            html += '<span style="font-size:0.8rem;color:var(--muted)">Received: ' + (ch.messages_received || 0) + ' · Sent: ' + (ch.messages_sent || 0) + (ch.error_count ? ' · Errors: ' + ch.error_count : '') + '</span>';
            html += '<span style="margin-left:auto;display:inline-flex;align-items:center;gap:0.4rem">' + channelTestControlHTML(ch.name, pendingTests[ch.name]) + '</span>';
            if (ch.last_error) html += '<div style="color:var(--error);font-size:0.78rem;flex-basis:100%">' + errorDetailsHtml(ch.last_error) + '</div>';
            html += '</div>';
          });
          html += '</div>';
        }

        // Dead letter queue section.
        return Promise.resolve().then(function() {
          var dls = res.dead_letters || [];
          if (dls.length) {
            html += '<h4 style="margin-top:2rem">Dead Letter Queue (' + dls.length + ')</h4>';
            html += '<table class="dt"><thead><tr><th>Channel</th><th>Recipient</th><th>Error</th><th>Created</th><th></th></tr></thead><tbody>';
            dls.forEach(function(dl) {
              html += '<tr>';
              html += '<td>' + esc(dl.channel || '') + '</td>';
              html += '<td>' + esc(dl.recipient || '') + '</td>';
              html += '<td style="font-size:0.8rem;color:var(--error);max-width:300px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">' + esc(dl.error || '') + '</td>';
              html += '<td style="font-size:0.8rem">' + esc((dl.created_at || '').slice(0, 19)) + '</td>';
              html += '<td><button class="btn secondary" style="font-size:0.7rem" data-dead-letter-replay="' + esc(dl.id) + '">Replay</button></td>';
              html += '</tr>';
            });
            html += '</tbody></table>';
          }
          // ── Relocated channel configuration editor (operator IA) ──
          // Editable channel config moved here from Settings. It reads/writes the same
          // shared draft as Settings did; the save-bar persists edits in place so the
          // user never has to leave Integrations. Render only once the config snapshot
          // is present (the editor reads the shared draft + schema).
          if (typeof _cachedConfig !== 'undefined' && _cachedConfig) {
            html += '<div style="margin-top:2rem">' + self._renderChannelConfigEditor() + '</div>' + self._renderSettingsSaveBar();
          } else {
            html += '<div style="margin-top:2rem"><div class="skeleton" style="height:160px"></div></div>';
          }
          return html;
        });
      });
    },

  });
