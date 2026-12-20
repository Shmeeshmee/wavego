// wavego Overview: the filter bar (v2.2 SPEC §2). Each term of q is a chip in one field; typing suggests the
// keys, then after "key:" that key's values from the facets with their counts. Enter or a click adds the
// chip, Backspace on an empty field removes the last one, a click on a chip leaves its runs out and a second
// click removes it, the × removes it at once. Free words are "text" chips; a term the server could not apply
// is a red chip with the server's message as its title. Range, Custom dates, Steps, Views and "?" sit in the
// same row. Every change goes through wavego.ui.setQuery, so the address stays the one source of truth.
// Without this script the plain field and links under the bar do the same.
(function () {
  'use strict';

  // KEYS are the keys the suggestions offer, in the order of SPEC §2.
  var KEYS = ['project', 'model', 'effort', 'status', 'kind', 'type', 'pkg', 'class', 'pr', 'outcome'];
  // ALLOWED are the values of the closed keys (filterq), offered when the facets have none.
  var ALLOWED = {
    status: ['finished', 'stopped', 'interrupted', 'cancelled', 'running'],
    kind: ['plan', 'land', 'integration'],
    class: ['bare', 'stack', 'svc'],
    pr: ['merged', 'open', 'none'],
    outcome: ['resumed', 'pressure', 'uncapped', 'ratelimited']
  };
  var MAX_VALUES = 20;

  // split cuts a query into terms at spaces outside double quotes, as filterq does.
  function split(q) {
    var out = [];
    var b = '';
    var inQ = false, esc = false, any = false;
    String(q || '').split('').forEach(function (r) {
      if (esc) { esc = false; }
      else if (inQ && r === '\\') { esc = true; }
      else if (r === '"') { inQ = !inQ; }
      else if (!inQ && /\s/.test(r)) {
        if (any) { out.push(b); b = ''; any = false; }
        return;
      }
      b += r;
      any = true;
    });
    if (any) { out.push(b); }
    return out;
  }

  // unquote removes double quotes and their escapes, cutting at commas outside quotes when commas is set.
  function unquote(s, commas) {
    var out = [];
    var b = '';
    var inQ = false, esc = false;
    s.split('').forEach(function (r) {
      if (esc) { b += r; esc = false; }
      else if (inQ && r === '\\') { esc = true; }
      else if (r === '"') { inQ = !inQ; }
      else if (commas && !inQ && r === ',') { out.push(b); b = ''; }
      else { b += r; }
    });
    out.push(b);
    return out;
  }

  // read makes a term of a raw term: { raw, neg, key ('' for free text), values }.
  function read(raw) {
    var t = { raw: raw, neg: false, key: '', values: [] };
    var s = raw;
    if (s.charAt(0) === '-') { t.neg = true; s = s.slice(1); }
    var m = s.search(/[:"]/);
    if (m > 0 && s.charAt(m) === ':') {
      t.key = s.slice(0, m).toLowerCase();
      t.values = unquote(s.slice(m + 1), true);
      return t;
    }
    t.values = unquote(s, false);
    return t;
  }

  // quote writes a value so that the server reads it back whole; text also needs quotes for ":" or a leading "-".
  function quote(v, text) {
    v = String(v);
    var plain = v !== '' && !/[\s,"\\]/.test(v);
    if (text) { plain = plain && v.indexOf(':') < 0 && v.charAt(0) !== '-'; }
    if (plain) { return v; }
    return '"' + v.replace(/\\/g, '\\\\').replace(/"/g, '\\"') + '"';
  }

  // label is what a chip says: "project: example-app", "not status: stopped", "text: word".
  function label(raw) {
    var t = read(raw);
    if (!t.key) { return (t.neg ? 'not ' : '') + 'text: ' + t.values.join(''); }
    return (t.neg ? 'not ' : '') + t.key + ': ' + t.values.join(', ');
  }

  // suggest gives what the field offers for the text typed: keys while no colon is typed, then the key's values
  // from the facets (or the closed values) that hold what follows the colon. Each is { kind, label, count, text }:
  // a key's text is "key:" to go on typing, a value's text is the whole term.
  function suggest(text, facets) {
    var s = String(text || '').replace(/^\s+/, '');
    var neg = s.charAt(0) === '-';
    var body = neg ? s.slice(1) : s;
    var sign = neg ? '-' : '';
    var c = body.indexOf(':');
    if (c > 0) {
      var key = body.slice(0, c).toLowerCase();
      if (KEYS.indexOf(key) < 0) { return []; }
      var typed = body.slice(c + 1).replace(/^"/, '').toLowerCase();
      var vals = facets && facets[key] && facets[key].length ? facets[key] :
        (ALLOWED[key] || []).map(function (v) { return { value: v, count: null }; });
      return vals.filter(function (v) { return String(v.value).toLowerCase().indexOf(typed) >= 0; })
        .slice(0, MAX_VALUES)
        .map(function (v) {
          return { kind: 'value', label: String(v.value), count: v.count === undefined ? null : v.count, text: sign + key + ':' + quote(v.value, false) };
        });
    }
    if (/\s/.test(body)) { return []; }
    var lw = body.toLowerCase();
    return KEYS.filter(function (k) { return k.indexOf(lw) === 0; })
      .map(function (k) { return { kind: 'key', label: k, count: null, text: sign + k + ':' }; });
  }

  // addTerms gives terms with the terms of text added; a term already there, or a key without a value, is not.
  function addTerms(terms, text) {
    var out = terms.slice();
    split(text).forEach(function (raw) {
      if (raw === '-' || /^-?[^:"]+:$/.test(raw) || out.indexOf(raw) >= 0) { return; }
      out.push(raw);
    });
    return out;
  }

  // flip is a click on a chip: a key term is negated, a negated term or free text is removed.
  function flip(terms, i) {
    var out = terms.slice();
    var t = read(out[i]);
    if (t.key && !t.neg) { out[i] = '-' + out[i]; } else { out.splice(i, 1); }
    return out;
  }

  function removeAt(terms, i) {
    var out = terms.slice();
    out.splice(i, 1);
    return out;
  }

  var api = { KEYS: KEYS, split: split, read: read, quote: quote, label: label, suggest: suggest, addTerms: addTerms, flip: flip, removeAt: removeAt };
  if (typeof module !== 'undefined' && module.exports) { module.exports = api; }
  if (typeof document === 'undefined') { return; }

  function json(doc, id, dflt) {
    var el = doc.getElementById(id);
    if (!el) { return dflt; }
    try { return JSON.parse(el.textContent || 'null') || dflt; } catch (e) { return dflt; }
  }

  function each(root, sel, fn) { Array.prototype.forEach.call(root.querySelectorAll(sel), fn); }

  function button(doc, cls, text, aria) {
    var b = doc.createElement('button');
    b.type = 'button';
    b.setAttribute('type', 'button');
    b.className = cls;
    b.setAttribute('class', cls);
    b.textContent = text;
    b.setAttribute('aria-label', aria);
    return b;
  }

  // init wires the bar of doc. It is safe to call again after a refresh (wavego.onRefresh): the mark of a wired
  // bar sits on its chips' part, inside the section, so a refresh that put back the server's html for the bar
  // (the section kept, its inside replaced; or the section replaced whole) is wired again, and a bar the
  // refresh left alone is not wired twice. The no-script controls (.nojs) are hidden by style.css whenever the
  // script runs, never by this script.
  function init(doc) {
    var bar = doc.getElementById('ov-bar');
    var ui = window.wavego && window.wavego.ui;
    var bound = bar && (bar.querySelector('.ov-chips') || bar);
    if (!bar || !ui || bound.getAttribute('data-fb-bound')) { return; }
    bound.setAttribute('data-fb-bound', '1');
    bar.classList.add('ov-live');
    each(bar, '.ov-js', function (el) { el.hidden = false; });
    // what lives on the document across refreshes: the one outside-click listener, the field being typed in
    var st = doc.__fb;
    if (!st) {
      st = doc.__fb = { close: null, inside: null, input: null, focused: false };
      doc.addEventListener('click', function (e) {
        if (st.close && !(st.inside && st.inside.contains(e.target))) { st.close(); }
      });
    }

    function go(params) { params.page = null; return ui.setQuery(params); }

    // ---- the chips
    var field = doc.getElementById('ov-chipfield');
    var input = doc.getElementById('ov-chip-input');
    var list = doc.getElementById('ov-suggest');
    var facets = json(doc, 'ov-facets', {});
    var problems = json(doc, 'ov-problems', []);
    var terms = split(field ? field.getAttribute('data-q') : '');
    var shown = [];
    var active = -1;

    function problemOf(raw) {
      for (var i = 0; i < problems.length; i++) { if (problems[i] && problems[i].Term === raw) { return problems[i]; } }
      return null;
    }

    function render() {
      each(field, '.chip', function (c) { field.removeChild(c); });
      terms.forEach(function (raw, i) {
        var t = read(raw);
        var text = label(raw);
        var bad = problemOf(raw);
        var chip = doc.createElement('span');
        var cls = 'chip' + (bad ? ' chip-bad' : (t.neg ? ' chip-neg' : ''));
        chip.className = cls;
        chip.setAttribute('class', cls);
        chip.setAttribute('data-i', String(i));
        if (bad) { chip.setAttribute('title', bad.Message); }
        var leave = t.key && !t.neg;
        chip.appendChild(button(doc, 'ov-chip-flip', text, (leave ? 'leave out ' : 'remove ') + text));
        chip.appendChild(button(doc, 'ov-chip-x', '×', 'remove ' + text));
        field.insertBefore(chip, input);
      });
    }

    function commit(next) {
      terms = next;
      render();
      go({ q: terms.join(' ') || null });
    }

    function close() {
      shown = [];
      active = -1;
      list.hidden = true;
      input.setAttribute('aria-expanded', 'false');
      input.removeAttribute('aria-activedescendant');
    }

    function mark() {
      each(list, 'li', function (li, i) { li.setAttribute('aria-selected', i === active ? 'true' : 'false'); });
      if (active >= 0) { input.setAttribute('aria-activedescendant', 'ov-sug-' + active); } else { input.removeAttribute('aria-activedescendant'); }
    }

    function open() {
      shown = suggest(input.value, facets);
      active = -1;
      while (list.firstChild) { list.removeChild(list.firstChild); }
      if (!shown.length) { close(); return; }
      shown.forEach(function (s, i) {
        var li = doc.createElement('li');
        li.setAttribute('role', 'option');
        li.setAttribute('id', 'ov-sug-' + i);
        li.id = 'ov-sug-' + i;
        li.setAttribute('data-i', String(i));
        li.setAttribute('aria-selected', 'false');
        var name = doc.createElement('span');
        name.textContent = s.kind === 'key' ? s.label + ':' : s.label;
        li.appendChild(name);
        if (s.kind === 'key') {
          var k = doc.createElement('span');
          k.setAttribute('class', 'ov-sug-key');
          k.className = 'ov-sug-key';
          k.textContent = 'key';
          li.appendChild(k);
        }
        if (s.count !== null && s.count !== undefined) {
          var n = doc.createElement('span');
          n.setAttribute('class', 'facet-count');
          n.className = 'facet-count';
          n.textContent = String(s.count);
          li.appendChild(n);
        }
        list.appendChild(li);
      });
      list.hidden = false;
      input.setAttribute('aria-expanded', 'true');
    }

    function apply(s) {
      if (s.kind === 'key') {
        input.value = s.text;
        input.focus();
        open();
        return;
      }
      input.value = '';
      close();
      commit(addTerms(terms, s.text));
    }

    if (field && input && list) {
      render();
      // a refresh that replaced the field keeps what was typed in it, and the focus when it was there
      var was = st.input, typing = st.focused;
      st.input = input;
      st.focused = false;
      st.inside = field.parentNode;
      st.close = function () { if (!list.hidden) { close(); } };
      if (was && was !== input && was.value) { input.value = was.value; }
      input.addEventListener('focus', function () { if (st.input === input) { st.focused = true; } });
      input.addEventListener('blur', function () {
        // a blur because a refresh took the field away keeps the mark; a real one clears it
        setTimeout(function () { if (st.input === input && doc.body.contains(input)) { st.focused = false; } }, 0);
      });
      input.addEventListener('input', open);
      input.addEventListener('focus', open);
      input.addEventListener('keydown', function (e) {
        if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
          if (list.hidden) { open(); }
          if (!shown.length) { return; }
          e.preventDefault();
          active = e.key === 'ArrowDown' ? (active + 1) % shown.length : (active <= 0 ? shown.length - 1 : active - 1);
          mark();
        } else if (e.key === 'Enter') {
          e.preventDefault();
          if (active >= 0 && shown[active]) { apply(shown[active]); return; }
          var text = input.value.trim();
          if (!text) { return; }
          var next = addTerms(terms, text);
          if (next.length === terms.length) { open(); return; }
          input.value = '';
          close();
          commit(next);
        } else if (e.key === 'Escape' || e.key === 'Esc') {
          if (!list.hidden) { e.preventDefault(); close(); }
        } else if (e.key === 'Backspace' && input.value === '' && terms.length) {
          e.preventDefault();
          commit(removeAt(terms, terms.length - 1));
        }
      });
      list.addEventListener('mousedown', function (e) { e.preventDefault(); }); // keep the focus in the field
      list.addEventListener('click', function (e) {
        var li = e.target && e.target.closest ? e.target.closest('li') : null;
        if (!li) { return; }
        var s = shown[Number(li.getAttribute('data-i'))];
        if (s) { apply(s); }
      });
      field.addEventListener('click', function (e) {
        var b = e.target && e.target.closest ? e.target.closest('button') : null;
        var chip = b && b.closest('.chip');
        if (!chip) {
          if (e.target === field) { input.focus(); }
          return;
        }
        var i = Number(chip.getAttribute('data-i'));
        commit(b.classList.contains('ov-chip-x') ? removeAt(terms, i) : flip(terms, i));
      });
      var now = doc.activeElement;
      if (typing && was && was !== input && (!now || now === doc.body || !doc.body.contains(now))) { input.focus(); }
    }

    // ---- range, custom dates, steps
    var range = doc.getElementById('ov-range');
    if (range) {
      ui.seg(range, function (v) {
        if (v === 'custom') { return; } // the popover opens
        go({ range: v, from: null, to: null, bucket: null });
      });
    }
    var customBtn = doc.getElementById('ov-custom-btn');
    var custom = doc.getElementById('ov-custom');
    if (customBtn && custom) {
      ui.popover(customBtn, custom);
      var dates = custom.querySelector('form');
      if (dates) {
        dates.addEventListener('submit', function (e) {
          if (e.defaultPrevented) { return; } // overview.js went to the address already
          e.preventDefault();
          var from = dates.querySelector('#ov-from'), to = dates.querySelector('#ov-to');
          go({ from: from ? from.value : null, to: to ? to.value : null, range: null });
        });
      }
    }
    var steps = doc.getElementById('ov-bucket');
    if (steps) {
      steps.addEventListener('change', function () {
        go({ bucket: steps.value === 'auto' ? null : steps.value });
      });
    }

    // ---- views and help: popovers; views.js posts the saves and removals
    var pairs = [['ov-views-btn', 'ov-views'], ['ov-help-btn', 'ov-filter-help']];
    pairs.forEach(function (p) {
      var b = doc.getElementById(p[0]), panel = doc.getElementById(p[1]);
      if (b && panel) { ui.popover(b, panel); }
    });
  }

  api.init = init;
  window.wavego = window.wavego || {};
  window.wavego.filterbar = api;
  init(document);
  if (window.wavego.onRefresh) { window.wavego.onRefresh(function () { init(document); }); }
}());
