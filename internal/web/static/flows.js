// wavego page: the flows page (v2.14 SPEC F1). It shows the plans of the chosen repository, moves a plan up or
// down, and sends the buttons with the page's token: Preview lanes (a dry run that writes nothing), Start
// (after a second click), each flow's Stop and Resume (after a second click), and a running flow's Add plans
// (v2.17 SPEC G2, after a second click). The graphs are drawn by the server; the preview's comes in its answer. Answers are shown in words
// under the buttons; the server checks everything. Clicks are taken on the document, so the parts the page's
// refresh replaces keep working.
(function () {
  'use strict';

  var TITLE_MAX = 80; // maxLen of internal/title

  // move returns names with the one at i moved up (dir -1) or down (dir 1); unchanged at either end.
  function move(names, i, dir) {
    var out = names.slice(), j = i + dir;
    if (i < 0 || i >= out.length || j < 0 || j >= out.length) { return out; }
    var t = out[i]; out[i] = out[j]; out[j] = t;
    return out;
  }

  // startBody is what a preview or a start posts, from the form's values; the plans are the ticked ones in the
  // order shown.
  function startBody(action, repo, ticked, name, branch, confirm) {
    var b = { action: action, repo: String(repo || ''), plans: ticked.slice(), name: String(name || '').trim(), branch: !!branch };
    if (confirm) { b.confirm = true; }
    return b;
  }

  // previewLines are the lines that say a preview: the refusals, or the target, the lanes and what each waiting
  // plan waits for and why.
  function previewLines(d) {
    if (!d) { return ['The server gave no answer.']; }
    if (d.problems && d.problems.length) {
      return ['The flow would be refused:'].concat(d.problems.map(function (p) { return '- ' + p; }));
    }
    var lines = ['Towards ' + (d.target || 'the default branch') + ':'];
    (d.lanes || []).forEach(function (lane, i) { lines.push('Lane ' + (i + 1) + ': ' + lane.join(', then ')); });
    (d.waits || []).forEach(function (w) {
      lines.push(w.plan + ' waits for ' + w.on.map(function (o, i) {
        return o + (w.why && w.why[i] ? ' (' + w.why[i] + ')' : '');
      }).join(', '));
    });
    return lines;
  }

  // titleOf is the title of a flow without a name, from its plans' titles: as title.Flow makes it.
  function titleOf(titles) {
    var all = titles.join(', ');
    if (titles.length < 2 || Array.from(all).length <= TITLE_MAX) { return all; }
    for (var n = titles.length - 1; n > 0; n--) {
      var s = titles.slice(0, n).join(', ') + ' and ' + (titles.length - n) + ' more';
      if (n === 1 || Array.from(s).length <= TITLE_MAX) { return s; }
    }
  }

  // addBody is what Add plans posts: the ticked plans of a running flow, confirmed by the second click.
  function addBody(flowID, ticked) {
    return { action: 'add', flow: String(flowID || ''), plans: ticked.slice(), confirm: true };
  }

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { move: move, startBody: startBody, previewLines: previewLines, addBody: addBody, titleOf: titleOf };
  }
  if (typeof document === 'undefined') { return; }

  function token() {
    if (window.wavego && window.wavego.token) { return window.wavego.token; }
    var m = document.querySelector('meta[name="wavego-token"]');
    return m ? m.getAttribute('content') : '';
  }

  function post(body) {
    return fetch('/api/flows', {
      method: 'POST',
      cache: 'no-store',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json', 'X-Wavego-Token': token() },
      body: JSON.stringify(body)
    }).then(function (r) {
      return r.text().then(function (t) {
        var d = null;
        try { d = t ? JSON.parse(t) : null; } catch (e) { d = null; }
        return { ok: r.ok, status: r.status, d: d };
      });
    });
  }

  function say(el, text) { if (el) { el.textContent = text; } }

  function answerText(a) {
    if (a.d && a.ok && a.d.status) { return a.d.status; }
    if (a.d && a.d.error) { return a.d.error; }
    return a.ok ? 'Done.' : 'The server refused (status ' + a.status + ').';
  }

  function currentRepo() {
    var sel = document.getElementById('flow-repo');
    return sel ? sel.value : '';
  }

  function repoSet(repo) {
    var found = null;
    Array.prototype.forEach.call(document.querySelectorAll('.flow-repo'), function (fs) {
      if (fs.getAttribute('data-repo') === repo) { found = fs; }
    });
    return found;
  }

  function showRepo() {
    var repo = currentRepo();
    Array.prototype.forEach.call(document.querySelectorAll('.flow-repo'), function (fs) {
      fs.hidden = fs.getAttribute('data-repo') !== repo;
    });
  }

  function ticked() {
    var fs = repoSet(currentRepo()), out = [];
    if (!fs) { return out; }
    Array.prototype.forEach.call(fs.querySelectorAll('.flow-pick'), function (c) { if (c.checked) { out.push(c.value); } });
    return out;
  }

  // hint says the title the flow gets without a name.
  function hint() {
    var el = document.getElementById('flow-name-hint'), fs = repoSet(currentRepo()), titles = [];
    if (!el || !fs) { return; }
    Array.prototype.forEach.call(fs.querySelectorAll('.flow-pick'), function (c) {
      if (c.checked) { titles.push(c.closest('li').getAttribute('data-title')); }
    });
    el.textContent = titles.length ? 'Without a name the title is: ' + titleOf(titles)
      : "Without a name the flow is called by its plans' titles.";
  }

  function body(action, confirm) {
    var name = document.getElementById('flow-name'), br = document.getElementById('flow-branch');
    return startBody(action, currentRepo(), ticked(), name ? name.value : '', br ? br.checked : false, confirm);
  }

  function showPreview(d) {
    var out = document.getElementById('flow-preview-out');
    if (!out) { return; }
    out.textContent = '';
    previewLines(d).forEach(function (l) {
      var p = document.createElement('p');
      p.textContent = l;
      out.appendChild(p);
    });
    if (d && d.estimate && !(d.problems && d.problems.length)) {
      var est = document.createElement('div');
      est.className = 'flow-estimate-out';
      est.innerHTML = d.estimate; // the server drew it and escaped every name and line in it
      out.appendChild(est);
    }
    if (d && d.graph && !(d.problems && d.problems.length)) {
      var line = document.createElement('p');
      line.className = 'meta flow-atonce';
      line.textContent = d.at_once || '';
      out.appendChild(line);
      var g = document.createElement('div');
      g.className = 'flow-graph';
      g.innerHTML = d.graph; // the server drew it and escaped every name and reason in it
      out.appendChild(g);
    }
  }

  function confirmBox(show) {
    var c = document.getElementById('flow-confirm');
    if (c) { c.hidden = !show; }
  }

  document.addEventListener('change', function (ev) {
    if (ev.target && ev.target.id === 'flow-repo') { showRepo(); confirmBox(false); hint(); }
    if (ev.target && ev.target.classList && ev.target.classList.contains('flow-pick')) {
      var ran = ev.target.closest('.flow-ran');
      if (ran && ev.target.checked) { // a plan that already ran joins the others, to be put in order with them
        ran.parentNode.querySelector('.flow-fresh').appendChild(ev.target.closest('li'));
        var left = ran.querySelectorAll('.flow-pick').length;
        ran.querySelector('summary .tally').textContent = String(left);
        ran.hidden = !left;
        ev.target.focus();
      }
      hint();
    }
  });

  document.addEventListener('submit', function (ev) {
    if (ev.target && ev.target.id === 'flow-form') { ev.preventDefault(); }
  });

  document.addEventListener('click', function (ev) {
    var t = ev.target && ev.target.closest ? ev.target.closest('button') : null;
    if (!t) { return; }
    var result = document.getElementById('flow-result');
    if (t.hasAttribute('data-move')) {
      var li = t.closest('li'), ol = li && li.parentNode;
      if (!ol) { return; }
      if (t.getAttribute('data-move') === 'up' && li.previousElementSibling) { ol.insertBefore(li, li.previousElementSibling); }
      if (t.getAttribute('data-move') === 'down' && li.nextElementSibling) { ol.insertBefore(li.nextElementSibling, li); }
      t.focus();
      hint();
      return;
    }
    switch (t.id) {
      case 'flow-preview':
        say(result, 'Checking...');
        post(body('preview', false)).then(function (a) {
          if (a.ok) { showPreview(a.d); say(result, ''); } else { say(result, answerText(a)); }
        }, function (e) { say(result, 'The request failed: ' + e.message); });
        return;
      case 'flow-start-btn':
        if (ticked().length === 0) { say(result, 'Tick at least one plan.'); return; }
        confirmBox(true);
        return;
      case 'flow-start-no':
        confirmBox(false);
        return;
      case 'flow-start-yes':
        confirmBox(false);
        say(result, 'Starting...');
        post(body('start', true)).then(function (a) {
          say(result, answerText(a));
          if (!a.ok && a.d && a.d.problems && a.d.problems.length) { showPreview({ problems: a.d.problems }); }
        }, function (e) { say(result, 'The request failed: ' + e.message); });
        return;
    }
    var add = t.closest('.flow-add');
    if (add) {
      var res = add.querySelector('.flow-add-result');
      if (t.classList.contains('flow-add-ask')) {
        var picked = [];
        Array.prototype.forEach.call(add.querySelectorAll('.flow-add-pick'), function (c) { if (c.checked) { picked.push(c.value); } });
        if (picked.length === 0) { say(res, 'Tick at least one plan.'); return; }
        var cb = t.nextElementSibling;
        if (cb && cb.classList.contains('flow-confirm')) { cb.hidden = !cb.hidden; }
        return;
      }
      if (t.classList.contains('flow-add-do')) {
        var plans = [];
        Array.prototype.forEach.call(add.querySelectorAll('.flow-add-pick'), function (c) { if (c.checked) { plans.push(c.value); } });
        t.parentNode.hidden = true;
        say(res, 'Adding...');
        post(addBody(add.getAttribute('data-flow'), plans)).then(function (a) {
          say(res, answerText(a));
        }, function (e) { say(res, 'The request failed: ' + e.message); });
      }
      return;
    }
    var act = t.closest('.flow-act');
    if (!act) { return; }
    var out = act.querySelector('.flow-act-result');
    if (t.classList.contains('flow-ask')) {
      var box = t.nextElementSibling;
      if (box && box.classList.contains('flow-confirm')) { box.hidden = !box.hidden; }
      return;
    }
    if (t.classList.contains('flow-do')) {
      t.parentNode.hidden = true;
      say(out, '...');
      post({ action: t.getAttribute('data-action'), flow: act.getAttribute('data-flow'), confirm: true }).then(function (a) {
        say(out, answerText(a));
      }, function (e) { say(out, 'The request failed: ' + e.message); });
    }
  });
})();
