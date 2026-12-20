// wavego page: wavego.ui, the four small parts every control of the pages shares. The page works without
// them: each control they drive is a link or a form underneath, and they only make it quicker to use.
//
//   popover(button, panel)  opens and closes a panel by a button; Escape and a click outside close it; focus
//                           moves into the panel when it opens and back to the button when Escape closes it.
//                           One Escape and one outside-click listener per document serve every popover, so
//                           wiring a page again after a refresh adds none; a panel that left the document
//                           is dropped from them
//   seg(container, onPick)  a segmented control from buttons or links (one marked with aria-current or
//                           aria-pressed); the arrow keys, Home and End move between them
//   remember(key, value?)   reads (one argument) or writes (two; null removes) a string in localStorage, and
//                           never throws: a storage that refuses reads as nothing
//   setQuery(params)        rewrites the address with these parameters and loads it: the one way a control
//                           changes the view, so the address stays the one source of truth
(function () {
  'use strict';

  var FOCUSABLE = 'input, select, textarea, button, a[href], [tabindex]';

  function docOf(el) { return el.ownerDocument || (typeof document !== 'undefined' ? document : null); }

  // attached tells whether el is still in doc. A document that cannot tell (a test's small fake) keeps it.
  function attached(doc, el) {
    if (typeof el.isConnected === 'boolean') { return el.isConnected; }
    for (var x = el; x; x = x.parentNode) { if (x === doc) { return true; } }
    return !(doc.body && typeof doc.body.contains === 'function');
  }

  // pops returns doc's list of popovers, adding the document's one Escape and one outside-click listener the
  // first time. Each event first drops the popovers whose panel left the document, so a replaced panel is
  // released, then closes the open ones it concerns.
  function pops(doc) {
    var list = doc.__wavegoPops;
    if (list) { return list; }
    list = doc.__wavegoPops = [];
    function each(fn) {
      prune(doc);
      doc.__wavegoPops.slice().forEach(fn);
    }
    doc.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape' && e.key !== 'Esc') { return; }
      each(function (p) { if (p.isOpen()) { e.preventDefault(); p.close(true); } });
    });
    doc.addEventListener('click', function (e) {
      each(function (p) {
        if (p.isOpen() && !p.panel.contains(e.target) && !p.button.contains(e.target)) { p.close(false); }
      });
    });
    return list;
  }

  // prune drops from doc's popovers those whose panel or button left the document.
  function prune(doc) {
    var list = doc.__wavegoPops || [];
    doc.__wavegoPops = list.filter(function (p) { return attached(doc, p.panel) && attached(doc, p.button); });
  }

  // popover wires button to panel and returns { open, close, toggle, isOpen }.
  function popover(button, panel) {
    var doc = docOf(button);
    var shown = false;
    if (panel.id) { button.setAttribute('aria-controls', panel.id); }
    button.setAttribute('aria-expanded', 'false');
    panel.hidden = true;

    function open() {
      if (shown) { return; }
      shown = true;
      panel.hidden = false;
      button.setAttribute('aria-expanded', 'true');
      var first = panel.querySelector(FOCUSABLE);
      if (!first) {
        if (!panel.hasAttribute('tabindex')) { panel.setAttribute('tabindex', '-1'); }
        first = panel;
      }
      first.focus();
    }
    function close(back) {
      if (!shown) { return; }
      shown = false;
      panel.hidden = true;
      button.setAttribute('aria-expanded', 'false');
      if (back) { button.focus(); }
    }
    function toggle() { if (shown) { close(true); } else { open(); } }

    button.addEventListener('click', function (e) { e.preventDefault(); toggle(); });
    pops(doc);
    prune(doc);
    doc.__wavegoPops.push({ button: button, panel: panel, close: close, isOpen: function () { return shown; } });
    return { open: open, close: function () { close(true); }, toggle: toggle, isOpen: function () { return shown; } };
  }

  function isCurrent(el) {
    var c = el.getAttribute('aria-current');
    return (c && c !== 'false') || el.getAttribute('aria-pressed') === 'true';
  }

  // seg makes container's buttons and links one tab stop (the current one) that the arrow keys move through.
  // With onPick, a click calls onPick(value, item) instead of following a link, value being the item's
  // data-value, else its text; buttons are marked pressed. Without it, links are followed as they are.
  function seg(container, onPick) {
    var items = Array.prototype.slice.call(container.querySelectorAll('button, a'));
    if (!items.length) { return null; }
    if (!container.getAttribute('role')) { container.setAttribute('role', 'group'); }
    var cur = 0;
    items.forEach(function (it, i) { if (isCurrent(it)) { cur = i; } });
    function stop(i) { items.forEach(function (it, j) { it.setAttribute('tabindex', i === j ? '0' : '-1'); }); }
    stop(cur);

    function move(i) {
      cur = (i + items.length) % items.length;
      stop(cur);
      items[cur].focus();
    }
    container.addEventListener('keydown', function (e) {
      var i = items.indexOf(e.target);
      if (i < 0) { return; }
      var to = null;
      if (e.key === 'ArrowRight' || e.key === 'ArrowDown') { to = i + 1; }
      else if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') { to = i - 1; }
      else if (e.key === 'Home') { to = 0; }
      else if (e.key === 'End') { to = items.length - 1; }
      if (to === null) { return; }
      e.preventDefault();
      move(to);
    });
    items.forEach(function (it, i) {
      it.addEventListener('click', function (e) {
        if (typeof onPick !== 'function') { return; }
        e.preventDefault();
        cur = i;
        stop(i);
        items.forEach(function (o) { if (o.tagName === 'BUTTON' || o.tagName === 'button') { o.setAttribute('aria-pressed', o === it ? 'true' : 'false'); } });
        onPick(it.getAttribute('data-value') || (it.textContent || '').trim(), it);
      });
    });
    return { items: items, move: move, current: function () { return items[cur]; } };
  }

  function storage() {
    var g = typeof window !== 'undefined' ? window : (typeof globalThis !== 'undefined' ? globalThis : {});
    return g.localStorage;
  }

  // remember reads the string under key, or null; with a value it writes it, and null or undefined removes it.
  function remember(key, value) {
    try {
      var s = storage();
      if (!s) { return arguments.length > 1 ? value : null; }
      if (arguments.length < 2) { return s.getItem(key); }
      if (value === null || value === undefined) { s.removeItem(key); return null; }
      s.setItem(key, String(value));
      return String(value);
    } catch (e) {
      return arguments.length > 1 ? value : null;
    }
  }

  function here() {
    var g = typeof window !== 'undefined' ? window : globalThis;
    return g.location;
  }

  // setQuery sets each parameter of params on the current address (a list sets the key once per value; null,
  // undefined or '' removes it), keeps the others, loads the address and returns it.
  function setQuery(params) {
    var loc = here();
    var u = new URL(loc.href);
    Object.keys(params || {}).forEach(function (k) {
      var v = params[k];
      if (Array.isArray(v)) {
        u.searchParams.delete(k);
        v.forEach(function (x) { if (x !== null && x !== undefined && x !== '') { u.searchParams.append(k, String(x)); } });
      } else if (v !== null && v !== undefined && v !== '') {
        u.searchParams.set(k, String(v)); // in its place when the address has it already
      } else {
        u.searchParams.delete(k);
      }
    });
    var addr = u.pathname + u.search + u.hash;
    if (typeof loc.assign === 'function') { loc.assign(addr); } else { loc.href = addr; }
    return addr;
  }

  var ui = { popover: popover, seg: seg, remember: remember, setQuery: setQuery };
  if (typeof module !== 'undefined' && module.exports) { module.exports = ui; }
  if (typeof window !== 'undefined') {
    window.wavego = window.wavego || {};
    window.wavego.ui = ui;
  }
}());
