// wavego Settings page: each group's form sends the values that changed to POST /api/settings with the page's
// token, shows the reason of a refusal beside its setting, and takes the saved values as the new starting
// point. The server checks everything; this script only sends and shows.
(function () {
  'use strict';

  // changed returns the inputs of a form whose value differs from the one the page was served with, as
  // {key: value}.
  function changed(fields) {
    var out = {};
    fields.forEach(function (f) {
      if (f.name && f.value !== f.getAttribute('data-value')) { out[f.name] = f.value; }
    });
    return out;
  }

  // reason is the sentence of a refused answer.
  function reason(status, body) {
    if (body && body.error) { return body.error; }
    return 'The server refused the change (status ' + status + ').';
  }

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { changed: changed, reason: reason };
  }
  if (typeof document === 'undefined') { return; }

  // token is the page's secret: the shared script's, else the meta tag's.
  function token() {
    if (window.wavego && window.wavego.token) { return window.wavego.token; }
    var m = document.querySelector('meta[name="wavego-token"]');
    return m ? m.getAttribute('content') : '';
  }

  // send posts body and resolves with {ok, status, body}.
  function send(body) {
    return fetch('/api/settings', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Wavego-Token': token() },
      body: JSON.stringify(body),
      cache: 'no-store'
    }).then(function (r) {
      return r.json().catch(function () { return null; }).then(function (b) { return { ok: r.ok, status: r.status, body: b }; });
    });
  }

  function fieldsOf(form) {
    return Array.prototype.slice.call(form.querySelectorAll('input[name], select[name], textarea[name]'));
  }

  function clearErrors(form) {
    form.querySelectorAll('.settings-error').forEach(function (p) { p.textContent = ''; p.hidden = true; });
  }

  function showError(form, key, msg) {
    var row = key ? form.querySelector('tr[data-key="' + key + '"]') : null;
    var p = row ? row.querySelector('.settings-error') : null;
    if (p) { p.textContent = msg; p.hidden = false; }
    return p;
  }

  // The page's sections may be replaced by the shared refresh; a listener on the document survives that.
  document.addEventListener('submit', function (ev) {
    var form = ev.target;
    if (!form.classList || !form.classList.contains('settings-form')) { return; }
    ev.preventDefault();
    var status = form.querySelector('.settings-status');
    var fields = fieldsOf(form);
    var body = changed(fields);
    clearErrors(form);
    if (Object.keys(body).length === 0) {
      status.textContent = 'Nothing changed.';
      return;
    }
    status.textContent = 'Saving…';
    send(body).then(function (res) {
      if (!res.ok) {
        var msg = reason(res.status, res.body);
        status.textContent = showError(form, res.body && res.body.key, msg) ? 'Not saved; see the setting marked below.' : msg;
        return;
      }
      var byKey = {};
      (res.body || []).forEach(function (s) { byKey[s.key] = s; });
      fields.forEach(function (f) {
        var s = byKey[f.name];
        if (!s) { return; }
        f.value = s.value;
        f.setAttribute('data-value', s.value);
      });
      status.textContent = 'Saved. The next session that starts uses the new values.';
    }, function () {
      status.textContent = 'The page could not reach wavego serve; nothing was saved.';
    });
  });
})();
