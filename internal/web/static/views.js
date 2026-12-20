// wavego Overview: the Views popover of the filter bar. "Save current view…" posts the name and what the page
// shows to POST /api/views; the small × beside a saved view posts its name to POST /api/views/remove. Both carry
// the page's token; on success the page reloads to show the list as it now is, and a refusal is shown in words.
// A name already saved is replaced only after the page asks and the owner says yes. The server checks everything.
(function () {
  'use strict';

  // viewBody is the JSON a save posts, from the form's fields.
  function viewBody(fields) {
    var out = { name: '', query: '', range: '', from: '', to: '', bucket: '' };
    fields.forEach(function (f) { if (Object.prototype.hasOwnProperty.call(out, f.name)) { out[f.name] = f.value; } });
    return out;
  }

  // taken tells whether name is one of the saved views' names, as the server compares them (trimmed).
  function taken(names, name) {
    var n = String(name || '').trim();
    return n !== '' && names.some(function (x) { return String(x).trim() === n; });
  }

  function reason(status, body) {
    if (body && body.error) { return body.error; }
    return 'The server refused (status ' + status + ').';
  }

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { viewBody: viewBody, reason: reason, taken: taken };
  }
  if (typeof document === 'undefined') { return; }

  function token() {
    if (window.wavego && window.wavego.token) { return window.wavego.token; }
    var m = document.querySelector('meta[name="wavego-token"]');
    return m ? m.getAttribute('content') : '';
  }

  function post(path, body) {
    return fetch(path, {
      method: 'POST',
      cache: 'no-store',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json', 'X-Wavego-Token': token() },
      body: JSON.stringify(body)
    }).then(function (r) {
      return r.json().catch(function () { return null; }).then(function (b) { return { ok: r.ok, status: r.status, body: b }; });
    });
  }

  function status(msg) {
    var s = document.querySelector('#ov-save .ov-views-status');
    if (s) { s.textContent = msg; }
  }

  function savedNames() {
    return Array.prototype.map.call(document.querySelectorAll('.ov-view-remove'), function (b) {
      return b.getAttribute('data-name') || '';
    });
  }

  // ask shows, in the form's status line, that a view of this name is saved already, with "Replace it" and
  // "Keep it". The text is built from nodes: the name is the owner's text.
  function ask(form, name) {
    var s = form.querySelector('.ov-views-status');
    if (!s) { return; }
    s.textContent = 'A view named "' + name + '" is saved already. ';
    var yes = document.createElement('button');
    yes.type = 'button';
    yes.className = 'btn btn-quiet ov-save-yes';
    yes.textContent = 'Replace it';
    var no = document.createElement('button');
    no.type = 'button';
    no.className = 'btn btn-quiet ov-save-no';
    no.textContent = 'Keep it';
    s.appendChild(yes);
    s.appendChild(document.createTextNode(' '));
    s.appendChild(no);
    form.setAttribute('data-asked', name.trim());
  }

  function save(form) {
    var body = viewBody(Array.prototype.slice.call(form.querySelectorAll('input[name]')));
    if (taken(savedNames(), body.name) && form.getAttribute('data-replace') !== body.name.trim()) {
      ask(form, body.name);
      return;
    }
    form.removeAttribute('data-replace');
    status('Saving…');
    post('/api/views', body).then(function (res) {
      if (!res.ok) { status(reason(res.status, res.body)); return; }
      location.reload();
    }, function () { status('The page could not reach wavego serve; nothing was saved.'); });
  }

  document.addEventListener('submit', function (ev) {
    var form = ev.target;
    if (!form || form.id !== 'ov-save') { return; }
    ev.preventDefault();
    save(form);
  });

  document.addEventListener('click', function (ev) {
    var b = ev.target;
    if (!b.classList) { return; }
    var form = b.closest ? b.closest('#ov-save') : null;
    if (form && b.classList.contains('ov-save-yes')) {
      form.setAttribute('data-replace', form.getAttribute('data-asked') || '');
      save(form);
      return;
    }
    if (form && b.classList.contains('ov-save-no')) {
      form.removeAttribute('data-asked');
      status('Nothing was saved; the saved view is as it was.');
    }
  });

  document.addEventListener('click', function (ev) {
    var b = ev.target;
    if (!b.classList || !b.classList.contains('ov-view-remove')) { return; }
    post('/api/views/remove', { name: b.getAttribute('data-name') }).then(function (res) {
      if (!res.ok) { status(reason(res.status, res.body)); return; }
      location.reload();
    }, function () { status('The page could not reach wavego serve; nothing was removed.'); });
  });
})();
