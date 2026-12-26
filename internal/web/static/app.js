// wavego page: the shared script object `wavego` (token, JSON helpers, project colours, themed charts, number
// formats, refresh hooks); it draws the charts from the page's /api/ JSON and refreshes in every state: every
// data-poll-live milliseconds while something runs (the page says data-live="1", 3 seconds by default), every
// data-poll-idle milliseconds otherwise (15 seconds by default).
(function () {
  'use strict';

  // A page's main element holds sections, each with a stable id. A refresh replaces only the sections whose
  // html the server changed since it last sent them (served, by id), restores the open state of every details
  // element in a replaced section (by id, else by its place in the section), and leaves the others alone, so
  // what the reader opened stays open. A page whose sections changed in number or order is replaced whole.

  // sections returns main's children by id and their order; null when a child has no id.
  function sections(main) {
    var byId = {}, order = [];
    for (var i = 0; i < main.children.length; i++) {
      var c = main.children[i];
      if (!c.id) { return null; }
      byId[c.id] = c;
      order.push(c.id);
    }
    return { byId: byId, order: order };
  }

  // openState is the open state of every details element under root, by id or else by place.
  function openState(root) {
    var open = {};
    Array.prototype.forEach.call(root.querySelectorAll('details'), function (d, i) { open[d.id || ('#' + i)] = d.open; });
    return open;
  }

  function restoreOpen(root, open) {
    Array.prototype.forEach.call(root.querySelectorAll('details'), function (d, i) {
      var k = d.id || ('#' + i);
      if (Object.prototype.hasOwnProperty.call(open, k)) { d.open = open[k]; }
    });
  }

  // remember records the html the server sent for each section of main.
  function remember(main, served) {
    var s = sections(main);
    if (!s) { return; }
    s.order.forEach(function (id) { served[id] = steady(s.byId[id].innerHTML); });
  }

  // filled is the html of the sections a script filled (the containers panel) that the server sends empty: a
  // whole swap puts it back, so the section does not blink empty until its script fills it again. Their served
  // html stays empty, so the next refresh leaves them alone too.
  function filled(a, b) {
    var keep = {};
    if (!a || !b) { return keep; }
    b.order.forEach(function (id) {
      var el = a.byId[id];
      if (el && b.byId[id].innerHTML.trim() === '' && el.innerHTML.trim() !== '') { keep[id] = el.innerHTML; }
    });
    return keep;
  }

  // swapParts brings cur (the page's main) up to fresh (main of the page just fetched) and returns the ids of
  // the sections it replaced, ['*'] when it replaced everything.
  function swapParts(cur, fresh, served) {
    var a = sections(cur), b = sections(fresh);
    if (!a || !b || a.order.join('\n') !== b.order.join('\n')) {
      var open = openState(cur), keep = filled(a, b);
      cur.innerHTML = fresh.innerHTML;
      restoreOpen(cur, open);
      Object.keys(served).forEach(function (k) { delete served[k]; });
      remember(cur, served);
      var now = sections(cur);
      Object.keys(keep).forEach(function (id) { if (now && now.byId[id]) { now.byId[id].innerHTML = keep[id]; } });
      return ['*'];
    }
    var changed = [];
    b.order.forEach(function (id) {
      var html = b.byId[id].innerHTML;
      if (served[id] === steady(html)) { return; }
      var el = a.byId[id], open = openState(el);
      el.innerHTML = html;
      restoreOpen(el, open);
      served[id] = steady(html);
      changed.push(id);
    });
    return changed;
  }

  // ---- the shared script object, wavego ----

  // PALETTE is the twelve project colours of palette.go, in the same order (a test keeps them equal).
  var PALETTE = ['#f472b6', '#ff7f2a', '#e9f56b', '#a3e635', '#b5e3a1', '#2dd4bf',
    '#22d3ee', '#8b7cf6', '#c084fc', '#e879f9', '#d6b88a', '#fca5a5'];

  // utf8 is the UTF-8 bytes of s.
  function utf8(s) {
    if (typeof TextEncoder !== 'undefined') { return new TextEncoder().encode(s); }
    var e = unescape(encodeURIComponent(s)), b = [];
    for (var i = 0; i < e.length; i++) { b.push(e.charCodeAt(i)); }
    return b;
  }

  // assigned is the colours the server gave its projects (ProjectColors), by name, from the page's
  // wavego-colors meta tag: no two projects share one.
  var assigned = {};

  // setColors reads the meta tag's JSON; what does not read leaves the hashed colours.
  function setColors(json) {
    var m = null;
    try { m = JSON.parse(json || '{}'); } catch (e) { m = null; }
    assigned = m && typeof m === 'object' ? m : {};
  }

  // color is a project's colour: the assigned one, else (a project the server did not know) the 32-bit FNV-1a
  // hash of its name's UTF-8 bytes, mixed as mix32 does, modulo twelve, as in ProjectColor.
  function color(project) {
    var name = String(project == null ? '' : project);
    if (Object.prototype.hasOwnProperty.call(assigned, name)) { return assigned[name]; }
    var b = utf8(name), h = 0x811c9dc5;
    for (var i = 0; i < b.length; i++) {
      h ^= b[i];
      h = Math.imul(h, 0x01000193) >>> 0;
    }
    h ^= h >>> 16;
    h = Math.imul(h, 0x85ebca6b) >>> 0;
    h ^= h >>> 13;
    h = Math.imul(h, 0xc2b2ae35) >>> 0;
    h ^= h >>> 16;
    return PALETTE[(h >>> 0) % PALETTE.length];
  }

  // steady is a section's html without the words of its times, which change with the clock alone: a section is
  // not replaced for "3 min ago" becoming "4 min ago" (keepTimes changes the words in place).
  function steady(html) { return html.replace(/(<time class="ago"[^>]*>)[^<]*/g, '$1'); }

  // agoText is a time's words now, as agoAt of parts.go says them within a day; after that the date of its
  // exact time.
  function agoText(at, now, exact) {
    var min = Math.floor((now - at) / 60000);
    if (min < 1) { return 'just now'; }
    if (min < 60) { return min + ' min ago'; }
    if (min < 1440) { return Math.floor(min / 60) + ' h ago'; }
    return String(exact || '').slice(0, 10);
  }

  // keepTimes brings the words of the page's times up to now. A time already written as a date stays.
  function keepTimes(root, now) {
    Array.prototype.forEach.call(root.querySelectorAll('time.ago'), function (el) {
      var at = Date.parse(el.getAttribute('datetime')), was = el.textContent;
      if (isNaN(at) || !(was === 'just now' || / ago$/.test(was))) { return; }
      var text = agoText(at, now, el.getAttribute('title'));
      if (text && text !== was) { el.textContent = text; }
    });
  }

  function group3(digits) { return digits.replace(/\B(?=(\d{3})+(?!\d))/g, ','); }

  // fmt writes numbers for a person, each with its unit.
  var fmt = {
    // money is US dollars with cents: "$1,234.50".
    money: function (usd) {
      var n = Number(usd) || 0, s = Math.abs(n).toFixed(2).split('.');
      return (n < 0 ? '-' : '') + '$' + group3(s[0]) + '.' + s[1];
    },
    // bytes is a size in the units of the server's tables: "512 B", "1.5K", "6G".
    bytes: function (n) {
      n = Number(n) || 0;
      var units = [['T', 1099511627776], ['G', 1073741824], ['M', 1048576], ['K', 1024]];
      for (var i = 0; i < units.length; i++) {
        if (Math.abs(n) >= units[i][1]) { return (n / units[i][1]).toFixed(1).replace(/\.0$/, '') + units[i][0]; }
      }
      return Math.round(n) + ' B';
    },
    // duration is seconds as "4.2 s", "42 s", "3 min 05 s", "2 h 05 min" or "3 d 4 h".
    duration: function (secs) {
      var s = Math.max(0, Number(secs) || 0);
      if (s < 10) { return s.toFixed(1) + ' s'; }
      if (s < 60) { return Math.round(s) + ' s'; }
      var t = Math.round(s), pad = function (x) { return (x < 10 ? '0' : '') + x; };
      if (t < 3600) { return Math.floor(t / 60) + ' min ' + pad(t % 60) + ' s'; }
      if (t < 172800) { return Math.floor(t / 3600) + ' h ' + pad(Math.floor(t % 3600 / 60)) + ' min'; }
      return Math.floor(t / 86400) + ' d ' + Math.floor(t % 86400 / 3600) + ' h';
    },
    // count is a whole number with thousands separators: "12,345".
    count: function (n) {
      var r = Math.round(Number(n) || 0);
      return (r < 0 ? '-' : '') + group3(String(Math.abs(r)));
    }
  };

  // THEME is the stylesheet's colours, used when the page's variables cannot be read (outside a browser).
  var THEME = { fg: '#e8ecf4', muted: '#9aa6bb', line: '#253047', surface: '#121826', surface2: '#1a2233' };

  function theme() {
    if (typeof document === 'undefined' || typeof getComputedStyle === 'undefined') { return THEME; }
    var cs = getComputedStyle(document.documentElement), t = {};
    var names = { fg: '--fg', muted: '--muted', line: '--line', surface: '--surface', surface2: '--surface-2' };
    Object.keys(names).forEach(function (k) { t[k] = (cs.getPropertyValue(names[k]) || '').trim() || THEME[k]; });
    return t;
  }

  // rgba is #rrggbb (or #rgb) at alpha a; anything else comes back as it is.
  function rgba(c, a) {
    var m = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(String(c).trim());
    if (!m) { return c; }
    var h = m[1].length === 3 ? m[1].replace(/./g, '$&$&') : m[1];
    return 'rgba(' + parseInt(h.slice(0, 2), 16) + ',' + parseInt(h.slice(2, 4), 16) + ',' + parseInt(h.slice(4, 6), 16) + ',' + a + ')';
  }

  // gradient is a scriptable background: base from alpha top to alpha bottom, from the top of the chart area
  // to its bottom; a plain colour before the chart has an area.
  function gradient(base, top, bottom) {
    return function (ctx) {
      var ch = ctx && ctx.chart, area = ch && ch.chartArea;
      if (!area || !ch.ctx || !ch.ctx.createLinearGradient) { return rgba(base, top); }
      var g = ch.ctx.createLinearGradient(0, area.top, 0, area.bottom);
      g.addColorStop(0, rgba(base, top));
      g.addColorStop(1, rgba(base, bottom));
      return g;
    };
  }

  // legendClick hides or shows the series of the legend entry clicked, as the chart library does by default.
  function legendClick(e, item, legend) {
    var ch = legend.chart;
    if (item.datasetIndex !== undefined && item.datasetIndex !== null && typeof ch.isDatasetVisible === 'function') {
      if (ch.isDatasetVisible(item.datasetIndex)) { ch.hide(item.datasetIndex); } else { ch.show(item.datasetIndex); }
      item.hidden = !ch.isDatasetVisible(item.datasetIndex);
      return;
    }
    if (typeof ch.toggleDataVisibility === 'function') { ch.toggleDataVisibility(item.index); ch.update(); }
  }

  function reducedMotion() {
    return typeof window !== 'undefined' && typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  }

  // themed applies the theme, the colours and the gradient fills to a chart configuration and returns it. A
  // dataset's colour is its color, else its borderColor or backgroundColor when that is a plain colour, else the
  // palette by its place. Lines and areas fade from the series colour to nothing, bars fade slightly from top to
  // bottom; a dataset with flat: true keeps a plain fill.
  function themed(config) {
    var t = theme(), type = config.type;
    var data = config.data = config.data || {};
    var opts = config.options = config.options || {};
    (data.datasets || []).forEach(function (ds, i) {
      var kind = ds.type || type;
      if (kind === 'pie' || kind === 'doughnut' || kind === 'polarArea') {
        if (!ds.backgroundColor) { ds.backgroundColor = (data.labels || []).map(function (_, j) { return PALETTE[j % PALETTE.length]; }); }
        if (!ds.borderColor) { ds.borderColor = t.surface; }
        return;
      }
      var base = ds.color || (typeof ds.borderColor === 'string' && ds.borderColor) ||
        (typeof ds.backgroundColor === 'string' && ds.backgroundColor) || PALETTE[i % PALETTE.length];
      ds.borderColor = base;
      if (ds.flat) { ds.backgroundColor = base; return; }
      if (kind === 'line' || kind === 'radar') {
        ds.backgroundColor = gradient(base, 0.32, 0);
        if (ds.fill === undefined) { ds.fill = 'origin'; }
        if (ds.borderWidth === undefined) { ds.borderWidth = 2; }
        if (ds.pointRadius === undefined) { ds.pointRadius = 0; }
        if (ds.tension === undefined) { ds.tension = 0.25; }
      } else {
        ds.backgroundColor = gradient(base, 0.9, 0.55);
        if (ds.borderWidth === undefined) { ds.borderWidth = 0; }
        if (ds.borderRadius === undefined) { ds.borderRadius = 3; }
      }
    });
    if (opts.animation === undefined) { opts.animation = reducedMotion() ? false : { duration: 200 }; }
    if (opts.responsive === undefined) { opts.responsive = true; }
    if (opts.maintainAspectRatio === undefined) { opts.maintainAspectRatio = false; }
    opts.color = opts.color || t.muted;
    opts.borderColor = opts.borderColor || t.line;
    var plugins = opts.plugins = opts.plugins || {};
    var legend = plugins.legend = plugins.legend || {};
    if (!legend.onClick) { legend.onClick = legendClick; }
    // the legend sits at the top right of every chart, the same place in all of them
    if (!legend.position) { legend.position = 'top'; }
    if (!legend.align) { legend.align = 'end'; }
    legend.labels = Object.assign({ color: t.fg, usePointStyle: true, boxWidth: 8, boxHeight: 8 }, legend.labels || {});
    plugins.tooltip = Object.assign({ backgroundColor: t.surface2, titleColor: t.fg, bodyColor: t.fg, borderColor: t.line, borderWidth: 1 },
      plugins.tooltip || {});
    Object.keys(opts.scales || {}).forEach(function (k) {
      var sc = opts.scales[k];
      sc.grid = Object.assign({ color: t.line }, sc.grid || {});
      sc.border = Object.assign({ color: t.line }, sc.border || {});
      sc.ticks = Object.assign({ color: t.muted }, sc.ticks || {});
      if (sc.title) { sc.title = Object.assign({ color: t.muted }, sc.title); }
    });
    return config;
  }

  // chart draws config on canvas with the theme of the page and returns the chart; null without the library.
  function chart(canvas, config) {
    if (typeof Chart === 'undefined') { return null; }
    var t = theme();
    if (Chart.defaults) {
      Chart.defaults.color = t.muted;
      Chart.defaults.borderColor = t.line;
      if (Chart.defaults.font) { Chart.defaults.font.family = 'system-ui, -apple-system, "Segoe UI", sans-serif'; }
    }
    return new Chart(canvas, themed(config));
  }

  // answer reads a fetch answer as JSON and fails with the server's {"error": ...} sentence.
  function answer(r) {
    return r.text().then(function (text) {
      var d = null;
      try { d = text ? JSON.parse(text) : null; } catch (e) { d = null; }
      if (!r.ok) { throw new Error((d && d.error) || ('the server answered ' + r.status)); }
      return d;
    });
  }

  var refreshers = [];

  var wavego = {
    token: '',
    getJSON: function (url) {
      return fetch(url, { cache: 'no-store', headers: { Accept: 'application/json' } }).then(answer);
    },
    postJSON: function (url, body) {
      return fetch(url, {
        method: 'POST',
        cache: 'no-store',
        headers: { 'Content-Type': 'application/json', Accept: 'application/json', 'X-Wavego-Token': wavego.token },
        body: JSON.stringify(body)
      }).then(answer);
    },
    color: color,
    palette: PALETTE.slice(),
    // onRefresh registers fn(doc, data), called after each poll that brought a new page, with the fetched
    // document and the page's JSON.
    onRefresh: function (fn) { if (typeof fn === 'function') { refreshers.push(fn); } },
    chart: chart,
    fmt: fmt
  };

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { swapParts: swapParts, remember: remember, wavego: wavego, themed: themed, legendClick: legendClick,
      setColors: setColors, agoText: agoText, keepTimes: keepTimes };
  }
  if (typeof document === 'undefined') { return; }

  window.wavego = wavego;
  var meta = document.querySelector('meta[name="wavego-token"]');
  wavego.token = meta ? meta.getAttribute('content') || '' : '';

  function readColors(doc) {
    var m = doc.querySelector('meta[name="wavego-colors"]');
    if (m) { setColors(m.getAttribute('content')); }
  }
  readColors(document);

  var body = document.body;
  var served = {};
  // on a phone the navigation scrolls sideways: the tab of this page is brought into view
  var here = document.querySelector('nav.top [aria-current]'), top = here && here.closest('nav.top');
  if (top && here.offsetLeft + here.offsetWidth > top.clientWidth) { top.scrollLeft = here.offsetLeft - top.clientWidth / 2; }

  if (document.getElementById('main')) { remember(document.getElementById('main'), served); }
  var api = body.getAttribute('data-api');
  var FAST = 3000, SLOW = 15000;
  FAST = Number(body.getAttribute('data-poll-live')) || FAST;
  SLOW = Number(body.getAttribute('data-poll-idle')) || SLOW;
  var live = body.getAttribute('data-live') === '1';
  var charts = [];
  var last = '';
  var GiB = 1024 * 1024 * 1024;

  function bars(labels, sets, opts) {
    return {
      type: 'bar',
      data: { labels: labels, datasets: sets },
      options: Object.assign({ animation: false, responsive: true, maintainAspectRatio: false }, opts || {})
    };
  }

  var builders = {
    tools: function (d) {
      var t = d.tools || [];
      return bars(t.map(function (r, i) { return (i + 1) + ' ' + r.name; }), [
        { label: 'tool call', data: t.map(function (r) { return [r.start_s, r.start_s + r.duration_ms / 1000]; }) }
      ], { indexAxis: 'y', scales: { x: { title: { display: true, text: 'seconds from the first call' } } } });
    },
    mem_curve: function (d) {
      var m = d.memory || [];
      return {
        type: 'line',
        data: { labels: m.map(function (p) { return p.t.toFixed(0); }),
          datasets: [{ label: 'GiB', data: m.map(function (p) { return p.bytes / GiB; }), pointRadius: 0 }] },
        options: { animation: false, maintainAspectRatio: false, scales: { x: { title: { display: true, text: 'seconds' } } } }
      };
    }
  };

  function draw(d) {
    charts.forEach(function (c) { c.destroy(); });
    charts = [];
    if (typeof Chart === 'undefined') { return; }
    document.querySelectorAll('canvas[data-chart]').forEach(function (cv) {
      var b = builders[cv.getAttribute('data-chart')];
      if (b) { charts.push(chart(cv, b(d))); }
    });
  }

  function swap(html, text) {
    var doc = new DOMParser().parseFromString(html, 'text/html');
    var fresh = doc.getElementById('main');
    if (!fresh) { return; }
    readColors(doc);
    var y = window.scrollY;
    var changed = swapParts(document.getElementById('main'), fresh, served);
    if (changed.length > 0) { window.scrollTo(0, y); }
    live = doc.body.getAttribute('data-live') === '1';
    body.setAttribute('data-live', live ? '1' : '');
    var mark = document.getElementById('live-mark');
    if (mark) { mark.hidden = !live; }
    var data = JSON.parse(text);
    draw(data);
    refreshers.forEach(function (fn) {
      try { fn(doc, data); } catch (e) { if (typeof console !== 'undefined') { console.error(e); } }
    });
  }

  function load(first) {
    return fetch(api, { cache: 'no-store' }).then(function (r) { return r.text(); }).then(function (text) {
      if (text === last) { return; }
      var was = last;
      last = text;
      if (first || was === '') { draw(JSON.parse(text)); return; }
      return fetch(location.href, { cache: 'no-store' }).then(function (r) { return r.text(); }).then(function (html) { swap(html, text); });
    }).catch(function () { /* the server may be restarting; try again on the next tick */ });
  }

  // The next poll is planned after each answer, so a page that becomes live (or idle) changes its rate.
  function tick() {
    keepTimes(document, Date.now());
    setTimeout(function () { load(false).then(tick, tick); }, live ? FAST : SLOW);
  }

  if (api) {
    load(true).then(tick, tick);
  }
})();
