  Object.assign(App, {
    renderSkills: function() {
      _catalogThemeVars = [];
      _catalogThemeData = [];
      var self = this;
      var tab = self._skillsTab || 'installed';
      if (tab !== 'installed' && tab !== 'catalog') tab = 'installed';
      var tabs = '<div class="tabs" style="margin-bottom:1rem">'
        + '<button class="' + (tab === 'installed' ? 'active' : '') + '" data-skills-tab="installed">Installed</button>'
        + '<button class="' + (tab === 'catalog' ? 'active' : '') + '" data-skills-tab="catalog">Catalog</button>'
        + '</div>';
      if (!self._skillsSnapshot) self._wsSubscribe(['skills']);
      if (tab === 'installed') {
        var installedSkills = (self._skillsSnapshot && self._skillsSnapshot.skills) || [];
        return Promise.resolve(renderInstalledSkillsPanel(tabs, installedSkills));
      }
      if (!self._skillsSnapshot) {
        return Promise.resolve(tabs + renderTopicLoadingCard('skills', 'skills catalog'));
      }
      if (!self._pluginsSnapshot) self._wsSubscribe(['plugins']);
      return Promise.all([
        Promise.resolve({ skills: (self._skillsSnapshot && self._skillsSnapshot.skills) || [] }),
        Promise.resolve({
          ok: true,
          data: (self._skillsSnapshot && self._skillsSnapshot.catalog) || { items: [], skills: [], plugins: [], themes: [], apps: [] },
          label: 'skills-catalog'
        }),
        Promise.resolve((self._pluginsSnapshot || { plugins: [] }))
      ]).then(function(results) {
        var data = results[0] || {};
        var catalogData = (results[1] && results[1].data) ? results[1].data : { items: [] };
        var catalogStatus = catalogData.status || {};
        var skillCatalogStatus = catalogStatus.skills || {};
        var pluginCatalogStatus = catalogStatus.plugins || {};
        var installedPlugins = (results[2] && results[2].plugins) || [];
        var skills = data.skills || [];
        var catalogItems = (catalogData.skills || catalogData.items || []).filter(function(i) { return (i.source || '') === 'registry'; });
        var installedSkillSet = {};
        skills.forEach(function(s) {
          var skillName = (s && s.name) ? String(s.name).trim().toLowerCase() : '';
          if (skillName) installedSkillSet[skillName] = true;
        });

        var catalogHtml = '';
        if (catalogItems.length > 0) {
          var catRows = catalogItems.map(function(item) {
            var name = item.name || item.filename || '';
            var description = String(item.description || '').trim();
            var summary = description || 'No description provided for this catalog entry yet.';
            var metaParts = [];
            if (item.kind) metaParts.push(String(item.kind));
            if (item.version) metaParts.push('v' + String(item.version));
            if (item.tags && item.tags.length) metaParts.push(String(item.tags.slice(0, 4).join(', ')));
            var metaLine = metaParts.length ? metaParts.join(' • ') : '';
            var searchText = [
              name,
              summary,
              item.kind || '',
              item.version || '',
              (item.tags && item.tags.length) ? item.tags.join(' ') : ''
            ].join(' ').toLowerCase();
            var isInstalled = !!installedSkillSet[String(name).trim().toLowerCase()];
            var installedMark = isInstalled
              ? '<span class="badge success" style="font-size:0.62rem;padding:0.08rem 0.35rem">installed</span>'
              : '';
            return '<label data-catalog-row="1" data-catalog-search="' + esc(searchText) + '" style="display:flex;align-items:flex-start;gap:0.6rem;padding:0.6rem 0.65rem;border:1px solid var(--border-ghost);border-radius:6px;background:rgba(255,255,255,0.01)">'
              + '<input type="checkbox" class="cat-skill-check" value="' + esc(name) + '"' + (isInstalled ? ' checked' : '') + ' data-installed="' + (isInstalled ? '1' : '0') + '" data-content="' + esc(item.content || item.source_content || '') + '">'
              + '<div style="min-width:0;flex:1">'
              + '<div style="display:flex;align-items:center;gap:0.4rem;flex-wrap:wrap">'
              + '<span style="font-family:var(--font-mono);font-size:0.82rem;color:var(--text)">' + esc(name) + '</span>'
              + installedMark
              + '</div>'
              + '<div style="margin-top:0.18rem;font-size:0.75rem;color:var(--muted);line-height:1.35">' + esc(summary) + '</div>'
              + (metaLine ? '<div style="margin-top:0.2rem;font-size:0.68rem;color:var(--text-dim);text-transform:uppercase;letter-spacing:0.04em">' + esc(metaLine) + '</div>' : '')
              + '</div>'
              + '</label>';
          }).join('');
          catalogHtml = ''
            + '<div class="card" style="margin-bottom:1rem">'
            + '  <div style="display:flex;justify-content:space-between;align-items:center;gap:0.75rem;flex-wrap:wrap">'
            + '    <div><div class="card-title">catalog</div><div style="font-size:0.75rem;color:var(--muted)">registry skills (' + catalogItems.length + ')</div></div>'
            + '    <div style="display:flex;gap:0.5rem;flex-wrap:wrap">'
            + '      <button class="btn secondary" id="btn-catalog-refresh">' + uiBtnLabel('refresh', 'Refresh Catalog') + '</button>'
            + '      <button class="btn secondary" id="btn-catalog-install">' + uiBtnLabel('download', 'Install selected') + '</button>'
            + '      <button class="btn secondary" id="btn-catalog-activate">' + uiBtnLabel('power', 'Activate selected') + '</button>'
            + '      <button class="btn" id="btn-catalog-install-activate">' + uiBtnLabel('spark', 'Install + Activate') + '</button>'
            + '    </div>'
            + '  </div>'
            + '  <div style="margin-top:0.75rem">'
            + '    <input type="text" id="catalog-filter-input" placeholder="Search catalog by name, description, tags..."'
            + '      style="width:100%;padding:0.5rem 0.65rem;background:var(--surface);border:1px solid var(--border);border-radius:4px;color:var(--text);font-family:var(--font)">'
            + '  </div>'
            + '  <div style="margin-top:0.75rem;max-height:min(62vh,680px);overflow:auto;padding-right:0.25rem;display:grid;grid-template-columns:repeat(auto-fit,minmax(360px,1fr));gap:0.55rem">' + catRows + '</div>'
            + '  <div id="catalog-filter-empty" style="display:none;margin-top:0.5rem;font-size:0.78rem;color:var(--muted)">No catalog skills match this filter.</div>'
            + '</div>';
        } else {
          catalogHtml = ''
            + '<div class="card" style="margin-bottom:1rem">'
            + '  <div style="display:flex;justify-content:space-between;align-items:center;gap:0.75rem;flex-wrap:wrap">'
            + '    <div><div class="card-title">catalog</div><div style="font-size:0.75rem;color:var(--muted)">registry skills (0)</div></div>'
            + '    <div style="display:flex;gap:0.5rem;flex-wrap:wrap">'
            + '      <button class="btn secondary" id="btn-catalog-refresh">' + uiBtnLabel('refresh', 'Refresh Catalog') + '</button>'
            + '    </div>'
            + '  </div>'
            + '  <div style="margin-top:0.75rem;font-size:0.8125rem;color:var(--muted)">' + esc(skillCatalogStatus.message || 'No registry catalog skills available.') + '</div>'
            + '</div>';
        }

        // ── Plugins section ──
        // Merge catalog plugins with locally installed plugins
        // A copy: installed plugins are appended below, and catalogData is the cached snapshot
        // that every later render reads.
        var pluginItems = (catalogData.plugins || []).slice();
        var pluginCatalogNotice = '';
        if (pluginCatalogStatus && pluginCatalogStatus.message) {
          var pluginNoticeColor = pluginCatalogStatus.state === 'unavailable' ? 'var(--warning)' : 'var(--muted)';
          pluginCatalogNotice = '<div style="margin-top:0.55rem;font-size:0.75rem;color:' + pluginNoticeColor + ';line-height:1.35">'
            + esc(pluginCatalogStatus.message)
            + (pluginCatalogStatus.fallback_used ? ' Bundled fallback plugins are shown below.' : '')
            + '</div>';
        }
        var catalogPluginNames = {};
        pluginItems.forEach(function(p) { catalogPluginNames[(p.name || '').toLowerCase()] = true; });
        // Add installed plugins not already in catalog
        installedPlugins.forEach(function(p) {
          if (!catalogPluginNames[(p.name || '').toLowerCase()]) {
            pluginItems.push({
              name: p.name,
              description: (p.tools && p.tools.length > 0 ? p.tools.map(function(t) { return t.name; }).join(', ') : 'Installed plugin'),
              version: '',
              tier: 'installed',
              author: '',
              status: p.status,
              tools: p.tools,
            });
          }
        });
        var pluginsHtml = '';
        if (pluginItems.length > 0) {
          var pluginRows = pluginItems.map(function(p) {
            var name = p.name || '';
            var desc = p.description || '';
            var version = p.version || '';
            var tier = p.tier || '';
            var author = p.author || '';
            var installable = !!(p.source_url || p.source_path || p.content);
            var tierBadge = tier === 'official'
              ? statusBadgeHTML('success', 'official')
              : tier === 'community'
                ? statusBadgeHTML('neutral', 'community')
                : statusBadgeHTML('neutral', tier);
            return '<div style="display:flex;align-items:flex-start;gap:0.6rem;padding:0.6rem 0.65rem;border:1px solid var(--border-ghost);border-radius:6px;background:rgba(255,255,255,0.01)">'
              + '<div style="min-width:0;flex:1">'
              + '<div style="display:flex;align-items:center;gap:0.4rem;flex-wrap:wrap">'
              + '<span style="font-family:var(--font-mono);font-size:0.82rem;color:var(--text)">' + esc(name) + '</span>'
              + tierBadge
              + '<span style="font-size:0.68rem;color:var(--text-dim)">v' + esc(version) + '</span>'
              + '</div>'
              + '<div style="margin-top:0.18rem;font-size:0.75rem;color:var(--muted);line-height:1.35">' + esc(desc) + '</div>'
              + (author ? '<div style="margin-top:0.15rem;font-size:0.68rem;color:var(--text-dim)">by ' + esc(author) + '</div>' : '')
              + '</div>'
              + (tier === 'installed'
                ? '<span class="badge success" style="font-size:0.7rem;padding:0.25rem 0.5rem">\u2714 Installed</span>'
                : installable
                  ? '<button class="btn secondary" data-plugin-install="' + esc(name) + '" style="font-size:0.75rem;padding:0.3rem 0.6rem;white-space:nowrap">' + uiBtnLabel('download', 'Install') + '</button>'
                  : '<span class="badge muted" title="Install unavailable: the plugin catalog entry does not publish a source URL yet." style="font-size:0.7rem;padding:0.25rem 0.5rem">install unavailable</span>')
              + '</div>';
          }).join('');
          pluginsHtml = ''
            + '<div class="card" style="margin-bottom:1rem">'
            + '  <div style="display:flex;justify-content:space-between;align-items:center;gap:0.75rem;flex-wrap:wrap">'
            + '    <div><div class="card-title">plugins</div><div style="font-size:0.75rem;color:var(--muted)">available plugins (' + pluginItems.length + ')</div></div>'
            + '  </div>'
            + pluginCatalogNotice
            + '  <div style="margin-top:0.75rem;display:grid;grid-template-columns:repeat(auto-fit,minmax(360px,1fr));gap:0.55rem">' + pluginRows + '</div>'
            + '</div>';
        }

        // ── Plugins empty state ──
        if (!pluginsHtml) {
          pluginsHtml = ''
            + '<div class="card" style="margin-bottom:1rem">'
            + '  <div style="display:flex;justify-content:space-between;align-items:center;gap:0.75rem;flex-wrap:wrap">'
            + '    <div><div class="card-title">plugins</div><div style="font-size:0.75rem;color:var(--muted)">0 plugins installed</div></div>'
            + '  </div>'
            + pluginCatalogNotice
            + '  <div style="margin-top:0.75rem;font-size:0.8125rem;color:var(--muted)">No plugins installed. Install with <code style="background:var(--surface);padding:0.15rem 0.35rem;border-radius:3px;font-size:0.78rem">kopos plugins install &lt;name&gt;</code></div>'
            + '</div>';
        }

        // ── Themes section ──
        var themeItems = catalogData.themes || [];
        var themesHtml = '';
        if (themeItems.length > 0) {
          var themeRows = themeItems.map(function(th) {
            var name = th.name || th.id || '';
            var desc = th.description || '';
            var author = th.author || '';
            var swatch = th.swatch || th.variables && th.variables['--accent'] || '#888';
            var installed = th.installed;
            var source = th.source || '';
            var installedBadge = installed
              ? '<span class="badge success" style="font-size:0.62rem;padding:0.08rem 0.35rem">installed</span>'
              : '';
            var sourceBadge = source === 'builtin'
              ? '<span class="badge neutral" style="font-size:0.62rem;padding:0.08rem 0.35rem">builtin</span>'
              : source === 'catalog'
                ? '<span class="badge neutral" style="font-size:0.62rem;padding:0.08rem 0.35rem;background:var(--accent-dim);color:var(--text)">catalog</span>'
                : '';
            var vars = th.variables || {};
            var textures = th.textures || {};
            var textureNames = Object.keys(textures);
            var textureHint = textureNames.length > 0
              ? '<div style="margin-top:0.15rem;font-size:0.62rem;color:var(--accent-dim);text-transform:uppercase;letter-spacing:0.05em">\u2728 ' + textureNames.join(', ') + ' texture' + (textureNames.length > 1 ? 's' : '') + '</div>'
              : '';
            var fonts = th.fonts || [];
            _catalogThemeVars = _catalogThemeVars || [];
            var varIdx = _catalogThemeVars.length;
            _catalogThemeVars.push(vars);
            _catalogThemeData.push({ textures: textures, fonts: th.fonts || [] });

            // ── The entire card IS the theme preview ──
            // Every element uses the theme's own colors, font, and texture.
            var v = {
              bg:      vars['--bg'] || '#111',
              surface: vars['--surface'] || '#222',
              accent:  vars['--accent'] || '#888',
              text:    vars['--text'] || '#eee',
              muted:   vars['--muted'] || '#999',
              border:  vars['--border'] || '#444',
              highlight: vars['--highlight'] || vars['--secondary'] || vars['--accent'] || '#888'
            };

            // Texture as card background. Wrap raw URLs in url(); CSS values used as-is.
            var bodyTex = '';
            if (textures.body && textures.body.value) {
              var rawVal = textures.body.value;
              // If kind is "url", the value is a raw URL — wrap in css url().
              // If kind is "css" or "file", the value is already a CSS expression (url() or gradient).
              if (textures.body.kind === 'url' && rawVal.indexOf('url(') !== 0) {
                bodyTex = "url('" + rawVal.replace(/'/g, "\\'") + "')";
              } else {
                bodyTex = rawVal.replace(/"/g, "'");
              }
            }
            var bgStyle;
            if (bodyTex) {
              var isTiled = textures.body && textures.body.tile;
              bgStyle = 'background-image:' + bodyTex + ';background-color:' + v.bg
                + (isTiled ? ';background-repeat:repeat' : ';background-size:cover;background-position:center');
            } else {
              bgStyle = 'background:' + v.bg;
            }

            // Font from theme's Google Fonts URL.
            var fontStyle = '';
            var thFonts = th.fonts || [];
            if (thFonts.length > 0) {
              var fm = thFonts[0].match(/family=([^:&]+)/);
              if (fm) fontStyle = "font-family:'" + fm[1].replace(/\+/g, ' ') + "',var(--font-mono);";
            }

            // Action button styled in theme colors.
            var actionBtn = '';
            if (source === 'builtin') {
              actionBtn = '<span style="display:inline-block;font-size:0.68rem;padding:0.2rem 0.5rem;border:1px solid ' + v.accent + ';border-radius:4px;color:' + v.accent + '">builtin</span>';
            } else if (installed) {
              actionBtn = '<button data-theme-uninstall="' + esc(th.id) + '" style="width:100%;padding:0.4rem;font-size:0.72rem;background:transparent;border:1px solid ' + v.muted + ';border-radius:4px;color:' + v.muted + ';cursor:pointer">Uninstall</button>';
            } else {
              actionBtn = '<button data-theme-install="' + esc(th.id) + '" style="width:100%;padding:0.4rem;font-size:0.72rem;background:' + v.accent + ';border:none;border-radius:4px;color:' + v.bg + ';cursor:pointer;font-weight:600">Install</button>';
            }

            // D4: scrim behind the text using the theme's OWN bg color (alpha) so
            // name/description meet the A6 contrast floor over busy photographic
            // backgrounds (Parchment/Tokyo/Ancient Cosmic), while the artwork still
            // shows through faintly and around the card.
            var scrim = (function(c) { c = String(c || '').trim(); var m = c.match(/^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$/); if (!m) return c; var h = m[1]; if (h.length === 3) h = h.replace(/(.)/g, '$1$1'); var r = parseInt(h.slice(0, 2), 16), g = parseInt(h.slice(2, 4), 16), b = parseInt(h.slice(4, 6), 16); return 'rgba(' + r + ',' + g + ',' + b + ',0.86)'; })(v.bg);
            return '<div style="display:flex;flex-direction:column;gap:0.4rem;padding:0.75rem;border:1px solid ' + v.border + ';border-radius:8px;' + bgStyle + ';' + fontStyle + ';min-height:180px">'
              // Text sits on a theme-bg scrim for legibility over artwork.
              + '<div style="background:' + scrim + ';border-radius:6px;padding:0.55rem 0.65rem;display:flex;flex-direction:column;gap:0.4rem;flex:1">'
              // Title row: name + badge.
              + '<div style="display:flex;align-items:center;gap:0.4rem;flex-wrap:wrap">'
              + '<span style="font-size:0.9rem;font-weight:700;color:' + v.text + ';letter-spacing:0.01em">' + esc(name) + '</span>'
              + (installed ? '<span style="font-size:0.58rem;padding:0.12rem 0.35rem;border-radius:3px;background:' + v.accent + ';color:' + v.bg + ';font-weight:600;text-transform:uppercase;letter-spacing:0.08em">installed</span>' : '')
              + '</div>'
              // Accent divider line.
              + '<div style="height:2px;background:linear-gradient(90deg,' + v.accent + ',' + v.highlight + ',transparent);border-radius:1px;margin:0.1rem 0"></div>'
              // Description in theme's muted color.
              + '<div style="font-size:0.78rem;color:' + v.muted + ';line-height:1.4;flex:1">' + esc(desc) + '</div>'
              // Font name.
              + '<div style="font-size:0.62rem;color:' + v.accent + ';opacity:0.8">'
              + (thFonts.length > 0 ? 'Font: ' + esc((thFonts[0].match(/family=([^:&]+)/) || ['', 'System'])[1].replace(/\+/g, ' ')) : 'Font: System Default')
              + '</div>'
              // Author.
              + (author ? '<div style="font-size:0.62rem;color:' + v.muted + ';opacity:0.7">by ' + esc(author) + '</div>' : '')
              + '</div>'
              // Install button at bottom, themed (outside the scrim).
              + '<div style="margin-top:auto;padding-top:0.5rem">' + actionBtn + '</div>'
              + '</div>';
          }).join('');
          themesHtml = ''
            + '<div class="card" style="margin-bottom:1rem">'
            + '  <div><div class="card-title">themes</div><div style="font-size:0.75rem;color:var(--muted)">available themes (' + themeItems.length + ')</div></div>'
            + '  <div style="margin-top:0.75rem;display:grid;grid-template-columns:repeat(auto-fit,minmax(280px,1fr));gap:0.55rem">' + themeRows + '</div>'
            + '</div>';
          // Post-render: populate theme previews using buildThemePreview
          setTimeout(function() {
            document.querySelectorAll('.catalog-theme-preview').forEach(function(el) {
              var idx = parseInt(el.getAttribute('data-theme-var-idx'), 10);
              if (_catalogThemeVars && _catalogThemeVars[idx]) {
                var preview = buildThemePreview(_catalogThemeVars[idx], _catalogThemeData[idx]);
                el.appendChild(preview);
              }
            });
            // Preload theme fonts so previews render with correct typography.
            (_catalogThemeData || []).forEach(function(td) {
              if (td.fonts && td.fonts.length > 0) {
                td.fonts.forEach(function(url) {
                  if (!document.querySelector('link[href="' + url + '"]')) {
                    var link = document.createElement('link');
                    link.rel = 'stylesheet';
                    link.href = url;
                    document.head.appendChild(link);
                  }
                });
              }
            });
          }, 0);
        }

        if (tab === 'catalog') {
        // ── Apps section ──
        var appItems = catalogData.apps || [];
        var appsHtml = '';
        if (appItems.length > 0) {
          var appRows = appItems.map(function(a) {
            var name = a.name || '';
            var desc = a.description || '';
            var agentName = a.agent_name || '';
            var tier = a.tier || '';
            var tierBadge = tier === 'official'
              ? '<span class="badge success" style="font-size:0.62rem;padding:0.08rem 0.35rem">official</span>'
              : '<span class="badge neutral" style="font-size:0.62rem;padding:0.08rem 0.35rem">' + esc(tier) + '</span>';
            return '<div style="display:flex;align-items:flex-start;gap:0.6rem;padding:0.6rem 0.65rem;border:1px solid var(--border-ghost);border-radius:6px;background:rgba(255,255,255,0.01)">'
              + '<div style="min-width:0;flex:1">'
              + '<div style="display:flex;align-items:center;gap:0.4rem;flex-wrap:wrap">'
              + '<span style="font-family:var(--font-mono);font-size:0.82rem;color:var(--text)">' + esc(name) + '</span>'
              + tierBadge
              + (a.version ? '<span style="font-size:0.68rem;color:var(--text-dim)">v' + esc(a.version) + '</span>' : '')
              + '</div>'
              + (agentName ? '<div style="margin-top:0.15rem;font-size:0.75rem;color:var(--accent)">\u2728 ' + esc(agentName) + '</div>' : '')
              + '<div style="margin-top:0.18rem;font-size:0.75rem;color:var(--muted);line-height:1.35">' + esc(desc) + '</div>'
              + '<div style="margin-top:0.2rem;font-size:0.68rem;color:var(--text-dim)">'
              + (a.skills_count ? a.skills_count + ' skills' : '') + (a.subagents_count ? ' \u00b7 ' + a.subagents_count + ' subagents' : '')
              + (a.min_model_params ? ' \u00b7 min ' + a.min_model_params : '')
              + '</div>'
              + '</div>'
              + (a.installed
                  ? '<span class="badge success" style="font-size:0.62rem;padding:0.08rem 0.35rem;align-self:center;white-space:nowrap">installed</span>'
                  : '<button class="btn secondary" data-app-install="' + esc(name) + '" style="font-size:0.75rem;padding:0.3rem 0.6rem;white-space:nowrap">' + uiBtnLabel('download', 'Install') + '</button>')
              + '</div>';
          }).join('');
          appsHtml = ''
            + '<div class="card" style="margin-bottom:1rem">'
            + '  <div><div class="card-title">apps</div><div style="font-size:0.75rem;color:var(--muted)">available apps (' + appItems.length + ')</div></div>'
            + '  <div style="margin-top:0.75rem;display:grid;grid-template-columns:repeat(auto-fit,minmax(360px,1fr));gap:0.55rem">' + appRows + '</div>'
            + '</div>';
        }

          return tabs + catalogHtml + pluginsHtml + appsHtml + themesHtml;
        }

        return renderInstalledSkillsPanel(tabs, skills);
      });
    },

    _closeSkillDeleteModal: function() {
      var modal = document.getElementById('skill-delete-modal');
      if (modal) modal.remove();
    },

    _closeSkillDetailModal: function() {
      var modal = document.getElementById('skill-detail-modal');
      if (modal) modal.remove();
    },

    _openSkillDetailModal: function(skillId, skillName) {
      var self = this;
      if (!skillId) {
        toast('Skill definition is unavailable for this entry');
        return;
      }
      self._closeSkillDetailModal();
      var skill = ((self._skillsSnapshot && self._skillsSnapshot.skills) || []).find(function(entry) {
        return String(entry.id || entry.name || '') === String(skillId) || String(entry.name || '') === String(skillName || '');
      }) || { id: skillId, name: skillName };
      var detailPromise = Promise.resolve(skill);
      if (skill.id && skill.source_path && !skill.source_content) {
        detailPromise = self._wsControlRequest('skill.source.read', { id: skill.id }, 30000).then(function(result) {
          skill.source_content = result.content || '';
          skill.source_path = result.source_path || skill.source_path;
          return skill;
        });
      }
      detailPromise.then(function(skill) {
        var modal = document.createElement('div');
        modal.id = 'skill-detail-modal';
        modal.style.position = 'fixed';
        modal.style.inset = '0';
        modal.style.zIndex = '1000';
        modal.style.background = 'rgba(0,0,0,0.65)';
        modal.style.display = 'flex';
        modal.style.alignItems = 'center';
        modal.style.justifyContent = 'center';
        modal.style.padding = '1.5rem';

        var sourceContent = skill.source_content || '';
        var sourcePath = skill.source_path || '';
        var summary = skill.description || 'No description available.';
        var kindLabel = skill.built_in ? 'builtin' : (skill.kind || 'skill');
        var canEdit = !!sourcePath && !skill.built_in;
        var metaBadges = ''
          + '<span class="badge muted">' + esc(kindLabel) + '</span>'
          + '<span class="badge">' + esc(skill.risk_level || 'Unknown') + '</span>'
          + '<span class="badge ' + (skill.enabled ? 'success' : 'muted') + '">' + (skill.enabled ? 'enabled' : 'disabled') + '</span>';

        var html = ''
          + '<div style="width:min(960px, 100%);max-height:calc(100vh - 3rem);overflow:hidden;background:var(--bg);border:1px solid var(--border);border-radius:8px;box-shadow:0 20px 40px rgba(0,0,0,0.45);display:flex;flex-direction:column">'
          + '  <div style="padding:1rem 1.25rem;border-bottom:1px solid var(--border);display:flex;align-items:flex-start;justify-content:space-between;gap:1rem">'
          + '    <div style="min-width:0">'
          + '      <div style="font-weight:700;font-size:1rem">' + esc(skill.name || skillName || 'Skill') + '</div>'
          + '      <div style="margin-top:0.35rem;display:flex;gap:0.4rem;flex-wrap:wrap">' + metaBadges + '</div>'
          + '      <div style="margin-top:0.6rem;font-size:0.85rem;color:var(--muted);line-height:1.45">' + esc(summary) + '</div>'
          + '    </div>'
          + '    <div style="display:flex;gap:0.5rem;align-items:center">'
          + (canEdit ? '<button class="btn secondary" data-skill-edit-start style="padding:0.25rem 0.6rem">Edit</button>' : '')
          + '      <button class="btn secondary" data-skill-detail-close style="padding:0.25rem 0.6rem">Close</button>'
          + '    </div>'
          + '  </div>'
          + '  <div style="padding:1rem 1.25rem;overflow:auto">'
          + (sourcePath ? '<div style="margin-bottom:0.75rem;font-size:0.75rem;color:var(--muted)">Source: <span style="font-family:var(--font-mono);color:var(--text)">' + esc(sourcePath) + '</span></div>' : '')
          + (sourceContent
            ? '<div data-skill-source-view>'
              + '<div style="padding:1rem;background:var(--surface);border:1px solid var(--border);border-radius:6px;line-height:1.6;font-size:0.85rem" class="md-content">' + renderSafeMarkdown(sourceContent) + '</div>'
              + '</div>'
            : '<div class="card" style="color:var(--muted)">No source definition is available for this skill.</div>')
          + (canEdit
            ? '<div data-skill-source-editor style="display:none">'
              + '<textarea id="skill-detail-editor" style="width:100%;min-height:420px;padding:1rem;background:var(--surface);border:1px solid var(--border);border-radius:6px;white-space:pre;font-family:var(--font-mono);font-size:0.78rem;line-height:1.45;color:var(--text);resize:vertical">' + esc(sourceContent) + '</textarea>'
              + '<div style="display:flex;justify-content:flex-end;gap:0.5rem;margin-top:0.75rem">'
              + '<button class="btn secondary" data-skill-edit-cancel>Cancel</button>'
              + '<button class="btn" data-skill-edit-save="' + esc(skill.id || '') + '">Save</button>'
              + '</div>'
              + '</div>'
            : '')
          + '  </div>'
          + '</div>';
        setHtml(modal, html);
        document.body.appendChild(modal);
        modal.addEventListener('click', function(ev) {
          if (ev.target.closest('[data-skill-edit-start]')) {
            var view = modal.querySelector('[data-skill-source-view]');
            var editor = modal.querySelector('[data-skill-source-editor]');
            var editBtn = modal.querySelector('[data-skill-edit-start]');
            if (view) view.style.display = 'none';
            if (editor) editor.style.display = 'block';
            if (editBtn) editBtn.style.display = 'none';
            var textarea = document.getElementById('skill-detail-editor');
            if (textarea) textarea.focus();
            return;
          }
          if (ev.target.closest('[data-skill-edit-cancel]')) {
            var viewCancel = modal.querySelector('[data-skill-source-view]');
            var editorCancel = modal.querySelector('[data-skill-source-editor]');
            var editBtnCancel = modal.querySelector('[data-skill-edit-start]');
            if (viewCancel) viewCancel.style.display = '';
            if (editorCancel) editorCancel.style.display = 'none';
            if (editBtnCancel) editBtnCancel.style.display = '';
            return;
          }
          var saveBtn = ev.target.closest('[data-skill-edit-save]');
          if (saveBtn) {
            saveBtn.disabled = true;
            var sourceBody = (document.getElementById('skill-detail-editor') || {}).value || '';
            self._wsControlRequest('skill.source.update', { id: skill.id || saveBtn.getAttribute('data-skill-edit-save') || '', content: sourceBody }, 120000).then(function(result) {
              skill.source_content = result.content || sourceBody;
              toast('Updated skill source "' + (skill.name || skillName || skill.id || '') + '"');
              self._closeSkillDetailModal();
              self.refreshSkills();
            }).catch(function(err) {
              toast(err.message || 'Skill source update failed');
            }).finally(function() {
              saveBtn.disabled = false;
            });
            return;
          }
          if (ev.target === modal || ev.target.closest('[data-skill-detail-close]')) {
            self._closeSkillDetailModal();
          }
        });
      }).catch(function(err) {
        toast(err.message || 'Failed to load skill definition');
      });
    },

    _closeSkillEditorModal: function() {
      var modal = document.getElementById('skill-editor-modal');
      if (modal) modal.remove();
    },

    _openSkillEditorModal: function(skillId, existingContent) {
      // skillId === null  → create mode (POST)
      // skillId !== null  → edit mode   (PUT)
      var self = this;
      self._closeSkillEditorModal();
      var isCreate = !skillId;
      var defaultTemplate = '---\n# Skill name: lowercase, hyphenated (e.g., "combat-tactics")\nname: my-new-skill\n\n# Brief description of what this skill teaches the agent\ndescription: Describe what this skill does\n\n# Kind: "instruction" (behavioral guidance), "operational" (tool/process), or "knowledge" (reference material)\nkind: instruction\n\n# Triggers: keywords that activate this skill when they appear in user messages\ntriggers:\n  keywords:\n    - "keyword1"\n    - "keyword2"\n---\n\n# Skill Title\n\nWrite your skill instructions here. The agent will follow these\ninstructions when the trigger keywords match a user\\\'s message.\n\n## Section Heading\n\nUse markdown formatting for structure. The agent reads this content\nas guidance for how to behave, what to prioritize, and what patterns\nto follow.\n';
      var initialContent = existingContent != null ? existingContent : defaultTemplate;

      var modal = document.createElement('div');
      modal.id = 'skill-editor-modal';
      modal.style.position = 'fixed';
      modal.style.inset = '0';
      modal.style.zIndex = '1000';
      modal.style.background = 'rgba(0,0,0,0.65)';
      modal.style.display = 'flex';
      modal.style.alignItems = 'center';
      modal.style.justifyContent = 'center';
      modal.style.padding = '1.5rem';

      var html = ''
        + '<div style="width:min(780px,100%);max-height:calc(100vh - 3rem);overflow:hidden;background:var(--bg);border:1px solid var(--border);border-radius:8px;box-shadow:0 20px 40px rgba(0,0,0,0.45);display:flex;flex-direction:column">'
        + '  <div style="padding:1rem 1.25rem;border-bottom:1px solid var(--border);display:flex;align-items:center;justify-content:space-between;gap:1rem">'
        + '    <div style="font-weight:700;font-size:1rem">' + (isCreate ? 'Create Skill' : 'Edit Skill') + '</div>'
        + '    <button class="btn secondary" data-skill-editor-close style="padding:0.25rem 0.6rem">Close</button>'
        + '  </div>'
        + '  <div style="padding:1rem 1.25rem;overflow:auto;display:flex;flex-direction:column;gap:0.75rem">'
        + '    <div style="font-size:0.78rem;color:var(--muted);line-height:1.45">Write your skill in YAML+Markdown format. The YAML frontmatter (between <code>---</code> markers) defines metadata; the body below is the skill content.</div>'
        + '    <textarea id="skill-editor-textarea"'
        + '      style="width:100%;min-height:420px;padding:1rem;background:var(--surface);border:1px solid var(--border);border-radius:6px;font-family:var(--font-mono);font-size:0.78rem;line-height:1.55;color:var(--text);resize:vertical;tab-size:2"'
        + '    >' + esc(initialContent) + '</textarea>'
        + '    <div style="display:flex;justify-content:flex-end;gap:0.5rem">'
        + '      <button class="btn secondary" data-skill-editor-cancel>Cancel</button>'
        + '      <button class="btn" data-skill-editor-save="' + esc(skillId || '') + '" data-skill-editor-mode="' + (isCreate ? 'create' : 'edit') + '">' + (isCreate ? 'Create' : 'Save') + '</button>'
        + '    </div>'
        + '  </div>'
        + '</div>';

      setHtml(modal, html);
      document.body.appendChild(modal);

      var textarea = document.getElementById('skill-editor-textarea');
      if (textarea) textarea.focus();

      modal.addEventListener('click', function(ev) {
        if (ev.target === modal || ev.target.closest('[data-skill-editor-close]') || ev.target.closest('[data-skill-editor-cancel]')) {
          self._closeSkillEditorModal();
          return;
        }
        var saveBtn = ev.target.closest('[data-skill-editor-save]');
        if (saveBtn) {
          var mode = saveBtn.getAttribute('data-skill-editor-mode') || 'create';
          saveBtn.disabled = true;
          var body = (textarea && textarea.value) || '';
          if (mode !== 'create') {
            self._wsControlRequest('skill.source.update', { id: skillId || '', content: body }, 120000).then(function() {
              toast('Updated skill source');
              self._closeSkillEditorModal();
              self.refreshSkills();
            }).catch(function(err) {
              toast(err.message || 'Skill source update failed');
            }).finally(function() {
              saveBtn.disabled = false;
            });
            return;
          }
          var nameMatch = body.match(/(?:^|\n)\s*name\s*:\s*['"]?([^'"\n#]+)['"]?/);
          var skillName = nameMatch && nameMatch[1] ? nameMatch[1].trim() : '';
          if (!skillName) {
            saveBtn.disabled = false;
            toast('Skill YAML must include a name field');
            return;
          }
          self._wsControlRequest('skill.catalog.install', { name: skillName, content: body }, 120000).then(function() {
            toast('Created skill "' + skillName + '"');
            self._closeSkillEditorModal();
            self.refreshSkills();
          }).catch(function(err) {
            toast(err.message || 'Skill creation failed');
          }).finally(function() {
            saveBtn.disabled = false;
          });
          return;
        }
      });
    },

    _openSkillDeleteModal: function(skillId, skillName) {
      var self = this;
      self._closeSkillDeleteModal();
      var modal = document.createElement('div');
      modal.id = 'skill-delete-modal';
      modal.style.position = 'fixed';
      modal.style.inset = '0';
      modal.style.zIndex = '1000';
      modal.style.background = 'rgba(0,0,0,0.65)';
      modal.style.display = 'flex';
      modal.style.alignItems = 'center';
      modal.style.justifyContent = 'center';
      modal.style.padding = '1.5rem';

      var html = ''
        + '<div style="width:min(520px, 100%);background:var(--bg);border:1px solid var(--border);border-radius:8px;box-shadow:0 20px 40px rgba(0,0,0,0.45)">'
        + '  <div style="padding:1rem 1.25rem;border-bottom:1px solid var(--border);display:flex;align-items:center;justify-content:space-between;gap:1rem">'
        + '    <div style="font-weight:700">Delete Skill</div>'
        + '    <button class="btn secondary" data-skill-delete-cancel style="padding:0.25rem 0.6rem">Close</button>'
        + '  </div>'
        + '  <div style="padding:1rem 1.25rem;color:var(--muted);font-size:0.9rem;line-height:1.45">'
        + '    This action permanently removes the skill record from the runtime database.'
        + '  </div>'
        + '  <div style="padding:0 1.25rem 1rem 1.25rem">'
        + '    <div style="margin-bottom:0.45rem;font-size:0.75rem;text-transform:uppercase;color:var(--muted);letter-spacing:0.05em">Confirm skill name</div>'
        + '    <div style="margin-bottom:0.6rem;font-family:var(--font-mono);font-size:0.9rem;color:var(--text)">' + esc(skillName) + '</div>'
        + '    <input id="skill-delete-confirm-input" type="text" placeholder="Type exact skill name"'
        + '      style="width:100%;padding:0.55rem 0.7rem;background:var(--surface);border:1px solid var(--border);border-radius:4px;color:var(--text);font-family:var(--font-mono)">'
        + '    <div id="skill-delete-confirm-hint" style="margin-top:0.5rem;font-size:0.75rem;color:var(--muted)">Type the exact name to enable deletion.</div>'
        + '  </div>'
        + '  <div style="padding:0.9rem 1.25rem;border-top:1px solid var(--border);display:flex;gap:0.6rem;justify-content:flex-end">'
        + '    <button class="btn secondary" data-skill-delete-cancel>Cancel</button>'
        + '    <button class="btn" id="skill-delete-confirm-btn" disabled style="border-color:var(--error);color:var(--error);opacity:0.45;pointer-events:none">Delete Skill</button>'
        + '  </div>'
        + '</div>';
      setHtml(modal, html);
      document.body.appendChild(modal);

      var input = document.getElementById('skill-delete-confirm-input');
      var btn = document.getElementById('skill-delete-confirm-btn');
      var hint = document.getElementById('skill-delete-confirm-hint');
      if (input) input.focus();

      function syncState() {
        if (!input || !btn) return;
        var matches = input.value === skillName;
        btn.disabled = !matches;
        btn.style.opacity = matches ? '' : '0.45';
        btn.style.pointerEvents = matches ? '' : 'none';
        if (hint) {
          hint.style.color = matches ? 'var(--success)' : 'var(--muted)';
          hint.textContent = matches ? 'Name matches. You can delete this skill.' : 'Type the exact name to enable deletion.';
        }
      }

      if (input) {
        input.addEventListener('input', syncState);
        input.addEventListener('keydown', function(ev) {
          if (ev.key === 'Enter' && btn && !btn.disabled) btn.click();
        });
      }

      modal.addEventListener('click', function(ev) {
        if (ev.target === modal || ev.target.closest('[data-skill-delete-cancel]')) {
          self._closeSkillDeleteModal();
          return;
        }
        if (ev.target.closest('#skill-delete-confirm-btn')) {
          var deleteBtn = ev.target.closest('#skill-delete-confirm-btn');
          deleteBtn.disabled = true;
          self._wsControlRequest('skill.delete', { id: skillId }, 30000).then(function() {
            toast('Deleted skill "' + skillName + '"');
            self._closeSkillDeleteModal();
            self.refreshSkills();
          }).catch(function(err) {
            toast(err.message || 'Skill deletion failed');
          }).finally(function() {
            deleteBtn.disabled = false;
          });
        }
      });
    },

  });
