// wavego Queue page: the memory estimates are one closed section per project (v2.6 SPEC §1 V9). The page
// works without this script: each section is a details element the reader opens. The script remembers, with
// wavego.ui.remember, which projects the reader opened, and opens them again on the next visit and after a
// refresh of the page's parts.
(function () {
  'use strict';

  var KEY = 'wavego.queue.estimates.';  // + the project: "open" when the reader opened its section

  // init opens the remembered sections of doc and binds each one's toggle once; ui is wavego.ui. Safe to call
  // again after a refresh.
  function init(doc, ui) {
    if (!doc || !ui || !ui.remember) { return 0; }
    var n = 0;
    Array.prototype.forEach.call(doc.querySelectorAll('details.est-group'), function (d) {
      var project = d.getAttribute('data-project');
      if (!project) { return; }
      n++;
      if (d.getAttribute('data-est-bound')) { return; }
      d.setAttribute('data-est-bound', '1');
      if (ui.remember(KEY + project) === 'open') { d.open = true; }
      d.addEventListener('toggle', function () { ui.remember(KEY + project, d.open ? 'open' : null); });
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
