// wavego Settings page: each group's form sends the values that changed to POST /api/settings with the page's
// token, shows the reason of a refusal beside its setting, and takes the saved values as the new starting
// point. The server checks everything; this script only sends and shows.
//
// The models by project are shown one project at a time in place of the lines of models.by_repo. Only the
// fields that were changed are sent, and the server merges them, so another page's changes stay.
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

  // draftKey names one field of the models by project.
  function draftKey(repo, use, field) { return JSON.stringify([repo, use, field]); }

  // modelChanges turns the changed fields, {draftKey: value}, into {repo: {use: {field: value}}}.
  function modelChanges(drafts) {
    var out = {};
    Object.keys(drafts).forEach(function (k) {
      var p = JSON.parse(k);
      var uses = out[p[0]] = out[p[0]] || {};
      var entry = uses[p[1]] = uses[p[1]] || {};
      entry[p[2]] = drafts[k];
    });
    return out;
  }

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { changed: changed, reason: reason, draftKey: draftKey, modelChanges: modelChanges };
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
    return Array.prototype.slice.call(form.querySelectorAll('input[name], select[name], textarea[name]'))
      .filter(function (f) { return !f.disabled; });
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

  var SAVED = 'Saved. The next session that starts uses the new values.';

  // The models by project. drafts holds the changed fields and chosen the project shown: both outlive a refresh
  // that replaces the section.
  var drafts = {};
  var chosen = '';

  function modelsBox() { return document.getElementById('models-projects'); }

  function modelFields(box) { return Array.prototype.slice.call(box.querySelectorAll('[data-field]')); }

  function keyOf(f) { return draftKey(f.getAttribute('data-repo'), f.getAttribute('data-use'), f.getAttribute('data-field')); }

  function showProject(box) {
    var picker = box.querySelector('#models-repo');
    var tables = Array.prototype.slice.call(box.querySelectorAll('.models-project'));
    var repos = tables.map(function (t) { return t.getAttribute('data-repo'); });
    if (repos.indexOf(chosen) < 0) { chosen = repos[0]; }
    picker.value = chosen;
    tables.forEach(function (t) { t.hidden = t.getAttribute('data-repo') !== chosen; });
  }

  // setupModels shows the models by project and puts the lines of models.by_repo away: a disabled field is
  // never sent, so the whole list cannot undo another page's change. With no project the lines stay.
  function setupModels() {
    var box = modelsBox();
    if (!box) { return; }
    box.hidden = false;
    if (!box.querySelector('#models-repo')) { return; }
    var row = document.querySelector('tr[data-key="models.by_repo"]');
    if (row) {
      row.hidden = true;
      row.querySelector('textarea').disabled = true;
    }
    modelFields(box).forEach(function (f) {
      var k = keyOf(f);
      if (k in drafts) { f.value = drafts[k]; }
    });
    showProject(box);
  }

  // reloadModels fetches the page again for what now applies where nothing is set, and the warnings.
  function reloadModels(message) {
    return fetch('/settings', { cache: 'no-store' }).then(function (r) {
      if (!r.ok) { throw new Error('status ' + r.status); }
      return r.text();
    }).then(function (html) {
      var next = new DOMParser().parseFromString(html, 'text/html').getElementById('models-projects');
      var box = modelsBox();
      if (!next || !box) { return; }
      var active = document.activeElement;
      var focus = active && box.contains(active) ? active.id : '';
      box.parentNode.insertBefore(next, box);
      box.parentNode.removeChild(box);
      setupModels();
      var status = next.querySelector('.settings-status');
      if (status && message) { status.textContent = message; }
      var again = focus ? document.getElementById(focus) : null;
      if (again) { again.focus(); }
    }).catch(function () { /* the saved values stand; the next refresh of the page brings the rest */ });
  }

  function edited(ev) {
    var f = ev.target;
    if (!f || !f.getAttribute) { return; }
    if (f.id === 'models-repo') {
      chosen = f.value;
      showProject(modelsBox());
      return;
    }
    if (!f.getAttribute('data-field')) { return; }
    if (f.value === f.getAttribute('data-value')) { delete drafts[keyOf(f)]; } else { drafts[keyOf(f)] = f.value; }
  }

  function saveModels(form) {
    var status = form.querySelector('.settings-status');
    var sent = {};
    Object.keys(drafts).forEach(function (k) { sent[k] = drafts[k]; });
    clearErrors(form);
    if (Object.keys(sent).length === 0) {
      status.textContent = 'Nothing changed.';
      return;
    }
    status.textContent = 'Saving…';
    send({ 'models.by_repo': modelChanges(sent) }).then(function (res) {
      var box = modelsBox();
      status = box.querySelector('.settings-status') || status;
      if (!res.ok) {
        var no = res.body || {};
        var msg = reason(res.status, res.body);
        var at = modelFields(box).filter(function (f) { return keyOf(f) === draftKey(no.repo, no.use, no.field); })[0];
        if (!at) {
          status.textContent = msg;
          return;
        }
        chosen = no.repo;
        showProject(box);
        var p = at.closest('td').querySelector('.settings-error');
        p.textContent = msg;
        p.hidden = false;
        status.textContent = 'Not saved; see the field marked above.';
        return;
      }
      modelFields(box).forEach(function (f) {
        var k = keyOf(f);
        if (!(k in sent)) { return; }
        f.setAttribute('data-value', sent[k]);
        if (drafts[k] === sent[k]) { delete drafts[k]; } else { drafts[k] = f.value; }
      });
      status.textContent = SAVED;
      return reloadModels(SAVED);
    }, function () {
      status.textContent = 'The page could not reach wavego serve; nothing was saved.';
    });
  }

  document.addEventListener('input', edited);
  document.addEventListener('change', edited);
  if (window.wavego && window.wavego.onRefresh) { window.wavego.onRefresh(setupModels); }
  setupModels();

  // The page's sections may be replaced by the shared refresh; a listener on the document survives that.
  document.addEventListener('submit', function (ev) {
    var form = ev.target;
    if (form.id === 'models-form') {
      ev.preventDefault();
      saveModels(form);
      return;
    }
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
      status.textContent = SAVED;
      if ('run.model' in body || 'run.effort' in body) { reloadModels(); }
    }, function () {
      status.textContent = 'The page could not reach wavego serve; nothing was saved.';
    });
  });
})();
