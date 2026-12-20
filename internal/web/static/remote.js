// wavego Settings page, the "Pair a phone" box (v2.19 P2): the button asks the computer's own page for a new
// pairing code and shows its QR code, its address and when it expires; Remove ends a paired device at once.
// Both send the page's token; the server refuses them on the remote listener.
(function () {
  'use strict';
  if (typeof document === 'undefined') { return; }

  function token() {
    if (window.wavego && window.wavego.token) { return window.wavego.token; }
    var m = document.querySelector('meta[name="wavego-token"]');
    return m ? m.getAttribute('content') : '';
  }

  function post(url, body) {
    return fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Wavego-Token': token() },
      body: JSON.stringify(body || {}),
      cache: 'no-store'
    }).then(function (r) {
      return r.json().catch(function () { return null; }).then(function (b) { return { ok: r.ok, status: r.status, body: b }; });
    });
  }

  function reason(res) {
    return (res.body && res.body.error) || ('The computer refused (status ' + res.status + ').');
  }

  function byId(id) { return document.getElementById(id); }

  // The page's sections may be replaced by the shared refresh; a listener on the document survives that.
  document.addEventListener('click', function (ev) {
    var t = ev.target;
    if (!t || !t.closest) { return; }
    if (t.closest('#pair-make')) {
      var status = byId('pair-status');
      status.textContent = 'Making a code…';
      post('/api/pair').then(function (res) {
        if (!res.ok) { status.textContent = reason(res); return; }
        var d = res.body, img = byId('pair-qr');
        if (d.qr) { img.src = d.qr; img.hidden = false; } else { img.hidden = true; }
        byId('pair-url').textContent = d.url;
        byId('pair-expires').textContent = d.expires_text;
        byId('pair-code').hidden = false;
        status.textContent = 'Fingerprint to compare: ' + d.fingerprint;
      }, function () { status.textContent = 'The page did not answer.'; });
      return;
    }
    var rm = t.closest('.device-remove');
    if (rm) {
      var name = rm.getAttribute('data-name'), out = byId('devices-status');
      if (!window.confirm('Remove ' + name + '? It is signed out at once.')) { return; }
      post('/api/devices/remove', { name: name }).then(function (res) {
        if (!res.ok) { out.textContent = reason(res); return; }
        var row = rm.closest('tr');
        if (row) { row.parentNode.removeChild(row); }
        out.textContent = name + ' is removed.';
      }, function () { out.textContent = 'The page did not answer.'; });
    }
  });
})();
