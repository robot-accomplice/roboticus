  Object.assign(App, {
    // --- MCP Server Management ---
    _mcpEnrichStatuses: function() {
      Promise.resolve(App._mcpSnapshot || { servers: [] }).then(function(data) {
        var servers = (data && data.servers) || [];
        servers.forEach(function(srv) {
          var statusEl = document.getElementById('mcp-status-' + srv.name);
          var toolsEl = document.getElementById('mcp-tools-' + srv.name);
          if (statusEl) {
            if (srv.connected) {
              statusEl.className = 'badge success';
              statusEl.textContent = 'connected';
            } else {
              statusEl.className = 'badge muted';
              statusEl.textContent = 'disconnected';
            }
          }
          if (toolsEl && srv.tool_count > 0) {
            toolsEl.className = 'badge';
            toolsEl.style.cssText = 'background:rgba(139,92,246,0.15);color:#a78bfa';
            toolsEl.textContent = srv.tool_count + ' tool' + (srv.tool_count === 1 ? '' : 's');
          } else if (toolsEl) {
            toolsEl.textContent = '';
          }
        });
      }).catch(function() {});
    },
    _mcpCloseMod: function() {
      var m = document.getElementById('mcp-server-modal');
      if (m) m.remove();
    },
    _mcpBrowseCatalog: function() {
      var self = this;
      self._mcpCloseMod();
      var modal = document.createElement('div');
      modal.id = 'mcp-server-modal';
      modal.style.cssText = 'position:fixed;inset:0;z-index:1000;background:rgba(0,0,0,0.65);display:flex;align-items:center;justify-content:center;padding:1.5rem';

      var contentHtml = '<div style="width:min(700px,100%);background:var(--bg);border:1px solid var(--border);border-radius:8px;box-shadow:0 20px 40px color-mix(in srgb, var(--shadow-ink) 45%, transparent);display:flex;flex-direction:column;max-height:calc(100vh - 3rem);overflow:auto">'
        + '<div style="display:flex;align-items:center;justify-content:space-between;padding:0.75rem 1rem;border-bottom:1px solid var(--border-ghost)">'
        + '<h3 style="font-size:0.8125rem;text-transform:uppercase;letter-spacing:0.06em;margin:0">MCP Server Catalog</h3>'
        + '<button data-mcp-modal-close style="background:none;border:none;color:var(--muted);font-size:1.25rem;cursor:pointer;font-family:var(--font)">x</button></div>'
        + '<div style="padding:1rem" id="mcp-catalog-body"><div style="color:var(--muted);font-size:0.8125rem">Loading catalog...</div></div></div>';

      modal.innerHTML = contentHtml;
      document.body.appendChild(modal);
      modal.addEventListener('click', function(ev) {
        if (ev.target === modal || ev.target.closest('[data-mcp-modal-close]')) { self._mcpCloseMod(); }
        var addBtn = ev.target.closest('[data-mcp-catalog-add]');
        if (addBtn) {
          var idx = Number(addBtn.getAttribute('data-mcp-catalog-add'));
          if (self._mcpCatalogData && self._mcpCatalogData[idx]) {
            self._mcpCloseMod();
            var tpl = self._mcpCatalogData[idx];
            self._mcpOpenModal(null, {
              name: tpl.id,
              transport: tpl.transport || 'stdio',
              command: tpl.command || '',
              args: tpl.args || [],
              url: tpl.url || '',
              env: tpl.env || {},
              auth_token_env: '',
              enabled: true,
              _setup_notes: tpl.setup_notes || ''
            });
          }
        }
      });

      App._wsControlRequest('mcp.catalog.list', {}, 30000)
        .then(function(data) {
          var servers = data.servers || [];
          self._mcpCatalogData = servers;
          // Check which are already configured.
          var draft = self._getSettingsDraft();
          var configured = {};
          if (draft.mcp && Array.isArray(draft.mcp.servers)) {
            draft.mcp.servers.forEach(function(s) { configured[s.name] = true; });
          }
          var body = document.getElementById('mcp-catalog-body');
          if (!body) return;
          if (servers.length === 0) {
            body.textContent = 'No servers in catalog.';
            return;
          }
          // Group by registry, then by category within each registry.
          var byRegistry = {};
          servers.forEach(function(s, i) {
            s._idx = i;
            var reg = s.registry_label || s.registry || 'local';
            if (!byRegistry[reg]) byRegistry[reg] = {};
            var cat = s.category || 'other';
            if (!byRegistry[reg][cat]) byRegistry[reg][cat] = [];
            byRegistry[reg][cat].push(s);
          });
          var html = '';
          var regKeys = Object.keys(byRegistry).sort();
          regKeys.forEach(function(reg) {
            // Subtle registry separator — only shown when multiple registries.
            if (regKeys.length > 1) {
              html += '<div style="margin:0.75rem 0 0.5rem;padding-bottom:0.35rem;border-bottom:1px solid var(--border-ghost)">'
                + '<span style="font-size:0.58rem;text-transform:uppercase;letter-spacing:0.12em;color:var(--accent);font-weight:600">' + esc(reg) + '</span></div>';
            }
            var categories = byRegistry[reg];
            Object.keys(categories).sort().forEach(function(cat) {
              html += '<div style="margin-bottom:1rem"><div style="font-size:0.625rem;text-transform:uppercase;letter-spacing:0.1em;color:var(--muted);margin-bottom:0.5rem">' + esc(cat) + '</div>';
            html += '<div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(280px,1fr));gap:0.5rem">';
            categories[cat].forEach(function(s) {
              var isConfigured = configured[s.id];
              var envKeys = Object.keys(s.env || {}).filter(function(k) { return !s.env[k]; });
              var needsKey = envKeys.length > 0;
              html += '<div style="border:1px solid var(--border-ghost);border-radius:6px;padding:0.6rem;display:flex;flex-direction:column;gap:0.3rem">'
                + '<div style="display:flex;align-items:center;gap:0.4rem"><strong style="font-size:0.82rem;color:var(--text)">' + esc(s.name) + '</strong>'
                + '<span class="badge muted" style="font-size:0.55rem">' + esc(s.transport) + '</span>'
                + (isConfigured ? '<span class="badge success" style="font-size:0.55rem">configured</span>' : '')
                + '</div>'
                + '<div style="font-size:0.72rem;color:var(--muted);line-height:1.35;flex:1">' + esc(s.description) + '</div>'
                + (needsKey ? '<div style="font-size:0.62rem;color:var(--accent)">Requires: ' + esc(envKeys.join(', ')) + '</div>' : '')
                + '<div style="margin-top:auto;padding-top:0.3rem">'
                + (isConfigured
                  ? '<span style="font-size:0.72rem;color:var(--muted)">Already added</span>'
                  : '<button class="btn secondary" data-mcp-catalog-add="' + s._idx + '" style="width:100%;font-size:0.72rem;padding:0.3rem">Add ' + esc(s.name) + '</button>')
                + '</div></div>';
            });
            html += '</div></div>';
            });
          });
          body.innerHTML = html;
        })
        .catch(function(err) {
          var body = document.getElementById('mcp-catalog-body');
          if (body) body.textContent = 'Failed to load catalog: ' + (err.message || err);
        });
    },

    _mcpOpenModal: function(editIdx, template) {
      var self = this;
      self._mcpCloseMod();
      var draft = self._getSettingsDraft();
      if (!draft.mcp) draft.mcp = {};
      if (!Array.isArray(draft.mcp.servers)) draft.mcp.servers = [];
      var isEdit = editIdx != null && editIdx >= 0;
      var srv = isEdit ? (draft.mcp.servers[editIdx] || {}) : (template || {});
      var transport = srv.transport || 'stdio';
      var envStr = '';
      if (srv.env && typeof srv.env === 'object') {
        envStr = Object.keys(srv.env).map(function(k) { return k + '=' + srv.env[k]; }).join('\n');
      }
      var modal = document.createElement('div');
      modal.id = 'mcp-server-modal';
      modal.style.cssText = 'position:fixed;inset:0;z-index:1000;background:rgba(0,0,0,0.65);display:flex;align-items:center;justify-content:center;padding:1.5rem';

      var formHtml = '<div style="width:min(520px,100%);background:var(--bg);border:1px solid var(--border);border-radius:8px;box-shadow:0 20px 40px color-mix(in srgb, var(--shadow-ink) 45%, transparent);display:flex;flex-direction:column;max-height:calc(100vh - 3rem);overflow:auto">'
        + '<div style="display:flex;align-items:center;justify-content:space-between;padding:0.75rem 1rem;border-bottom:1px solid var(--border-ghost)">'
        + '<h3 style="font-size:0.8125rem;text-transform:uppercase;letter-spacing:0.06em;margin:0">' + (isEdit ? 'Edit MCP Server' : 'Add MCP Server') + '</h3>'
        + '<button data-mcp-modal-close style="background:none;border:none;color:var(--muted);font-size:1.25rem;cursor:pointer;font-family:var(--font)">x</button></div>'
        + '<div style="padding:1rem;display:flex;flex-direction:column;gap:0.75rem">';
      // Name
      formHtml += '<div style="display:flex;flex-direction:column;gap:0.25rem"><label style="font-size:0.625rem;text-transform:uppercase;letter-spacing:0.06em;color:var(--muted)">Name *</label>'
        + '<input id="mcp-f-name" class="settings-input" type="text" value="' + esc(srv.name || '') + '" placeholder="e.g. filesystem"' + (isEdit ? ' readonly style="opacity:0.6;cursor:not-allowed"' : '') + '></div>';
      // Transport
      formHtml += '<div style="display:flex;flex-direction:column;gap:0.25rem"><label style="font-size:0.625rem;text-transform:uppercase;letter-spacing:0.06em;color:var(--muted)">Transport</label>'
        + '<select id="mcp-f-transport" class="settings-input" style="appearance:auto"><option value="stdio"' + (transport === 'stdio' ? ' selected' : '') + '>stdio</option><option value="sse"' + (transport === 'sse' ? ' selected' : '') + '>sse</option></select></div>';
      // Stdio fields
      formHtml += '<div id="mcp-f-stdio-fields" style="display:' + (transport === 'stdio' ? 'flex' : 'none') + ';flex-direction:column;gap:0.75rem">'
        + '<div style="display:flex;flex-direction:column;gap:0.25rem"><label style="font-size:0.625rem;text-transform:uppercase;letter-spacing:0.06em;color:var(--muted)">Command</label>'
        + '<input id="mcp-f-command" class="settings-input" type="text" value="' + esc(srv.command || '') + '" placeholder="e.g. npx"></div>'
        + '<div style="display:flex;flex-direction:column;gap:0.25rem"><label style="font-size:0.625rem;text-transform:uppercase;letter-spacing:0.06em;color:var(--muted)">Args (comma-separated)</label>'
        + '<input id="mcp-f-args" class="settings-input" type="text" value="' + esc((srv.args || []).join(', ')) + '" placeholder="e.g. -y, @modelcontextprotocol/server-filesystem, /tmp"></div></div>';
      // SSE fields
      formHtml += '<div id="mcp-f-sse-fields" style="display:' + (transport === 'sse' ? 'flex' : 'none') + ';flex-direction:column;gap:0.75rem">'
        + '<div style="display:flex;flex-direction:column;gap:0.25rem"><label style="font-size:0.625rem;text-transform:uppercase;letter-spacing:0.06em;color:var(--muted)">URL</label>'
        + '<input id="mcp-f-url" class="settings-input" type="text" value="' + esc(srv.url || '') + '" placeholder="https://example.com/mcp/sse"></div></div>';
      // Env vars
      formHtml += '<div style="display:flex;flex-direction:column;gap:0.25rem"><label style="font-size:0.625rem;text-transform:uppercase;letter-spacing:0.06em;color:var(--muted)">Environment Variables (KEY=VALUE, one per line)</label>'
        + '<textarea id="mcp-f-env" class="settings-input" rows="3" style="font-family:var(--font-mono);font-size:0.75rem" placeholder="API_KEY=xxx">' + esc(envStr) + '</textarea></div>';
      // Auth token
      formHtml += '<div style="display:flex;flex-direction:column;gap:0.25rem"><label style="font-size:0.625rem;text-transform:uppercase;letter-spacing:0.06em;color:var(--muted)">Auth Token Env Var Name (optional)</label>'
        + '<input id="mcp-f-auth" class="settings-input" type="text" value="' + esc(srv.auth_token_env || '') + '" placeholder="e.g. MCP_AUTH_TOKEN"></div>';
      // Setup notes from catalog template.
      if (srv._setup_notes) {
        formHtml += '<div style="background:color-mix(in srgb, var(--accent) 10%, transparent);border:1px solid color-mix(in srgb, var(--accent) 30%, transparent);border-radius:6px;padding:0.5rem 0.75rem;font-size:0.75rem;color:var(--text);line-height:1.4">'
          + '<strong style="color:var(--accent)">Setup:</strong> ' + esc(srv._setup_notes) + '</div>';
      }
      // Enabled toggle
      formHtml += '<div style="display:flex;align-items:center;gap:0.5rem"><label class="toggle"><input type="checkbox" id="mcp-f-enabled"' + (isEdit ? (srv.enabled ? ' checked' : '') : ' checked') + '><span class="toggle-track"></span></label>'
        + '<span style="font-size:0.8125rem">Enabled</span></div>';
      // Footer
      formHtml += '</div>'
        + '<div style="display:flex;gap:0.5rem;justify-content:flex-end;padding:0.75rem 1rem;border-top:1px solid var(--border-ghost)">'
        + ((isEdit && srv.url) ? '<button class="btn secondary" id="mcp-modal-oauth" title="Authorize this server via OAuth (no token to paste). Save the server first." style="font-size:0.75rem;padding:0.375rem 0.875rem;margin-right:auto">Connect (OAuth)</button>' : '')
        + '<button class="btn secondary" data-mcp-modal-close style="font-size:0.75rem;padding:0.375rem 0.875rem">Cancel</button>'
        + '<button class="btn" id="mcp-modal-save" style="font-size:0.75rem;padding:0.375rem 0.875rem">' + (isEdit ? 'Update' : 'Add') + '</button></div></div>';

      modal.textContent = '';
      var wrapper = document.createElement('div');
      wrapper.style.cssText = 'width:100%;display:flex;justify-content:center';
      wrapper.insertAdjacentHTML('afterbegin', formHtml);
      modal.appendChild(wrapper);

      modal.addEventListener('change', function(ev) {
        if (ev.target.id === 'mcp-f-transport') {
          var val = ev.target.value;
          var stdioDiv = document.getElementById('mcp-f-stdio-fields');
          var sseDiv = document.getElementById('mcp-f-sse-fields');
          if (stdioDiv) stdioDiv.style.display = val === 'stdio' ? 'flex' : 'none';
          if (sseDiv) sseDiv.style.display = val === 'sse' ? 'flex' : 'none';
        }
      });
      modal.addEventListener('click', function(ev) {
        if (ev.target === modal || ev.target.closest('[data-mcp-modal-close]')) {
          self._mcpCloseMod();
          return;
        }
        if (ev.target.id === 'mcp-modal-save' || ev.target.closest('#mcp-modal-save')) {
          self._mcpSaveFromModal(isEdit ? editIdx : null);
        }
        if (ev.target.id === 'mcp-modal-oauth' || ev.target.closest('#mcp-modal-oauth')) {
          self._mcpStartOAuth(srv.name);
        }
      });
      document.body.appendChild(modal);
      if (!isEdit) {
        var nameField = document.getElementById('mcp-f-name');
        if (nameField) nameField.focus();
      }
    },
    _mcpSaveFromModal: function(editIdx) {
      var self = this;
      var nameEl = document.getElementById('mcp-f-name');
      var transportEl = document.getElementById('mcp-f-transport');
      var commandEl = document.getElementById('mcp-f-command');
      var argsEl = document.getElementById('mcp-f-args');
      var urlEl = document.getElementById('mcp-f-url');
      var envEl = document.getElementById('mcp-f-env');
      var authEl = document.getElementById('mcp-f-auth');
      var enabledEl = document.getElementById('mcp-f-enabled');

      var name = (nameEl && nameEl.value || '').trim();
      if (!name) { toast('Server name is required'); return; }
      var transport = (transportEl && transportEl.value) || 'stdio';
      var command = (commandEl && commandEl.value || '').trim();
      var argsRaw = (argsEl && argsEl.value || '').trim();
      var args = argsRaw ? argsRaw.split(',').map(function(s) { return s.trim(); }).filter(Boolean) : [];
      var url = (urlEl && urlEl.value || '').trim();
      var envRaw = (envEl && envEl.value || '').trim();
      var env = {};
      if (envRaw) {
        envRaw.split('\n').forEach(function(line) {
          var eq = line.indexOf('=');
          if (eq > 0) env[line.substring(0, eq).trim()] = line.substring(eq + 1).trim();
        });
      }
      var authTokenEnv = (authEl && authEl.value || '').trim();
      var enabled = enabledEl ? enabledEl.checked : true;

      if (transport === 'stdio' && !command) { toast('Command is required for stdio transport'); return; }
      if (transport === 'sse' && !url) { toast('URL is required for SSE transport'); return; }

      var entry = { name: name, transport: transport, command: command, args: args, url: url, env: env, enabled: enabled };
      if (authTokenEnv) entry.auth_token_env = authTokenEnv;

      var draft = self._getSettingsDraft();
      if (!draft.mcp) draft.mcp = {};
      if (!Array.isArray(draft.mcp.servers)) draft.mcp.servers = [];
      var isEdit = editIdx != null && editIdx >= 0;
      if (isEdit) {
        draft.mcp.servers[editIdx] = entry;
      } else {
        var dup = draft.mcp.servers.some(function(s) { return s.name === name; });
        if (dup) { toast('A server named "' + name + '" already exists'); return; }
        draft.mcp.servers.push(entry);
      }
      self._settingsDirty = JSON.stringify(draft) !== JSON.stringify(_cachedConfig);
      self._settingsRawText = null;
      self._mcpCloseMod();
      toast(isEdit ? 'Server updated (save to apply)' : 'Server added (save to apply)');
      App.rerender();
    },
    _mcpStartOAuth: function(name) {
      // Non-CLI MCP OAuth via the websocket control seam: the daemon discovers + registers
      // + starts the flow and returns the authorize URL; it completes the localhost callback
      // and stores the token in the background (equivalent to `kopos mcp auth <name>`).
      // Targets the RUNNING config, so the server must already be saved+applied.
      toast('Starting OAuth for "' + name + '"...');
      App._wsControlRequest('mcp.oauth.start', { name: name }, 60000).then(function(r) {
        if (r && r.authorize_url) {
          window.open(r.authorize_url, '_blank', 'noopener');
          toast('Authorize in the opened tab; the server connects after you approve (restart to apply).');
        } else {
          toast('OAuth start failed: ' + ((r && r.error) || 'unknown error'));
        }
      }).catch(function(e) { toast('OAuth start failed: ' + (e && e.message ? e.message : e)); });
    },
    _mcpDeleteServer: function(idx, name) {
      var self = this;
      requestDashboardConfirmation('Delete MCP server "' + name + '"? Save settings to apply.', { confirmLabel: 'Delete' }).then(function(confirmed) {
        if (!confirmed) return;
        var draft = self._getSettingsDraft();
        if (!draft.mcp || !Array.isArray(draft.mcp.servers)) return;
        draft.mcp.servers.splice(idx, 1);
        self._settingsDirty = JSON.stringify(draft) !== JSON.stringify(_cachedConfig);
        self._settingsRawText = null;
        toast('Server removed (save to apply)');
        App.rerender();
      });
    },
    _mcpToggleServer: function(idx) {
      var self = this;
      var draft = self._getSettingsDraft();
      if (!draft.mcp || !Array.isArray(draft.mcp.servers) || !draft.mcp.servers[idx]) return;
      draft.mcp.servers[idx].enabled = !draft.mcp.servers[idx].enabled;
      self._settingsDirty = JSON.stringify(draft) !== JSON.stringify(_cachedConfig);
      self._settingsRawText = null;
      toast('Server ' + (draft.mcp.servers[idx].enabled ? 'enabled' : 'disabled') + ' (save to apply)');
      App.rerender();
    },
    _mcpTestServer: function(name) {
      var btn = document.querySelector('[data-mcp-test="' + name + '"]');
      var statusEl = document.getElementById('mcp-status-' + name);
      if (btn) { btn.disabled = true; btn.textContent = 'Testing...'; }
      // Persistent inline result on the row badge (not just a fleeting toast) so the
      // operator can see exactly what TEST did: reachable + tool count, or why it failed.
      if (statusEl) { statusEl.className = 'badge muted'; statusEl.textContent = 'testing…'; }
      App._wsControlRequest('mcp.server.test', { name: name }, 30000).then(function(resp) {
        if (resp && resp.ok === false) {
          if (statusEl) { statusEl.className = 'badge error'; statusEl.textContent = 'unreachable'; }
          toast('MCP test failed: ' + (resp.error || 'not reachable'));
          return;
        }
        var tools = (resp && resp.tool_count != null) ? resp.tool_count : null;
        if (statusEl) { statusEl.className = 'badge success'; statusEl.textContent = 'reachable' + (tools != null ? ' · ' + tools + ' tools' : ''); }
        toast('MCP server reachable' + (tools != null ? ' (' + tools + ' tools)' : ''));
      }).catch(function(err) {
        if (statusEl) { statusEl.className = 'badge error'; statusEl.textContent = 'test failed'; }
        toast(err.message || 'MCP server test failed');
      }).finally(function() {
        if (btn) { btn.disabled = false; btn.textContent = 'Test'; }
      });
    },
    _mcpRefreshTools: function(name) {
      var btn = document.querySelector('[data-mcp-refresh="' + name + '"]');
      if (btn) { btn.disabled = true; btn.textContent = 'Refreshing...'; }
      App._wsControlRequest('mcp.tools.refresh', { name: name }, 30000).then(function(resp) {
        toast('MCP tools refreshed' + (resp && resp.tool_count != null ? ': ' + resp.tool_count : ''));
        App._mcpSnapshot = null;
        App._wsSubscribe(['mcp']);
      }).catch(function(err) {
        toast(err.message || 'MCP tool refresh failed');
      }).finally(function() {
        if (btn) { btn.disabled = false; btn.textContent = 'Refresh Tools'; }
      });
    },
    renderSettings: function() {
      var self = this;
      var mode = self._settingsMode;
      // Agency authority moved to the Agents page; fall a stale 'agency' settings mode back
      // to the form so it never renders an orphaned/empty tab here.
      if (mode === 'agency') { mode = 'form'; self._settingsMode = 'form'; }
      // ── Design-language helpers (scoped to Settings) ───────────────────────
      // Off-palette colors are banned (§01): error fills use --error at low alpha,
      // caution uses --warning at low alpha. There is no --warning-dim.
      var ERR_FILL = 'color-mix(in srgb, var(--error) 10%, transparent)';     // --error var(--error) @ .10
      var ERR_BORDER = 'color-mix(in srgb, var(--error) 35%, transparent)';  // --error @ .35
      var WARN_FILL = 'rgba(234,179,8,0.1)';      // --warning #eab308 @ .10
      var WARN_BORDER = 'rgba(234,179,8,0.4)';    // --warning @ .40
      // Human-readable label from a snake_case / lowercase config key. The raw key
      // is preserved separately (mono sublabel / tooltip) for the power user.
      var prettyLabel = function(key) {
        var k = String(key == null ? '' : key);
        if (!k) return k;
        return k.replace(/[_\-.]+/g, ' ')
          .replace(/\s+/g, ' ')
          .trim()
          .replace(/\b([a-z])/g, function(m, c) { return c.toUpperCase(); });
      };
      // Caution (warning) banner — used for security-affecting sections.
      var warnBanner = function(text) {
        return '<div style="background:' + WARN_FILL + ';border:1px solid ' + WARN_BORDER + ';border-radius:var(--radius);padding:0.55rem 0.8rem;margin-bottom:0.75rem;font-size:0.78rem;color:var(--warning);display:flex;align-items:center;gap:0.5rem">'
          + '<span aria-hidden="true">⚠</span><span>' + text + '</span></div>';
      };
      if (!self._configSnapshot) {
        self._wsSubscribe(self._wsTopicsForPage ? self._wsTopicsForPage('settings') : ['config', 'models', 'media.devices']);
        return Promise.resolve(renderTopicLoadingCard('config', 'runtime settings'));
      }
      return Promise.resolve(self._configSnapshot).then(function(snapshot) {
        var schemaData = snapshot.schema || {};
        var cfg = normalizeDashboardConfig(snapshot.config || {}, schemaData);
        var caps = snapshot.capabilities || { immutable_sections: ['server', 'a2a'] };
        var rawToml = mode === 'raw' ? (snapshot.raw || '') : null;
        var keystoreStatus = snapshot.keystore || {};
        // Build a lookup index: dotted path -> schema field info.
        var _schemaIndex = {};
        (schemaData.fields || []).forEach(function(f) { _schemaIndex[f.name] = f; });
        self._schemaIndex = _schemaIndex;
        self._schemaFields = schemaData.fields || [];
        cfg._keystore_locked = !keystoreStatus.unlocked;
        self._configCapabilities = caps;
        var immutableSet = {};
        (caps.immutable_sections || []).forEach(function(s) { immutableSet[s] = true; });
        _cachedConfig = cfg;
        if (!self._settingsDraft) self._settingsDraft = deepClone(cfg);
        var draft = self._getSettingsDraft();
        var dirty = self._settingsDirty;
        // Count the changed leaf paths so the save bar can report "N unsaved changes"
        // (E4). Walks draft vs the disk-backed cached config in parallel.
        var dirtyCount = (function() {
          if (mode === 'raw') return dirty ? 1 : 0;
          var n = 0;
          var walk = function(a, b) {
            var keys = {};
            if (a && typeof a === 'object') Object.keys(a).forEach(function(k) { keys[k] = true; });
            if (b && typeof b === 'object') Object.keys(b).forEach(function(k) { keys[k] = true; });
            Object.keys(keys).forEach(function(k) {
              if (k.charAt(0) === '_') return; // internal annotations (_key_status etc.)
              var av = a ? a[k] : undefined, bv = b ? b[k] : undefined;
              var aObj = av && typeof av === 'object' && !Array.isArray(av);
              var bObj = bv && typeof bv === 'object' && !Array.isArray(bv);
              if (aObj || bObj) { walk(aObj ? av : {}, bObj ? bv : {}); }
              else if (JSON.stringify(av) !== JSON.stringify(bv)) { n++; }
            });
          };
          walk(draft, _cachedConfig || {});
          return n;
        })();
        // One control for the three views. A separate Form/TOML pill beside the
        // Form/Access Control tabs showed two "Form" buttons.
        var tabs = '<div class="tabs" style="margin-bottom:1rem">'
          + '<button class="' + (mode === 'form' ? 'active' : '') + '" data-settings-mode="form">Form</button>'
          // The config file editor and the authority matrix are expert views: grouped apart
          // under an "Advanced" marker so the form reads as the normal path.
          + '<span class="tabs-group-label" aria-hidden="true">Advanced</span>'
          + '<button class="' + (mode === 'raw' ? 'active' : '') + '" data-settings-mode="raw" title="Edit kopos.toml directly">Config file (TOML)</button>'
          + '<button class="' + (mode === 'access' ? 'active' : '') + '" data-settings-mode="access" title="Authority matrix: who may use which tools">Access Control</button>'
          + '</div>';
        // ── Signature sticky save bar (E4) ────────────────────────────────────
        // Appears only when dirty; reports the pending-change count and offers
        // Discard / Save to disk / Apply to runtime. Apply runs a confirm step
        // first. The action buttons keep their canonical ids (#settings-save /
        // #settings-apply / #settings-cancel) so the existing delegated handlers
        // and the live enable/disable logic continue to drive them unchanged.
        var actions = self._renderSettingsSaveBar();

        // ── Page info strip (D1) ──────────────────────────────────────────────
        // The shell header breadcrumb already reads SETTINGS, so the page does not
        // repeat a large title (it would render twice). It opens with a single
        // dismissible info strip matching the hero, and caps content at 1080px.
        var infoStrip = self._settingsInfoDismissed
          ? ''
          : '<div id="settings-info-strip" style="margin-bottom:1.1rem;padding:0.75rem 1rem;background:linear-gradient(100deg,var(--accent-dim),transparent);border:1px solid var(--border-ghost);border-radius:var(--radius);display:flex;align-items:center;justify-content:space-between;gap:0.75rem">'
            + '<div style="display:flex;align-items:center;gap:0.7rem;font-size:0.8rem;color:var(--muted)"><span style="width:18px;height:18px;border-radius:50%;border:1.4px solid var(--accent);color:var(--accent);display:flex;align-items:center;justify-content:center;font-size:0.7rem;flex-shrink:0">i</span><span>Edit runtime configuration safely. Identity, runtime, access &amp; agency live here; model routing, providers &amp; embedding config live on the <a href="#models" style="color:var(--text);font-weight:600;text-decoration:none">Models</a> page.</span></div>'
            + '<button type="button" aria-label="Dismiss" style="background:none;border:none;color:var(--outline);font-size:1rem;line-height:1;padding:0.2rem 0.4rem;cursor:pointer" data-settings-info-dismiss="1">✕</button>'
            + '</div>';
        // Cap content width to 1080px (hero) and align top with the nav (no leading
        // spacer). Prepend the info strip to the tab row for all sub-views.
        tabs = '<div style="max-width:1080px">' + infoStrip + tabs + '</div>';

        if (mode === 'raw') {
          var rawText = self._settingsRawText != null ? self._settingsRawText : String(rawToml || '');
          return tabs + '<div class="settings-editor settings-editor-fullheight"><div class="json-editor-wrap"><pre class="json-highlight" id="settings-raw-highlight" aria-hidden="true"></pre><textarea id="settings-raw-editor" spellcheck="false">' + esc(rawText) + '</textarea><div class="json-editor-focus-ring"></div></div><div class="settings-lint ok">\u2713 Raw TOML from disk-backed config</div></div>' + actions;
        }

        if (mode === 'models') {
          // Retired (C2): model management moved to the dedicated Models page. Redirect
          // instead of the old editor (no capability lost — Models → Routing covers
          // reorder/make-primary/add/remove + metascore; Providers covers sources).
          return tabs + '<div class="settings-form" style="max-width:1080px"><div class="settings-section"><div class="settings-section-title">Model management</div><div style="padding:14px 16px;border:1px solid var(--accent-glow);background:var(--accent-dim);border-radius:5px;font-size:0.84rem;display:flex;align-items:center;gap:10px;flex-wrap:wrap"><span style="color:var(--accent);font-size:1rem">⤳</span><span style="flex:1;min-width:220px">Model management has moved to the <a href="#models" style="color:var(--accent);font-weight:600;text-decoration:none">Models</a> page — routing (reorder, make-primary, add/remove, metascore weights), local runtime, comparison, providers, and the HuggingFace catalog.</span><a href="#models" class="btn" style="font-size:0.64rem;text-decoration:none">Open Models</a></div></div></div>';
        }

        if (mode === 'access') {
          var sec = draft.security || {};
          // Canonical Go source: authLevels must match core.ValidAuthorityNames() settable set {External, Peer, SelfGenerated, Operator}
          // (Operator is the top; "Creator" is a legacy accepted-but-not-offered alias, deliberately NOT in this dropdown).
          // ceilLevels must match core.ValidThreatCautionCeilings() {External, Peer, SelfGenerated} (a ceiling must be below Operator). Keep both in sync.
          var authLevels = [['External','External \u2014 safe tools only'],['Peer','Peer \u2014 safe + caution'],['SelfGenerated','SelfGenerated \u2014 safe + caution + dangerous'],['Operator','Operator \u2014 full access']];
          var ceilLevels = [['External','External \u2014 safe tools only'],['Peer','Peer \u2014 safe + caution'],['SelfGenerated','SelfGenerated \u2014 safe + caution + dangerous']];
          var mkOpts = function(levels, cur) { return levels.map(function(l) { return '<option value="' + l[0] + '"' + (cur === l[0] ? ' selected' : '') + '>' + l[1] + '</option>'; }).join(''); };
          var accHtml = '';
          accHtml += '<div class="settings-section"><div class="settings-section-title">Authority Matrix</div>'
            + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.75rem">What each authority level can do:</div>'
            + '<table style="width:100%;font-size:0.72rem;border-collapse:collapse">'
            + '<thead><tr style="border-bottom:1px solid var(--border)"><th style="text-align:left;padding:0.35rem 0.5rem">Level</th><th style="text-align:center;padding:0.35rem">Safe</th><th style="text-align:center;padding:0.35rem">Caution</th><th style="text-align:center;padding:0.35rem">Dangerous</th><th style="text-align:center;padding:0.35rem">Forbidden</th></tr></thead>'
            + '<tbody>'
            + '<tr style="border-bottom:1px solid var(--border)"><td style="padding:0.35rem 0.5rem"><strong>Operator</strong></td><td style="text-align:center"><span style="color:var(--success)" title="granted">\u2713</span></td><td style="text-align:center"><span style="color:var(--success)" title="granted">\u2713</span></td><td style="text-align:center"><span style="color:var(--success)" title="granted">\u2713</span></td><td style="text-align:center"><span style="color:var(--outline)" title="not granted">\u2715</span></td></tr>'
            + '<tr style="border-bottom:1px solid var(--border)"><td style="padding:0.35rem 0.5rem"><strong>SelfGenerated</strong></td><td style="text-align:center"><span style="color:var(--success)" title="granted">\u2713</span></td><td style="text-align:center"><span style="color:var(--success)" title="granted">\u2713</span></td><td style="text-align:center"><span style="color:var(--success)" title="granted">\u2713</span></td><td style="text-align:center"><span style="color:var(--outline)" title="not granted">\u2715</span></td></tr>'
            + '<tr style="border-bottom:1px solid var(--border)"><td style="padding:0.35rem 0.5rem"><strong>Peer</strong></td><td style="text-align:center"><span style="color:var(--success)" title="granted">\u2713</span></td><td style="text-align:center"><span style="color:var(--success)" title="granted">\u2713</span></td><td style="text-align:center"><span style="color:var(--outline)" title="not granted">\u2715</span></td><td style="text-align:center"><span style="color:var(--outline)" title="not granted">\u2715</span></td></tr>'
            + '<tr><td style="padding:0.35rem 0.5rem"><strong>External</strong></td><td style="text-align:center"><span style="color:var(--success)" title="granted">\u2713</span></td><td style="text-align:center"><span style="color:var(--outline)" title="not granted">\u2715</span></td><td style="text-align:center"><span style="color:var(--outline)" title="not granted">\u2715</span></td><td style="text-align:center"><span style="color:var(--outline)" title="not granted">\u2715</span></td></tr>'
            + '</tbody></table>'
            + '<div style="font-size:0.68rem;color:var(--muted);margin-top:0.5rem">'
            + '<strong>Safe:</strong> conversation, summarization, web search. '
            + '<strong>Caution:</strong> read_file, write_file, delegation. '
            + '<strong>Dangerous:</strong> run_script, shell execution.'
            + '</div></div>';
          accHtml += '<div class="settings-section"><div class="settings-section-title">Security Policy</div>'
            + warnBanner('Changes here affect system security. Review carefully before you Save to disk or Apply to runtime.')
            + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.75rem">'
            + 'Authority resolution: effective = min(max(positive grants\u2026), min(negative ceilings\u2026))'
            + '</div>';
          var fsSecForPolicy = (sec.filesystem || {});
          var denyEmpty = fsSecForPolicy.deny_on_empty_allowlist !== false;
          accHtml += '<div class="settings-row"><div class="settings-label">Deny on empty allow-list</div>'
            + '<div class="settings-toggle-wrap"><label class="toggle">'
            + '<input type="checkbox" data-settings-path="security.filesystem.deny_on_empty_allowlist"' + (denyEmpty ? ' checked' : '') + '>'
            + '<span class="toggle-track"></span></label>'
            + '<span class="settings-toggle-label">' + (denyEmpty ? 'On' : 'Off') + '</span></div></div>'
            + '<div style="font-size:0.72rem;color:var(--muted);margin:0.25rem 0 0.7rem 0;line-height:1.45">'
            + 'When enabled, channels with no allow-list entries reject all messages (secure default). When disabled, empty allow-lists permit all senders.'
            + '</div>';
          var alAuth = sec.allowlist_authority || 'Peer';
          accHtml += '<div class="settings-row"><div class="settings-label">Allow-list authority</div>'
            + '<select class="settings-input" data-settings-path="security.allowlist_authority" style="max-width:280px">'
            + mkOpts(authLevels, alAuth) + '</select></div>'
            + '<div style="font-size:0.72rem;color:var(--muted);margin:0.25rem 0 0.7rem 0;line-height:1.45">'
            + 'Authority granted to senders who pass a channel\u2019s allow-list check.'
            + '</div>';
          var trAuth = sec.trusted_authority || 'Operator';
          accHtml += '<div class="settings-row"><div class="settings-label">Trusted sender authority</div>'
            + '<select class="settings-input" data-settings-path="security.trusted_authority" style="max-width:280px">'
            + mkOpts(authLevels, trAuth) + '</select></div>'
            + '<div style="font-size:0.72rem;color:var(--muted);margin:0.25rem 0 0.7rem 0;line-height:1.45">'
            + 'Authority granted to senders listed in channels.trusted_sender_ids.'
            + '</div>';
          var apiAuth = sec.api_authority || 'Operator';
          accHtml += '<div class="settings-row"><div class="settings-label">API authority</div>'
            + '<select class="settings-input" data-settings-path="security.api_authority" style="max-width:280px">'
            + mkOpts(authLevels, apiAuth) + '</select></div>'
            + '<div style="font-size:0.72rem;color:var(--muted);margin:0.25rem 0 0.7rem 0;line-height:1.45">'
            + 'Authority for HTTP API and WebSocket requests.'
            + '</div>';
          var threatCeil = sec.threat_caution_ceiling || 'External';
          accHtml += '<div class="settings-row"><div class="settings-label">Threat scanner ceiling</div>'
            + '<select class="settings-input" data-settings-path="security.threat_caution_ceiling" style="max-width:280px">'
            + mkOpts(ceilLevels, threatCeil) + '</select></div>'
            + '<div style="font-size:0.72rem;color:var(--muted);margin:0.25rem 0 0.7rem 0;line-height:1.45">'
            + 'Maximum authority when the threat scanner flags input as Caution. Must be below Operator.'
            + '</div>';
          accHtml += '</div>';

          // ── Filesystem Security section ────────────────────────────
          var fsSec = (sec.filesystem || {});
          var wsOnly = fsSec.workspace_only !== false;
          var scriptConf = fsSec.script_fs_confinement !== false;
          var protectedPaths = (fsSec.protected_paths || []).join('\n');
          var extraProtected = (fsSec.extra_protected_paths || []).join('\n');
          var scriptAllowed = (fsSec.script_allowed_paths || []).join('\n');

          accHtml += '<div class="settings-section"><div class="settings-section-title">Filesystem Security</div>'
            + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.75rem">'
            + 'Controls filesystem access for agent tools and skill scripts.'
            + '</div>';

          accHtml += '<div class="settings-row"><div class="settings-label">Workspace-only mode</div>'
            + '<div class="settings-toggle-wrap"><label class="toggle">'
            + '<input type="checkbox" data-settings-path="security.filesystem.workspace_only"' + (wsOnly ? ' checked' : '') + '>'
            + '<span class="toggle-track"></span></label>'
            + '<span class="settings-toggle-label">' + (wsOnly ? 'On' : 'Off') + '</span></div></div>'
            + '<div style="font-size:0.72rem;color:var(--muted);margin:0.25rem 0 0.7rem 0;line-height:1.45">'
            + 'Restrict agent file tools to the workspace directory. Absolute paths outside workspace are denied.'
            + '</div>';

          accHtml += '<div class="settings-row"><div class="settings-label">Script FS confinement</div>'
            + '<div class="settings-toggle-wrap"><label class="toggle">'
            + '<input type="checkbox" data-settings-path="security.filesystem.script_fs_confinement"' + (scriptConf ? ' checked' : '') + '>'
            + '<span class="toggle-track"></span></label>'
            + '<span class="settings-toggle-label">' + (scriptConf ? 'On' : 'Off') + '</span></div></div>'
            + '<div style="font-size:0.72rem;color:var(--muted);margin:0.25rem 0 0.7rem 0;line-height:1.45">'
            + 'OS-level sandbox for skill scripts (macOS sandbox-exec). Confines writes to workspace + /tmp.'
            + '</div>';

          accHtml += '<div class="settings-row" style="align-items:start"><div class="settings-label" style="padding-top:0.3rem">Protected paths</div>'
            + '<textarea class="settings-input" data-settings-path="security.filesystem.protected_paths" data-settings-array="1" '
            + 'rows="6" style="font-family:var(--font-mono);font-size:0.7rem;resize:vertical"'
            + ' placeholder="One pattern per line">' + esc(protectedPaths) + '</textarea></div>'
            + '<div style="font-size:0.72rem;color:var(--muted);margin:0.25rem 0 0.7rem 0;line-height:1.45">'
            + 'Blacklisted path patterns (case-insensitive substring match). One per line.'
            + '</div>';

          accHtml += '<div class="settings-row" style="align-items:start"><div class="settings-label" style="padding-top:0.3rem">Extra protected paths</div>'
            + '<textarea class="settings-input" data-settings-path="security.filesystem.extra_protected_paths" data-settings-array="1" '
            + 'rows="3" style="font-family:var(--font-mono);font-size:0.7rem;resize:vertical"'
            + ' placeholder="Your custom patterns (merged with defaults)">' + esc(extraProtected) + '</textarea></div>'
            + '<div style="font-size:0.72rem;color:var(--muted);margin:0.25rem 0 0.7rem 0;line-height:1.45">'
            + 'Additional patterns merged with the default list above.'
            + '</div>';

          accHtml += '<div class="settings-row" style="align-items:start"><div class="settings-label" style="padding-top:0.3rem">Script allowed paths</div>'
            + '<textarea class="settings-input" data-settings-path="security.filesystem.script_allowed_paths" data-settings-array="1" '
            + 'rows="2" style="font-family:var(--font-mono);font-size:0.7rem;resize:vertical"'
            + ' placeholder="Absolute paths scripts may write to (one per line)">' + esc(scriptAllowed) + '</textarea></div>'
            + '<div style="font-size:0.72rem;color:var(--muted);margin:0.25rem 0 0.7rem 0;line-height:1.45">'
            + 'Additional absolute paths that sandboxed scripts may access for writing. One per line.'
            + '</div>';

          accHtml += '</div>';

          accHtml += '<div class="settings-section"><div class="settings-section-title">How Claims Are Resolved</div>'
            + '<div style="font-size:0.72rem;line-height:1.6;color:var(--text)">'
            + '<strong>Positive grants</strong> OR across layers \u2014 any layer can grant authority (best grant wins):<br>'
            + '<span style="color:var(--muted)">\u2022 Channel allow-list \u2192 allow-list authority &nbsp;\u2022 trusted_sender_ids \u2192 trusted authority &nbsp;\u2022 API key \u2192 API authority</span><br><br>'
            + '<strong>Negative ceilings</strong> AND across layers \u2014 strictest restriction wins:<br>'
            + '<span style="color:var(--muted)">\u2022 Threat scanner (Caution) \u2192 threat ceiling</span><br><br>'
            + '<strong>Final authority</strong> = min(best grant, strictest ceiling)'
            + '</div></div>';
          return tabs + '<div class="settings-form" style="max-width:1080px">' + accHtml + '</div>' + actions;
        }

        // Build CONFIG_SCHEMA from the struct-driven config snapshot schema.
        // This ensures every field from the Go Config struct appears in the form,
        // even if the live config has no value for it yet.
        var CONFIG_SCHEMA = {};
        (self._schemaFields || []).forEach(function(f) {
          var parts = f.name.split('.');
          var topSection = parts[0];
          if (!CONFIG_SCHEMA[topSection]) CONFIG_SCHEMA[topSection] = {};
          // Build nested structure from dotted path.
          var obj = CONFIG_SCHEMA[topSection];
          for (var pi = 1; pi < parts.length - 1; pi++) {
            if (!obj[parts[pi]] || typeof obj[parts[pi]] !== 'object') obj[parts[pi]] = {};
            obj = obj[parts[pi]];
          }
          if (parts.length > 1) {
            var leaf = parts[parts.length - 1];
            if (obj[leaf] === undefined) obj[leaf] = f['default'];
          }
        });
        // Ensure channels sub-configs exist for the channel UI.
        if (!CONFIG_SCHEMA.channels) CONFIG_SCHEMA.channels = {};
        ['telegram','discord','whatsapp','signal','email','web','voice'].forEach(function(ch) {
          if (CONFIG_SCHEMA.channels[ch] === undefined) CONFIG_SCHEMA.channels[ch] = null;
        });
        // Ensure providers exists as empty object for provider UI.
        if (!CONFIG_SCHEMA.providers) CONFIG_SCHEMA.providers = {};
        Object.keys(CONFIG_SCHEMA).forEach(function(k) {
          if (draft[k] === undefined || draft[k] === null) draft[k] = JSON.parse(JSON.stringify(CONFIG_SCHEMA[k]));
        });

        window.fieldTooltips = {
            // --- Agent & Identity ---
            'name': 'The agent\'s display name, shown in chat and dashboard headers.',
            'id': 'Unique identifier for this agent instance. Used in logs and multi-agent coordination.',
            'workspace': 'Root directory for agent file operations. Tools are sandboxed to this path.',
            'log_level': 'Logging verbosity: trace, debug, info, warn, error.',
            'delegation_enabled': 'Allow this agent to delegate sub-tasks to specialist agents.',
            'delegation_min_complexity': 'Minimum task complexity score (0.0-1.0) before delegation is considered.',
            'delegation_min_utility_margin': 'Minimum expected utility gain to justify delegation overhead.',
            'specialist_creation_requires_approval': 'Require human approval before spawning a new specialist agent.',
            'composition_policy': 'How multi-agent compositions are orchestrated: sequential, parallel, or adaptive.',
            'skill_creation_rigor': 'Rigor level for auto-generated skills: generate, validate, or full.',
            'output_validation_policy': 'Output quality checking: strict (all), sample (random subset), or off.',
            'output_validation_sample_rate': 'Fraction of outputs to validate when policy is "sample" (0.0-1.0).',
            'max_output_retries': 'Maximum retries when output validation fails.',
            'retirement_success_threshold': 'Success rate threshold (0.0-1.0) below which a specialist is retired.',
            'retirement_min_delegations': 'Minimum delegations before retirement evaluation applies.',
            'autonomy_max_react_turns': 'Max consecutive ReAct turns the agent can take autonomously.',
            'autonomy_max_turn_duration_seconds': 'Max seconds per autonomous turn before timeout.',
            // --- Session ---
            'scope_mode': 'Session scoping: agent (global), peer (per-user), or group (per-channel).',
            'ttl_seconds': 'Session time-to-live in seconds. 0 = no expiry.',
            'reset_schedule': 'Cron expression for automatic session resets (e.g. "0 0 * * *" for daily).',
            // --- Server ---
            'port': 'HTTP server port. Default: 18789. Requires restart.',
            'bind': 'Network interface to bind. localhost = local only, 0.0.0.0 = all interfaces.',
            'log_dir': 'Directory for server log files.',
            'cron_max_concurrency': 'Maximum number of cron jobs that can run simultaneously.',
            'api_key': 'API key for authenticating dashboard and API requests.',
            'log_max_days': 'Number of days to retain log files before rotation.',
            'trusted_proxy_cidrs': 'CIDR ranges of trusted reverse proxies for X-Forwarded-For handling.',
            'rate_limit_requests': 'Global rate limit: max requests per window.',
            'rate_limit_window_secs': 'Global rate limit window in seconds.',
            'per_ip_rate_limit_requests': 'Per-IP rate limit: max requests per window.',
            'per_actor_rate_limit_requests': 'Per-actor (authenticated user) rate limit.',
            // --- Models ---
            'primary': 'Primary LLM model in provider/model format (e.g. openai/gpt-4o).',
            'fallbacks': 'Ordered list of fallback models tried when the primary fails.',
            'stream_by_default': 'Stream LLM responses by default for lower perceived latency.',
            'mode': 'Routing strategy: metascore, round_robin, cost_aware, or local_first.',
            'confidence_threshold': 'Minimum confidence score (0.0-1.0) to accept a model\'s response.',
            'estimated_output_tokens': 'Expected output size in tokens for cost estimation.',
            'accuracy_floor': 'Minimum accuracy score before a model is deprioritized.',
            'accuracy_min_obs': 'Minimum observations before accuracy stats are trusted.',
            'cost_aware': 'Factor inference cost into routing decisions.',
            'canary_fraction': 'Fraction of traffic (0.0-1.0) routed to the canary model.',
            'canary_model': 'Model to test with canary traffic for evaluation.',
            'blocked_models': 'Models excluded from routing. Overrides all other routing logic.',
            'per_provider_timeout_seconds': 'Max seconds to wait for a single provider response.',
            'max_fallback_attempts': 'Maximum number of fallback models to try before giving up.',
            'local_first': 'Prefer locally-hosted models when available and capable.',
            // --- Tiered Inference ---
            'enabled': 'Enable or disable this subsystem.',
            'confidence_floor': 'Minimum confidence for the fast tier before escalating to a larger model.',
            'escalation_latency_budget_ms': 'Max latency budget (ms) for tier escalation decisions.',
            // --- Memory ---
            'working_budget': 'Percentage of memory budget allocated to working memory.',
            'episodic_budget': 'Percentage of memory budget allocated to episodic (conversation) memory.',
            'semantic_budget': 'Percentage of memory budget allocated to semantic (knowledge) memory.',
            'procedural_budget': 'Percentage of memory budget allocated to procedural (skill) memory.',
            'relationship_budget': 'Percentage of memory budget allocated to relationship memory.',
            'embedding_provider': 'Provider for generating embeddings (e.g. openai, local).',
            'embedding_model': 'Specific embedding model to use for vector similarity.',
            'hybrid_weight': 'Balance between keyword (0.0) and semantic (1.0) search. Default: 0.5.',
            'ann_index': 'Enable approximate nearest neighbor indexing for faster vector search.',
            'decay_half_life_days': 'Half-life in days for memory recency decay scoring.',
            'similarity_threshold': 'Minimum cosine similarity (0.0-1.0) for memory retrieval matches.',
            'ann_activation_threshold': 'Minimum stored vectors before ANN index activates.',
            // --- Context Budget ---
            'l0': 'Token budget for trivial queries (tier 0). Min: 512.',
            'l1': 'Token budget for low-complexity queries (tier 1).',
            'l2': 'Token budget for moderate-complexity queries (tier 2).',
            'l3': 'Token budget for high-complexity queries (tier 3).',
            'soul_max_context_pct': 'Max context percentage (0.0-1.0) for personality/soul content. Default: 0.4.',
            'channel_minimum': 'Minimum budget tier for channel messages: L0, L1, L2, or L3.',
            // --- Cache ---
            'max_entries': 'Maximum number of cached entries before eviction.',
            'prompt_compression': 'Experimental benchmark-only feature. Not recommended for live use on the current runtime because the history-bearing soak was decisively negative.',
            'compression_target_ratio': 'Used only for controlled prompt-compression comparison runs. Lower = more aggressive compression when the experimental gate is enabled.',
            // --- Security ---
            'workspace_only': 'Restrict all file operations to the workspace directory.',
            'deny_on_empty_allowlist': 'Deny all operations when the allowlist is empty (fail-closed).',
            'allowed_paths': 'Filesystem paths the agent is allowed to read/write.',
            'protected_paths': 'Paths that are read-only even within the workspace.',
            'extra_protected_paths': 'Additional protected paths beyond the defaults.',
            'interpreter_allow': 'Script interpreters allowed for tool execution (e.g. python3, node).',
            'script_allowed_paths': 'Paths accessible to script/plugin execution.',
            // Canonical Go source: core.ValidThreatCautionCeilings() = {External, Peer, SelfGenerated}.
            // The ceiling is an AuthorityLevel cap and must be BELOW Operator, so the top authority is excluded. Keep in sync.
            'threat_caution_ceiling': 'Authority ceiling applied when the threat scanner flags input as Caution: External, Peer, or SelfGenerated. Must be below Operator.',
            // Canonical Go source: core.ValidAuthorityNames() = {External, Peer, SelfGenerated, Operator} (Creator is a legacy alias, accepted but not offered). Keep in sync.
            'allowlist_authority': 'Authority granted to senders who pass a channel allow-list check: External, Peer, SelfGenerated, or Operator.',
            'trusted_authority': 'Authority level granted to trusted sender IDs.',
            'api_authority': 'Authority level granted to API key holders.',
            'script_fs_confinement': 'Confine script file access to the workspace directory only.',
            'trusted_sender_ids': 'Sender/chat IDs that receive elevated trust via TrustedAuthority.',
            'tool_allowed_paths': 'Paths accessible to tool execution (filesystem security).',
            // --- Plugins ---
            'dir': 'Directory to scan for plugin definitions.',
            'allow': 'Allowlist of plugin names permitted to load.',
            'deny': 'Denylist of plugin names blocked from loading.',
            'strict_permissions': 'Require explicit permission grants for each plugin capability.',
            // --- Skills / Script Runtime ---
            'directory': 'Directory containing skill script files.',
            'watch_mode': 'Watch skill directory for changes and auto-reload.',
            'script_timeout_seconds': 'Max execution time in seconds for a single script run.',
            'script_max_output_bytes': 'Max output size in bytes from a script execution.',
            'allowed_interpreters': 'Interpreters permitted for script execution.',
            'sandbox_env': 'Run scripts in a sandboxed environment with restricted syscalls.',
            'hot_reload': 'Automatically reload scripts when files change on disk.',
            'script_max_memory_bytes': 'Maximum memory a script process may consume.',
            'workspace_dir': 'Override workspace directory for script file access.',
            // --- Channels (legacy flat fields) ---
            'telegram_token_env': 'Env var holding the Telegram bot token.',
            'whatsapp_token_env': 'Env var holding the WhatsApp Cloud API token.',
            'discord_token_env': 'Env var holding the Discord bot token.',
            'signal_account': 'Signal phone number for the signal-cli daemon.',
            'signal_daemon_url': 'URL of the signal-cli REST daemon.',
            'email_from_address': 'Default From address for outbound email.',
            // --- Channel sub-configs ---
            'token_env': 'Environment variable name containing the API token.',
            'token_ref': 'Secret reference (e.g. vault path) for the API token.',
            'allowed_chat_ids': 'Chat/group IDs permitted to interact with the bot.',
            'poll_timeout_seconds': 'Long-poll timeout in seconds for message fetching.',
            'webhook_mode': 'Use webhook delivery instead of polling.',
            'webhook_path': 'URL path for receiving webhook callbacks.',
            'webhook_secret': 'Shared secret for webhook signature verification.',
            'phone_number_id': 'WhatsApp Cloud API phone number ID.',
            'verify_token': 'Webhook verification token for initial handshake.',
            'allowed_numbers': 'Phone numbers permitted to interact with the bot.',
            'app_secret': 'Application secret for webhook payload verification.',
            'application_id': 'Discord application ID for slash commands.',
            'allowed_guild_ids': 'Discord server (guild) IDs the bot may operate in.',
            'phone_number': 'Phone number registered with Signal for this bot.',
            'daemon_url': 'URL of the Signal REST API daemon.',
            'imap_host': 'IMAP server hostname for incoming email.',
            'imap_port': 'IMAP server port (993 for TLS, 143 for STARTTLS).',
            'pop3_host': 'POP3 server hostname for incoming email.',
            'pop3_port': 'POP3 server port (995 for TLS, 110 for STARTTLS/plain depending on provider).',
            'smtp_host': 'SMTP server hostname for outgoing email.',
            'smtp_port': 'SMTP server port (587 for STARTTLS, 465 for TLS).',
            'username': 'Email account username for IMAP/POP3/SMTP authentication.',
            'password_env': 'Env var holding the email account password.',
            'from_address': 'From address for outbound email messages.',
            'allowed_senders': 'Email addresses permitted to send messages to the bot.',
            'poll_interval_seconds': 'Seconds between mailbox polls for new messages.',
            'oauth2_token_env': 'Env var for OAuth2 token (Gmail, Outlook).',
            'use_oauth2': 'Use OAuth2 instead of password authentication.',
            'imap_idle_enabled': 'Use IMAP IDLE for real-time push notifications.',
            'stt_backend': 'Speech-to-text backend. Use whisper.cpp for local-first transcription, or openai for cloud transcription.',
            'tts_backend': 'Text-to-speech backend. Output speech is rendered only after the canonical assistant response exists.',
            'stt_model': 'Speech-to-text model for voice input transcription.',
            'tts_model': 'Text-to-speech model for voice output synthesis.',
            'tts_voice': 'Voice preset for TTS output.',
            'whisper_path': 'Optional path to whisper.cpp executable. If empty, Kopos discovers whisper-cli or whisper on PATH.',
            'whisper_model_path': 'Path to the local whisper.cpp model file used for local transcription.',
            'input_device_id': 'Preferred microphone/input device ID. Use the media device inventory before setting this.',
            'output_device_id': 'Preferred audio output route ID. Use the media device inventory before setting this.',
            'default_provider': 'Runtime provider used for camera capture when the request does not name one.',
            'default_device_id': 'Preferred camera device identifier. Empty lets the provider choose its default device.',
            'require_consent': 'Require explicit user consent before camera capture. This should remain enabled except for deliberately configured policies.',
            'max_capture_bytes': 'Maximum raw camera frame size accepted by the runtime camera service.',
            'default_retention': 'Default retention decision for camera frames, normally ephemeral.',
            // --- Matrix ---
            'homeserver_url': 'Matrix homeserver URL (e.g. https://matrix.org).',
            'access_token_env': 'Env var holding the Matrix access token.',
            'access_token': 'Matrix access token (prefer access_token_env for security).',
            'device_id': 'Matrix device ID for this bot session.',
            'allowed_rooms': 'Matrix room IDs the bot may join and respond in.',
            'auto_join': 'Automatically accept room invitations.',
            'sync_timeout_seconds': 'Timeout for Matrix /sync long-polling.',
            'e2ee_enabled': 'Enable end-to-end encryption for Matrix messages.',
            'device_store_path': 'File path for persisting E2EE device keys.',
            'device_display_name': 'Display name for this bot\'s Matrix device.',
            // --- MCP ---
            'servers': 'List of MCP (Model Context Protocol) server connections.',
            'transport': 'MCP transport: stdio (subprocess) or sse (HTTP streaming).',
            'command': 'Command to launch an MCP stdio server.',
            'args': 'Arguments passed to the MCP server command.',
            'url': 'URL for SSE-based MCP server connections.',
            'env': 'Environment variables passed to the MCP server process.',
            'auth_token_env': 'Env var holding the authentication token for the MCP server.',
            'tool_allowlist': 'Only expose these tools from the MCP server (empty = all).',
            // --- Treasury ---
            'daily_cap': 'Maximum total spend per day across all operations (USDC / $).',
            'per_payment_cap': 'Maximum amount for a single payment transaction (USDC / $).',
            'transfer_limit': 'Maximum amount for a single transfer (USDC / $).',
            'minimum_reserve': 'Minimum wallet balance to maintain as reserve (USDC / $).',
            'hourly_transfer_limit': 'Maximum total transfer amount per hour (USDC / $).',
            'daily_transfer_limit': 'Maximum total transfer amount per day (USDC / $).',
            'daily_inference_budget': 'Maximum daily spend on LLM inference (USD / $).',
            // --- Wallet ---
            'chain_id': 'Blockchain chain ID (e.g. 8453 = Base, 1 = Ethereum, 137 = Polygon).',
            'rpc_url': 'JSON-RPC endpoint URL for blockchain interactions.',
            'balance_poll_seconds': 'Seconds between on-chain wallet balance checks. 0 = disabled.',
            // --- Themes ---
            'catalog_url': 'URL of the theme catalog for dashboard theme downloads.',
            // --- Update ---
            'check_interval_hours': 'Hours between automatic update checks.',
            // --- Providers ---
            'url': 'API endpoint URL for this provider.',
            'tier': 'Provider tier for cost/quality classification (T1=premium, T2=standard, T3=budget).',
            'format': 'API format: openai, anthropic, ollama, google.',
            'api_key_ref': 'Keystore reference name for this provider\'s API key.',
            'chat_path': 'API path for chat completions (e.g. /v1/chat/completions).',
            'embedding_path': 'API path for embeddings (e.g. /v1/embeddings).',
            'embedding_model': 'Model name to use for embedding requests.',
            'embedding_dimensions': 'Output dimensions for embeddings. 0 = model default.',
            'is_local': 'Whether this provider runs locally (Ollama, llama.cpp, vLLM).',
            'cost_per_input_token': 'Cost in USD per input token for cost tracking.',
            'cost_per_output_token': 'Cost in USD per output token for cost tracking.',
            'auth_header': 'Custom header name for API key (default: Authorization: Bearer).',
            'tpm_limit': 'Tokens-per-minute rate limit. 0 = unlimited.',
            'timeout_seconds': 'Per-request timeout in seconds. 0 = use global default.',
            // --- Revenue Swap ---
            'target_symbol': 'Target token symbol for revenue swaps (e.g. USDC, USDC).',
            'default_chain': 'Default blockchain for swap execution (e.g. ETH, Base).',
            // --- Heartbeat ---
            'treasury_interval_seconds': 'Seconds between treasury balance sync cycles.',
            'memory_interval_seconds': 'Seconds between memory consolidation cycles.',
            'maintenance_interval_seconds': 'Seconds between maintenance tasks (cleanup, compaction).',
            'session_interval_seconds': 'Seconds between session expiry checks.',
            'discovery_interval_seconds': 'Seconds between mDNS/agent discovery scans.',
            // --- Approvals ---
            'gated_tools': 'Tool names that require human approval before execution.',
            'blocked_tools': 'Tool names permanently blocked from execution.',
            'timeout_seconds': 'Seconds to wait for human approval before auto-denying.',
            // --- Circuit Breaker ---
            'failure_threshold': 'Consecutive failures before opening the breaker.',
            'recovery_timeout_seconds': 'Seconds before a half-open probe is attempted.',
            'half_open_max_requests': 'Max requests in half-open state before re-evaluating.',
            // --- Database ---
            'path': 'File path for data storage.',
            'database.path': 'SQLite database file path. Use :memory: for in-memory (dev only).',
            'wallet.path': 'Path to the encrypted wallet keyfile on disk.',
            'wallet.chain_id': 'Blockchain chain ID (e.g. 8453 = Base, 1 = Ethereum, 137 = Polygon).',
            'wallet.rpc_url': 'JSON-RPC endpoint URL for blockchain interactions.',
            'wallet.balance_poll_seconds': 'Seconds between on-chain wallet balance checks. 0 = disabled.',
            // --- Personality (visible via context_budget) ---
            'tone': 'Personality tone directive for the agent.',
            'greeting': 'Initial greeting message for new conversations.',
            // --- Section-qualified 'enabled' fields ---
            'cache.enabled': 'Enable the semantic response cache to avoid re-inferring identical prompts.',
            'skills.enabled': 'Enable the skill/script execution system.',
            'a2a.enabled': 'Enable agent-to-agent communication protocol.',
            'abuse.enabled': 'Enable abuse detection and rate limiting.',
            'approvals.enabled': 'Enable human-in-the-loop approval for gated operations.',
            'backups.enabled': 'Enable automatic database backups.',
            'browser.enabled': 'Enable headless browser for web automation tools.',
            'cors.enabled': 'Enable CORS headers for cross-origin API access.',
            'daemon.enabled': 'Enable background daemon subsystems (cron, delivery, health).',
            'dkim.enabled': 'Enable DKIM signature verification for inbound email.',
            'digest.enabled': 'Enable periodic conversation digest generation.',
            'discovery.enabled': 'Enable mDNS/DNS-SD agent discovery on the local network.',
            'heartbeat.enabled': 'Enable periodic heartbeat checks for subsystem health.',
            'knowledge.enabled': 'Enable the knowledge graph for structured fact storage.',
            'learning.enabled': 'Enable automatic skill learning from successful tool sequences.',
            'multimodal.enabled': 'Enable image/audio/video processing in conversations.',
            'obsidian.enabled': 'Enable Obsidian vault integration for knowledge sync.',
            'planner.enabled': 'Enable the action planner for multi-step task decomposition.',
            'sandbox.enabled': 'Enable OS-level sandbox confinement for tool execution.',
            'tier_adapt.enabled': 'Enable adaptive tier adjustment based on query complexity.',
            'update.enabled': 'Check for kopos updates on startup.',
            'classifier.enabled': 'Enable intent classification for routing decisions.',
            'devices.pairing_enabled': 'Enable device pairing for cross-device session sync.',
            'circuit_breaker.enabled': 'Enable circuit breakers for provider failure isolation.',
            // --- Treasury fields ---
            'treasury.daily_cap': 'Maximum total spend per day across all operations (USDC / $).',
            'treasury.per_payment_cap': 'Maximum amount for a single payment transaction (USDC / $).',
            'treasury.transfer_limit': 'Maximum amount for a single transfer (USDC / $).',
            'treasury.minimum_reserve': 'Minimum wallet balance to maintain as reserve (USDC / $).',
            'treasury.hourly_transfer_limit': 'Maximum total transfer amount per hour (USDC / $).',
            'treasury.daily_transfer_limit': 'Maximum total transfer amount per day (USDC / $).',
            'treasury.daily_inference_budget': 'Maximum daily spend on LLM inference (USD / $).',
            // --- Revenue Swap ---
            'treasury.revenue_swap.enabled': 'Enable automatic revenue token swaps.',
            'treasury.revenue_swap.target_symbol': 'Target token symbol for swaps (e.g. USDC).',
            'treasury.revenue_swap.default_chain': 'Default blockchain for swap execution.'
        };

        // --- Tooltip popover system ---
        var _activePopover = null;
        window.showSettingsTooltip = function(triggerEl, text) {
          hideSettingsTooltip();
          var pop = document.createElement('div');
          pop.className = 'settings-tooltip-popover';
          pop.textContent = text;
          document.body.appendChild(pop);
          // Position near trigger
          var rect = triggerEl.getBoundingClientRect();
          var popW = Math.min(320, window.innerWidth - 32);
          var left = Math.max(8, Math.min(rect.left - 12, window.innerWidth - popW - 16));
          var top = rect.bottom + 6;
          // If below viewport, show above
          if (top + 80 > window.innerHeight) {
            top = rect.top - 10;
            pop.style.transform = 'translateY(-100%)';
          }
          pop.style.left = left + 'px';
          pop.style.top = top + 'px';
          pop.style.maxWidth = popW + 'px';
          // Adjust arrow to point at trigger
          var arrowLeft = Math.max(8, rect.left - left + rect.width / 2 - 4);
          pop.style.setProperty('--arrow-left', arrowLeft + 'px');
          _activePopover = pop;
          requestAnimationFrame(function() { pop.classList.add('visible'); });
          // Close on click outside (next tick to avoid immediate close)
          setTimeout(function() {
            document.addEventListener('click', _closePopoverHandler, true);
          }, 0);
        }
        window.hideSettingsTooltip = function() {
          if (_activePopover) {
            _activePopover.remove();
            _activePopover = null;
          }
          document.removeEventListener('click', _closePopoverHandler, true);
        }
        function _closePopoverHandler(e) {
          if (_activePopover && !_activePopover.contains(e.target) && !e.target.classList.contains('settings-help-trigger')) {
            hideSettingsTooltip();
          }
        }
        function tooltipSpan(key, fullPath) {
          // Try full dotted path first (e.g. "wallet.path"), then short key (e.g. "path").
          var tipKey = (fullPath && window.fieldTooltips[fullPath]) ? fullPath : key;
          if (!window.fieldTooltips[tipKey]) return '';
          return ' <span class="settings-help-trigger" data-tooltip-key="' + esc(tipKey) + '">(?)</span>';
        }
        var html = tabs + '<div class="settings-form" style="max-width:1080px">';
        // The embedding config card + provider config editor moved to the Models page
        // (operator IA: everything model-related, including configuration, lives on
        // Models). See App._renderEmbeddingConfigCard / _renderProviderConfigEditor.
        // A pointer to Models renders below in place of the providers section.
        var specialSections = ['models', 'providers', 'wallet'];
        var defaultEditableSections = {
          channels: {}
        };
        Object.keys(defaultEditableSections).forEach(function(sectionName) {
          if (!draft[sectionName] || typeof draft[sectionName] !== 'object' || Array.isArray(draft[sectionName])) {
            draft[sectionName] = Object.assign({}, defaultEditableSections[sectionName]);
          }
        });
        // Internal/structural sections hidden from the settings UI.
        // Hide internal/structural sections. Only show sections an operator would edit.
        // Visible: agent, models, providers, memory, skills, plugins, channels, matrix,
        //          mcp, server, session, wallet, treasury, security, cache, context_budget, themes, update
        var hiddenSections = {
          abuse: true, a2a: true, agency: true, approvals: true, backups: true, browser: true,
          circuit_breaker: true, classifier: true, context: true, cors: true,
          daemon: true, devices: true, digest: true, disabled_bundled_providers: true,
          discovery: true, dkim: true, heartbeat: true, knowledge: true,
          learning: true, multimodal: true, obsidian: true, personality: true,
          planner: true, rate_limit: true, sandbox: true,
          tier_adapt: true, workspace: true
        };
        var renderMediaDeviceInventory = function() {
          var snapshot = self._mediaDevicesSnapshot || {};
          var devices = snapshot.devices || [];
          var selected = snapshot.selected || {};
          var groupedDevices = {
            audio_input: [],
            audio_output: [],
            video_input: [],
            screen_input: []
          };
          devices.forEach(function(device) {
            if (!device || !groupedDevices[device.kind]) return;
            groupedDevices[device.kind].push(device);
          });
          var pathForKind = function(kind) {
            if (kind === 'audio_input') return 'voice.input_device_id';
            if (kind === 'audio_output') return 'voice.output_device_id';
            if (kind === 'video_input' || kind === 'screen_input') return 'camera.default_device_id';
            return '';
          };
          var selectedForKind = function(kind) {
            if (kind === 'screen_input') return selected.video_input || '';
            return selected[kind] || '';
          };
          var labelForKind = function(kind) {
            if (kind === 'audio_input') return 'Microphones';
            if (kind === 'audio_output') return 'Audio Outputs';
            if (kind === 'video_input') return 'Cameras';
            if (kind === 'screen_input') return 'Screen Capture Sources';
            return kind;
          };
          var htmlOut = '<div class="settings-section"><div class="settings-section-title">Runtime Media Devices</div>'
            + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.75rem">Device discovery is runtime-owned. Selecting a device here writes the same config fields as the form below; saving still goes through the central settings path.</div>';
          if (snapshot.error) {
            htmlOut += '<div class="card" style="padding:0.7rem 0.85rem;margin-bottom:0.75rem;border-color:' + ERR_BORDER + ';color:var(--error)">' + errorDetailsHtml(snapshot.error, 'Device inventory unavailable: ') + '</div>';
          }
          // One on-design card per device group; a .dt table for discovered devices,
          // emptyState() when none. State / selected use statusBadgeHTML (no color-only,
          // no sub-12px badges).
          Object.keys(groupedDevices).forEach(function(kind) {
            var rows = groupedDevices[kind];
            var targetPath = pathForKind(kind);
            var activeID = selectedForKind(kind);
            htmlOut += '<div style="margin-top:0.75rem;padding:0.875rem 1rem;background:var(--surface-2);border:1px solid var(--border-ghost);border-radius:var(--radius)">'
              + '<div style="display:flex;align-items:center;gap:0.5rem;margin-bottom:0.6rem">'
              + '<div style="font-family:var(--font-headline);font-size:0.625rem;text-transform:uppercase;letter-spacing:0.08em;color:var(--accent)">' + esc(labelForKind(kind)) + '</div>'
              + statusBadgeHTML('neutral', rows.length + ' found')
              + '</div>';
            if (!rows.length) {
              htmlOut += emptyState('No ' + labelForKind(kind).toLowerCase() + ' discovered on this host.');
            } else {
              htmlOut += '<table class="dt"><thead><tr><th>Device</th><th>Provider</th><th>State</th><th></th></tr></thead><tbody>';
              rows.forEach(function(device) {
                var isSelected = activeID && activeID === device.id;
                var stateBadge = device.state === 'selected'
                  ? statusBadgeHTML('success', 'system default')
                  : statusBadgeHTML(device.state === 'available' || !device.state ? 'neutral' : 'neutral', device.state || 'available');
                htmlOut += '<tr>'
                  + '<td><div style="color:var(--text)">' + esc(device.name || device.id) + '</div><div class="dt-mono" style="font-size:0.62rem;color:var(--outline)">' + esc(device.id || '') + '</div></td>'
                  + '<td style="color:var(--muted)">' + esc(device.provider || '—') + '</td>'
                  + '<td>' + stateBadge + (isSelected ? ' ' + statusBadgeHTML('success', 'selected') : '') + '</td>'
                  + '<td style="text-align:right"><button class="btn secondary" data-media-select-path="' + esc(targetPath) + '" data-media-select-id="' + esc(device.id || '') + '" style="font-size:0.68rem;padding:0.22rem 0.6rem"' + (targetPath ? '' : ' disabled') + '>Use</button></td>'
                  + '</tr>';
              });
              htmlOut += '</tbody></table>';
            }
            htmlOut += '</div>';
          });
          htmlOut += '</div>';
          return htmlOut;
        };
        // Section order per settings-page-overhaul-handoff.md — hand-crafted, not dynamic.
        var sectionGroups = [
          { label: 'Agent & Identity', sections: ['agent'] },
          { label: 'Models & Routing', sections: ['models', 'providers'] },
          { label: 'Security', sections: ['security'] },
          { label: 'Memory', sections: ['memory'] },
          { label: 'Context Budget', sections: ['context_budget'] },
          { label: 'Session', sections: ['session'] },
          { label: 'Cache', sections: ['cache'] },
          { label: 'Channels', sections: ['channels', 'matrix'] },
          { label: 'Media Devices', sections: ['voice', 'camera'] },
          { label: 'MCP Servers', sections: ['mcp'] },
          { label: 'Plugins', sections: ['plugins'] },
          { label: 'Skills', sections: ['skills'] },
          { label: 'Server', sections: ['server'] },
          { label: 'Wallet', sections: ['wallet'] },
          { label: 'Treasury', sections: ['treasury'] },
          { label: 'Advanced', sections: ['themes', 'update'] }
        ];
        // Collect any sections not in any group (future-proof).
        var grouped = {};
        sectionGroups.forEach(function(g) { g.sections.forEach(function(s) { grouped[s] = true; }); });
        var ungrouped = Object.keys(draft).filter(function(s) {
          return typeof draft[s] === 'object' && draft[s] !== null && !hiddenSections[s] && !grouped[s];
        }).sort();
        if (ungrouped.length) sectionGroups.push({ label: 'Other', sections: ungrouped });

        // Field display name overrides for ambiguous keys.
        var _fieldDisplayNames = {
          'database.path': 'database_path',
          'wallet.path': 'wallet_keyfile_path',
          'wallet.chain_id': 'blockchain_chain_id',
          'wallet.rpc_url': 'blockchain_rpc_url',
          'wallet.balance_poll_seconds': 'balance_poll_interval',
          'plugins.dir': 'plugins_directory',
          'skills.directory': 'skills_directory'
        };

        // Schema-driven field renderer — defined before sectionGroups loop so immutable sections can use it.
        var _schemaIdx = self._schemaIndex || {};
        // Field label cell: the plain name, with the (?) help trigger and restart/critical
        // badges beside it. The raw config key is in the label's tooltip, for the operator
        // who edits kopos.toml or reads logs.
        var _fieldLabelCell = function(displayKey, configPath, tooltipHtml, badges) {
          return settingsLabelCell(prettyLabel(displayKey), configPath, tooltipHtml, badges);
        };
        // Per-section Advanced expander. While a section renders, _advSink collects the rows
        // of fields the schema does not mark essential (or critical); the section loop puts
        // them in a closed "Advanced settings" <details> at the end of the section. null means
        // no split: every row goes to the page (the Themes/Update group is already collapsed).
        var _advSink = null;
        var _isEssentialPath = function(path) {
          var sf = _schemaIdx[path];
          return !!(sf && (sf.essential || sf.critical));
        };
        var _emitRow = function(path, row) {
          if (_advSink !== null && !_isEssentialPath(path)) _advSink += row;
          else html += row;
        };
        // A nested group (e.g. Filesystem) splits the same way: its heading goes with each part
        // that has rows, so an advanced row never loses the group it belongs to.
        var _emitNested = function(label, renderChildren) {
          var outerHtml = html, outerAdv = _advSink;
          html = ''; if (_advSink !== null) _advSink = '';
          renderChildren();
          var basicRows = html, advRows = _advSink;
          html = outerHtml; _advSink = outerAdv;
          var head = '<div class="settings-nested"><div style="font-family:var(--font-headline);font-size:0.625rem;text-transform:uppercase;letter-spacing:0.06em;color:var(--muted);margin-bottom:0.5rem">' + esc(label) + '</div>';
          if (basicRows) html += head + basicRows + '</div>';
          if (advRows) _advSink += head + advRows + '</div>';
        };
        var _renderSettingsField = function(key, val, path, tooltipHtml) {
          var displayKey = _fieldDisplayNames[path] || key;
          var sf = _schemaIdx[path];
          // Build tooltip from schema description if no static tooltip exists.
          if (sf && sf.description && !tooltipHtml) {
            tooltipHtml = ' <span class="settings-help-trigger" data-tooltip-text="' + esc(sf.description) + '">(?)</span>';
          }
          // Immutable field hint.
          var immutableHint = (sf && sf.immutable) ? ' <span class="badge muted" style="font-size:0.55rem;vertical-align:middle">restart</span>' : '';
          // Critical field hint — foundational settings (e.g. the embedder) get
          // elevated so their importance is visible, not buried as a plain field.
          if (sf && sf.critical) {
            immutableHint += ' <span class="badge" style="background:' + ERR_FILL + ';color:var(--error);border:1px solid ' + ERR_BORDER + ';font-size:0.55rem;vertical-align:middle" title="Foundational setting — a correct value is critical to behavioral correctness">critical</span>';
          }
          var labelCell = _fieldLabelCell(displayKey, path, tooltipHtml, immutableHint);
          // Placeholder from schema default.
          var placeholder = 'none';
          if (sf && sf['default'] != null && sf['default'] !== '') {
            placeholder = String(sf['default']);
          }
          // Enum from schema.
          var enumValues = (sf && sf['enum'] && sf['enum'].length) ? sf['enum'] : null;

          if (typeof val === 'boolean') {
            _emitRow(path, '<div class="settings-row">' + labelCell + '<div class="settings-toggle-wrap"><label class="toggle"><input type="checkbox" data-settings-path="' + esc(path) + '"' + (val ? ' checked' : '') + '><span class="toggle-track"></span></label><span class="settings-toggle-label">' + (val ? 'On' : 'Off') + '</span></div></div>');
          } else if (enumValues) {
            var selHtml = '<select class="settings-input" data-settings-path="' + esc(path) + '" style="min-width:160px">';
            enumValues.forEach(function(o) { selHtml += '<option value="' + esc(o) + '"' + (String(val) === o ? ' selected' : '') + '>' + esc(o) + '</option>'; });
            selHtml += '</select>';
            _emitRow(path, '<div class="settings-row">' + labelCell + selHtml + '</div>');
          } else if (Array.isArray(val)) {
            var joined = val.join('\n');
            _emitRow(path, '<div class="settings-row">' + labelCell
              + '<textarea class="settings-input" data-settings-path="' + esc(path) + '" data-settings-array="1" '
              + 'rows="' + Math.max(2, Math.min(6, val.length + 1)) + '" placeholder="One entry per line" style="font-family:var(--font-mono);font-size:0.75rem">' + esc(joined) + '</textarea></div>');
          } else if (typeof val === 'object' && val !== null) {
            _emitNested(prettyLabel(key), function() {
              Object.keys(val).forEach(function(subKey) {
                var subVal = val[subKey]; var subPath = path + '.' + subKey;
                var subTooltipHtml = tooltipSpan(subKey, subPath);
                _renderSettingsField(subKey, subVal, subPath, subTooltipHtml);
              });
            });
          } else {
            var type = (sf && (sf.type === 'integer' || sf.type === 'float')) ? 'number' : (typeof val === 'number' ? 'number' : 'text');
            var sv = (val == null || val === '') ? '' : esc(String(val));
            var step = (sf && sf.type === 'float') ? ' step="any"' : '';
            _emitRow(path, '<div class="settings-row">' + labelCell + '<input class="settings-input" type="' + type + '" data-settings-path="' + esc(path) + '" value="' + sv + '" placeholder="' + esc(placeholder) + '"' + step + '></div>');
          }
        };

        // C2 master-detail: a left section-nav, then only the active group's content.
        var _renderableGroups = sectionGroups.filter(function(g) {
          return g.sections.some(function(s) { return draft[s] && typeof draft[s] === 'object' && !hiddenSections[s]; });
        });
        var _activeSection = self._settingsActiveSection;
        if (!_renderableGroups.some(function(g) { return g.label === _activeSection; })) {
          _activeSection = _renderableGroups.length ? _renderableGroups[0].label : null;
        }
        self._settingsActiveSection = _activeSection;
        var _groupDirty = function(g) {
          return _cachedConfig && g.sections.some(function(s) { return JSON.stringify(draft[s]) !== JSON.stringify(_cachedConfig[s]); });
        };
        html += '<div class="settings-config-layout"><div class="settings-section-nav">'
          + _renderableGroups.map(function(g) {
              return '<button data-settings-section="' + esc(g.label) + '" class="' + (g.label === _activeSection ? 'active' : '') + '"><span>' + esc(g.label) + '</span>' + (_groupDirty(g) ? '<span class="sec-dirty-dot" title="Unsaved changes in this section"></span>' : '') + '</button>';
            }).join('')
          + '</div><div class="settings-config-content">';
        sectionGroups.forEach(function(group) {
        if (_activeSection && group.label !== _activeSection) return;
        var groupSections = group.sections.filter(function(s) {
          return draft[s] && typeof draft[s] === 'object' && !hiddenSections[s];
        });
        if (!groupSections.length) return;
        // Master-detail renders one active group at a time; the section card carries
        // its own spacing, so no leading spacer (it would push content below the nav top).
        if (group.label === 'Media Devices') {
          html += renderMediaDeviceInventory();
        }
        // Display-friendly labels for config sections whose JSON key is misleading.
        var sectionDisplayLabels = {
          skills: 'Script Runtime',
          mcp: 'MCP Servers'
        };
        // Advanced group: render once as a collapsible section, not per-section.
        if (group.label === 'Advanced') {
          var advExpanded = !!self._settingsAdvancedExpanded;
          html += '<div class="settings-section">'
            + '<div class="settings-section-title" style="cursor:pointer;user-select:none" data-settings-toggle-advanced>'
            + (advExpanded ? '\u25be' : '\u25b8') + ' Advanced'
            + ' <span class="badge muted" style="font-size:0.55rem;vertical-align:middle">' + groupSections.length + ' subsections</span>'
            + '</div>';
          html += '<div id="settings-advanced-body" style="' + (advExpanded ? '' : 'display:none') + '">';
          var advancedSections = groupSections.slice();
          Object.keys(hiddenSections).forEach(function(hs) {
            if (draft[hs] && typeof draft[hs] === 'object' && advancedSections.indexOf(hs) === -1) {
              advancedSections.push(hs);
            }
          });
          advancedSections.sort();
          advancedSections.forEach(function(subSec) {
            var subData = draft[subSec];
            if (!subData || typeof subData !== 'object') return;
            html += '<div class="settings-nested"><div style="font-family:var(--font-headline);font-size:0.625rem;text-transform:uppercase;letter-spacing:0.06em;color:var(--muted);margin-bottom:0.5rem">' + esc(prettyLabel(subSec)) + '</div>';
            Object.keys(subData).forEach(function(key) {
              _renderSettingsField(key, subData[key], subSec + '.' + key, tooltipSpan(key, subSec + '.' + key));
            });
            html += '</div>';
          });
          html += '</div></div>';
          return; // skip per-section loop for Advanced group
        }

        groupSections.forEach(function(section) {
          _advSink = '';
          (function() {
          var sectionData = draft[section];
          if (typeof sectionData !== 'object' || sectionData === null) return;
          var isImmutableSection = !!immutableSet[section];

          if (isImmutableSection) {
            var immSectionTitle = sectionDisplayLabels[section] || (groupSections.length === 1 ? group.label : prettyLabel(section));
            html += '<div class="settings-section"><div class="settings-section-title">' + esc(immSectionTitle) + ' <span class="badge muted" style="font-size:0.6rem">restart required</span></div>'
              + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.5rem">This section is immutable at runtime. Edit &#96;kopos.toml&#96; and restart.</div>';
            // Render as editable fields — changes save to TOML but require restart.
            Object.keys(sectionData).forEach(function(key) {
              var val = sectionData[key];
              var path = section + '.' + key;
              var tip = tooltipSpan(key, section + '.' + key);
              _renderSettingsField(key, val, path, tip);
            });
            html += '</div>';
            return;
          }

          if (section === 'models') {
            html += '<div class="settings-section"><div class="settings-section-title">Models</div>';
            html += self._renderProviderDiscoveryAlerts();
            var routingMode = (sectionData.routing && sectionData.routing.mode) || 'auto';
            html += '<div class="settings-row"><div class="settings-label" title="Config key: models.routing.mode">Routing' + tooltipSpan('mode', 'models.routing.mode') + '</div><select class="settings-input" data-settings-path="models.routing.mode" style="max-width:200px">'
              + '<option value="primary"' + (routingMode === 'primary' ? ' selected' : '') + '>Primary Only</option>'
              + '<option value="fallback"' + (routingMode === 'fallback' ? ' selected' : '') + '>Fallback</option>'
              + '<option value="auto"' + (routingMode === 'auto' || routingMode === 'metascore' || routingMode === 'routed' ? ' selected' : '') + '>Auto / Routed</option>'
              + '</select></div>';
            var primaryVal = sectionData.primary || '';
            var modelOpts = self._renderModelOptionsHtml({
              config: draft,
              includeControlModes: false
            });
            html += '<div class="settings-row"><div class="settings-label" title="Config key: models.primary">Primary' + tooltipSpan('primary', 'models.primary') + '</div><div style="position:relative;width:100%"><input class="settings-input" list="model-list" type="text" data-settings-path="models.primary" value="' + esc(primaryVal) + '" placeholder="Select or type a model"><datalist id="model-list">' + modelOpts + '</datalist></div></div>';
            Object.keys(sectionData).forEach(function(key) {
              if (key === 'mode' || key === 'routing' || key === 'primary') return;
              var val = sectionData[key]; var path = 'models.' + key;
              var tip = tooltipSpan(key, path);
              if (typeof val === 'object' && val !== null) {
                // Render nested objects (routing, tiered_inference) with tooltips.
                _renderSettingsField(key, val, path, tip);
              } else {
                _renderSettingsField(key, val, path, tip);
              }
            });
            html += '</div>';
            return;
          }

          if (section === 'providers') {
            // Provider configuration (routes, keys, add/remove) moved to the Models
            // page Providers tab, alongside live provider health (operator IA:
            // everything model-related, including configuration, lives on Models).
            html += '<div class="settings-section"><div class="settings-section-title">Providers</div>'
              + '<div style="padding:14px 16px;border:1px solid var(--accent-glow);background:var(--accent-dim);border-radius:5px;font-size:0.84rem;display:flex;align-items:center;gap:10px;flex-wrap:wrap"><span style="color:var(--accent);font-size:1rem">\u2933</span><span style="flex:1;min-width:220px">Provider configuration moved to the <a href="#models" style="color:var(--accent);font-weight:600;text-decoration:none">Models</a> page \u2014 the Providers tab shows live health plus editable routes, keys (encrypted keystore), and add/remove, all in one place.</span><a href="#models" class="btn" style="font-size:0.64rem;text-decoration:none">Open Models</a></div></div>';
            return;
          }

          if (section === 'channels') {
            // Channel configuration (startup announcements, trusted senders, and
            // per-channel adapters: telegram/whatsapp/signal/discord/email/voice)
            // moved to the Integrations page, alongside live channel health (operator
            // IA: all channel configuration lives under Integrations).
            html += '<div class="settings-section"><div class="settings-section-title">Channels</div>'
              + '<div style="padding:14px 16px;border:1px solid var(--accent-glow);background:var(--accent-dim);border-radius:5px;font-size:0.84rem;display:flex;align-items:center;gap:10px;flex-wrap:wrap"><span style="color:var(--accent);font-size:1rem">\u2933</span><span style="flex:1;min-width:220px">Channel configuration moved to the <a href="#integrations" style="color:var(--accent);font-weight:600;text-decoration:none">Integrations</a> page \u2014 it shows live channel health plus editable startup announcements, trusted senders, and per-channel adapter config, all in one place.</span><a href="#integrations" class="btn" style="font-size:0.64rem;text-decoration:none">Open Integrations</a></div></div>';
            return;
          }

          if (section === 'wallet') {
            // Wallet configuration (chain/RPC/USDC, BYO self-custody key import)
            // moved to the Wallet page, alongside the live balance/address/ledger
            // (operator IA: "wallet and treasury should be combined").
            html += '<div class="settings-section"><div class="settings-section-title">Wallet</div>'
              + '<div style="padding:14px 16px;border:1px solid var(--accent-glow);background:var(--accent-dim);border-radius:5px;font-size:0.84rem;display:flex;align-items:center;gap:10px;flex-wrap:wrap"><span style="color:var(--accent);font-size:1rem">⤳</span><span style="flex:1;min-width:220px">Wallet &amp; treasury configuration moved to the <a href="#wallet" style="color:var(--accent);font-weight:600;text-decoration:none">Wallet</a> page — it shows live balance, address, and the ledger plus editable chain/RPC/USDC, self-custody key import, treasury limits, and revenue swap, all in one place.</span><a href="#wallet" class="btn" style="font-size:0.64rem;text-decoration:none">Open Wallet</a></div></div>';
            return;
          }

          if (section === 'treasury') {
            // Treasury configuration (spending limits + revenue swap) moved to the
            // Wallet page, alongside the live treasury runtime state (operator IA:
            // "wallet and treasury should be combined").
            html += '<div class="settings-section"><div class="settings-section-title">Treasury</div>'
              + '<div style="padding:14px 16px;border:1px solid var(--accent-glow);background:var(--accent-dim);border-radius:5px;font-size:0.84rem;display:flex;align-items:center;gap:10px;flex-wrap:wrap"><span style="color:var(--accent);font-size:1rem">⤳</span><span style="flex:1;min-width:220px">Treasury &amp; wallet configuration moved to the <a href="#wallet" style="color:var(--accent);font-weight:600;text-decoration:none">Wallet</a> page — spending limits, the revenue-swap policy, and configured chains are editable there alongside the live balance and ledger.</span><a href="#wallet" class="btn" style="font-size:0.64rem;text-decoration:none">Open Wallet</a></div></div>';
            return;
          }

          // MCP Servers: full management UI with add/edit/delete/test/refresh.
          if (section === 'mcp') {
            html += '<div class="settings-section"><div class="settings-section-title" style="display:flex;justify-content:space-between;align-items:center">MCP Servers'
              + '<div style="display:flex;gap:0.35rem">'
              + '<button class="btn secondary" data-mcp-browse-catalog style="font-size:0.72rem;padding:0.25rem 0.6rem">Browse Catalog</button>'
              + '<button class="btn secondary" data-mcp-add style="font-size:0.72rem;padding:0.25rem 0.6rem">+ Add Server</button>'
              + '</div></div>';
            var servers = sectionData.servers || [];
            if (!Array.isArray(servers) || servers.length === 0) {
              html += '<div style="padding:1rem 0;color:var(--muted);font-size:0.8125rem">'
                + 'No MCP servers configured. Click <strong>+ Add Server</strong> above to get started.'
                + '</div>';
            } else {
              // Fetch live status to enrich cards.
              html += '<div id="mcp-server-list">';
              servers.forEach(function(srv, idx) {
                var name = srv.name || 'server-' + idx;
                var enabledBadge = srv.enabled ? '<span class="badge success">enabled</span>' : '<span class="badge muted">disabled</span>';
                var transportBadge = '<span class="badge" style="background:var(--accent-dim);color:var(--accent);border:1px solid var(--accent-glow)">' + esc(srv.transport || 'stdio') + '</span>';
                html += '<div class="card" style="margin-bottom:0.75rem;border-left:3px solid ' + (srv.enabled ? 'var(--success)' : 'var(--border)') + '">'
                  + '<div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:0.5rem;flex-wrap:wrap;gap:0.35rem">'
                  + '<div style="display:flex;align-items:center;gap:0.5rem"><strong>' + esc(name) + '</strong> ' + transportBadge + ' ' + enabledBadge
                  + ' <span class="badge muted" id="mcp-status-' + esc(name) + '">checking...</span>'
                  + ' <span class="badge muted" id="mcp-tools-' + esc(name) + '"></span></div>'
                  + '<div style="display:flex;gap:0.35rem;flex-wrap:wrap">'
                  + '<button class="btn secondary" data-mcp-test="' + esc(name) + '" style="font-size:0.68rem;padding:0.2rem 0.5rem">Test</button>'
                  + '<button class="btn secondary" data-mcp-refresh="' + esc(name) + '" style="font-size:0.68rem;padding:0.2rem 0.5rem">Refresh Tools</button>'
                  + '<button class="btn secondary" data-mcp-toggle="' + idx + '" style="font-size:0.68rem;padding:0.2rem 0.5rem">' + (srv.enabled ? 'Disable' : 'Enable') + '</button>'
                  + '<button class="btn secondary" data-mcp-edit="' + idx + '" style="font-size:0.68rem;padding:0.2rem 0.5rem">Edit</button>'
                  + '<button class="btn secondary" data-mcp-delete="' + idx + '" data-mcp-delete-name="' + esc(name) + '" style="font-size:0.68rem;padding:0.2rem 0.5rem;border-color:var(--error);color:var(--error)">Delete</button>'
                  + '</div></div>';
                html += '<div style="display:grid;grid-template-columns:auto 1fr;gap:0.25rem 0.75rem;font-size:0.8125rem">';
                if (srv.command) html += '<span style="color:var(--muted)">Command</span><span class="card-mono">' + esc(srv.command) + '</span>';
                if (srv.args && srv.args.length) html += '<span style="color:var(--muted)">Args</span><span class="card-mono">' + esc(srv.args.join(' ')) + '</span>';
                if (srv.url) html += '<span style="color:var(--muted)">URL</span><span class="card-mono">' + esc(srv.url) + '</span>';
                if (srv.auth_token_env) html += '<span style="color:var(--muted)">Auth Env</span><span class="card-mono">' + esc(srv.auth_token_env) + '</span>';
                if (srv.env && Object.keys(srv.env).length) {
                  html += '<span style="color:var(--muted)">Env Vars</span><span class="card-mono">' + esc(Object.keys(srv.env).join(', ')) + '</span>';
                }
                if (srv.tool_allowlist && srv.tool_allowlist.length) {
                  html += '<span style="color:var(--muted)">Tool Allowlist</span><span class="card-mono">' + esc(srv.tool_allowlist.join(', ')) + '</span>';
                }
                html += '</div></div>';
              });
              html += '</div>';
            }
            html += '</div>';
            // Kick off async status enrichment after render.
            setTimeout(function() { App._mcpEnrichStatuses(); }, 50);
            return;
          }

          // _renderSettingsField and _schemaIdx are now defined above the sectionGroups loop.

          // ── Hand-crafted field orderings per section ──────────────────
          // Helper: render a list of fields in explicit order, falling back to
          // rendering any remaining keys that exist in the data but are not in the list.
          var _renderFieldsInOrder = function(sectionKey, fieldNames, titleText) {
            var sd = draft[sectionKey];
            if (!sd || typeof sd !== 'object') return;
            html += '<div class="settings-section"><div class="settings-section-title">' + esc(titleText) + '</div>';
            var rendered = {};
            fieldNames.forEach(function(key) {
              var val = sd[key];
              if (val === undefined) {
                // Try to pull a default from schema so the field still appears.
                var sf = _schemaIdx[sectionKey + '.' + key];
                if (sf && sf['default'] != null) val = sf['default'];
                else return; // Field does not exist in draft or schema — skip.
              }
              rendered[key] = true;
              _renderSettingsField(key, val, sectionKey + '.' + key, tooltipSpan(key, sectionKey + '.' + key));
            });
            // Render any remaining keys not in the hand-crafted list (future-proofing).
            Object.keys(sd).forEach(function(key) {
              if (rendered[key]) return;
              _renderSettingsField(key, sd[key], sectionKey + '.' + key, tooltipSpan(key, sectionKey + '.' + key));
            });
            html += '</div>';
          };

          // ── 1. Agent & Identity ────────────────────────────────────────
          if (section === 'agent') {
            _renderFieldsInOrder('agent', [
              'name', 'id', 'workspace', 'delegation_enabled', 'delegation_min_complexity',
              'delegation_min_utility_margin', 'specialist_creation_requires_approval',
              'composition_policy', 'skill_creation_rigor', 'output_validation_policy',
              'output_validation_sample_rate', 'max_output_retries',
              'retirement_success_threshold', 'retirement_min_delegations',
              'autonomy_max_react_turns', 'autonomy_max_turn_duration_seconds',
              'log_level'
            ], group.label);
            return;
          }

          // ── 4. Memory ──────────────────────────────────────────────────
          if (section === 'memory') {
            _renderFieldsInOrder('memory', [
              'working_budget', 'episodic_budget', 'semantic_budget',
              'procedural_budget', 'relationship_budget',
              'hybrid_weight', 'embedding_provider', 'embedding_model',
              'similarity_threshold', 'ann_index', 'ann_activation_threshold',
              'decay_half_life_days'
            ], group.label);
            return;
          }

          // ── 5. Context Budget ──────────────────────────────────────────
          if (section === 'context_budget') {
            _renderFieldsInOrder('context_budget', [
              'l0', 'l1', 'l2', 'l3', 'channel_minimum', 'soul_max_context_pct'
            ], group.label);
            return;
          }

          // ── 6. Session ─────────────────────────────────────────────────
          if (section === 'session') {
            _renderFieldsInOrder('session', [
              'scope_mode', 'ttl_seconds', 'reset_schedule'
            ], group.label);
            return;
          }

          // ── 7. Cache ───────────────────────────────────────────────────
          if (section === 'cache') {
            _renderFieldsInOrder('cache', [
              'enabled', 'similarity_threshold', 'max_entries',
              'prompt_compression', 'compression_target_ratio'
            ], group.label);
            return;
          }

          // ── 9. Matrix ──────────────────────────────────────────────────
          if (section === 'matrix') {
            _renderFieldsInOrder('matrix', [
              'homeserver_url', 'user_id', 'access_token_env', 'access_token',
              'device_id', 'device_display_name', 'device_store_path',
              'allowed_rooms', 'auto_join', 'sync_timeout_seconds',
              'e2ee_enabled'
            ], group.label);
            return;
          }

          // ── 11. Plugins ────────────────────────────────────────────────
          if (section === 'plugins') {
            _renderFieldsInOrder('plugins', [
              'dir', 'strict_permissions', 'allow', 'deny'
            ], group.label);
            return;
          }

          // ── 12. Skills (Script Runtime) ────────────────────────────────
          if (section === 'skills') {
            _renderFieldsInOrder('skills', [
              'directory', 'script_timeout_seconds', 'script_max_output_bytes',
              'allowed_interpreters', 'sandbox_env', 'hot_reload',
              'script_max_memory_bytes', 'workspace_dir',
              'watch_mode'
            ], 'Script Runtime');
            return;
          }

          // ── 13. Server ─────────────────────────────────────────────────
          if (section === 'server') {
            _renderFieldsInOrder('server', [
              'port', 'bind', 'api_key', 'log_dir', 'log_max_days',
              'cron_max_concurrency',
              'rate_limit_requests', 'rate_limit_window_secs',
              'per_ip_rate_limit_requests', 'per_actor_rate_limit_requests',
              'trusted_proxy_cidrs'
            ], group.label);
            return;
          }

          // ── 3. Security (form tab — non-access-control fields) ─────────
          if (section === 'security') {
            var secData = draft.security || {};
            html += '<div class="settings-section"><div class="settings-section-title">' + esc(group.label) + '</div>';
            html += warnBanner('Changes here affect system security. Review carefully before you Save to disk or Apply to runtime.');
            html += '<div style="font-size:0.72rem;color:var(--muted);margin-bottom:0.75rem">Core security policy. For the full authority matrix, see the <strong>Access Control</strong> tab.</div>';
            var secFields = [
              'threat_caution_ceiling', 'allowlist_authority', 'trusted_authority',
              'api_authority',
              'trusted_sender_ids'
            ];
            var secRendered = {};
            secFields.forEach(function(key) {
              var val = secData[key];
              if (val === undefined) {
                var sf = _schemaIdx['security.' + key];
                if (sf && sf['default'] != null) val = sf['default'];
                else return;
              }
              secRendered[key] = true;
              _renderSettingsField(key, val, 'security.' + key, tooltipSpan(key, 'security.' + key));
            });
            // Filesystem subsection
            if (secData.filesystem && typeof secData.filesystem === 'object') {
              secRendered.filesystem = true;
              _emitNested('Filesystem', function() {
              var fsFields = ['workspace_only', 'deny_on_empty_allowlist', 'script_fs_confinement', 'protected_paths', 'extra_protected_paths', 'script_allowed_paths', 'tool_allowed_paths'];
              var fsRendered = {};
              var fsData = secData.filesystem;
              fsFields.forEach(function(key) {
                var val = fsData[key];
                if (val === undefined) return;
                fsRendered[key] = true;
                _renderSettingsField(key, val, 'security.filesystem.' + key, tooltipSpan(key, 'security.filesystem.' + key));
              });
              Object.keys(fsData).forEach(function(key) {
                if (fsRendered[key]) return;
                _renderSettingsField(key, fsData[key], 'security.filesystem.' + key, tooltipSpan(key, 'security.filesystem.' + key));
              });
              });
            }
            // Remaining security keys not hand-crafted
            Object.keys(secData).forEach(function(key) {
              if (secRendered[key]) return;
              _renderSettingsField(key, secData[key], 'security.' + key, tooltipSpan(key, 'security.' + key));
            });
            html += '</div>';
            return;
          }

          // Advanced group is handled above the forEach loop — skip here.

          // ── Fallback: generic section rendering for any unhandled section ──
          var sectionTitle = sectionDisplayLabels[section] || (groupSections.length === 1 ? group.label : prettyLabel(section));
          html += '<div class="settings-section"><div class="settings-section-title">' + esc(sectionTitle) + '</div>';
          Object.keys(sectionData).forEach(function(key) {
            var val = sectionData[key];
            var path = section + '.' + key;
            var tooltipHtml = tooltipSpan(key, section + '.' + key);
            _renderSettingsField(key, val, path, tooltipHtml);
          });
          html += '</div>';
        })();
          var advRows = _advSink; _advSink = null;
          if (!advRows) return;
          // Every field-rendering branch ends by closing its settings-section div; the expander
          // goes just inside it, after the essential rows.
          var close = html.lastIndexOf('</div>');
          html = html.slice(0, close) + '<details class="settings-advanced" data-settings-advanced="' + esc(section) + '"><summary>Advanced settings</summary>' + advRows + '</details>' + html.slice(close);
        });
        }); // end sectionGroups.forEach
        html += '</div></div></div>' + actions;
        return html;
      });
    },
    _renderAgencyAuthorityPanel: function(agency) {
      agency = agency || {};
      var agencyStops = [
        ['disabled', 'Disabled', 'No agent-initiated work discovery.'],
        ['conservative', 'Conservative', 'Inspect explicit follow-ups and scheduled checks only.'],
        ['balanced', 'Balanced', 'Inspect follow-ups, active tasks, recent sessions, and obvious workspace signals.'],
        ['proactive', 'Proactive', 'Also look for stale work, failed jobs, blocked threads, and maintenance opportunities.'],
        ['aggressive', 'Aggressive', 'Broad discovery within configured scopes, policy, quiet hours, and resource limits.']
      ];
      var autonomyStops = [
        ['always_ask', 'Always ask', 'Propose every action and wait for confirmation.'],
        ['ask_for_writes', 'Ask for writes', 'Run read-only diagnostics and summaries; ask before creating, editing, deleting, sending, installing, spending, or publishing.'],
        ['ask_for_sensitive_actions', 'Ask for sensitive actions', 'Run reversible low-risk work; ask before destructive, external, credential, financial, privacy-sensitive, or broad-impact actions.'],
        ['ask_only_on_policy_escalation', 'Ask only on policy escalation', 'Run approved non-destructive work; ask when risk, scope, or action-class policy requires confirmation.'],
        ['never_ask_not_recommended', 'Never ask (not recommended)', 'Run approved work without confirmation wherever policy allows; hard safety blocks still apply.']
      ];
      function stopIndex(stops, value) {
        for (var i = 0; i < stops.length; i++) {
          if (stops[i][0] === value) return i;
        }
        return 0;
      }
      if (!this._agencyDraft) this._agencyDraft = JSON.parse(JSON.stringify(agency));
      agency = this._agencyDraft;
      function renderDiscreteSlider(title, field, value, stops, help) {
        var selected = stopIndex(stops, value);
        var lastIdx = stops.length - 1;
        // Inset the slider so the thumb lands at each column's CENTER, where the
        // dot+label sit together. A column is 1/N of the width, centered at
        // (i+0.5)/N, so the thumb travel must start half a column in — minus the
        // 8px thumb radius. With this, thumb value i resolves to exactly
        // (i+0.5)/N of the full width = the dot above its label.
        var insetPct = (0.5 / stops.length) * 100;
        // Equal contiguous columns (no flex gap, so centers are exactly
        // (i+0.5)/N); padding gives the labels breathing room without moving the
        // center. The dot sits centered above its label.
        var markers = stops.map(function(stop, idx) {
          var active = idx === selected;
          return '<div class="agency-stop' + (active ? ' active' : '') + '" style="flex:1;min-width:6rem;padding:0 0.4rem;text-align:center">'
            + '<div style="height:0.55rem;width:0.55rem;border-radius:9999px;margin:0 auto 0.4rem;background:' + (active ? 'var(--accent)' : 'var(--border)') + ';box-shadow:' + (active ? '0 0 0 4px color-mix(in srgb, var(--accent) 14.000000000000002%, transparent)' : 'none') + '"></div>'
            + '<div style="font-family:var(--font-headline);font-size:0.58rem;letter-spacing:0.12em;text-transform:uppercase;color:' + (active ? 'var(--accent)' : 'var(--muted)') + '">' + esc(stop[1]) + '</div>'
            + '<div style="font-size:0.67rem;color:var(--muted);line-height:1.35;margin-top:0.25rem">' + esc(stop[2]) + '</div>'
            + '</div>';
        }).join('');
        return '<div class="settings-section agency-control-panel" data-agency-authority-panel="1">'
          + '<div class="settings-section-title">' + esc(title) + '</div>'
          + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.85rem">' + esc(help) + '</div>'
          + '<div style="padding:0 calc(' + insetPct + '% - 8px)">'
          +   '<input class="agency-discrete-slider" data-agency-slider="' + esc(field) + '" data-agency-values="' + esc(stops.map(function(stop) { return stop[0]; }).join('|')) + '" type="range" min="0" max="' + lastIdx + '" step="1" value="' + selected + '" aria-label="' + esc(title) + ' level">'
          + '</div>'
          + '<div style="display:flex;align-items:flex-start;margin-top:0.6rem">' + markers + '</div>'
          + '</div>';
      }
      function listValue(values) {
        if (!values || !values.length) return '<span style="color:var(--muted)">none configured</span>';
        return values.map(function(v) { return '<span class="badge muted" style="font-size:0.62rem;margin:0 0.25rem 0.25rem 0">' + esc(v) + '</span>'; }).join('');
      }
      function renderLastEvaluation(evaluation) {
        if (!evaluation) {
          return '<div class="settings-section"><div class="settings-section-title">Agency Evaluation Evidence</div>'
            + '<div style="font-size:0.78rem;color:var(--muted)">No agency evaluation has been recorded yet.</div></div>';
        }
        var providers = evaluation.providers || [];
        var providerRows = providers.length
          ? providers.map(function(provider) {
            return '<tr><td>' + esc(provider.provider || 'unknown') + '</td><td>' + esc(String(provider.candidates_discovered || 0)) + '</td><td>' + esc(String(provider.candidates_included || 0)) + '</td><td>' + esc(String(provider.skipped_by_agency_level || 0)) + '</td></tr>';
          }).join('')
          : '<tr><td colspan="4" style="color:var(--muted)">No provider detail recorded.</td></tr>';
        return '<div class="settings-section" data-agency-evaluation-evidence="1">'
          + '<div class="settings-section-title">Agency Evaluation Evidence</div>'
          + '<div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(10rem,1fr));gap:0.75rem;margin-bottom:0.75rem">'
          + '<div><div class="settings-label">Outcome</div><div style="font-family:var(--font-mono);font-size:0.8rem">' + esc(evaluation.outcome || 'unknown') + '</div></div>'
          + '<div><div class="settings-label">Recorded</div><div style="font-family:var(--font-mono);font-size:0.8rem">' + esc(evaluation.created_at || 'unknown') + '</div></div>'
          + '<div><div class="settings-label">Candidates</div><div style="font-family:var(--font-mono);font-size:0.8rem">' + esc(String(evaluation.candidate_count || 0)) + '</div></div>'
          + '<div><div class="settings-label">Providers</div><div style="font-family:var(--font-mono);font-size:0.8rem">' + esc(String(evaluation.provider_count || 0)) + '</div></div>'
          + '</div>'
          + (evaluation.error ? '<div style="font-size:0.74rem;color:var(--error);margin-bottom:0.65rem">' + errorDetailsHtml(evaluation.error) + '</div>' : '')
          + '<table class="table compact"><thead><tr><th>Provider</th><th>Found</th><th>Included</th><th>Skipped</th></tr></thead><tbody>' + providerRows + '</tbody></table>'
          + '</div>';
      }
      var enabled = !!agency.enabled;
      var agencyLevel = agency.agency_level || 'disabled';
      var autonomyLevel = agency.autonomy_level || 'always_ask';
      var statusBadge = enabled
        ? statusBadgeHTML('success', 'enabled')
        : statusBadgeHTML('neutral', 'disabled');
      var saveDisabled = this._agencyDirty ? '' : ' disabled style="opacity:0.4;pointer-events:none"';
      // Live phrase-match status mirroring the hero ("✓ phrase matches").
      var confirmPhrase = 'CONFIRM AGENCY AUTHORITY CHANGE';
      var html = '<div class="settings-form agency-authority-readonly" style="max-width:1080px">'
        + '<div class="settings-section" style="border-color:rgba(234,179,8,0.4);background:linear-gradient(100deg,rgba(234,179,8,0.08),transparent)">'
        + '<div class="settings-section-title" style="color:var(--warning)" title="Agency authority">Proactive behavior and safety</div>'
        + '<div style="font-size:0.78rem;line-height:1.55;color:var(--text);margin-bottom:0.65rem">'
        + 'These settings decide how much Kopos does on its own, and when it must ask you first. A change needs your typed confirmation, and Kopos records it.'
        + '</div>'
        + '<details class="settings-advanced"><summary>How changes are applied</summary>'
        + '<div style="font-size:0.72rem;line-height:1.5;color:var(--muted)">Agency and autonomy are authority-bearing runtime controls. This panel renders finite persisted controls and intentionally does not save through ordinary config routes. '
        + 'Writable dashboard controls use the runtime websocket/control channel with explicit operator confirmation and audit evidence. '
        + 'No agency-specific REST endpoint is used here. Raising agency or autonomy through generic settings is blocked by the central config service.</div>'
        + '</details>'
        + '</div>'
        + '<div class="settings-section">'
        + '<div class="settings-section-title">Current Policy Summary</div>'
        + '<div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(13rem,1fr));gap:0.75rem">'
        + '<div><div class="settings-label">Runtime agency</div><div class="settings-toggle-wrap"><label class="toggle"><input type="checkbox" data-agency-toggle="enabled"' + (enabled ? ' checked' : '') + '><span class="toggle-track"></span></label><span class="settings-toggle-label">' + (enabled ? 'On' : 'Off') + '</span> ' + statusBadge + '</div></div>'
        + '<div><div class="settings-label">Pause unasked actions</div><div class="settings-toggle-wrap"><label class="toggle"><input type="checkbox" data-agency-toggle="paused"' + (agency.paused ? ' checked' : '') + '><span class="toggle-track"></span></label><span class="settings-toggle-label">' + (agency.paused ? 'Paused' : 'Running') + '</span></div></div>'
        + '<div><div class="settings-label">Cadence</div><div style="font-family:var(--font-mono);font-size:0.8rem">' + esc(String(agency.cadence_minutes || 0)) + ' minutes</div></div>'
        + '<div><div class="settings-label">Max concurrent autonomous tasks</div><div style="font-family:var(--font-mono);font-size:0.8rem">' + esc(String(agency.max_concurrent_tasks || 0)) + '</div></div>'
        + '<div><div class="settings-label">Cloud token daily limit</div><div style="font-family:var(--font-mono);font-size:0.8rem">' + esc(String(agency.cloud_token_daily_limit || 0)) + ' tokens</div></div>'
        + '<div><div class="settings-label">Notification policy</div><div style="font-family:var(--font-mono);font-size:0.8rem">' + esc(agency.notification_policy || 'summary_only') + '</div></div>'
        + '<div><div class="settings-label">Quiet hours (HH:MM, local)</div><div style="display:flex;gap:0.4rem;align-items:center">'
        +   '<input type="text" data-agency-field="quiet_hours_start" value="' + esc(agency.quiet_hours_start || '') + '" placeholder="22:00" style="width:4.5rem">'
        +   '<span>to</span><input type="text" data-agency-field="quiet_hours_end" value="' + esc(agency.quiet_hours_end || '') + '" placeholder="07:00" style="width:4.5rem"></div></div>'
        + '<div><div class="settings-label">Message me with its own ideas</div><div class="settings-toggle-wrap"><label class="toggle"><input type="checkbox" data-agency-field="outreach.enabled" data-agency-field-type="bool"' + ((agency.outreach || {}).enabled ? ' checked' : '') + '><span class="toggle-track"></span></label><span class="settings-toggle-label">' + ((agency.outreach || {}).enabled ? 'On' : 'Off') + '</span></div></div>'
        + '<div><div class="settings-label">Most unasked messages a day</div><input type="number" min="1" data-agency-field="outreach.max_per_day" data-agency-field-type="number" value="' + esc(String((agency.outreach || {}).max_per_day || '')) + '" style="width:5rem"></div>'
        + '<div><div class="settings-label">Minutes between unasked messages</div><input type="number" min="0" data-agency-field="outreach.min_interval_minutes" data-agency-field-type="number" value="' + esc(String((agency.outreach || {}).min_interval_minutes || 0)) + '" style="width:5rem"></div>'
        + '<div><div class="settings-label">Channels for unasked messages</div><input type="text" data-agency-field="outreach.platforms" data-agency-field-type="list" value="' + esc(((agency.outreach || {}).platforms || []).join(', ')) + '" placeholder="all operator channels" style="width:12rem"></div>'
        + '</div>'
        + '<div style="margin-top:0.85rem"><div class="settings-label">Allowed scopes</div>' + listValue(agency.allowed_scopes || []) + '</div>'
        + '<div style="margin-top:0.65rem"><div class="settings-label">Allowed action classes</div>' + listValue(agency.allowed_action_classes || []) + '</div>'
        + '</div>'
        + renderLastEvaluation(agency.last_evaluation)
        + renderDiscreteSlider('How proactive (agency)', 'agency_level', agencyLevel, agencyStops, 'How actively Kopos looks for useful work on its own.')
        + renderDiscreteSlider('When to ask first (autonomy)', 'autonomy_level', autonomyLevel, autonomyStops, 'When Kopos must ask you before it does approved work.')
        + '<div class="settings-section" style="border-color:var(--border-ghost)">'
        + '<div class="settings-section-title">Autonomy is not permission</div>'
        + '<div style="font-size:0.74rem;line-height:1.55;color:var(--muted)">Autonomy controls <strong>when</strong> the agent asks before acting and whether it self-initiates work. It does <strong>not</strong> grant the agent the <strong>capability</strong> to run shell/CLI/tools — that is gated separately by the security allowlists (filesystem, interpreter, tool surfaces). Setting autonomy to a level that never asks does not enable any tool the security policy still denies; it only removes the confirmation step for actions already permitted.</div>'
        + '</div>'
        + '<div class="settings-section agency-control-panel" data-agency-authority-panel="1">'
        + '<div class="settings-section-title">Cloud Token Budget</div>'
        + '<div style="font-size:0.75rem;color:var(--muted);margin-bottom:0.85rem">Caps unattended cloud-model tokens for agency-initiated work. 0 blocks agency-initiated cloud inference.</div>'
        + '<label class="settings-label" for="agency-cloud-token-daily-limit">Daily token limit</label>'
        + '<input class="settings-input" id="agency-cloud-token-daily-limit" data-agency-number="cloud_token_daily_limit" type="number" min="0" step="1" value="' + esc(String(agency.cloud_token_daily_limit || 0)) + '" style="max-width:14rem">'
        + '</div>'
        + '<div class="settings-section" style="border-color:' + (this._agencyDirty ? 'var(--accent-glow)' : 'var(--border-ghost)') + '">'
        + '<div class="settings-section-title">Confirm the change</div>'
        + '<div style="font-size:0.74rem;line-height:1.55;color:var(--muted)">Changes on this tab apply only after you confirm them here.</div>'
        + '<div style="margin-top:0.85rem;display:grid;gap:0.55rem">'
        + '<label style="display:flex;align-items:center;gap:0.5rem;font-size:0.74rem;color:var(--text)"><input type="checkbox" id="agency-confirm-authority"> I understand this changes what the runtime may do proactively or without asking.</label>'
        + '<div style="margin-top:0.1rem;font-size:0.72rem;color:var(--muted)">Type the confirmation phrase exactly:</div>'
        + '<div style="display:inline-block;font-family:var(--font-mono);font-size:0.78rem;letter-spacing:0.04em;color:var(--accent);background:var(--surface-2);border:1px dashed var(--accent-glow);border-radius:var(--radius);padding:0.45rem 0.7rem;user-select:all">' + confirmPhrase + '</div>'
        + '<input class="settings-input" id="agency-confirm-text" type="text" placeholder="Type the phrase above here" style="max-width:30rem" data-confirm-phrase="' + esc(confirmPhrase) + '">'
        + '<div id="agency-confirm-match" style="font-family:var(--font-mono);font-size:0.72rem;min-height:1rem"></div>'
        + '<div style="display:flex;align-items:center;gap:0.75rem;flex-wrap:wrap"><button class="btn" id="agency-control-save"' + saveDisabled + '>Apply Agency Controls</button><button class="btn secondary" id="agency-control-cancel"' + saveDisabled + '>Cancel</button><div id="agency-control-status" style="font-size:0.74rem;color:var(--muted)"></div></div>'
        + '</div>'
        + '</div>'
        + '</div>';
      return html;
    },
  });
