// wavego run page: the buttons of SPEC §6. The first click only opens the question beside the button, with the
// sentence of what will happen; the second click, on its confirming button, posts to the run's action with
// {"confirm": true} and the page's token, and shows the answer in words. The server checks everything.
(function () {
  'use strict';

  // answerText is the sentence of an answer: the new status, or the reason it was refused.
  function answerText(ok, status, body) {
    if (body && ok && body.status) { return body.status; }
    if (body && body.error) { return body.error; }
    return ok ? 'Done.' : 'The server refused (status ' + status + ').';
  }

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { answerText: answerText };
  }
  if (typeof document === 'undefined') { return; }

  function token() {
    if (window.wavego && window.wavego.token) { return window.wavego.token; }
    var m = document.querySelector('meta[name="wavego-token"]');
    return m ? m.getAttribute('content') : '';
  }

  function statusLine(el) {
    var box = el.closest('.run-actions');
    return box ? box.querySelector('.run-action-status') : null;
  }

  function closeAll(box) {
    box.querySelectorAll('.run-action-confirm').forEach(function (p) { p.hidden = true; });
  }

  // A listener on the document survives the shared refresh replacing the header.
  document.addEventListener('click', function (ev) {
    var t = ev.target;
    if (!t.classList) { return; }
    var box = t.closest('.run-actions');
    if (!box) { return; }
    if (t.classList.contains('run-action-ask')) {
      closeAll(box);
      var q = t.parentNode.querySelector('.run-action-confirm');
      if (q) { q.hidden = false; }
      return;
    }
    if (t.classList.contains('run-action-no')) {
      closeAll(box);
      return;
    }
    if (!t.classList.contains('run-action-yes')) { return; }
    var line = statusLine(t);
    t.disabled = true;
    if (line) { line.textContent = 'Asking wavego…'; }
    fetch(t.getAttribute('data-path'), {
      method: 'POST',
      cache: 'no-store',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json', 'X-Wavego-Token': token() },
      body: JSON.stringify({ confirm: true, now: t.getAttribute('data-now') === 'true' })
    }).then(function (r) {
      return r.json().catch(function () { return null; }).then(function (b) {
        if (line) { line.textContent = answerText(r.ok, r.status, b); }
        closeAll(box);
        t.disabled = false;
      });
    }, function () {
      if (line) { line.textContent = 'The page could not reach wavego serve; nothing was done.'; }
      t.disabled = false;
    });
  });
})();
