// wavego page: the page size of a paged table, remembered in the browser per table (v2.4 SPEC §3). The pager
// (templates/pager.html) is links that work without this script; the script adds two things:
//
//   a click on a size link remembers that size for the table (wavego.ui.remember)
//   on load, a table whose address has no size of its own gets the remembered one: every such table at once,
//   in one wavego.ui.setQuery, so the page loads once more and then has the size in its address. A size in
//   the address always wins, and a remembered size equal to the one shown changes nothing.
(function () {
  'use strict';

  var SIZES = ['10', '25', '50', '100'];

  // key is where the size of a pager's table is remembered: its table key, or for a page with one table the
  // first part of the page's path.
  function key(el, loc) {
    var t = el.getAttribute('data-table');
    if (!t) { t = '/' + ((loc && loc.pathname) || '/').split('/')[1]; }
    return 'wavego.pager.per.' + t;
  }

  function pagers(doc) {
    return Array.prototype.slice.call(doc.querySelectorAll('.pager[data-per-param]'));
  }

  // apply sets the remembered size of every pager whose address has no size, keeping the first row shown in
  // view, and returns the parameters it set (null when none).
  function apply(doc, loc, ui) {
    var have = new URL(loc.href).searchParams;
    var params = null;
    pagers(doc).forEach(function (el) {
      var perParam = el.getAttribute('data-per-param');
      if (!perParam || have.has(perParam)) { return; }
      var n = ui.remember(key(el, loc));
      if (SIZES.indexOf(n) < 0 || n === el.getAttribute('data-per')) { return; }
      params = params || {};
      params[perParam] = n;
      var pageParam = el.getAttribute('data-page-param');
      if (pageParam) {
        var page = Math.floor((parseInt(el.getAttribute('data-from'), 10) || 0) / parseInt(n, 10)) + 1;
        params[pageParam] = page > 1 ? String(page) : null;
      }
    });
    if (params) { ui.setQuery(params); }
    return params;
  }

  // onClick remembers the size of a size link clicked; the link itself is followed as it is.
  function onClick(e, loc, ui) {
    var a = e.target && e.target.closest ? e.target.closest('a[data-size]') : null;
    if (!a) { return; }
    var el = a.closest('.pager[data-per-param]');
    if (!el) { return; }
    ui.remember(key(el, loc), a.getAttribute('data-size'));
  }

  var pager = { key: key, apply: apply, onClick: onClick };
  if (typeof module !== 'undefined' && module.exports) { module.exports = pager; }
  if (typeof window !== 'undefined' && window.document) {
    window.wavego = window.wavego || {};
    // Every pager of the page loads this script: the first run does the work.
    if (window.wavego.pager) { return; }
    window.wavego.pager = pager;
    var ui = window.wavego.ui;
    if (!ui) { return; }
    window.document.addEventListener('click', function (e) { onClick(e, window.location, ui); });
    apply(window.document, window.location, ui);
  }
}());
