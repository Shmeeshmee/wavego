// wavego Overview: the side panel (v2.2 SPEC §3). The panel works without this script: every value is a
// link that rewrites the address, and "Show all" is a details element. The script adds:
//   - the bar's button (#ov-panel-toggle) shows or hides the panel, remembered with wavego.ui.remember;
//   - below 1100px the panel becomes a .drawer over the page, closed at first, closed by Escape, a click
//     outside or its close button;
//   - each group remembers whether it is open;
//   - a group with more than 8 values gets its search field, which narrows its values as one types.
(function () {
  'use strict';

  var KEY = 'wavego.overview.sidebar';     // "closed" when the reader hid the panel on a wide window
  var GROUP = 'wavego.overview.sidebar.';  // + the group's key: "closed" when the reader closed the group
  var NARROW = '(max-width: 1099px)';

  function each(list, fn) { Array.prototype.forEach.call(list || [], fn); }

  // init wires the panel of doc; win gives matchMedia, ui is wavego.ui. It is safe to call again after the
  // page's parts were refreshed: what is bound already is not bound twice.
  function init(doc, win, ui) {
    var panel = doc.getElementById('ov-panel');
    if (!panel || !ui) { return null; }
    var remember = ui.remember;
    var button = doc.getElementById('ov-panel-toggle');
    var close = doc.getElementById('ov-side-close');
    var mq = win && win.matchMedia ? win.matchMedia(NARROW) : null;
    // the state lives on the document, so a refreshed panel keeps whether the drawer is open
    var st = doc.__side || { drawerOpen: false };
    doc.__side = st;

    function narrow() { return !!(mq && mq.matches); }
    function shown() { return narrow() ? st.drawerOpen : remember(KEY) !== 'closed'; }
    function apply() {
      var n = narrow();
      if (n) { panel.classList.add('drawer'); } else { panel.classList.remove('drawer'); }
      if (n) { panel.setAttribute('role', 'dialog'); } else { panel.removeAttribute('role'); }
      panel.hidden = !shown();
      if (close) { close.hidden = !n; }
      if (button) {
        button.hidden = false;
        button.setAttribute('aria-controls', 'ov-panel');
        button.setAttribute('aria-expanded', shown() ? 'true' : 'false');
      }
      var bar = doc.getElementById('ov-bar');
      if (bar && win && win.getComputedStyle && win.getComputedStyle(bar).position === 'sticky') {
        panel.style.setProperty('--side-top', (bar.offsetHeight || 0) + 'px');
      }
    }
    function setOpen(open, back) {
      if (narrow()) {
        st.drawerOpen = open;
      } else {
        remember(KEY, open ? null : 'closed');
      }
      apply();
      if (open && narrow()) {
        var first = panel.querySelector('a[href], input:not([hidden]), button:not([hidden]), summary');
        if (first && first.focus) { first.focus(); }
      } else if (!open && back && button && button.focus) {
        button.focus();
      }
    }
    st.setOpen = setOpen;

    if (button && !button.getAttribute('data-side-bound')) {
      button.setAttribute('data-side-bound', '1');
      button.addEventListener('click', function (e) {
        e.preventDefault();
        e.stopPropagation();
        st.setOpen(!shown(), false);
      });
    }
    if (close && !close.getAttribute('data-side-bound')) {
      close.setAttribute('data-side-bound', '1');
      close.addEventListener('click', function () { st.setOpen(false, true); });
    }
    if (!st.bound) {
      st.bound = true;
      doc.addEventListener('keydown', function (e) {
        if ((e.key === 'Escape' || e.key === 'Esc') && narrow() && st.drawerOpen) { e.preventDefault(); st.setOpen(false, true); }
      });
      doc.addEventListener('click', function (e) {
        var p = doc.getElementById('ov-panel');
        if (narrow() && st.drawerOpen && p && !p.contains(e.target)) { st.setOpen(false, false); }
      });
      if (mq) {
        var onChange = function () { st.drawerOpen = false; st.apply(); };
        if (mq.addEventListener) { mq.addEventListener('change', onChange); } else if (mq.addListener) { mq.addListener(onChange); }
      }
    }
    st.apply = apply;
    apply();

    // each group remembers whether it is open
    each(panel.querySelectorAll('.pickers'), function (g) {
      var key = g.getAttribute('data-key');
      var d = g.querySelector('details.facet');
      if (!d || !key || d.getAttribute('data-side-bound')) { return; }
      d.setAttribute('data-side-bound', '1');
      if (remember(GROUP + key) === 'closed') { d.open = false; }
      d.addEventListener('toggle', function () { remember(GROUP + key, d.open ? null : 'closed'); });
    });

    // the search field of a long group
    each(panel.querySelectorAll('.facet-search'), function (input) {
      input.hidden = false;
      if (input.getAttribute('data-side-bound')) { return; }
      input.setAttribute('data-side-bound', '1');
      input.addEventListener('input', function () { search(input); });
    });
    return { apply: apply, setOpen: setOpen, search: search };
  }

  // search shows only the values of the field's group whose name holds what was typed, opening "Show all"
  // while there is something typed.
  function search(input) {
    var g = input.closest('.pickers');
    if (!g) { return; }
    var q = (input.value || '').trim().toLowerCase();
    each(g.querySelectorAll('.facet-value'), function (li) {
      var name = li.querySelector('.facet-name');
      var text = (name ? name.textContent : li.textContent || '').toLowerCase();
      li.hidden = q !== '' && text.indexOf(q) < 0;
    });
    var more = g.querySelector('details.facet-more');
    if (more) {
      if (q !== '') {
        if (!more.open) { more.open = true; more.__bySearch = true; }
      } else if (more.__bySearch) {
        more.open = false;
        more.__bySearch = false;
      }
    }
  }

  var side = { init: init, search: search, KEY: KEY, GROUP: GROUP, NARROW: NARROW };
  if (typeof module !== 'undefined' && module.exports) { module.exports = side; }
  if (typeof window === 'undefined' || typeof document === 'undefined') { return; }
  window.wavego = window.wavego || {};
  window.wavego.sidebar = side;
  function start() { init(document, window, window.wavego.ui); }
  start();
  if (window.wavego.onRefresh) { window.wavego.onRefresh(start); }
}());
