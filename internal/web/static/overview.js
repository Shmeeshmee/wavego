// wavego Overview: draws the charts of /api/overview. The server computes every number, every link and every
// "other"; this script only draws them and follows a clicked bar or legend entry to the link the server gave.
// Everything else (the filter box, the panel's pickers, the range, the tables) is plain links and forms, so the
// page works without it.
(function () {
  'use strict';

  // secs writes seconds with their unit: 4.2 s, 3 min 5 s, 2 h 10 min.
  function secs(s) {
    if (s < 10) { return s.toFixed(1) + ' s'; }
    if (s < 60) { return Math.round(s) + ' s'; }
    if (s < 3600) { return Math.floor(s / 60) + ' min ' + Math.floor(s % 60) + ' s'; }
    return Math.floor(s / 3600) + ' h ' + Math.floor((s % 3600) / 60) + ' min';
  }

  function count(n) { return Math.round(n).toString().replace(/\B(?=(\d{3})+(?!\d))/g, ','); }

  function bytes(n) {
    var u = ['B', 'KiB', 'MiB', 'GiB', 'TiB'], i = 0;
    while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
    return (i === 0 ? n.toFixed(0) : n.toFixed(1)) + ' ' + u[i];
  }

  // formatter is how a chart's unit is written; the shared formatters are used where the page has them.
  function formatter(unit, shared) {
    var f = shared || {};
    switch (unit) {
      case 'usd': return f.money || function (v) { return '$' + v.toFixed(2); };
      case 'bytes': return f.bytes || bytes;
      case 'seconds': return secs; // the data is in seconds
      case 'tokens': return function (v) { return (f.count || count)(v) + ' tokens'; };
      default: return f.count || count;
    }
  }

  // short writes a number for an axis tick: 1.5B, 1.5M, 12K, 3, 0.25.
  function short(v) {
    var a = Math.abs(v), steps = [[1e9, 'B'], [1e6, 'M'], [1e3, 'K']];
    for (var i = 0; i < steps.length; i++) {
      if (a >= steps[i][0]) { return trim((v / steps[i][0]).toFixed(1)) + steps[i][1]; }
    }
    return trim(v.toFixed(a < 10 ? 2 : 1));
  }
  function trim(s) { return s.indexOf('.') < 0 ? s : s.replace(/0+$/, '').replace(/\.$/, ''); }

  // LABEL is the most characters a chart's label shows; clip keeps its start and its end around an ellipsis, so
  // two long check names that differ only at the end stay apart. The tooltip and the table show it whole.
  var LABEL = 40;
  function clip(s, n) {
    n = n || LABEL;
    var ch = Array.from(String(s === undefined || s === null ? '' : s));
    if (ch.length <= n) { return ch.join(''); }
    var head = Math.ceil((n - 1) / 2), tail = n - 1 - head;
    return ch.slice(0, head).join('') + '\u2026' + ch.slice(ch.length - tail).join('');
  }

  // TIME is the unit a time axis is written in, chosen by its largest value: [below, name, seconds].
  var TIME = [[120, 'seconds', 1], [7200, 'minutes', 60], [172800, 'hours', 3600], [Infinity, 'days', 86400]];

  // peak is the largest value a chart's value axis reaches: the largest sum of a label when stacked.
  function peak(c, stacked) {
    var m = 0, sum = [];
    (c.series || []).forEach(function (s) {
      (s.data || []).forEach(function (v, i) {
        sum[i] = (sum[i] || 0) + Math.max(0, v);
        m = Math.max(m, v);
      });
    });
    if (stacked) { sum.forEach(function (v) { m = Math.max(m, v); }); }
    return m;
  }

  // axis is how the value axis of a chart in unit is written: the title that names the unit once (none for
  // counts) and the tick callback. Counts get whole numbers only, each once: a step between two whole numbers
  // has no label. Money, time and tokens get short ticks (1.5M, 3) under their unit.
  function axis(unit, max, shared) {
    switch (unit) {
      case 'usd': return { title: 'US dollars', tick: short };
      case 'tokens': return { title: 'tokens', tick: short };
      case 'seconds': {
        var t = TIME[0];
        for (var i = 0; i < TIME.length && max >= TIME[i][0]; i++) { t = TIME[i + 1]; }
        return { title: t[1], tick: function (v) { return short(v / t[2]); } };
      }
      case 'bytes': return { title: '', tick: formatter('bytes', shared) };
      default: {
        var f = formatter('count', shared);
        return { title: '', integer: true, tick: function (v) { return Number.isInteger(v) ? f(v) : null; } };
      }
    }
  }

  // config turns one chart of /api/overview into a Chart.js configuration. The legend is at the top right of
  // every chart; the tooltips write the full value with its unit.
  function config(c, shared) {
    var fmt = formatter(c.unit, shared);
    var horizontal = c.kind === 'hbar' || c.kind === 'hstacked';
    var stacked = c.kind === 'stacked' || c.kind === 'hstacked';
    var type = c.kind === 'line' ? 'line' : 'bar';
    var sets = (c.series || []).map(function (s) {
      var d = { label: s.name, data: s.data };
      if (s.color) { d.backgroundColor = s.color; d.borderColor = s.color; }
      if (type === 'line') { d.fill = true; d.pointRadius = 2; d.tension = 0.25; }
      return d;
    });
    var ax = axis(c.unit, peak(c, stacked), shared);
    var value = horizontal ? 'x' : 'y', index = horizontal ? 'y' : 'x';
    var scales = {};
    scales[value] = { stacked: stacked, beginAtZero: true, ticks: { callback: function (v) { return ax.tick(v); } } };
    if (ax.integer) { scales[value].ticks.precision = 0; }
    if (ax.title) { scales[value].title = { display: true, text: ax.title }; }
    var labels = c.labels || [];
    // the label axis writes each label clipped; Chart.js gives a category tick its index
    scales[index] = { stacked: stacked, ticks: { callback: function (v) {
      var room = horizontal && this && this.chart && this.chart.width; // half of a narrow card is too little for 40
      return clip(typeof v === 'number' && labels[v] !== undefined ? labels[v] : v, room ? Math.max(12, Math.min(LABEL, Math.floor(room / 15))) : LABEL);
    } } };
    return {
      type: type,
      data: { labels: labels, datasets: sets },
      options: {
        animation: false, responsive: true, maintainAspectRatio: false,
        indexAxis: horizontal ? 'y' : 'x',
        scales: scales,
        plugins: {
          legend: { position: 'top', align: 'end' },
          tooltip: { callbacks: {
            title: function (items) { return items && items.length ? String(labels[items[0].dataIndex]) : ''; },
            label: function (ctx) { return ctx.dataset.label + ': ' + fmt(horizontal ? ctx.parsed.x : ctx.parsed.y); } } }
        }
      }
    };
  }

  // pickTop is what a click on "Top 5 | 10 | 25" does: it rewrites the address with the chart's top_ parameter.
  function pickTop(ui, param, value) {
    var p = {};
    p[param] = value;
    return ui.setQuery(p);
  }

  // linkAt is where a click on the bar or point of a label leads: a narrower range, or a filter term.
  function linkAt(c, index) {
    return (c.links && c.links[index]) || '';
  }

  // legendLink is where a click on a legend entry leads: a project series is switched off as a -project: term;
  // other series are only hidden and shown by the chart.
  function legendLink(c, datasetIndex) {
    var s = (c.series || [])[datasetIndex];
    return (s && s.off) || '';
  }

  var FAILED = 'This chart could not be drawn';

  // say writes text in the room of a chart instead of its canvas, or, with no text, shows the canvas again.
  function say(cv, text) {
    var box = cv.parentNode, p = box && box.querySelector ? box.querySelector('p.ov-chart-msg') : null;
    if (!text) {
      if (p && p.parentNode) { p.parentNode.removeChild(p); }
      cv.hidden = false;
      return;
    }
    if (!p && box) {
      p = box.ownerDocument.createElement('p');
      p.className = 'empty ov-chart-msg';
      box.appendChild(p);
    }
    if (p) { p.textContent = text; }
    cv.hidden = true;
  }

  // drawOne draws chart c of /api/overview on canvas cv with make (the page's chart function) and answers what
  // came of it: 'drawn'; 'empty', its sentence in the chart's room, when it has nothing to draw; 'failed', "This
  // chart could not be drawn" with the reason on the console, when the library throws or leaves the chart no
  // room; 'none' without the library, where the table under it stays the chart.
  function drawOne(cv, c, shared, make, log, extend) {
    var cfg;
    try {
      cfg = config(c, shared);
    } catch (e) {
      log('wavego: the chart ' + c.id + ' could not be drawn: ' + (e && e.message ? e.message : e));
      say(cv, FAILED);
      return { state: 'failed' };
    }
    var has = cfg.data.labels.length > 0 && cfg.data.datasets.some(function (d) {
      return (d.data || []).some(function (v) { return typeof v === 'number' && v !== 0; });
    });
    if (c.empty || !has) {
      say(cv, c.empty || 'Nothing to show in this range.');
      return { state: 'empty' };
    }
    say(cv, '');
    if (extend) { extend(cfg); }
    var ch;
    try {
      ch = make(cv, cfg);
    } catch (e) {
      log('wavego: the chart ' + c.id + ' could not be drawn: ' + (e && e.message ? e.message : e));
      say(cv, FAILED);
      return { state: 'failed' };
    }
    if (!ch) { return { state: 'none' }; }
    var a = ch.chartArea, box = cv.parentNode;
    if (a && box && box.offsetWidth > 0 && (a.right - a.left <= 0 || a.bottom - a.top <= 0)) {
      log('wavego: the chart ' + c.id + ' could not be drawn: its labels and legend leave no room for the chart');
      if (ch.destroy) { ch.destroy(); }
      say(cv, FAILED);
      return { state: 'failed' };
    }
    return { state: 'drawn', chart: ch };
  }

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { config: config, linkAt: linkAt, legendLink: legendLink, formatter: formatter, secs: secs, short: short,
      axis: axis, pickTop: pickTop, clip: clip, drawOne: drawOne, FAILED: FAILED };
  }
  if (typeof document === 'undefined') { return; }

  var drawn = [];

  function getJSON(url) {
    if (window.wavego && window.wavego.getJSON) { return window.wavego.getJSON(url); }
    return fetch(url, { cache: 'no-store' }).then(function (r) { return r.json(); });
  }

  function makeChart(canvas, cfg) {
    if (window.wavego && window.wavego.chart) { return window.wavego.chart(canvas, cfg); }
    if (typeof Chart === 'undefined') { return null; }
    return new Chart(canvas, cfg);
  }

  function draw(d) {
    drawn.forEach(function (ch) { if (ch && ch.destroy) { ch.destroy(); } });
    drawn = [];
    var byId = {};
    (d.charts || []).forEach(function (c) { byId[c.id] = c; });
    var shared = window.wavego && window.wavego.fmt;
    var log = function (m) { if (window.console && console.error) { console.error(m); } };
    document.querySelectorAll('canvas[data-ov-chart]').forEach(function (cv) {
      var id = cv.getAttribute('data-ov-chart'), c = byId[id];
      if (!c) {
        log('wavego: the chart ' + id + ' could not be drawn: /api/overview has no chart of that name');
        say(cv, FAILED);
        return;
      }
      var r = drawOne(cv, c, shared, makeChart, log, function (cfg) {
        cfg.options.onClick = function (ev, els) {
          if (els && els.length) {
            var to = linkAt(c, els[0].index);
            if (to) { window.location.assign(to); }
          }
        };
        cfg.options.onHover = function (ev, els) {
          var t = ev.native && ev.native.target;
          if (t) { t.style.cursor = els && els.length && linkAt(c, els[0].index) ? 'pointer' : ''; }
        };
      });
      var ch = r.chart;
      if (!ch) { return; }
      var legend = ch.options.plugins && ch.options.plugins.legend;
      if (legend) {
        var own = legend.onClick;
        legend.onClick = function (e, item, l) {
          var to = legendLink(c, item.datasetIndex);
          if (to) { window.location.assign(to); return; }
          if (own) { own.call(this, e, item, l); }
        };
      }
      drawn.push(ch);
    });
  }

  function load() {
    var api = document.body.getAttribute('data-api') || ('/api/overview' + window.location.search);
    if (api.indexOf('/api/overview') !== 0) { api = '/api/overview' + window.location.search; }
    return getJSON(api).then(draw).catch(function () { /* the server may be restarting; the next refresh draws again */ });
  }

  // The filter box sends only what is set, so the address stays short and the same view has one address.
  function box() {
    document.querySelectorAll('form.ov-filter, form.ov-dates').forEach(function (f) {
      if (f.getAttribute('data-ov-bound')) { return; }
      f.setAttribute('data-ov-bound', '1');
      f.addEventListener('submit', function (ev) {
        ev.preventDefault();
        var p = new URLSearchParams();
        Array.prototype.forEach.call(f.elements, function (el) {
          if (el.name && el.value && el.value.trim() !== '') { p.set(el.name, el.value.trim()); }
        });
        if (p.has('from') || p.has('to')) { p.delete('range'); }
        var qs = p.toString();
        window.location.assign('/overview' + (qs ? '?' + qs : ''));
      });
    });
  }

  // VIEW keeps, per chart, the reader's choice of its Table view; the chart is the default.
  var VIEW = 'wavego.overview.view.';
  function ui() { return (window.wavego && window.wavego.ui) || null; }

  // views turns each chart's "Chart | Table" into a working control: the table, a details under the chart
  // without the script, takes the chart's room instead. A table the address opened (its page) starts open.
  function views() {
    var u = ui();
    document.querySelectorAll('[data-ov-view]').forEach(function (g) {
      if (g.getAttribute('data-ov-bound')) { return; }
      var id = g.getAttribute('data-ov-view');
      var card = document.getElementById('chart-' + id), det = document.getElementById('table-' + id);
      if (!card || !det) { return; }
      g.setAttribute('data-ov-bound', '1');
      var buttons = g.querySelectorAll('button');
      function show(v) {
        var t = v === 'table';
        card.classList.toggle('ov-as-table', t);
        det.open = t;
        Array.prototype.forEach.call(buttons, function (b) { b.setAttribute('aria-pressed', b.getAttribute('data-value') === v ? 'true' : 'false'); });
      }
      var kept = u && u.remember ? u.remember(VIEW + id) : null;
      show(det.open || kept === 'table' ? 'table' : 'chart');
      card.classList.add('ov-js');
      g.hidden = false;
      function pick(v) {
        show(v);
        if (u && u.remember) { u.remember(VIEW + id, v === 'table' ? 'table' : null); }
      }
      if (u && u.seg) { u.seg(g, pick); return; }
      Array.prototype.forEach.call(buttons, function (b) {
        b.addEventListener('click', function () { pick(b.getAttribute('data-value')); });
      });
    });
  }

  // segs makes "Top 5 | 10 | 25" rewrite the address through wavego.ui.setQuery and lets the arrow keys move
  // through it and the rank control; without the script both are plain links.
  function segs() {
    var u = ui();
    if (!u || !u.seg) { return; }
    document.querySelectorAll('nav.ov-top[data-param], nav.ov-by').forEach(function (n) {
      if (n.getAttribute('data-ov-bound')) { return; }
      n.setAttribute('data-ov-bound', '1');
      var param = n.getAttribute('data-param');
      if (param && u.setQuery) {
        u.seg(n, function (v) { pickTop(u, param, v); });
      } else {
        u.seg(n);
      }
    });
  }

  function start() {
    box();
    views();
    segs();
    load();
  }

  start();
  if (window.wavego && window.wavego.onRefresh) {
    window.wavego.onRefresh(function () { box(); views(); segs(); load(); });
  }
})();
