// The compare page (v1.6 SPEC §7). The page works without this script: the pickers are a form. With it, a
// choice in a picker shows the comparison at once.
(function () {
  'use strict';
  if (typeof document === 'undefined') { return; }
  var form = document.querySelector('form.cmp-pick');
  if (!form) { return; }
  ['cmp-a', 'cmp-b'].forEach(function (id) {
    var sel = document.getElementById(id);
    if (sel) {
      sel.addEventListener('change', function () { form.submit(); });
    }
  });
})();
