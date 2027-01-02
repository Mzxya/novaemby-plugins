/* 播放历史统计（Playback Reporting）完整 9 标签前端 —— 零外部依赖，完整支持 CSRF 与实时主题跟随 */
(function () {
  'use strict';

  var DEFAULT_COLORS = [
    '#6366F1', '#10B981', '#F59E0B', '#EC4899', '#06B6D4',
    '#8B5CF6', '#EF4444', '#14B8A6', '#F97316', '#3B82F6',
    '#84CC16', '#D946EF', '#0EA5E9', '#EAB308', '#F43F5E'
  ];

  var DAYS_OPTIONS = [7, 14, 28, 30, 60, 90, 180, 365];
  var WEEKDAYS = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'];

  var state = {
    tab: 'active',
    csrfCookieName: '',
    settings: null,
    users: [],
    types: [],
    charts: [],
    activeTimer: null,
    activeRefreshSec: 10,

    // 各分页持久化筛选条件
    playback: { days: 28, endDate: todayStr(), dataType: 'time', selectedTypes: null, drill: null },
    usersTab: { days: 30, endDate: todayStr(), search: '' },
    summary: { days: 30, endDate: todayStr(), userId: '', filterName: '', aggregate: false },
    breakdown: { days: 28, endDate: todayStr(), userId: '', topN: 10, includeOther: true },
    timeTab: { days: 28, endDate: todayStr(), userId: '', selectedTypes: null },
    played: {
      search: '',
      parentId: '',
      breadcrumbs: [],
      treeItems: [],
      selectedItem: null,
      userSearch: '',
      offset: 0,
      limit: 50,
      stats: null
    },
    query: {
      selectedId: '',
      name: '',
      sql: '',
      replaceUserId: true,
      chartType: 'none',
      labelCol: 0,
      dataCol: 1,
      lastResult: null
    },
    settingsTab: {
      backups: [],
      selectedColorIdx: 0,
      editHex: '#6366F1',
      rankPreview: null,
      rankDraftToken: '',
      rankClearToken: false
    }
  };

  // ───── 通用工具 ─────

  function todayStr() {
    var d = new Date();
    var m = String(d.getMonth() + 1).padStart(2, '0');
    var day = String(d.getDate()).padStart(2, '0');
    return d.getFullYear() + '-' + m + '-' + day;
  }

  function esc(s) {
    return String(s == null ? '' : s)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function fmtDuration(sec) {
    sec = Math.max(0, Math.round(Number(sec) || 0));
    var h = Math.floor(sec / 3600);
    var m = Math.floor((sec % 3600) / 60);
    var s = sec % 60;
    if (h > 0) return h + '小时 ' + String(m).padStart(2, '0') + '分';
    if (m > 0) return m + '分 ' + String(s).padStart(2, '0') + '秒';
    return s + '秒';
  }

  function fmtHMS(sec) {
    sec = Math.max(0, Math.round(Number(sec) || 0));
    var h = Math.floor(sec / 3600);
    var m = Math.floor((sec % 3600) / 60);
    var s = sec % 60;
    return String(h).padStart(2, '0') + ':' + String(m).padStart(2, '0') + ':' + String(s).padStart(2, '0');
  }

  function fmtTicks(ticks) {
    var sec = Math.floor((Number(ticks) || 0) / 10000000);
    return fmtHMS(sec);
  }

  function fmtBytes(n) {
    n = Number(n) || 0;
    if (n < 1024) return n + ' B';
    if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB';
    return (n / (1024 * 1024)).toFixed(2) + ' MB';
  }

  function fmtUnixTime(sec) {
    if (!sec) return '—';
    var d = new Date(sec * 1000);
    return d.getFullYear() + '-' + String(d.getMonth() + 1).padStart(2, '0') + '-' +
      String(d.getDate()).padStart(2, '0') + ' ' + String(d.getHours()).padStart(2, '0') + ':' +
      String(d.getMinutes()).padStart(2, '0');
  }

  function itemLink(id, name) {
    var label = esc(name || '未知条目');
    if (!id || id === '0' || id === 0) return label;
    return '<a class="pr-link" href="/web/item/' + encodeURIComponent(String(id)) + '" target="_top">' + label + '</a>';
  }

  function avatarHTML(userId, userName, hasAvatar) {
    var initial = (userName || '?').trim().charAt(0).toUpperCase() || '?';
    if (hasAvatar && userId) {
      return '<span class="pr-avatar"><img src="/Users/' + encodeURIComponent(userId) +
        '/Images/Primary?maxWidth=64" alt="" onerror="this.remove()">' + esc(initial) + '</span>';
    }
    return '<span class="pr-avatar">' + esc(initial) + '</span>';
  }

  function paletteColors() {
    var list = state.settings && state.settings.ui && state.settings.ui.colourPalette;
    return (list && list.length) ? list : DEFAULT_COLORS;
  }

  function colorAt(idx) {
    var list = paletteColors();
    return list[idx % list.length];
  }

  var toastTimer = null;
  function toast(msg) {
    var el = document.getElementById('pr-toast');
    if (!el) return;
    el.textContent = msg;
    el.classList.add('is-show');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(function () { el.classList.remove('is-show'); }, 2800);
  }

  // ───── CSRF 与统一请求封装 ─────

  function readCookie(name) {
    var parts = document.cookie ? document.cookie.split('; ') : [];
    var prefix = name + '=';
    for (var i = 0; i < parts.length; i++) {
      if (parts[i].indexOf(prefix) === 0) {
        return decodeURIComponent(parts[i].slice(prefix.length));
      }
    }
    return '';
  }

  function getCSRFToken() {
    var names = [];
    if (state.csrfCookieName) names.push(state.csrfCookieName);
    try {
      var lsName = localStorage.getItem('nova.csrf_cookie');
      if (lsName && names.indexOf(lsName) < 0) names.push(lsName);
    } catch (_) {}
    names.push('nova_csrf');
    for (var i = 0; i < names.length; i++) {
      var v = readCookie(names[i]);
      if (v) return v;
    }
    return '';
  }

  async function apiFetch(url, opts) {
    opts = opts || {};
    var method = (opts.method || 'GET').toUpperCase();
    var headers = Object.assign({}, opts.headers || {});
    if (method !== 'GET' && method !== 'HEAD') {
      var tok = getCSRFToken();
      if (tok) headers['X-Nova-CSRF'] = tok;
    }
    var body = opts.body;
    if (body && typeof body === 'object' && !(body instanceof Blob) && !(body instanceof ArrayBuffer)) {
      headers['Content-Type'] = 'application/json; charset=utf-8';
      body = JSON.stringify(body);
    }
    var res = await fetch(url, {
      method: method,
      credentials: 'same-origin',
      headers: headers,
      body: body
    });
    var ck = res.headers.get('X-Nova-CSRF-Cookie');
    if (ck) state.csrfCookieName = ck;
    var ct = res.headers.get('Content-Type') || '';
    var payload = ct.indexOf('application/json') >= 0 ? await res.json() : await res.text();
    if (!res.ok) {
      var errMsg = (payload && typeof payload === 'object' && (payload.error || payload.message)) || String(payload || ('HTTP ' + res.status));
      throw new Error(errMsg);
    }
    return payload;
  }

  // ───── Chart.js 管理与明暗主题同步 ─────

  function destroyCharts() {
    for (var i = 0; i < state.charts.length; i++) {
      try { state.charts[i].destroy(); } catch (_) {}
    }
    state.charts = [];
  }

  function chartColors() {
    var css = window.__PRTheme ? window.__PRTheme.cssVar : function (_, fb) { return fb; };
    return {
      text: css('--text-2', '#666'),
      grid: css('--border', 'rgba(128,128,128,0.12)'),
      surface: css('--surface', '#fff')
    };
  }

  function createChart(canvas, config) {
    if (!canvas || typeof Chart === 'undefined') return null;
    var ch = new Chart(canvas.getContext('2d'), config);
    state.charts.push(ch);
    return ch;
  }

  function stopActiveTimer() {
    if (state.activeTimer) {
      clearInterval(state.activeTimer);
      state.activeTimer = null;
    }
  }

  // ───── 初始化与基础数据加载 ─────

  async function loadBaseData() {
    var results = await Promise.all([
      apiFetch('/playback-reporting/api/settings'),
      apiFetch('/user_usage_stats/user_list').catch(function () { return []; }),
      apiFetch('/user_usage_stats/type_filter_list').catch(function () { return []; })
    ]);
    state.settings = results[0];
    state.users = Array.isArray(results[1]) ? results[1] : [];
    state.types = Array.isArray(results[2]) ? results[2] : [];
    if (state.playback.selectedTypes === null) {
      state.playback.selectedTypes = state.types.slice();
    }
    if (state.timeTab.selectedTypes === null) {
      state.timeTab.selectedTypes = state.types.slice();
    }
    if (!state.query.sql && state.settings && state.settings.savedQueries && state.settings.savedQueries.length) {
      var q0 = state.settings.savedQueries[0];
      state.query.selectedId = q0.id;
      state.query.name = q0.name;
      state.query.sql = q0.query;
    }
    var metaEl = document.getElementById('pr-meta');
    if (metaEl && state.settings) {
      metaEl.textContent = 'v' + (state.settings.version || '1.0.0') + ' · 共 ' +
        (state.settings.totalRecords || 0) + ' 条记录 · 时区 ' + (state.settings.timeZone || 'Local');
    }
  }

  function daysOptionsHTML(selected) {
    return DAYS_OPTIONS.map(function (d) {
      return '<option value="' + d + '"' + (Number(selected) === d ? ' selected' : '') + '>近 ' + d + ' 天</option>';
    }).join('');
  }

  function userOptionsHTML(selected) {
    var html = '<option value="">全部用户</option>';
    for (var i = 0; i < state.users.length; i++) {
      var u = state.users[i];
      html += '<option value="' + esc(u.id) + '"' + (selected === u.id ? ' selected' : '') + '>' + esc(u.name) + '</option>';
    }
    return html;
  }

  function typePillsHTML(selectedList, cls) {
    if (!state.types.length) return '<span class="pr-subtitle">暂无媒体类型记录</span>';
    return state.types.map(function (t) {
      var on = !selectedList || selectedList.indexOf(t) >= 0;
      return '<label class="pr-pill' + (on ? ' is-on' : '') + '">' +
        '<input type="checkbox" class="' + cls + '" value="' + esc(t) + '"' + (on ? ' checked' : '') + '>' +
        esc(t) + '</label>';
    }).join('');
  }

  // ───── Tab 切换调度 ─────

  function switchTab(tab) {
    stopActiveTimer();
    destroyCharts();
    state.tab = tab;
    var btns = document.querySelectorAll('#pr-tabs .pr-tab');
    for (var i = 0; i < btns.length; i++) {
      var on = btns[i].getAttribute('data-tab') === tab;
      btns[i].classList.toggle('is-active', on);
      btns[i].setAttribute('aria-selected', on ? 'true' : 'false');
    }
    renderCurrentTab();
  }

  function renderCurrentTab() {
    switch (state.tab) {
      case 'active': return renderActiveTab();
      case 'playback': return renderPlaybackTab();
      case 'users': return renderUsersTab();
      case 'summary': return renderSummaryTab();
      case 'breakdown': return renderBreakdownTab();
      case 'time': return renderTimeTab();
      case 'played': return renderPlayedTab();
      case 'query': return renderQueryTab();
      case 'settings': return renderSettingsTab();
    }
  }

  // ───── 1. 当前活跃 (Active) ─────

  function summarizeStreams(streams) {
    if (!Array.isArray(streams) || !streams.length) return '';
    var video = '', audio = '', subs = 0;
    for (var i = 0; i < streams.length; i++) {
      var st = streams[i] || {};
      var t = String(st.Type || '').toLowerCase();
      if (t === 'video' && !video) {
        var parts = [];
        if (st.Width && st.Height) parts.push(st.Width + 'x' + st.Height);
        if (st.Codec) parts.push(String(st.Codec).toUpperCase());
        if (st.VideoRange && st.VideoRange !== 'SDR') parts.push(st.VideoRange);
        video = parts.join(' ');
      } else if (t === 'audio' && !audio) {
        var ap = [];
        if (st.Codec) ap.push(String(st.Codec).toUpperCase());
        if (st.Channels) ap.push(st.Channels + 'ch');
        if (st.Language) ap.push(st.Language);
        audio = ap.join(' ');
      } else if (t === 'subtitle') {
        subs++;
      }
    }
    var segs = [];
    if (video) segs.push('视频 ' + video);
    if (audio) segs.push('音频 ' + audio);
    if (subs > 0) segs.push('字幕 ' + subs + ' 条');
    return segs.join(' · ');
  }

  async function renderActiveTab() {
    var root = document.getElementById('pr-view');
    root.innerHTML =
      '<div class="pr-card">' +
        '<div class="pr-card__head">' +
          '<div><h2 class="pr-card__title">当前活跃会话</h2><p class="pr-card__desc">实时展示最近活跃的客户端与正在播放的媒体流状态（NovaEmby 原生直放，不做转码）。</p></div>' +
          '<div class="pr-toolbar">' +
            '<label class="pr-field-inline">自动刷新 <select id="act-interval" class="pr-select">' +
              '<option value="0"' + (state.activeRefreshSec === 0 ? ' selected' : '') + '>关闭</option>' +
              '<option value="5"' + (state.activeRefreshSec === 5 ? ' selected' : '') + '>每 5 秒</option>' +
              '<option value="10"' + (state.activeRefreshSec === 10 ? ' selected' : '') + '>每 10 秒</option>' +
              '<option value="30"' + (state.activeRefreshSec === 30 ? ' selected' : '') + '>每 30 秒</option>' +
            '</select></label>' +
          '</div>' +
        '</div>' +
        '<div id="act-kpis" class="pr-stats"></div>' +
        '<div id="act-body" class="pr-table-wrap"><div class="pr-empty">正在加载活跃会话…</div></div>' +
      '</div>';

    document.getElementById('act-interval').addEventListener('change', function (e) {
      state.activeRefreshSec = Number(e.target.value) || 0;
      setupActiveTimer();
    });

    async function fetchAndDraw() {
      try {
        var list = await apiFetch('/user_usage_stats/session_list');
        if (!Array.isArray(list)) list = [];
        var playing = 0, paused = 0, userSet = {};
        for (var i = 0; i < list.length; i++) {
          var s = list[i];
          if (s.user_id) userSet[s.user_id] = true;
          if (s.NowPlayingItem) {
            if (s.PlayState && s.PlayState.IsPaused) paused++;
            else playing++;
          }
        }
        var kpiEl = document.getElementById('act-kpis');
        if (kpiEl) {
          kpiEl.innerHTML =
            '<div class="pr-stat"><span class="pr-stat__label">活跃会话</span><span class="pr-stat__value">' + list.length + '</span></div>' +
            '<div class="pr-stat"><span class="pr-stat__label">正在播放</span><span class="pr-stat__value">' + playing + '</span></div>' +
            '<div class="pr-stat"><span class="pr-stat__label">暂停中</span><span class="pr-stat__value">' + paused + '</span></div>' +
            '<div class="pr-stat"><span class="pr-stat__label">在线用户</span><span class="pr-stat__value">' + Object.keys(userSet).length + '</span></div>';
        }
        var bodyEl = document.getElementById('act-body');
        if (!bodyEl) return;
        if (!list.length) {
          bodyEl.innerHTML = '<div class="pr-empty">当前没有活跃客户端或正在播放的会话。</div>';
          return;
        }
        // 正在播放的排前面
        list.sort(function (a, b) {
          var ap = a.NowPlayingItem ? 1 : 0;
          var bp = b.NowPlayingItem ? 1 : 0;
          return bp - ap;
        });
        var rowsHtml = list.map(function (s) {
          var np = s.NowPlayingItem;
          var ps = s.PlayState || {};
          var mediaCell = '<span class="pr-badge">空闲在线</span>';
          var progressCell = '—';
          var methodCell = '—';
          if (np) {
            var title = np.Name || '';
            if (np.Type === 'Episode' && np.SeriesName) {
              var sn = np.ParentIndexNumber != null ? String(np.ParentIndexNumber).padStart(2, '0') : '00';
              var en = np.IndexNumber != null ? String(np.IndexNumber).padStart(2, '0') : '00';
              title = np.SeriesName + ' - S' + sn + 'E' + en + ' - ' + title;
            }
            var statusBadge = ps.IsPaused
              ? '<span class="pr-badge pr-badge--warn">已暂停</span>'
              : '<span class="pr-badge pr-badge--success">播放中</span>';
            var streamText = summarizeStreams(np.MediaStreams);
            var extraBits = [];
            if (np.Container) extraBits.push(String(np.Container).toUpperCase());
            if (np.Bitrate > 0) extraBits.push((np.Bitrate / 1000000).toFixed(1) + ' Mbps');
            if (streamText) extraBits.push(streamText);
            mediaCell = '<div>' + statusBadge + ' ' + itemLink(np.Id, title) + '</div>' +
              (extraBits.length ? '<div class="pr-streams">' + esc(extraBits.join(' · ')) + '</div>' : '');

            var pos = Number(ps.PositionTicks || 0);
            var dur = Number(np.RunTimeTicks || 0);
            var pct = dur > 0 ? Math.min(100, Math.round(pos * 100 / dur)) : 0;
            progressCell = '<div class="pr-num">' + fmtTicks(pos) + (dur > 0 ? ' / ' + fmtTicks(dur) + ' (' + pct + '%)' : '') + '</div>' +
              (dur > 0 ? '<div class="pr-bar"><i style="width:' + pct + '%"></i></div>' : '');
            methodCell = '<span class="pr-badge pr-badge--accent">' + esc(ps.PlayMethod || 'DirectPlay') + '</span>';
          }
          return '<tr>' +
            '<td><div class="pr-user">' + avatarHTML(s.user_id, s.user_name, !!s.has_avatar || !!s.has_image) + '<span>' + esc(s.user_name || '未知用户') + '</span></div></td>' +
            '<td><div>' + esc(s.client_name || '—') + (s.app_version ? ' <span class="pr-subtitle">' + esc(s.app_version) + '</span>' : '') + '</div><div class="pr-subtitle">' + esc(s.device_name || '') + '</div></td>' +
            '<td>' + mediaCell + '</td>' +
            '<td>' + progressCell + '</td>' +
            '<td>' + methodCell + '</td>' +
            '<td class="pr-mono">' + esc(s.remote_address || '—') + '</td>' +
            '<td class="pr-num pr-subtitle">' + esc(s.last_active || '—') + '</td>' +
          '</tr>';
        }).join('');
        bodyEl.innerHTML =
          '<table class="pr-table"><thead><tr>' +
          '<th>用户</th><th>客户端 / 设备</th><th>正在播放与媒体信息</th><th>播放进度</th><th>方式</th><th>IP</th><th>距上次活跃</th>' +
          '</tr></thead><tbody>' + rowsHtml + '</tbody></table>';
      } catch (err) {
        var bodyEl2 = document.getElementById('act-body');
        if (bodyEl2) bodyEl2.innerHTML = '<div class="pr-banner pr-banner--danger">加载失败：' + esc(err.message) + '</div>';
      }
    }

    function setupActiveTimer() {
      stopActiveTimer();
      if (state.activeRefreshSec > 0 && state.tab === 'active') {
        state.activeTimer = setInterval(function () {
          if (state.tab === 'active') fetchAndDraw();
        }, state.activeRefreshSec * 1000);
      }
    }

    await fetchAndDraw();
    setupActiveTimer();
  }

  // ───── 2. 每日播放 (Playback) ─────

  async function renderPlaybackTab() {
    var root = document.getElementById('pr-view');
    var pb = state.playback;
    root.innerHTML =
      '<div class="pr-card">' +
        '<div class="pr-card__head">' +
          '<div><h2 class="pr-card__title">每日播放趋势</h2><p class="pr-card__desc">按日期与用户堆叠展示观看时长或次数，点击图表任意柱段可下钻查看当日完整播放明细。</p></div>' +
          '<div class="pr-toolbar">' +
            '<select id="pb-days" class="pr-select">' + daysOptionsHTML(pb.days) + '</select>' +
            '<input id="pb-end" type="date" class="pr-input" value="' + esc(pb.endDate) + '">' +
            '<select id="pb-metric" class="pr-select">' +
              '<option value="time"' + (pb.dataType === 'time' ? ' selected' : '') + '>按观看时长（分钟）</option>' +
              '<option value="count"' + (pb.dataType === 'count' ? ' selected' : '') + '>按播放次数</option>' +
            '</select>' +
          '</div>' +
        '</div>' +
        '<div class="pr-pills" id="pb-types">' + typePillsHTML(pb.selectedTypes, 'pb-type-cb') + '</div>' +
        '<div id="pb-kpis" class="pr-stats"></div>' +
        '<div class="pr-chart-box"><canvas id="pb-chart"></canvas></div>' +
      '</div>' +
      '<div id="pb-drill-wrap" style="margin-top:var(--sp-4)"></div>';

    document.getElementById('pb-days').addEventListener('change', function (e) { pb.days = Number(e.target.value); loadPlaybackChart(); });
    document.getElementById('pb-end').addEventListener('change', function (e) { pb.endDate = e.target.value || todayStr(); loadPlaybackChart(); });
    document.getElementById('pb-metric').addEventListener('change', function (e) { pb.dataType = e.target.value; loadPlaybackChart(); });
    document.getElementById('pb-types').addEventListener('change', function () {
      var cbs = document.querySelectorAll('.pb-type-cb');
      var sel = [];
      for (var i = 0; i < cbs.length; i++) {
        cbs[i].parentElement.classList.toggle('is-on', cbs[i].checked);
        if (cbs[i].checked) sel.push(cbs[i].value);
      }
      pb.selectedTypes = sel;
      loadPlaybackChart();
    });

    async function loadPlaybackChart() {
      destroyCharts();
      var q = new URLSearchParams({
        days: String(pb.days),
        end_date: pb.endDate,
        data_type: pb.dataType
      });
      if (pb.selectedTypes && pb.selectedTypes.length) {
        q.set('filter', pb.selectedTypes.join(','));
      }
      try {
        var data = await apiFetch('/user_usage_stats/PlayActivity?' + q.toString());
        if (!Array.isArray(data)) data = [];
        var labels = [];
        var usersData = [];
        for (var i = 0; i < data.length; i++) {
          if (data[i].user_id === 'labels_user') {
            labels = Object.keys(data[i].user_usage || {}).sort();
          } else {
            usersData.push(data[i]);
          }
        }
        var totalVal = 0;
        var datasets = usersData.map(function (u, idx) {
          var vals = labels.map(function (d) {
            var raw = Number((u.user_usage && u.user_usage[d]) || 0);
            totalVal += raw;
            return pb.dataType === 'time' ? Math.round(raw / 60 * 10) / 10 : raw;
          });
          return {
            label: u.user_name || u.user_id,
            userId: u.user_id,
            data: vals,
            backgroundColor: colorAt(idx),
            borderRadius: 3
          };
        });

        var kpiEl = document.getElementById('pb-kpis');
        if (kpiEl) {
          var mainVal = pb.dataType === 'time' ? fmtDuration(totalVal) : (totalVal + ' 次');
          var avgVal = pb.dataType === 'time' ? fmtDuration(totalVal / Math.max(1, labels.length)) : ((totalVal / Math.max(1, labels.length)).toFixed(1) + ' 次/天');
          kpiEl.innerHTML =
            '<div class="pr-stat"><span class="pr-stat__label">统计周期</span><span class="pr-stat__value">' + labels.length + ' 天</span></div>' +
            '<div class="pr-stat"><span class="pr-stat__label">累计' + (pb.dataType === 'time' ? '净时长' : '播放次数') + '</span><span class="pr-stat__value">' + esc(mainVal) + '</span></div>' +
            '<div class="pr-stat"><span class="pr-stat__label">日均</span><span class="pr-stat__value">' + esc(avgVal) + '</span></div>' +
            '<div class="pr-stat"><span class="pr-stat__label">活跃用户数</span><span class="pr-stat__value">' + usersData.length + '</span></div>';
        }

        var cc = chartColors();
        createChart(document.getElementById('pb-chart'), {
          type: 'bar',
          data: { labels: labels, datasets: datasets },
          options: {
            responsive: true,
            maintainAspectRatio: false,
            interaction: { mode: 'nearest', intersect: true },
            onClick: function (_, elements) {
              if (!elements || !elements.length) return;
              var el = elements[0];
              var ds = datasets[el.datasetIndex];
              var dateStr = labels[el.index];
              if (ds && dateStr) {
                pb.drill = { userId: ds.userId, userName: ds.label, date: dateStr };
                loadDrilldown();
              }
            },
            plugins: {
              legend: { position: 'bottom', labels: { color: cc.text, boxWidth: 12 } },
              tooltip: {
                callbacks: {
                  label: function (ctx) {
                    return ctx.dataset.label + ': ' + (pb.dataType === 'time' ? ctx.parsed.y + ' 分钟' : ctx.parsed.y + ' 次');
                  }
                }
              }
            },
            scales: {
              x: { stacked: true, ticks: { color: cc.text }, grid: { display: false } },
              y: {
                stacked: true,
                beginAtZero: true,
                ticks: { color: cc.text },
                grid: { color: cc.grid },
                title: { display: true, text: pb.dataType === 'time' ? '分钟' : '次数', color: cc.text }
              }
            }
          }
        });

        if (pb.drill) loadDrilldown();
      } catch (err) {
        toast('加载每日播放失败：' + err.message);
      }
    }

    async function loadDrilldown() {
      var wrap = document.getElementById('pb-drill-wrap');
      if (!wrap || !pb.drill) return;
      wrap.innerHTML = '<div class="pr-card"><div class="pr-empty">正在加载明细…</div></div>';
      var q = new URLSearchParams();
      if (pb.selectedTypes && pb.selectedTypes.length) q.set('filter', pb.selectedTypes.join(','));
      try {
        var detail = await apiFetch('/user_usage_stats/' + encodeURIComponent(pb.drill.userId) + '/' + encodeURIComponent(pb.drill.date) + '/GetItems?' + q.toString());
        var list = (detail && detail.activity) || [];
        var rowsHtml = list.map(function (it) {
          return '<tr>' +
            '<td class="pr-num">' + esc(it.Time) + '</td>' +
            '<td>' + itemLink(it.Id, it.Name) + '</td>' +
            '<td><span class="pr-badge">' + esc(it.Type) + '</span></td>' +
            '<td>' + esc(it.Client) + ' / ' + esc(it.Device) + '</td>' +
            '<td><span class="pr-badge pr-badge--accent">' + esc(it.Method) + '</span></td>' +
            '<td class="pr-num">' + fmtDuration(it.Duration) + '</td>' +
            '<td class="pr-mono">' + esc(it.RemoteAddress || '—') + '</td>' +
            '<td><button type="button" class="pr-btn pr-btn--danger pr-btn--sm pb-del-row" data-rowid="' + esc(it.RowId) + '">删除</button></td>' +
          '</tr>';
        }).join('');
        wrap.innerHTML =
          '<div class="pr-card">' +
            '<div class="pr-card__head">' +
              '<div><h3 class="pr-card__title">' + esc(detail.user_name || pb.drill.userName) + ' · ' + esc(pb.drill.date) + ' 播放明细（' + list.length + ' 条）</h3></div>' +
              '<button type="button" id="pb-close-drill" class="pr-btn pr-btn--sm pr-btn--ghost">收起</button>' +
            '</div>' +
            (list.length ? '<div class="pr-table-wrap"><table class="pr-table"><thead><tr><th>时间</th><th>影片/剧集</th><th>类型</th><th>客户端/设备</th><th>方式</th><th>净时长</th><th>IP</th><th>操作</th></tr></thead><tbody>' + rowsHtml + '</tbody></table></div>' : '<div class="pr-empty">当日无符合筛选条件的播放记录。</div>') +
          '</div>';
        document.getElementById('pb-close-drill').addEventListener('click', function () {
          pb.drill = null;
          wrap.innerHTML = '';
        });
        wrap.querySelectorAll('.pb-del-row').forEach(function (btn) {
          btn.addEventListener('click', async function () {
            var rid = btn.getAttribute('data-rowid');
            if (!confirm('确认删除该条播放记录（rowid=' + rid + '）？此操作不可撤销。')) return;
            try {
              await apiFetch('/playback-reporting/api/activity/' + encodeURIComponent(rid), { method: 'DELETE' });
              toast('已删除播放记录');
              loadPlaybackChart();
            } catch (e) {
              toast('删除失败：' + e.message);
            }
          });
        });
      } catch (err) {
        wrap.innerHTML = '<div class="pr-card"><div class="pr-banner pr-banner--danger">加载明细失败：' + esc(err.message) + '</div></div>';
      }
    }

    await loadPlaybackChart();
  }

  // ───── 3. 用户汇总 (Users) ─────

  async function renderUsersTab() {
    var root = document.getElementById('pr-view');
    var ut = state.usersTab;
    root.innerHTML =
      '<div class="pr-card">' +
        '<div class="pr-card__head">' +
          '<div><h2 class="pr-card__title">用户播放汇总</h2><p class="pr-card__desc">查看每位用户的最近活跃时间、累计播放次数与净观看时长，一键穿透到该用户的流水、维度与时段分布。</p></div>' +
          '<div class="pr-toolbar">' +
            '<input id="u-search" type="search" class="pr-input" placeholder="筛选用户名…" value="' + esc(ut.search) + '">' +
            '<select id="u-days" class="pr-select">' + daysOptionsHTML(ut.days) + '</select>' +
            '<input id="u-end" type="date" class="pr-input" value="' + esc(ut.endDate) + '">' +
          '</div>' +
        '</div>' +
        '<div id="u-body" class="pr-table-wrap"><div class="pr-empty">正在加载用户统计…</div></div>' +
      '</div>';

    var rawList = [];
    function drawTable() {
      var kw = (ut.search || '').trim().toLowerCase();
      var list = rawList.filter(function (row) {
        return !kw || String(row.user_name || '').toLowerCase().indexOf(kw) >= 0;
      });
      var body = document.getElementById('u-body');
      if (!list.length) {
        body.innerHTML = '<div class="pr-empty">该时间范围内没有匹配的用户播放记录。</div>';
        return;
      }
      var rowsHtml = list.map(function (r) {
        return '<tr>' +
          '<td><div class="pr-user">' + avatarHTML(r.user_id, r.user_name, !!r.has_image) + '<strong>' + esc(r.user_name) + '</strong></div></td>' +
          '<td class="pr-num">' + esc(r.last_seen) + '</td>' +
          '<td>' + itemLink(r.item_id_str || r.item_id, r.item_name) + '</td>' +
          '<td>' + esc(r.client_name || '—') + '</td>' +
          '<td class="pr-num">' + esc(r.total_count) + '</td>' +
          '<td class="pr-num">' + fmtDuration(r.total_time) + '</td>' +
          '<td><div class="pr-toolbar">' +
            '<button type="button" class="pr-btn pr-btn--sm u-jump" data-go="summary" data-uid="' + esc(r.user_id) + '">流水</button>' +
            '<button type="button" class="pr-btn pr-btn--sm u-jump" data-go="breakdown" data-uid="' + esc(r.user_id) + '">维度</button>' +
            '<button type="button" class="pr-btn pr-btn--sm u-jump" data-go="time" data-uid="' + esc(r.user_id) + '">时段</button>' +
          '</div></td>' +
        '</tr>';
      }).join('');
      body.innerHTML =
        '<table class="pr-table"><thead><tr>' +
        '<th>用户</th><th>最近活跃</th><th>最后观看内容</th><th>设备</th><th>播放次数</th><th>累计净时长</th><th>快捷分析</th>' +
        '</tr></thead><tbody>' + rowsHtml + '</tbody></table>';
      body.querySelectorAll('.u-jump').forEach(function (btn) {
        btn.addEventListener('click', function () {
          var go = btn.getAttribute('data-go');
          var uid = btn.getAttribute('data-uid');
          if (go === 'summary') state.summary.userId = uid;
          if (go === 'breakdown') state.breakdown.userId = uid;
          if (go === 'time') state.timeTab.userId = uid;
          switchTab(go);
        });
      });
    }

    async function fetchUsers() {
      var q = new URLSearchParams({ days: String(ut.days), end_date: ut.endDate });
      try {
        rawList = await apiFetch('/user_usage_stats/user_activity?' + q.toString());
        if (!Array.isArray(rawList)) rawList = [];
        drawTable();
      } catch (err) {
        document.getElementById('u-body').innerHTML = '<div class="pr-banner pr-banner--danger">加载失败：' + esc(err.message) + '</div>';
      }
    }

    document.getElementById('u-search').addEventListener('input', function (e) { ut.search = e.target.value; drawTable(); });
    document.getElementById('u-days').addEventListener('change', function (e) { ut.days = Number(e.target.value); fetchUsers(); });
    document.getElementById('u-end').addEventListener('change', function (e) { ut.endDate = e.target.value || todayStr(); fetchUsers(); });
    await fetchUsers();
  }

  // ───── 4. 播放流水 (Summary) ─────

  async function renderSummaryTab() {
    var root = document.getElementById('pr-view');
    var sm = state.summary;
    root.innerHTML =
      '<div class="pr-card">' +
        '<div class="pr-card__head">' +
          '<div><h2 class="pr-card__title">播放流水记录</h2><p class="pr-card__desc">按日期分组展示完整播放流水，支持通配符（如 *三体*）名称筛选与同日同片时长聚合。</p></div>' +
          '<div class="pr-toolbar">' +
            '<select id="sm-user" class="pr-select">' + userOptionsHTML(sm.userId) + '</select>' +
            '<select id="sm-days" class="pr-select">' + daysOptionsHTML(sm.days) + '</select>' +
            '<input id="sm-end" type="date" class="pr-input" value="' + esc(sm.endDate) + '">' +
            '<input id="sm-filter" type="search" class="pr-input" placeholder="名称筛选（支持 * 通配符）" value="' + esc(sm.filterName) + '">' +
            '<label class="pr-pill' + (sm.aggregate ? ' is-on' : '') + '"><input id="sm-agg" type="checkbox"' + (sm.aggregate ? ' checked' : '') + '>按日聚合</label>' +
            '<button id="sm-go" type="button" class="pr-btn pr-btn--primary pr-btn--sm">查询</button>' +
          '</div>' +
        '</div>' +
        '<div id="sm-body" class="pr-table-wrap"><div class="pr-empty">正在加载播放流水…</div></div>' +
      '</div>';

    async function fetchSummary() {
      var q = new URLSearchParams({
        days: String(sm.days),
        end_date: sm.endDate,
        aggregate_data: sm.aggregate ? 'true' : 'false'
      });
      if (sm.userId) q.set('user_id', sm.userId);
      if (sm.filterName.trim()) q.set('filter_name', sm.filterName.trim());
      try {
        var list = await apiFetch('/user_usage_stats/UserPlaylist?' + q.toString());
        if (!Array.isArray(list)) list = [];
        var body = document.getElementById('sm-body');
        if (!list.length) {
          body.innerHTML = '<div class="pr-empty">未找到符合条件的播放流水记录。</div>';
          return;
        }
        var lastDate = '';
        var rowsHtml = '';
        for (var i = 0; i < list.length; i++) {
          var r = list[i];
          if (r.date !== lastDate) {
            lastDate = r.date;
            rowsHtml += '<tr class="pr-date-sep"><td colspan="7">' + esc(lastDate) + '</td></tr>';
          }
          rowsHtml += '<tr>' +
            '<td class="pr-num">' + esc(r.time) + '</td>' +
            '<td><div class="pr-user">' + avatarHTML(r.user_id, r.user_name, !!r.user_has_image) + '<span>' + esc(r.user_name) + '</span></div></td>' +
            '<td>' + itemLink(r.item_id_str || r.item_id, r.item_name) + '</td>' +
            '<td><span class="pr-badge">' + esc(r.item_type) + '</span></td>' +
            '<td class="pr-num">' + fmtDuration(r.duration_sec != null ? r.duration_sec : r.duration) + '</td>' +
            '<td class="pr-mono">' + esc(r.remote_address || '—') + '</td>' +
            '<td>' + (!sm.aggregate && r.rowid ? '<button type="button" class="pr-btn pr-btn--danger pr-btn--sm sm-del" data-rowid="' + esc(r.rowid) + '">删除</button>' : '<span class="pr-subtitle">聚合</span>') + '</td>' +
          '</tr>';
        }
        body.innerHTML =
          '<table class="pr-table"><thead><tr><th>时间</th><th>用户</th><th>内容名称</th><th>类型</th><th>净时长</th><th>IP</th><th>操作</th></tr></thead><tbody>' + rowsHtml + '</tbody></table>';
        body.querySelectorAll('.sm-del').forEach(function (btn) {
          btn.addEventListener('click', async function () {
            var rid = btn.getAttribute('data-rowid');
            if (!confirm('确认删除该条播放记录？')) return;
            try {
              await apiFetch('/playback-reporting/api/activity/' + encodeURIComponent(rid), { method: 'DELETE' });
              toast('已删除记录');
              fetchSummary();
            } catch (e) { toast('删除失败：' + e.message); }
          });
        });
      } catch (err) {
        document.getElementById('sm-body').innerHTML = '<div class="pr-banner pr-banner--danger">加载失败：' + esc(err.message) + '</div>';
      }
    }

    document.getElementById('sm-user').addEventListener('change', function (e) { sm.userId = e.target.value; fetchSummary(); });
    document.getElementById('sm-days').addEventListener('change', function (e) { sm.days = Number(e.target.value); fetchSummary(); });
    document.getElementById('sm-end').addEventListener('change', function (e) { sm.endDate = e.target.value || todayStr(); fetchSummary(); });
    document.getElementById('sm-agg').addEventListener('change', function (e) {
      sm.aggregate = e.target.checked;
      e.target.parentElement.classList.toggle('is-on', sm.aggregate);
      fetchSummary();
    });
    document.getElementById('sm-go').addEventListener('click', function () {
      sm.filterName = document.getElementById('sm-filter').value;
      fetchSummary();
    });
    document.getElementById('sm-filter').addEventListener('keydown', function (e) {
      if (e.key === 'Enter') { sm.filterName = e.target.value; fetchSummary(); }
    });
    await fetchSummary();
  }

  // ───── 5. 维度分析 (Breakdown：7 组 × 2 饼图 = 14 图表) ─────

  var BREAKDOWN_GROUPS = [
    { key: 'movies', title: '电影排行', endpoint: '/user_usage_stats/MoviesReport' },
    { key: 'tvshows', title: '剧集排行', endpoint: '/user_usage_stats/TvShowsReport' },
    { key: 'users', title: '用户分布', endpoint: '/user_usage_stats/UserId/BreakdownReport' },
    { key: 'types', title: '媒体类型', endpoint: '/user_usage_stats/ItemType/BreakdownReport' },
    { key: 'method', title: '播放方式', endpoint: '/user_usage_stats/PlaybackMethod/BreakdownReport' },
    { key: 'client', title: '客户端分布', endpoint: '/user_usage_stats/ClientName/BreakdownReport' },
    { key: 'device', title: '设备分布', endpoint: '/user_usage_stats/DeviceName/BreakdownReport' }
  ];

  async function renderBreakdownTab() {
    var root = document.getElementById('pr-view');
    var bd = state.breakdown;
    var topOpts = [5, 10, 15, 20, 30, 50, 100].map(function (n) {
      return '<option value="' + n + '"' + (bd.topN === n ? ' selected' : '') + '>Top ' + n + '</option>';
    }).join('');
    root.innerHTML =
      '<div class="pr-card">' +
        '<div class="pr-card__head">' +
          '<div><h2 class="pr-card__title">7 维度深度分析</h2><p class="pr-card__desc">按播放次数与净观看时长双向展示电影、剧集、用户、类型、播放方式、客户端与设备占比（点击图例可显隐单项）。</p></div>' +
          '<div class="pr-toolbar">' +
            '<select id="bd-user" class="pr-select">' + userOptionsHTML(bd.userId) + '</select>' +
            '<select id="bd-days" class="pr-select">' + daysOptionsHTML(bd.days) + '</select>' +
            '<input id="bd-end" type="date" class="pr-input" value="' + esc(bd.endDate) + '">' +
            '<select id="bd-top" class="pr-select">' + topOpts + '</select>' +
            '<label class="pr-pill' + (bd.includeOther ? ' is-on' : '') + '"><input id="bd-other" type="checkbox"' + (bd.includeOther ? ' checked' : '') + '>合并其余为 Other</label>' +
          '</div>' +
        '</div>' +
      '</div>' +
      '<div id="bd-grid" class="pr-breakdown-grid" style="margin-top:var(--sp-4)"></div>';

    function sliceTop(items, field) {
      var sorted = items.slice().sort(function (a, b) { return (Number(b[field]) || 0) - (Number(a[field]) || 0); });
      var top = sorted.slice(0, bd.topN);
      if (bd.includeOther && sorted.length > bd.topN) {
        var restSum = 0;
        for (var i = bd.topN; i < sorted.length; i++) restSum += Number(sorted[i][field]) || 0;
        if (restSum > 0) top.push({ label: 'Other（其余）', count: restSum, time: restSum });
      }
      return top;
    }

    async function loadAllBreakdowns() {
      destroyCharts();
      var grid = document.getElementById('bd-grid');
      grid.innerHTML = BREAKDOWN_GROUPS.map(function (g) {
        return '<div class="pr-card">' +
          '<div class="pr-card__head"><h3 class="pr-card__title">' + esc(g.title) + '</h3></div>' +
          '<div class="pr-pie-pair">' +
            '<div class="pr-pie-panel"><div class="pr-pie-panel__title">按播放次数</div><div class="pr-chart-box pr-chart-box--pie"><canvas id="bd-' + g.key + '-cnt"></canvas></div></div>' +
            '<div class="pr-pie-panel"><div class="pr-pie-panel__title">按净观看时长</div><div class="pr-chart-box pr-chart-box--pie"><canvas id="bd-' + g.key + '-time"></canvas></div></div>' +
          '</div>' +
        '</div>';
      }).join('');

      var q = new URLSearchParams({ days: String(bd.days), end_date: bd.endDate });
      if (bd.userId) q.set('user_id', bd.userId);
      var cc = chartColors();

      await Promise.all(BREAKDOWN_GROUPS.map(async function (g) {
        var items = await apiFetch(g.endpoint + '?' + q.toString()).catch(function () { return []; });
        if (!Array.isArray(items) || !items.length) {
          ['cnt', 'time'].forEach(function (suf) {
            var c = document.getElementById('bd-' + g.key + '-' + suf);
            if (c && c.parentElement) c.parentElement.innerHTML = '<div class="pr-empty">暂无数据</div>';
          });
          return;
        }
        [
          { suf: 'cnt', field: 'count', fmt: function (v) { return v + ' 次'; } },
          { suf: 'time', field: 'time', fmt: function (v) { return fmtDuration(v); } }
        ].forEach(function (cfg) {
          var sliced = sliceTop(items, cfg.field);
          var total = sliced.reduce(function (acc, x) { return acc + (Number(x[cfg.field]) || 0); }, 0);
          createChart(document.getElementById('bd-' + g.key + '-' + cfg.suf), {
            type: 'doughnut',
            data: {
              labels: sliced.map(function (x) { return x.label || 'Unknown'; }),
              datasets: [{
                data: sliced.map(function (x) { return Number(x[cfg.field]) || 0; }),
                backgroundColor: sliced.map(function (_, idx) { return colorAt(idx); }),
                borderColor: cc.surface,
                borderWidth: 2
              }]
            },
            options: {
              responsive: true,
              maintainAspectRatio: false,
              cutout: '52%',
              plugins: {
                legend: { position: 'bottom', labels: { color: cc.text, boxWidth: 10, font: { size: 11 } } },
                tooltip: {
                  callbacks: {
                    label: function (ctx) {
                      var val = ctx.parsed || 0;
                      var pct = total > 0 ? (val * 100 / total).toFixed(1) : '0.0';
                      return ctx.label + ': ' + cfg.fmt(val) + ' (' + pct + '%)';
                    }
                  }
                }
              }
            }
          });
        });
      }));
    }

    document.getElementById('bd-user').addEventListener('change', function (e) { bd.userId = e.target.value; loadAllBreakdowns(); });
    document.getElementById('bd-days').addEventListener('change', function (e) { bd.days = Number(e.target.value); loadAllBreakdowns(); });
    document.getElementById('bd-end').addEventListener('change', function (e) { bd.endDate = e.target.value || todayStr(); loadAllBreakdowns(); });
    document.getElementById('bd-top').addEventListener('change', function (e) { bd.topN = Number(e.target.value); loadAllBreakdowns(); });
    document.getElementById('bd-other').addEventListener('change', function (e) {
      bd.includeOther = e.target.checked;
      e.target.parentElement.classList.toggle('is-on', bd.includeOther);
      loadAllBreakdowns();
    });

    await loadAllBreakdowns();
  }

  // ───── 6. 时段分布 (Time：周 7×24 / 星期 / 24 小时 3 张图) ─────

  async function renderTimeTab() {
    var root = document.getElementById('pr-view');
    var tm = state.timeTab;
    root.innerHTML =
      '<div class="pr-card">' +
        '<div class="pr-card__head">' +
          '<div><h2 class="pr-card__title">播放时段分布</h2><p class="pr-card__desc">跨小时播放将精确拆分到对应小时槽位，分别展示一周 168 小时、按星期与按一天 24 小时观看高峰。</p></div>' +
          '<div class="pr-toolbar">' +
            '<select id="tm-user" class="pr-select">' + userOptionsHTML(tm.userId) + '</select>' +
            '<select id="tm-days" class="pr-select">' + daysOptionsHTML(tm.days) + '</select>' +
            '<input id="tm-end" type="date" class="pr-input" value="' + esc(tm.endDate) + '">' +
          '</div>' +
        '</div>' +
        '<div class="pr-pills" id="tm-types">' + typePillsHTML(tm.selectedTypes, 'tm-type-cb') + '</div>' +
      '</div>' +
      '<div class="pr-card" style="margin-top:var(--sp-4)"><h3 class="pr-card__title">一周 7×24 小时分布（分钟）</h3><div class="pr-chart-box pr-chart-box--sm"><canvas id="tm-weekly"></canvas></div></div>' +
      '<div class="pr-breakdown-grid" style="margin-top:var(--sp-4)">' +
        '<div class="pr-card"><h3 class="pr-card__title">按星期汇总（分钟）</h3><div class="pr-chart-box pr-chart-box--sm"><canvas id="tm-daily"></canvas></div></div>' +
        '<div class="pr-card"><h3 class="pr-card__title">按 24 小时汇总（分钟）</h3><div class="pr-chart-box pr-chart-box--sm"><canvas id="tm-hourly"></canvas></div></div>' +
      '</div>';

    async function loadTimeCharts() {
      destroyCharts();
      var q = new URLSearchParams({ days: String(tm.days), end_date: tm.endDate });
      if (tm.userId) q.set('user_id', tm.userId);
      if (tm.selectedTypes && tm.selectedTypes.length) q.set('filter', tm.selectedTypes.join(','));
      try {
        var data = await apiFetch('/user_usage_stats/HourlyReport?' + q.toString());
        var weeklyLabels = [], weeklyVals = [];
        var dailyVals = [0, 0, 0, 0, 0, 0, 0];
        var hourlyVals = new Array(24).fill(0);
        for (var d = 0; d < 7; d++) {
          for (var h = 0; h < 24; h++) {
            var k = d + '-' + String(h).padStart(2, '0');
            var sec = Number((data && data[k]) || 0);
            weeklyLabels.push(WEEKDAYS[d] + ' ' + String(h).padStart(2, '0') + ':00');
            weeklyVals.push(Math.round(sec / 60 * 10) / 10);
            dailyVals[d] += sec;
            hourlyVals[h] += sec;
          }
        }
        var cc = chartColors();
        function barOpt() {
          return {
            responsive: true,
            maintainAspectRatio: false,
            plugins: { legend: { display: false } },
            scales: {
              x: { ticks: { color: cc.text, maxTicksLimit: 14 }, grid: { display: false } },
              y: { beginAtZero: true, ticks: { color: cc.text }, grid: { color: cc.grid } }
            }
          };
        }
        createChart(document.getElementById('tm-weekly'), {
          type: 'bar',
          data: { labels: weeklyLabels, datasets: [{ label: '分钟', data: weeklyVals, backgroundColor: colorAt(0) }] },
          options: barOpt()
        });
        createChart(document.getElementById('tm-daily'), {
          type: 'bar',
          data: {
            labels: WEEKDAYS,
            datasets: [{ label: '分钟', data: dailyVals.map(function (s) { return Math.round(s / 60 * 10) / 10; }), backgroundColor: colorAt(1), borderRadius: 4 }]
          },
          options: barOpt()
        });
        createChart(document.getElementById('tm-hourly'), {
          type: 'bar',
          data: {
            labels: hourlyVals.map(function (_, i) { return String(i).padStart(2, '0') + ':00'; }),
            datasets: [{ label: '分钟', data: hourlyVals.map(function (s) { return Math.round(s / 60 * 10) / 10; }), backgroundColor: colorAt(2), borderRadius: 4 }]
          },
          options: barOpt()
        });
      } catch (err) {
        toast('加载时段分布失败：' + err.message);
      }
    }

    document.getElementById('tm-user').addEventListener('change', function (e) { tm.userId = e.target.value; loadTimeCharts(); });
    document.getElementById('tm-days').addEventListener('change', function (e) { tm.days = Number(e.target.value); loadTimeCharts(); });
    document.getElementById('tm-end').addEventListener('change', function (e) { tm.endDate = e.target.value || todayStr(); loadTimeCharts(); });
    document.getElementById('tm-types').addEventListener('change', function () {
      var cbs = document.querySelectorAll('.tm-type-cb');
      var sel = [];
      for (var i = 0; i < cbs.length; i++) {
        cbs[i].parentElement.classList.toggle('is-on', cbs[i].checked);
        if (cbs[i].checked) sel.push(cbs[i].value);
      }
      tm.selectedTypes = sel;
      loadTimeCharts();
    });
    await loadTimeCharts();
  }

  // ───── 7. 已看状态 (Played：树形浏览 + 搜索 + 分页单次 SQL 用户统计) ─────

  async function renderPlayedTab() {
    var root = document.getElementById('pr-view');
    var pl = state.played;
    root.innerHTML =
      '<div class="pr-split">' +
        '<div class="pr-card">' +
          '<div class="pr-card__head"><div><h2 class="pr-card__title">媒体库浏览</h2><p class="pr-card__desc">按媒体库 / 剧集 / 季 / 分集逐层下钻或关键词搜索。</p></div></div>' +
          '<div class="pr-toolbar">' +
            '<input id="pl-search" type="search" class="pr-input" style="flex:1;min-width:0" placeholder="搜索电影 / 剧集 / 视频…" value="' + esc(pl.search) + '">' +
            '<button id="pl-search-btn" type="button" class="pr-btn pr-btn--sm">搜索</button>' +
          '</div>' +
          '<div id="pl-crumbs" class="pr-breadcrumb"></div>' +
          '<div id="pl-tree" class="pr-tree-list"><div class="pr-empty">正在加载媒体库…</div></div>' +
        '</div>' +
        '<div class="pr-card">' +
          '<div class="pr-card__head">' +
            '<div><h2 id="pl-item-title" class="pr-card__title">用户已看状态</h2><p id="pl-item-sub" class="pr-card__desc">在左侧选择任意电影、剧集、季或分集查看各用户观看进度。</p></div>' +
            '<div class="pr-toolbar">' +
              '<input id="pl-user-search" type="search" class="pr-input" placeholder="筛选用户…" value="' + esc(pl.userSearch) + '">' +
            '</div>' +
          '</div>' +
          '<div id="pl-stats-body" class="pr-table-wrap"><div class="pr-empty">请先在左侧选择一个条目。</div></div>' +
          '<div id="pl-pager" class="pr-pager"></div>' +
        '</div>' +
      '</div>';

    async function loadTree(parentId, search) {
      pl.parentId = parentId || '';
      pl.search = search || '';
      var q = new URLSearchParams();
      if (pl.parentId) q.set('parent', pl.parentId);
      else if (pl.search.trim()) q.set('filter', pl.search.trim());
      try {
        var items = await apiFetch('/user_usage_stats/get_items?' + q.toString());
        pl.treeItems = Array.isArray(items) ? items : [];
        if (pl.parentId) {
          var crumbs = await apiFetch('/user_usage_stats/get_item_path?id=' + encodeURIComponent(pl.parentId)).catch(function () { return []; });
          pl.breadcrumbs = Array.isArray(crumbs) ? crumbs : [];
        } else {
          pl.breadcrumbs = [];
        }
        drawTree();
      } catch (err) {
        document.getElementById('pl-tree').innerHTML = '<div class="pr-empty">加载失败：' + esc(err.message) + '</div>';
      }
    }

    function drawTree() {
      var crumbEl = document.getElementById('pl-crumbs');
      var cHtml = '<button type="button" data-pid="">全部媒体库</button>';
      for (var i = 0; i < pl.breadcrumbs.length; i++) {
        var c = pl.breadcrumbs[i];
        cHtml += ' <span>/</span> <button type="button" data-pid="' + esc(c.IdStr || c.Id) + '">' + esc(c.Name) + '</button>';
      }
      crumbEl.innerHTML = cHtml;
      crumbEl.querySelectorAll('button').forEach(function (b) {
        b.addEventListener('click', function () {
          document.getElementById('pl-search').value = '';
          loadTree(b.getAttribute('data-pid'), '');
        });
      });

      var treeEl = document.getElementById('pl-tree');
      if (!pl.treeItems.length) {
        treeEl.innerHTML = '<div class="pr-empty">当前层级没有条目。</div>';
        return;
      }
      treeEl.innerHTML = pl.treeItems.map(function (it) {
        var idStr = String(it.IdStr || it.Id);
        var isSel = pl.selectedItem && String(pl.selectedItem.IdStr || pl.selectedItem.Id) === idStr;
        var canDrill = it.IsFolder || it.ItemType === 'CollectionFolder' || it.ItemType === 'Series' || it.ItemType === 'Season';
        return '<div class="pr-tree-item' + (isSel ? ' is-selected' : '') + '">' +
          '<button type="button" class="pr-btn--ghost pr-tree-item__name pl-pick" data-id="' + esc(idStr) + '" style="border:0;background:none;text-align:left;padding:0">' +
            esc(it.Name) + (it.Year ? ' <span class="pr-subtitle">(' + it.Year + ')</span>' : '') +
          '</button>' +
          '<span class="pr-toolbar" style="flex:none">' +
            '<span class="pr-badge">' + esc(it.ItemType) + '</span>' +
            (canDrill ? '<button type="button" class="pr-btn pr-btn--sm pl-enter" data-id="' + esc(idStr) + '">进入</button>' : '') +
          '</span>' +
        '</div>';
      }).join('');

      treeEl.querySelectorAll('.pl-pick').forEach(function (btn) {
        btn.addEventListener('click', function () {
          var idStr = btn.getAttribute('data-id');
          var found = pl.treeItems.find(function (x) { return String(x.IdStr || x.Id) === idStr; });
          if (!found) return;
          if (found.ItemType === 'CollectionFolder') {
            loadTree(idStr, '');
            return;
          }
          pl.selectedItem = found;
          pl.offset = 0;
          drawTree();
          loadItemStats();
        });
      });
      treeEl.querySelectorAll('.pl-enter').forEach(function (btn) {
        btn.addEventListener('click', function () {
          loadTree(btn.getAttribute('data-id'), '');
        });
      });
    }

    async function loadItemStats() {
      if (!pl.selectedItem) return;
      var idStr = String(pl.selectedItem.IdStr || pl.selectedItem.Id);
      document.getElementById('pl-item-title').innerHTML = itemLink(idStr, pl.selectedItem.Name) + ' <span class="pr-badge">' + esc(pl.selectedItem.ItemType) + '</span>';
      document.getElementById('pl-item-sub').textContent = '正在加载用户观看状态…';
      var q = new URLSearchParams({
        id: idStr,
        offset: String(pl.offset),
        limit: String(pl.limit)
      });
      if (pl.userSearch.trim()) q.set('search', pl.userSearch.trim());
      try {
        var res = await apiFetch('/playback-reporting/api/played/stats?' + q.toString());
        pl.stats = res;
        var users = (res && res.users) || [];
        document.getElementById('pl-item-sub').textContent = '共 ' + (res.total || 0) + ' 位用户（单次 SQL 分页查询）';
        var body = document.getElementById('pl-stats-body');
        if (!users.length) {
          body.innerHTML = '<div class="pr-empty">没有匹配的用户。</div>';
        } else {
          var rowsHtml = users.map(function (u) {
            var playedBadge = u.played
              ? '<span class="pr-badge pr-badge--success">已看</span>'
              : '<span class="pr-badge">未看</span>';
            var childCell = '—';
            if (u.hasChildStats) {
              var pct = u.childTotal > 0 ? Math.round(u.childWatched * 100 / u.childTotal) : 0;
              childCell = '<div class="pr-num">' + u.childWatched + ' / ' + u.childTotal + ' 集 (' + pct + '%)</div>' +
                '<div class="pr-bar pr-bar--success"><i style="width:' + pct + '%"></i></div>';
            }
            return '<tr>' +
              '<td><div class="pr-user">' + avatarHTML(u.embyUserId || u.userId, u.userName, !!u.hasAvatar) + '<span>' + esc(u.userName) + '</span></div></td>' +
              '<td>' + playedBadge + '</td>' +
              '<td class="pr-num">' + esc(u.playCount || 0) + '</td>' +
              '<td>' + childCell + '</td>' +
              '<td class="pr-num">' + fmtUnixTime(u.lastPlayedAt) + '</td>' +
            '</tr>';
          }).join('');
          body.innerHTML =
            '<table class="pr-table"><thead><tr><th>用户</th><th>状态</th><th>次数</th><th>剧集进度</th><th>最近观看</th></tr></thead><tbody>' + rowsHtml + '</tbody></table>';
        }
        var pager = document.getElementById('pl-pager');
        var total = Number(res.total || 0);
        var page = Math.floor(pl.offset / pl.limit) + 1;
        var maxPage = Math.max(1, Math.ceil(total / pl.limit));
        pager.innerHTML = '<span>第 ' + page + ' / ' + maxPage + ' 页（共 ' + total + ' 人）</span>' +
          '<div class="pr-toolbar">' +
            '<button type="button" id="pl-prev" class="pr-btn pr-btn--sm"' + (pl.offset <= 0 ? ' disabled' : '') + '>上一页</button>' +
            '<button type="button" id="pl-next" class="pr-btn pr-btn--sm"' + (pl.offset + pl.limit >= total ? ' disabled' : '') + '>下一页</button>' +
          '</div>';
        document.getElementById('pl-prev').addEventListener('click', function () { pl.offset = Math.max(0, pl.offset - pl.limit); loadItemStats(); });
        document.getElementById('pl-next').addEventListener('click', function () { pl.offset += pl.limit; loadItemStats(); });
      } catch (err) {
        document.getElementById('pl-stats-body').innerHTML = '<div class="pr-banner pr-banner--danger">加载失败：' + esc(err.message) + '</div>';
      }
    }

    document.getElementById('pl-search-btn').addEventListener('click', function () {
      loadTree('', document.getElementById('pl-search').value);
    });
    document.getElementById('pl-search').addEventListener('keydown', function (e) {
      if (e.key === 'Enter') loadTree('', e.target.value);
    });
    var userSearchTimer = null;
    document.getElementById('pl-user-search').addEventListener('input', function (e) {
      pl.userSearch = e.target.value;
      pl.offset = 0;
      clearTimeout(userSearchTimer);
      userSearchTimer = setTimeout(loadItemStats, 250);
    });

    await loadTree(pl.parentId, pl.search);
    if (pl.selectedItem) loadItemStats();
  }

  // ───── 8. 自定义查询 (Query：默认只读安全模式 + 模板 + 图表可视化) ─────

  async function renderQueryTab() {
    var root = document.getElementById('pr-view');
    var qst = state.query;
    var allowWrite = !!(state.settings && state.settings.effective && state.settings.effective.allowCustomSqlWrite);
    var saved = (state.settings && state.settings.savedQueries) || [];

    var banner = allowWrite
      ? '<div class="pr-banner pr-banner--warn"><span>当前已开启 SQL 写入/删除权限，请谨慎执行 DELETE / UPDATE 语句（建议先备份 .tsv）。</span></div>'
      : '<div class="pr-banner pr-banner--info"><span>当前为安全只读模式（SQLite query_only=ON），仅允许 SELECT / WITH / EXPLAIN / PRAGMA 查询。如需执行写/删语句，请在 NovaEmby「插件管理 → 播放历史统计 → 配置」中开启对应开关。</span></div>';

    var savedOpts = '<option value="">选择已保存的查询模板…</option>' + saved.map(function (item) {
      return '<option value="' + esc(item.id) + '"' + (item.id === qst.selectedId ? ' selected' : '') + '>' + esc(item.name) + '</option>';
    }).join('');

    root.innerHTML =
      '<div class="pr-card">' +
        '<div class="pr-card__head"><div><h2 class="pr-card__title">自定义 SQL 查询</h2><p class="pr-card__desc">核心数据表为 <code>PlaybackActivity</code>（含隐式 <code>rowid</code>）与 <code>UserList</code>，字段名与 Emby Playback Reporting 完全一致。</p></div></div>' +
        banner +
        '<div class="pr-toolbar">' +
          '<select id="q-saved" class="pr-select" style="min-width:220px">' + savedOpts + '</select>' +
          '<input id="q-name" type="text" class="pr-input" placeholder="保存名称…" value="' + esc(qst.name) + '">' +
          '<button id="q-save" type="button" class="pr-btn pr-btn--sm">保存模板</button>' +
          '<button id="q-del" type="button" class="pr-btn pr-btn--danger pr-btn--sm">删除模板</button>' +
        '</div>' +
        '<textarea id="q-sql" class="pr-textarea" placeholder="SELECT * FROM PlaybackActivity ORDER BY DateCreated DESC LIMIT 50">' + esc(qst.sql) + '</textarea>' +
        '<div class="pr-toolbar">' +
          '<button id="q-run" type="button" class="pr-btn pr-btn--primary">执行查询</button>' +
          '<label class="pr-pill' + (qst.replaceUserId ? ' is-on' : '') + '"><input id="q-rep" type="checkbox"' + (qst.replaceUserId ? ' checked' : '') + '>将 UserId 替换为用户名</label>' +
          '<label class="pr-field-inline">图表模式 <select id="q-chart-type" class="pr-select">' +
            '<option value="none"' + (qst.chartType === 'none' ? ' selected' : '') + '>仅表格</option>' +
            '<option value="bar"' + (qst.chartType === 'bar' ? ' selected' : '') + '>柱状图</option>' +
            '<option value="line"' + (qst.chartType === 'line' ? ' selected' : '') + '>折线图</option>' +
            '<option value="pie"' + (qst.chartType === 'pie' ? ' selected' : '') + '>饼图</option>' +
          '</select></label>' +
          '<span id="q-col-pickers" class="pr-toolbar"></span>' +
        '</div>' +
        '<div id="q-result"></div>' +
      '</div>';

    function renderResult() {
      destroyCharts();
      var res = qst.lastResult;
      var out = document.getElementById('q-result');
      var pickers = document.getElementById('q-col-pickers');
      if (!res) { out.innerHTML = ''; pickers.innerHTML = ''; return; }
      var cols = res.colums || [];
      var rows = res.results || [];
      if (qst.chartType !== 'none' && cols.length >= 2) {
        var colOpts = function (sel) {
          return cols.map(function (c, i) { return '<option value="' + i + '"' + (sel === i ? ' selected' : '') + '>' + esc(c) + '</option>'; }).join('');
        };
        pickers.innerHTML =
          '<label class="pr-field-inline">标签列 <select id="q-lcol" class="pr-select">' + colOpts(qst.labelCol) + '</select></label>' +
          '<label class="pr-field-inline">数值列 <select id="q-dcol" class="pr-select">' + colOpts(qst.dataCol) + '</select></label>';
        document.getElementById('q-lcol').addEventListener('change', function (e) { qst.labelCol = Number(e.target.value); renderResult(); });
        document.getElementById('q-dcol').addEventListener('change', function (e) { qst.dataCol = Number(e.target.value); renderResult(); });
      } else {
        pickers.innerHTML = '';
      }

      var html = '';
      if (res.message) {
        html += '<div class="pr-banner ' + (res.message.indexOf('失败') >= 0 || res.message.indexOf('只读') >= 0 ? 'pr-banner--danger' : 'pr-banner--info') + '">' + esc(res.message) + '</div>';
      }
      if (qst.chartType !== 'none' && cols.length >= 2 && rows.length > 0) {
        html += '<div class="pr-chart-box pr-chart-box--sm" style="margin-top:var(--sp-3)"><canvas id="q-canvas"></canvas></div>';
      }
      if (cols.length > 0) {
        html += '<div class="pr-subtitle" style="margin:var(--sp-3) 0 var(--sp-2)">返回 ' + rows.length + ' 行</div>';
        html += '<div class="pr-table-wrap"><table class="pr-table"><thead><tr>' +
          cols.map(function (c) { return '<th>' + esc(c) + '</th>'; }).join('') +
          '</tr></thead><tbody>' +
          rows.map(function (r) { return '<tr>' + r.map(function (v) { return '<td>' + esc(v) + '</td>'; }).join('') + '</tr>'; }).join('') +
          '</tbody></table></div>';
      }
      out.innerHTML = html;

      if (qst.chartType !== 'none' && cols.length >= 2 && rows.length > 0) {
        var cc = chartColors();
        var lIdx = Math.min(qst.labelCol, cols.length - 1);
        var dIdx = Math.min(qst.dataCol, cols.length - 1);
        var labels = rows.map(function (r) { return r[lIdx] || ''; });
        var vals = rows.map(function (r) { return Number(r[dIdx]) || 0; });
        createChart(document.getElementById('q-canvas'), {
          type: qst.chartType,
          data: {
            labels: labels,
            datasets: [{
              label: cols[dIdx],
              data: vals,
              backgroundColor: qst.chartType === 'pie' ? labels.map(function (_, i) { return colorAt(i); }) : colorAt(0),
              borderColor: qst.chartType === 'line' ? colorAt(0) : cc.surface,
              tension: 0.25
            }]
          },
          options: {
            responsive: true,
            maintainAspectRatio: false,
            plugins: { legend: { labels: { color: cc.text } } },
            scales: qst.chartType === 'pie' ? {} : {
              x: { ticks: { color: cc.text }, grid: { display: false } },
              y: { beginAtZero: true, ticks: { color: cc.text }, grid: { color: cc.grid } }
            }
          }
        });
      }
    }

    document.getElementById('q-saved').addEventListener('change', function (e) {
      var id = e.target.value;
      var item = saved.find(function (x) { return x.id === id; });
      if (!item) return;
      qst.selectedId = item.id;
      qst.name = item.name;
      qst.sql = item.query;
      document.getElementById('q-name').value = item.name;
      document.getElementById('q-sql').value = item.query;
    });
    document.getElementById('q-rep').addEventListener('change', function (e) {
      qst.replaceUserId = e.target.checked;
      e.target.parentElement.classList.toggle('is-on', qst.replaceUserId);
    });
    document.getElementById('q-chart-type').addEventListener('change', function (e) {
      qst.chartType = e.target.value;
      renderResult();
    });
    document.getElementById('q-run').addEventListener('click', async function () {
      qst.sql = document.getElementById('q-sql').value;
      try {
        qst.lastResult = await apiFetch('/user_usage_stats/submit_custom_query', {
          method: 'POST',
          body: { CustomQueryString: qst.sql, ReplaceUserId: qst.replaceUserId }
        });
        renderResult();
      } catch (err) {
        toast('查询失败：' + err.message);
      }
    });
    document.getElementById('q-save').addEventListener('click', async function () {
      qst.name = document.getElementById('q-name').value.trim();
      qst.sql = document.getElementById('q-sql').value.trim();
      if (!qst.name || !qst.sql) { toast('请先填写模板名称与 SQL 语句'); return; }
      try {
        var res = await apiFetch('/playback-reporting/api/queries', {
          method: 'POST',
          body: { id: qst.selectedId, name: qst.name, query: qst.sql }
        });
        state.settings.savedQueries = res.items || [];
        if (res.saved) qst.selectedId = res.saved.id;
        toast('已保存查询模板');
        renderQueryTab();
      } catch (err) { toast('保存失败：' + err.message); }
    });
    document.getElementById('q-del').addEventListener('click', async function () {
      if (!qst.selectedId) { toast('请先选择一个已保存的模板'); return; }
      if (!confirm('确认删除查询模板“' + qst.name + '”？')) return;
      try {
        var res = await apiFetch('/playback-reporting/api/queries/' + encodeURIComponent(qst.selectedId), { method: 'DELETE' });
        state.settings.savedQueries = res.items || [];
        qst.selectedId = '';
        qst.name = '';
        toast('已删除查询模板');
        renderQueryTab();
      } catch (err) { toast('删除失败：' + err.message); }
    });

    if (qst.lastResult) renderResult();
  }

  // ───── 9. 插件设置 (Settings：动态库 / 保留策略 / 忽略用户 / TSV+JSONL 备份恢复 / 配色 / 通知) ─────

  function hexToRgb(hex) {
    var m = /^#?([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$/i.exec(hex || '');
    if (!m) return { r: 99, g: 102, b: 241 };
    return { r: parseInt(m[1], 16), g: parseInt(m[2], 16), b: parseInt(m[3], 16) };
  }

  function rgbToHex(r, g, b) {
    return '#' + [r, g, b].map(function (v) {
      return Math.max(0, Math.min(255, Number(v) || 0)).toString(16).padStart(2, '0');
    }).join('').toUpperCase();
  }

  async function renderSettingsTab() {
    await loadBaseData();
    var backupsRes = await apiFetch('/playback-reporting/api/backups').catch(function () { return { items: [] }; });
    state.settingsTab.backups = (backupsRes && backupsRes.items) || [];

    var ui = JSON.parse(JSON.stringify(state.settings.ui));
    if (!Array.isArray(ui.dynamicLibRules)) ui.dynamicLibRules = [];
    if (!Array.isArray(ui.colourPalette) || !ui.colourPalette.length) ui.colourPalette = DEFAULT_COLORS.slice();
    if (!ui.rankNotify || typeof ui.rankNotify !== 'object') ui.rankNotify = {};
    ui.rankNotify = Object.assign({
      mode: 'telegram',
      period: 'yesterday',
      topN: 5,
      masthead: '',
      includeTopUsers: false,
      maskUserNames: true,
      skipWhenEmpty: true,
      tgApiUrl: 'https://api.telegram.org',
      tgBotToken: '',
      tgBotTokenSet: false,
      tgBotTokenMasked: '',
      clearTgBotToken: false,
      tgChatIds: '',
      tgTopicId: 0,
      tgSilent: false
    }, ui.rankNotify);
    var managedLibs = state.settings.managedDynamicLibs || [];

    var root = document.getElementById('pr-view');

    function formatPreviewCaptionHTML(title, body) {
      var lines = String(body || '').split('\n');
      var out = '<div class="pr-rank-bubble__title">' + esc(title || '') + '</div>';
      for (var i = 0; i < lines.length; i++) {
        var line = lines[i];
        if (!line) continue;
        if (/^(🎬|📺|👑)/.test(line)) {
          out += '<span class="pr-rank-bubble__sec">' + esc(line) + '</span>';
        } else {
          out += '<div>' + esc(line) + '</div>';
        }
      }
      return out;
    }

    function renderAll() {
      var selIdx = Math.min(state.settingsTab.selectedColorIdx, Math.max(0, ui.colourPalette.length - 1));
      var curHex = ui.colourPalette[selIdx] || '#6366F1';
      var rgb = hexToRgb(curHex);
      var rk = ui.rankNotify;
      var rkPrev = state.settingsTab.rankPreview;
      var isTGDirect = rk.mode !== 'host';

      var tokenStatusHtml = '';
      if (state.settingsTab.rankClearToken) {
        tokenStatusHtml = '<span class="pr-badge pr-badge--warn">保存后将清空已存 Token</span>';
      } else if (rk.tgBotTokenSet) {
        tokenStatusHtml = '<span class="pr-badge pr-badge--success">已保存：' + esc(rk.tgBotTokenMasked || '****') + '</span>' +
          ' <button id="rk-clear-tok" type="button" class="pr-btn pr-btn--sm pr-btn--ghost">清除 Token</button>';
      } else {
        tokenStatusHtml = '<span class="pr-badge">未配置</span>';
      }

      var rankPreviewHtml = '';
      if (rkPrev && rkPrev.imageDataUrl) {
        rankPreviewHtml =
          '<div class="pr-rank-preview">' +
            '<div class="pr-rank-poster-wrap">' +
              '<img class="pr-rank-poster" src="' + rkPrev.imageDataUrl + '" alt="播放排行榜海报预览">' +
              '<div class="pr-pills">' +
                '<span class="pr-badge pr-badge--accent">随机配色：' + esc(rkPrev.paletteName || '') + '（' + ((rkPrev.paletteIndex || 0) + 1) + '/' + (rkPrev.paletteCount || 12) + '）</span>' +
                '<span class="pr-badge">' + fmtBytes(rkPrev.imageBytes || 0) + ' · 1080×1350</span>' +
                (rkPrev.isDemo ? '<span class="pr-badge pr-badge--warn">当前周期暂无播放，已展示示例数据</span>' : '<span class="pr-badge pr-badge--success">真实播放数据</span>') +
              '</div>' +
            '</div>' +
            '<div>' +
              '<div class="pr-subtitle" style="margin-bottom:8px">图下文案预览 · ' + esc(rkPrev.periodLabel || '') + '</div>' +
              '<div class="pr-rank-bubble">' + formatPreviewCaptionHTML(rkPrev.plainTitle, rkPrev.plainBody) + '</div>' +
            '</div>' +
          '</div>';
      }

      var rulesHtml = ui.dynamicLibRules.length
        ? ui.dynamicLibRules.map(function (r, idx) {
            return '<tr>' +
              '<td><input type="text" class="pr-input dyn-name" data-idx="' + idx + '" value="' + esc(r.name) + '" placeholder="如：近30天热门电影"></td>' +
              '<td><select class="pr-select dyn-type" data-idx="' + idx + '">' +
                '<option value="movies"' + (r.type === 'movies' ? ' selected' : '') + '>电影</option>' +
                '<option value="tvshows"' + (r.type === 'tvshows' ? ' selected' : '') + '>剧集（按剧归并）</option>' +
                '<option value="mixed"' + (r.type === 'mixed' ? ' selected' : '') + '>混合</option>' +
              '</select></td>' +
              '<td><input type="number" class="pr-input dyn-days" data-idx="' + idx + '" min="1" max="3650" style="width:88px" value="' + esc(r.days) + '"></td>' +
              '<td><input type="number" class="pr-input dyn-size" data-idx="' + idx + '" min="1" max="500" style="width:84px" value="' + esc(r.size) + '"></td>' +
              '<td><input type="checkbox" class="dyn-en" data-idx="' + idx + '"' + (r.enabled ? ' checked' : '') + '></td>' +
              '<td><button type="button" class="pr-btn pr-btn--danger pr-btn--sm dyn-rm" data-idx="' + idx + '" data-ext="' + esc(r.externalId || '') + '">删除</button></td>' +
            '</tr>';
          }).join('')
        : '<tr><td colspan="6" class="pr-empty">尚未添加热门动态媒体库规则，点击右上角“添加规则”创建。</td></tr>';

      var syncedBadges = managedLibs.length
        ? '<div class="pr-pills">' + managedLibs.map(function (lib) {
            return '<span class="pr-badge pr-badge--success">' + esc(lib.name) + ' · ' + lib.memberCount + ' 项 · v' + lib.revision + '</span>';
          }).join('') + '</div>'
        : '<div class="pr-subtitle">尚未同步任何托管动态媒体库到 NovaEmby。</div>';

      var ignoredHtml = state.users.length
        ? state.users.map(function (u) {
            return '<label class="pr-switch-item">' +
              '<span class="pr-user">' + avatarHTML(u.id, u.name, !!u.has_avatar) + '<span>' + esc(u.name) + '</span></span>' +
              '<input type="checkbox" class="ign-cb" data-uid="' + esc(u.id) + '"' + (u.in_list ? ' checked' : '') + '>' +
            '</label>';
          }).join('')
        : '<div class="pr-empty">暂无用户数据。</div>';

      var backupsHtml = state.settingsTab.backups.length
        ? '<table class="pr-table"><thead><tr><th>文件名</th><th>大小</th><th>生成时间</th><th>操作</th></tr></thead><tbody>' +
          state.settingsTab.backups.map(function (b) {
            return '<tr>' +
              '<td class="pr-mono">' + esc(b.name) + '</td>' +
              '<td class="pr-num">' + fmtBytes(b.size) + '</td>' +
              '<td class="pr-num">' + fmtUnixTime(b.modTime) + '</td>' +
              '<td><div class="pr-toolbar">' +
                '<a class="pr-btn pr-btn--sm" href="/playback-reporting/api/backups/' + encodeURIComponent(b.name) + '" download>下载</a>' +
                '<button type="button" class="pr-btn pr-btn--sm bak-load" data-name="' + esc(b.name) + '">恢复导入</button>' +
                '<button type="button" class="pr-btn pr-btn--danger pr-btn--sm bak-del" data-name="' + esc(b.name) + '">删除</button>' +
              '</div></td>' +
            '</tr>';
          }).join('') + '</tbody></table>'
        : '<div class="pr-empty">backups/ 目录下暂无 .tsv 备份文件。</div>';

      var swatchesHtml = ui.colourPalette.map(function (hex, idx) {
        return '<button type="button" class="pr-swatch' + (idx === selIdx ? ' is-selected' : '') + '" data-cidx="' + idx + '">' +
          '<span class="pr-swatch__dot" style="background:' + esc(hex) + '"></span>' +
          '<span class="pr-mono">' + esc(hex) + '</span>' +
        '</button>';
      }).join('');

      root.innerHTML =
        // 卡片 1：热门动态媒体库
        '<div class="pr-card">' +
          '<div class="pr-card__head">' +
            '<div><h2 class="pr-card__title">热门动态媒体库（替代 Emby 播放列表）</h2><p class="pr-card__desc">按近期观影热度自动维护 NovaEmby 托管动态媒体库，直接投影原库影片/剧集且不复制文件。</p></div>' +
            '<div class="pr-toolbar">' +
              '<button id="dyn-add" type="button" class="pr-btn pr-btn--sm">添加规则</button>' +
              '<button id="dyn-save" type="button" class="pr-btn pr-btn--sm">保存设置</button>' +
              '<button id="dyn-sync" type="button" class="pr-btn pr-btn--primary pr-btn--sm">立即同步动态库</button>' +
            '</div>' +
          '</div>' +
          '<div class="pr-table-wrap"><table class="pr-table"><thead><tr><th>展示库名称</th><th>内容类型</th><th>统计天数</th><th>数量上限</th><th>启用</th><th>操作</th></tr></thead><tbody>' + rulesHtml + '</tbody></table></div>' +
          syncedBadges +
        '</div>' +

        // 卡片 2：播放排行榜图文推送（Telegram 群组 / 系统通知）
        '<div class="pr-card" style="margin-top:var(--sp-4)">' +
          '<div class="pr-card__head">' +
            '<div><h2 class="pr-card__title">播放排行榜图文推送（电影杂志封面 · 每日随机配色）</h2><p class="pr-card__desc">生成 4:5 电影杂志全幅双冠封面海报（内置 12 套深色主题每日随机切换且连续两天不重色）并附带完整榜单文案。可走独立群组 Bot 直推（隔离管理员告警），或直接复用 NovaEmby 系统通知。定时发送由计划任务「推送播放排行榜（默认每天 09:00，默认关闭）」控制。</p></div>' +
            '<div class="pr-toolbar">' +
              '<button id="rk-preview" type="button" class="pr-btn pr-btn--sm">实时生成预览</button>' +
              '<button id="rk-shuffle" type="button" class="pr-btn pr-btn--sm">换一组随机配色</button>' +
              '<button id="rk-test" type="button" class="pr-btn pr-btn--sm">立即测试发送</button>' +
              '<button id="rk-save" type="button" class="pr-btn pr-btn--primary pr-btn--sm">保存推送设置</button>' +
            '</div>' +
          '</div>' +
          '<div class="pr-form-grid">' +
            '<div class="pr-field"><label for="rk-mode">推送渠道模式</label><select id="rk-mode" class="pr-select">' +
              '<option value="telegram"' + (isTGDirect ? ' selected' : '') + '>模式 A · 独立 Telegram 群组直推（推荐公开群）</option>' +
              '<option value="host"' + (!isTGDirect ? ' selected' : '') + '>模式 B · 复用 NovaEmby 系统通知（host.notify）</option>' +
            '</select><span class="pr-field__hint">模式 A 独立填写群组 Bot，与后台告警彻底隔离；模式 B 零配置复用 NovaEmby 后台通知渠道。</span></div>' +
            '<div class="pr-field"><label for="rk-period">排行榜统计周期</label><select id="rk-period" class="pr-select">' +
              '<option value="yesterday"' + (rk.period === 'yesterday' ? ' selected' : '') + '>昨日自然日（00:00 ~ 23:59，推荐）</option>' +
              '<option value="last_24h"' + (rk.period === 'last_24h' ? ' selected' : '') + '>近 24 小时滚动窗口</option>' +
              '<option value="last_week"' + (rk.period === 'last_week' ? ' selected' : '') + '>上周（自然周 周一~周日）</option>' +
              '<option value="last_7d"' + (rk.period === 'last_7d' ? ' selected' : '') + '>近 7 天</option>' +
              '<option value="last_month"' + (rk.period === 'last_month' ? ' selected' : '') + '>上月（自然月）</option>' +
              '<option value="last_30d"' + (rk.period === 'last_30d' ? ' selected' : '') + '>近 30 天</option>' +
            '</select><span class="pr-field__hint">海报标题会自动按日/周/月切换为「每日 / 每周 / 每月播放榜」。</span></div>' +
            '<div class="pr-field"><label for="rk-topn">文字榜单 Top 数量（1–15）</label><input id="rk-topn" type="number" class="pr-input" min="1" max="15" value="' + esc(rk.topN) + '"><span class="pr-field__hint">海报画幅固定展示电影/剧集各前 5 名；图下文字可展示至多 15 名（超 1024 字自动分两条发）。</span></div>' +
            '<div class="pr-field"><label for="rk-masthead">自定义刊头名称（可选）</label><input id="rk-masthead" type="text" class="pr-input" maxlength="48" value="' + esc(rk.masthead) + '" placeholder="留空默认：{服务器名} MAGAZINE"><span class="pr-field__hint">显示在海报最上方居中位置，支持中英文。</span></div>' +
          '</div>' +
          (isTGDirect ? (
            '<div class="pr-form-grid" style="margin-top:var(--sp-3)">' +
              '<div class="pr-field"><label for="rk-token">群组专用 Bot Token ' + tokenStatusHtml + '</label><input id="rk-token" type="password" autocomplete="new-password" class="pr-input" value="' + esc(state.settingsTab.rankDraftToken) + '" placeholder="' + (rk.tgBotTokenSet ? '留空则保持已保存的 Token 不变' : '例如 123456789:AAH...') + '"></div>' +
              '<div class="pr-field"><label for="rk-chats">目标群组 / 频道 Chat ID</label><input id="rk-chats" type="text" class="pr-input pr-mono" value="' + esc(rk.tgChatIds) + '" placeholder="例如 -1001234567890（多个用逗号分隔）"><span class="pr-field__hint">最多 10 个目标，多群自动复用 Telegram file_id。</span></div>' +
              '<div class="pr-field"><label for="rk-topic">超级群 Topic 话题 ID（可选）</label><input id="rk-topic" type="number" class="pr-input" min="0" value="' + esc(rk.tgTopicId || 0) + '"><span class="pr-field__hint">对应 Telegram message_thread_id，0 表示发到主群。</span></div>' +
              '<div class="pr-field"><label for="rk-apiurl">Telegram API 地址（可选反代）</label><input id="rk-apiurl" type="text" class="pr-input pr-mono" value="' + esc(rk.tgApiUrl) + '" placeholder="https://api.telegram.org"><span class="pr-field__hint">默认官方地址，自动继承容器 HTTP_PROXY/HTTPS_PROXY 环境变量。</span></div>' +
            '</div>'
          ) : '') +
          '<div class="pr-pills" style="margin-top:var(--sp-3)">' +
            '<label class="pr-pill' + (rk.skipWhenEmpty ? ' is-on' : '') + '"><input id="rk-skip-empty" type="checkbox"' + (rk.skipWhenEmpty ? ' checked' : '') + '>本周期 0 播放时跳过推送</label>' +
            '<label class="pr-pill' + (rk.includeTopUsers ? ' is-on' : '') + '"><input id="rk-top-users" type="checkbox"' + (rk.includeTopUsers ? ' checked' : '') + '>文案底部附带观影达人 Top 3</label>' +
            (rk.includeTopUsers ? '<label class="pr-pill' + (rk.maskUserNames ? ' is-on' : '') + '"><input id="rk-mask-users" type="checkbox"' + (rk.maskUserNames ? ' checked' : '') + '>用户名打码保护隐私（如 张*）</label>' : '') +
            (isTGDirect ? '<label class="pr-pill' + (rk.tgSilent ? ' is-on' : '') + '"><input id="rk-silent" type="checkbox"' + (rk.tgSilent ? ' checked' : '') + '>静音发送（不响铃）</label>' : '') +
          '</div>' +
          '<div id="rk-status" style="margin-top:var(--sp-3)"></div>' +
          rankPreviewHtml +
        '</div>' +

        // 卡片 3：数据保留与过滤
        '<div class="pr-card" style="margin-top:var(--sp-4)">' +
          '<div class="pr-card__head">' +
            '<div><h2 class="pr-card__title">数据保留与统计过滤</h2><p class="pr-card__desc">控制历史记录保留周期、短播放过滤阈值与备份轮转上限。</p></div>' +
            '<div class="pr-toolbar">' +
              '<button id="cfg-cleanup-unknown" type="button" class="pr-btn pr-btn--danger pr-btn--sm">清理已删除用户的历史</button>' +
              '<button id="cfg-save" type="button" class="pr-btn pr-btn--primary pr-btn--sm">保存设置</button>' +
            '</div>' +
          '</div>' +
          '<div class="pr-form-grid">' +
            '<div class="pr-field"><label for="cfg-age">保留月数（0 或 -1 = 永久）</label><input id="cfg-age" type="number" class="pr-input" min="-1" max="120" value="' + esc(ui.maxDataAgeMonths) + '"><span class="pr-field__hint">每日 00:05 计划任务自动裁剪过期记录。</span></div>' +
            '<div class="pr-field"><label for="cfg-short">忽略短播放阈值（秒）</label><input id="cfg-short" type="number" class="pr-input" min="0" max="3600" value="' + esc(ui.ignoreShorterThanSec) + '"><span class="pr-field__hint">净播放时长不超过此值的记录不计入报表。</span></div>' +
            '<div class="pr-field"><label for="cfg-maxbak">最大 .tsv 备份份数</label><input id="cfg-maxbak" type="number" class="pr-input" min="1" max="100" value="' + esc(ui.maxBackupFiles) + '"><span class="pr-field__hint">超出后自动轮转删除最旧备份文件。</span></div>' +
            '<div class="pr-field"><label>清理前自动备份</label><label class="pr-pill' + (ui.backupOnRetentionTrim ? ' is-on' : '') + '" style="width:fit-content"><input id="cfg-baktrim" type="checkbox"' + (ui.backupOnRetentionTrim ? ' checked' : '') + '>执行过期清理前先生成 .tsv 备份</label></div>' +
          '</div>' +
        '</div>' +

        // 卡片 3：忽略用户
        '<div class="pr-card" style="margin-top:var(--sp-4)">' +
          '<div class="pr-card__head"><div><h2 class="pr-card__title">忽略用户列表</h2><p class="pr-card__desc">勾选后的用户（例如测试账号或自动化账号）将被排除在趋势图、汇总与热门动态库之外。</p></div></div>' +
          '<div class="pr-switch-list">' + ignoredHtml + '</div>' +
        '</div>' +

        // 卡片 4：备份与迁移导入
        '<div class="pr-card" style="margin-top:var(--sp-4)">' +
          '<div class="pr-card__head">' +
            '<div><h2 class="pr-card__title">备份恢复与数据迁移</h2><p class="pr-card__desc">兼容原版 Emby Playback Reporting 的 .tsv 备份导出/增量导入（自动去重），同时支持从旧版 playback-history 的 history.jsonl 迁移。</p></div>' +
            '<div class="pr-toolbar">' +
              '<button id="bak-now" type="button" class="pr-btn pr-btn--primary pr-btn--sm">立即生成 .tsv 备份</button>' +
              '<label class="pr-btn pr-btn--sm">上传导入 .tsv<input id="bak-upload-tsv" type="file" accept=".tsv,.txt" style="display:none"></label>' +
              '<label class="pr-btn pr-btn--sm">导入旧版 history.jsonl<input id="bak-upload-jsonl" type="file" accept=".jsonl,.json,.txt" style="display:none"></label>' +
            '</div>' +
          '</div>' +
          '<div class="pr-table-wrap">' + backupsHtml + '</div>' +
        '</div>' +

        // 卡片 5：图表配色
        '<div class="pr-card" style="margin-top:var(--sp-4)">' +
          '<div class="pr-card__head">' +
            '<div><h2 class="pr-card__title">图表自定义配色</h2><p class="pr-card__desc">调整每日播放柱状图与维度分析饼图的配色方案与顺序。</p></div>' +
            '<div class="pr-toolbar">' +
              '<button id="pal-reset" type="button" class="pr-btn pr-btn--sm">恢复默认</button>' +
              '<button id="pal-save" type="button" class="pr-btn pr-btn--primary pr-btn--sm">保存配色</button>' +
            '</div>' +
          '</div>' +
          '<div class="pr-palette">' + swatchesHtml + '</div>' +
          '<div class="pr-toolbar">' +
            '<input id="pal-picker" type="color" value="' + esc(curHex) + '" style="width:40px;height:34px;border:0;background:none;padding:0">' +
            '<input id="pal-hex" type="text" class="pr-input pr-mono" style="width:104px" value="' + esc(curHex) + '">' +
            '<label class="pr-field-inline">R <input id="pal-r" type="range" min="0" max="255" value="' + rgb.r + '" style="width:76px"></label>' +
            '<label class="pr-field-inline">G <input id="pal-g" type="range" min="0" max="255" value="' + rgb.g + '" style="width:76px"></label>' +
            '<label class="pr-field-inline">B <input id="pal-b" type="range" min="0" max="255" value="' + rgb.b + '" style="width:76px"></label>' +
            '<button id="pal-add" type="button" class="pr-btn pr-btn--sm">新增颜色</button>' +
            '<button id="pal-up" type="button" class="pr-btn pr-btn--sm">前移</button>' +
            '<button id="pal-down" type="button" class="pr-btn pr-btn--sm">后移</button>' +
            '<button id="pal-del" type="button" class="pr-btn pr-btn--danger pr-btn--sm">删除当前</button>' +
          '</div>' +
        '</div>' +

        // 卡片 7：通知与计划任务联动
        '<div class="pr-card" style="margin-top:var(--sp-4)">' +
          '<div class="pr-card__head">' +
            '<div><h2 class="pr-card__title">常规文字通知与计划任务联动</h2><p class="pr-card__desc">插件共注册了「推送播放排行榜（09:00）」「用户活跃定时汇报（00:20）」与「新片入库汇总汇报（06:00）」三项推送类计划任务（默认关闭防打扰）。可在 NovaEmby「计划任务」中启用并自定义触发时间；复用系统通知时请在「通知 → 通知类型」中确认开启“插件通知”。</p></div>' +
            '<button id="ntf-test" type="button" class="pr-btn pr-btn--sm">发送文字测试通知</button>' +
          '</div>' +
          '<div id="ntf-test-out"></div>' +
        '</div>';

      bindSettingsEvents();
    }

    function readFormIntoUI() {
      root.querySelectorAll('.dyn-name').forEach(function (el) { ui.dynamicLibRules[Number(el.dataset.idx)].name = el.value; });
      root.querySelectorAll('.dyn-type').forEach(function (el) { ui.dynamicLibRules[Number(el.dataset.idx)].type = el.value; });
      root.querySelectorAll('.dyn-days').forEach(function (el) { ui.dynamicLibRules[Number(el.dataset.idx)].days = Number(el.value) || 30; });
      root.querySelectorAll('.dyn-size').forEach(function (el) { ui.dynamicLibRules[Number(el.dataset.idx)].size = Number(el.value) || 20; });
      root.querySelectorAll('.dyn-en').forEach(function (el) { ui.dynamicLibRules[Number(el.dataset.idx)].enabled = el.checked; });
      ui.maxDataAgeMonths = Number(document.getElementById('cfg-age').value) || 0;
      ui.ignoreShorterThanSec = Number(document.getElementById('cfg-short').value) || 0;
      ui.maxBackupFiles = Number(document.getElementById('cfg-maxbak').value) || 10;
      ui.backupOnRetentionTrim = document.getElementById('cfg-baktrim').checked;
      var rkModeEl = document.getElementById('rk-mode');
      if (rkModeEl) {
        ui.rankNotify.mode = rkModeEl.value;
        ui.rankNotify.period = document.getElementById('rk-period').value;
        ui.rankNotify.topN = Math.max(1, Math.min(15, Number(document.getElementById('rk-topn').value) || 5));
        ui.rankNotify.masthead = document.getElementById('rk-masthead').value.trim();
        ui.rankNotify.skipWhenEmpty = document.getElementById('rk-skip-empty').checked;
        ui.rankNotify.includeTopUsers = document.getElementById('rk-top-users').checked;
        var maskEl = document.getElementById('rk-mask-users');
        if (maskEl) ui.rankNotify.maskUserNames = maskEl.checked;
        var tokEl = document.getElementById('rk-token');
        if (tokEl) {
          state.settingsTab.rankDraftToken = tokEl.value.trim();
          ui.rankNotify.tgBotToken = state.settingsTab.rankDraftToken;
          if (state.settingsTab.rankDraftToken) state.settingsTab.rankClearToken = false;
        }
        ui.rankNotify.clearTgBotToken = !!state.settingsTab.rankClearToken;
        var chatsEl = document.getElementById('rk-chats');
        if (chatsEl) ui.rankNotify.tgChatIds = chatsEl.value.trim();
        var topicEl = document.getElementById('rk-topic');
        if (topicEl) ui.rankNotify.tgTopicId = Math.max(0, Number(topicEl.value) || 0);
        var apiEl = document.getElementById('rk-apiurl');
        if (apiEl) ui.rankNotify.tgApiUrl = apiEl.value.trim();
        var silentEl = document.getElementById('rk-silent');
        if (silentEl) ui.rankNotify.tgSilent = silentEl.checked;
      }
    }

    async function saveUISettings(msg) {
      readFormIntoUI();
      try {
        state.settings = await apiFetch('/playback-reporting/api/settings', { method: 'PUT', body: ui });
        ui = JSON.parse(JSON.stringify(state.settings.ui));
        state.settingsTab.rankDraftToken = '';
        state.settingsTab.rankClearToken = false;
        managedLibs = state.settings.managedDynamicLibs || [];
        toast(msg || '设置已保存');
        renderAll();
      } catch (err) { toast('保存失败：' + err.message); }
    }

    function bindSettingsEvents() {
      document.getElementById('dyn-add').addEventListener('click', function () {
        readFormIntoUI();
        ui.dynamicLibRules.push({
          externalId: 'hot-' + Date.now(),
          name: '近 30 天热门电影',
          type: 'movies',
          days: 30,
          size: 20,
          enabled: true
        });
        renderAll();
      });
      document.getElementById('dyn-save').addEventListener('click', function () { saveUISettings('热门动态媒体库规则已保存'); });
      document.getElementById('rk-save').addEventListener('click', function () { saveUISettings('播放排行榜推送设置已保存'); });
      document.getElementById('cfg-save').addEventListener('click', function () { saveUISettings('数据保留与过滤设置已保存'); });
      document.getElementById('pal-save').addEventListener('click', function () { saveUISettings('图表配色已保存'); });

      document.getElementById('rk-mode').addEventListener('change', function () {
        readFormIntoUI();
        renderAll();
      });
      document.getElementById('rk-top-users').addEventListener('change', function () {
        readFormIntoUI();
        renderAll();
      });
      var clearTokBtn = document.getElementById('rk-clear-tok');
      if (clearTokBtn) {
        clearTokBtn.addEventListener('click', function () {
          readFormIntoUI();
          state.settingsTab.rankDraftToken = '';
          state.settingsTab.rankClearToken = true;
          renderAll();
        });
      }

      async function loadRankPreview(shuffle) {
        readFormIntoUI();
        var box = document.getElementById('rk-status');
        if (box) box.innerHTML = '<div class="pr-banner pr-banner--info">正在渲染排行榜海报与文案预览…</div>';
        try {
          var payload = { rankNotify: ui.rankNotify, allowDemo: true };
          if (shuffle && state.settingsTab.rankPreview && typeof state.settingsTab.rankPreview.paletteIndex === 'number') {
            payload.excludeIndex = state.settingsTab.rankPreview.paletteIndex;
          }
          var res = await apiFetch('/playback-reporting/api/rank-notify/preview', { method: 'POST', body: payload });
          state.settingsTab.rankPreview = res;
          renderAll();
        } catch (err) {
          var box2 = document.getElementById('rk-status');
          if (box2) box2.innerHTML = '<div class="pr-banner pr-banner--danger">生成预览失败：' + esc(err.message) + '</div>';
        }
      }

      document.getElementById('rk-preview').addEventListener('click', function () { loadRankPreview(false); });
      document.getElementById('rk-shuffle').addEventListener('click', function () { loadRankPreview(true); });
      document.getElementById('rk-test').addEventListener('click', async function () {
        readFormIntoUI();
        var box = document.getElementById('rk-status');
        if (box) box.innerHTML = '<div class="pr-banner pr-banner--info">正在渲染并发送测试排行榜…</div>';
        try {
          var payload = { rankNotify: ui.rankNotify, allowDemo: true };
          if (state.settingsTab.rankPreview && typeof state.settingsTab.rankPreview.paletteIndex === 'number') {
            payload.paletteIndex = state.settingsTab.rankPreview.paletteIndex;
          }
          var res = await apiFetch('/playback-reporting/api/rank-notify/test', { method: 'POST', body: payload });
          var cls = res.ok ? 'pr-banner--success' : 'pr-banner--warn';
          if (box) box.innerHTML = '<div class="pr-banner ' + cls + '">' + esc(res.message || '测试发送完成') + '</div>';
        } catch (err) {
          if (box) box.innerHTML = '<div class="pr-banner pr-banner--danger">测试发送失败：' + esc(err.message) + '</div>';
        }
      });

      document.getElementById('dyn-sync').addEventListener('click', async function () {
        await saveUISettings('规则已保存，正在同步动态媒体库…');
        try {
          var res = await apiFetch('/playback-reporting/api/dynamic-libs/sync', { method: 'POST' });
          toast(res.message || '同步完成');
          await renderSettingsTab();
        } catch (err) { toast('同步失败：' + err.message); }
      });

      root.querySelectorAll('.dyn-rm').forEach(function (btn) {
        btn.addEventListener('click', async function () {
          var idx = Number(btn.dataset.idx);
          var ext = btn.dataset.ext;
          if (!confirm('确认删除该热门动态库规则？若已同步至 NovaEmby，对应的展示库也会一并移除（不会删除原始媒体文件）。')) return;
          readFormIntoUI();
          if (ext) {
            await apiFetch('/playback-reporting/api/dynamic-libs/' + encodeURIComponent(ext), { method: 'DELETE' }).catch(function () {});
          }
          ui.dynamicLibRules.splice(idx, 1);
          await saveUISettings('已移除规则');
        });
      });

      document.getElementById('cfg-cleanup-unknown').addEventListener('click', async function () {
        if (!confirm('确认永久删除所有已不存在用户的播放历史记录？建议先生成 .tsv 备份。')) return;
        try {
          var n = await apiFetch('/user_usage_stats/user_manage/remove_unknown/none');
          toast('已清理 ' + n + ' 条未知用户记录');
          await renderSettingsTab();
        } catch (err) { toast('清理失败：' + err.message); }
      });

      root.querySelectorAll('.ign-cb').forEach(function (cb) {
        cb.addEventListener('change', async function () {
          var uid = cb.dataset.uid;
          var action = cb.checked ? 'add' : 'remove';
          try {
            await apiFetch('/user_usage_stats/user_manage/' + action + '/' + encodeURIComponent(uid));
            toast(cb.checked ? '已加入忽略列表' : '已移出忽略列表');
          } catch (err) {
            cb.checked = !cb.checked;
            toast('操作失败：' + err.message);
          }
        });
      });

      document.getElementById('bak-now').addEventListener('click', async function () {
        try {
          var res = await apiFetch('/user_usage_stats/save_backup');
          toast(Array.isArray(res) ? res[0] : '备份已生成');
          await renderSettingsTab();
        } catch (err) { toast('备份失败：' + err.message); }
      });

      root.querySelectorAll('.bak-load').forEach(function (btn) {
        btn.addEventListener('click', async function () {
          var name = btn.dataset.name;
          if (!confirm('确认增量导入备份文件 ' + name + '？（重复记录会自动跳过）')) return;
          try {
            var res = await apiFetch('/user_usage_stats/load_backup?backupfile=' + encodeURIComponent(name));
            toast(Array.isArray(res) ? res[0] : '导入完成');
            await renderSettingsTab();
          } catch (err) { toast('导入失败：' + err.message); }
        });
      });

      root.querySelectorAll('.bak-del').forEach(function (btn) {
        btn.addEventListener('click', async function () {
          var name = btn.dataset.name;
          if (!confirm('确认删除备份文件 ' + name + '？')) return;
          try {
            await apiFetch('/playback-reporting/api/backups/' + encodeURIComponent(name), { method: 'DELETE' });
            toast('已删除备份文件');
            await renderSettingsTab();
          } catch (err) { toast('删除失败：' + err.message); }
        });
      });

      document.getElementById('bak-upload-tsv').addEventListener('change', async function (e) {
        var f = e.target.files && e.target.files[0];
        if (!f) return;
        try {
          var text = await f.text();
          var res = await apiFetch('/user_usage_stats/import_backup', {
            method: 'POST',
            headers: { 'Content-Type': 'text/plain; charset=utf-8' },
            body: text
          });
          toast(res.message || 'TSV 导入完成');
          await renderSettingsTab();
        } catch (err) { toast('TSV 导入失败：' + err.message); }
        e.target.value = '';
      });

      document.getElementById('bak-upload-jsonl').addEventListener('change', async function (e) {
        var f = e.target.files && e.target.files[0];
        if (!f) return;
        try {
          var text = await f.text();
          var res = await apiFetch('/playback-reporting/api/import/jsonl', {
            method: 'POST',
            headers: { 'Content-Type': 'text/plain; charset=utf-8' },
            body: text
          });
          toast(res.message || 'JSONL 迁移完成');
          await renderSettingsTab();
        } catch (err) { toast('JSONL 导入失败：' + err.message); }
        e.target.value = '';
      });

      // 调色板交互
      function applyHex(hex) {
        if (!/^#[0-9A-Fa-f]{6}$/.test(hex)) return;
        var idx = Math.min(state.settingsTab.selectedColorIdx, ui.colourPalette.length - 1);
        ui.colourPalette[idx] = hex.toUpperCase();
        renderAll();
      }
      root.querySelectorAll('.pr-swatch').forEach(function (sw) {
        sw.addEventListener('click', function () {
          readFormIntoUI();
          state.settingsTab.selectedColorIdx = Number(sw.dataset.cidx);
          renderAll();
        });
      });
      document.getElementById('pal-picker').addEventListener('input', function (e) { readFormIntoUI(); applyHex(e.target.value); });
      document.getElementById('pal-hex').addEventListener('change', function (e) { readFormIntoUI(); applyHex(e.target.value.trim()); });
      ['pal-r', 'pal-g', 'pal-b'].forEach(function (id) {
        document.getElementById(id).addEventListener('input', function () {
          readFormIntoUI();
          var hex = rgbToHex(
            document.getElementById('pal-r').value,
            document.getElementById('pal-g').value,
            document.getElementById('pal-b').value
          );
          applyHex(hex);
        });
      });
      document.getElementById('pal-add').addEventListener('click', function () {
        readFormIntoUI();
        ui.colourPalette.push('#3B82F6');
        state.settingsTab.selectedColorIdx = ui.colourPalette.length - 1;
        renderAll();
      });
      document.getElementById('pal-up').addEventListener('click', function () {
        readFormIntoUI();
        var i = state.settingsTab.selectedColorIdx;
        if (i <= 0) return;
        var tmp = ui.colourPalette[i - 1];
        ui.colourPalette[i - 1] = ui.colourPalette[i];
        ui.colourPalette[i] = tmp;
        state.settingsTab.selectedColorIdx = i - 1;
        renderAll();
      });
      document.getElementById('pal-down').addEventListener('click', function () {
        readFormIntoUI();
        var i = state.settingsTab.selectedColorIdx;
        if (i >= ui.colourPalette.length - 1) return;
        var tmp = ui.colourPalette[i + 1];
        ui.colourPalette[i + 1] = ui.colourPalette[i];
        ui.colourPalette[i] = tmp;
        state.settingsTab.selectedColorIdx = i + 1;
        renderAll();
      });
      document.getElementById('pal-del').addEventListener('click', function () {
        readFormIntoUI();
        if (ui.colourPalette.length <= 1) { toast('至少保留 1 个颜色'); return; }
        ui.colourPalette.splice(state.settingsTab.selectedColorIdx, 1);
        state.settingsTab.selectedColorIdx = Math.max(0, state.settingsTab.selectedColorIdx - 1);
        renderAll();
      });
      document.getElementById('pal-reset').addEventListener('click', function () {
        readFormIntoUI();
        ui.colourPalette = DEFAULT_COLORS.slice();
        state.settingsTab.selectedColorIdx = 0;
        renderAll();
      });

      document.getElementById('ntf-test').addEventListener('click', async function () {
        var box = document.getElementById('ntf-test-out');
        box.innerHTML = '<div class="pr-banner pr-banner--info">正在发送测试通知…</div>';
        try {
          var res = await apiFetch('/playback-reporting/api/notify/test', { method: 'POST' });
          var cls = res.hasSubscriber ? 'pr-banner--success' : 'pr-banner--warn';
          box.innerHTML = '<div class="pr-banner ' + cls + '">' + esc(res.message || '已发送') + '</div>';
        } catch (err) {
          box.innerHTML = '<div class="pr-banner pr-banner--danger">发送失败：' + esc(err.message) + '</div>';
        }
      });
    }

    renderAll();
  }

  // ───── 启动绑定 ─────

  document.addEventListener('DOMContentLoaded', async function () {
    var themeBtn = document.getElementById('pr-theme-btn');
    if (themeBtn && window.__PRTheme && !window.__PRTheme.inIframe) {
      themeBtn.style.display = 'inline-flex';
      themeBtn.addEventListener('click', function () { window.__PRTheme.toggle(); });
    }
    document.getElementById('pr-refresh-btn').addEventListener('click', async function () {
      await loadBaseData();
      renderCurrentTab();
      toast('已刷新');
    });
    document.querySelectorAll('#pr-tabs .pr-tab').forEach(function (btn) {
      btn.addEventListener('click', function () { switchTab(btn.getAttribute('data-tab')); });
    });
    window.addEventListener('pr:theme-changed', function () {
      if (state.tab === 'playback' || state.tab === 'breakdown' || state.tab === 'time' || (state.tab === 'query' && state.query.lastResult)) {
        renderCurrentTab();
      }
    });

    try {
      await loadBaseData();
      renderCurrentTab();
    } catch (err) {
      document.getElementById('pr-view').innerHTML =
        '<div class="pr-card"><div class="pr-banner pr-banner--danger">初始化失败：' + esc(err.message) + '（请确认已使用管理员账号登录 NovaEmby 且版本 ≥ 0.18.20）</div></div>';
    }
  });
})();
