// wavego Queue page: the stored plans and the memory estimates are closed sections, one per project. The page
// works without this script: each section is a details element the reader opens. The script remembers, with
// wavego.ui.remember, which ones (data-remember) the reader opened, and opens them again on the next visit and
// after a refresh of the page's parts.
(function () {
  'use strict';

  var KEY = 'wavego.queue.';  // + data-remember: "open" when the reader opened the section

  // init opens the remembered sections of doc and binds each one's toggle once; ui is wavego.ui. Safe to call
  // again after a refresh.
  function init(doc, ui) {
    if (!doc || !ui || !ui.remember) { return 0; }
    var n = 0;
    Array.prototype.forEach.call(doc.querySelectorAll('details[data-remember]'), function (d) {
      var name = d.getAttribute('data-remember');
      if (!name) { return; }
      n++;
      if (d.getAttribute('data-bound')) { return; }
      d.setAttribute('data-bound', '1');
      if (ui.remember(KEY + name) === 'open') { d.open = true; }
      d.addEventListener('toggle', function () { ui.remember(KEY + name, d.open ? 'open' : null); });
    });
    return n;
  }

  var queue = { init: init, KEY: KEY };
  if (typeof module !== 'undefined' && module.exports) { module.exports = queue; }
  if (typeof window === 'undefined' || typeof document === 'undefined') { return; }
  window.wavego = window.wavego || {};
  window.wavego.queue = queue;
  function start() { init(document, window.wavego.ui); }
  start();
  if (window.wavego.onRefresh) { window.wavego.onRefresh(start); }
}());
