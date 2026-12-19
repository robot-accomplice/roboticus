  Object.assign(App, {
    _humanizeCronSchedule: function(expr) {
      var s = String(expr || '').trim();
      if (!s) return 'Custom schedule';
      var parts = s.split(/\s+/);
      if (parts.length !== 5) return s;
      var min = parts[0], hr = parts[1], dom = parts[2], mon = parts[3], dow = parts[4];
      if (min.indexOf('*/') === 0 && hr === '*' && dom === '*' && mon === '*' && dow === '*') {
        var n = min.slice(2);
        return 'Every ' + n + (n === '1' ? ' minute' : ' minutes');
      }
      if (min === '0' && hr.indexOf('*/') === 0 && dom === '*' && mon === '*' && dow === '*') {
        var h = hr.slice(2);
        return 'Every ' + h + (h === '1' ? ' hour' : ' hours');
      }
      if (/^\d+$/.test(min) && /^\d+$/.test(hr) && dom === '*' && mon === '*') {
        var hh = parseInt(hr, 10);
        var mm = parseInt(min, 10);
        var timeStr = (hh < 10 ? '0' + hh : String(hh)) + ':' + (mm < 10 ? '0' + mm : String(mm));
        if (dow === '*') return 'Daily at ' + timeStr;
        if (dow === '1-5') return 'Weekdays at ' + timeStr;
      }
      return s;
    },

    renderWork: function() {
      var self = this;
      if (!self._tasksSnapshot) self._wsSubscribe(['tasks']);
      if (!self._cronSnapshot) self._wsSubscribe(['cron']);
      return Promise.resolve().then(function() {
        var tSnap = self._tasksSnapshot || {};
        var tasks = Array.isArray(tSnap.tasks) ? tSnap.tasks.slice() : [];
        if (!tasks.length && Array.isArray(tSnap.lanes)) {
          tSnap.lanes.forEach(function(lane) {
            if (lane && Array.isArray(lane.tasks)) tasks = tasks.concat(lane.tasks);
          });
        }
        var jobs = (self._cronSnapshot && self._cronSnapshot.jobs) || [];
        var activeTasks = tasks.filter(function(t) {
          var st = (t.status || '').toLowerCase();
          return st !== 'done' && st !== 'completed' && st !== 'cancelled' && st !== 'failed';
        });

        var jobsTable = jobs.length === 0
          ? '<div class="ent-empty-row">No recurring schedules configured.</div>'
          : '<div class="ent-table-wrap"><table class="ent-table"><thead><tr><th>Job</th><th>Cadence</th><th>State</th><th class="ent-right">Action</th></tr></thead><tbody>'
            + jobs.map(function(j) {
                var name = j.name || j.description || j.id || 'Scheduled job';
                var raw = j.schedule || j.cron_expr || '';
                var when = self._humanizeCronSchedule(raw);
                var enabled = j.enabled !== false;
                return '<tr>'
                  + '<td class="ent-cell-title">' + esc(name) + '</td>'
                  + '<td title="' + esc(raw) + '">' + esc(when) + '</td>'
                  + '<td class="ent-mono ' + (enabled ? 'ent-status-ok' : 'ent-muted') + '">' + (enabled ? 'ACTIVE' : 'PAUSED') + '</td>'
                  + '<td class="ent-cell-actions"><button type="button" class="btn secondary ent-btn-xs" data-ask-agent="' + esc('Modify or review the scheduled job "' + name + '"') + '">Modify</button></td>'
                  + '</tr>';
              }).join('')
            + '</tbody></table></div>';

        var tasksTable = activeTasks.length === 0
          ? '<div class="ent-empty-row">No active tasks.</div>'
          : '<div class="ent-table-wrap"><table class="ent-table"><thead><tr><th>Task</th><th class="ent-hide-sm">Updated</th><th>State</th><th class="ent-right">Action</th></tr></thead><tbody>'
            + activeTasks.slice(0, 20).map(function(t) {
                var title = t.title || t.description || 'Task';
                var st = String(t.status || 'pending').toUpperCase();
                return '<tr>'
                  + '<td class="ent-cell-title">' + esc(title) + '</td>'
                  + '<td class="ent-mono ent-muted ent-hide-sm">' + esc(formatRelative(t.updated_at || t.created_at)) + '</td>'
                  + '<td class="ent-mono">' + esc(st) + '</td>'
                  + '<td class="ent-cell-actions"><button type="button" class="btn secondary ent-btn-xs" data-ask-agent="' + esc('Give me a status update on task: ' + title) + '">Inspect</button></td>'
                  + '</tr>';
              }).join('')
            + '</tbody></table></div>';

        return '<div class="ent-page">'
          + '<div class="ent-subbar">'
          + '  <div class="ent-subbar-left"><span class="ent-subbar-title">Schedules &amp; Active Tasks</span></div>'
          + '  <div class="ent-subbar-right">'
          + '    <button type="button" class="btn ent-btn-xs" data-ask-agent="Help me schedule a recurring task or reminder.">+ Schedule via Agent</button>'
          + '    <button type="button" class="btn secondary ent-btn-xs" data-switch-operator="tasks">Operator Board</button>'
          + '  </div>'
          + '</div>'
          + '<div class="ent-page-body ent-stack">'
          + '  <div><div class="ent-section-label">RECURRING SCHEDULES (' + jobs.length + ')</div>' + jobsTable + '</div>'
          + '  <div><div class="ent-section-label">ACTIVE TASKS (' + activeTasks.length + ')</div>' + tasksTable + '</div>'
          + '</div>'
          + '</div>';
      });
    }
  });
