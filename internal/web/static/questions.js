// wavego page: the questions to the owner (v2.12 SPEC Q9). On every page it keeps the navigation's badge, the
// count of questions waiting on you, at the page's refresh period. It fills the questions part of the run
// page (above its report) and of the Tickets page from the view's fragment (/questions?part=list). And it sends every answer box:
// a click on its button, or Ctrl+Enter in its text, posts {text, verdict} with the page's token to the box's
// address and shows the answer in words under the box: what answering did, or why it was refused. What is
// typed in a box survives the page's refresh. A button for several questions (Confirm all, Remove all, Remove old
// ones; v2.28 SPEC S5) asks with a second button and says how many worked. The server checks everything.
(function () {
  'use strict';

  // sendKey reports whether a key event sends a box: Ctrl+Enter (Cmd+Enter on a Mac).
  function sendKey(ev) {
    return !!ev && (ev.key === 'Enter' || ev.keyCode === 13) && !!(ev.ctrlKey || ev.metaKey);
  }

  // resultText is the line under a box: what answering did, or the refusal.
  function resultText(ok, status, body) {
    if (body && ok && body.status) { return body.status; }
    if (body && body.error) { return body.error; }
    return ok ? 'Answered.' : 'The server refused (status ' + status + ').';
  }

  // request is the body a button posts, or null with the reason when it needs text it does not have. opts are
  // the button's: textVerdict is the verdict it sends when there is text (a flow's Retry: confirm without a
  // note, answer with one); noText sends no text whatever the box holds (a flow's Skip ignores the note).
  function request(verdict, needsText, text, opts) {
    opts = opts || {};
    text = opts.noText ? '' : String(text || '').trim();
    if (needsText && text === '') {
      return { body: null, why: verdict === 'overrule' ? 'Write what to do instead, then overrule.' : 'Write the answer first.' };
    }
    if (text !== '' && opts.textVerdict) { verdict = opts.textVerdict; }
    return { body: { text: text, verdict: verdict || 'answer' }, why: '' };
  }

  // blocking is the badge's count from /api/questions.
  function blocking(data) {
    return data && typeof data.blocking === 'number' && data.blocking > 0 ? data.blocking : 0;
  }

  // fragmentURL is the address of a questions part's fragment, from its data-questions (run or kind).
  function fragmentURL(by, value) {
    if (!value || (by !== 'run' && by !== 'kind')) { return ''; }
    return '/questions?part=list&' + by + '=' + encodeURIComponent(value);
  }

  // idsOf reads the ids a button for several questions carries; [] when they do not read.
  function idsOf(text) {
    try {
      var l = JSON.parse(text || '[]');
      return Array.isArray(l) ? l.filter(function (x) { return typeof x === 'string' && x !== ''; }) : [];
    } catch (e) { return []; }
  }

  // chunks cuts a list into parts of at most n, the most one request takes.
  function chunks(list, n) {
    var out = [];
    for (var i = 0; i < list.length; i += n) { out.push(list.slice(i, i + n)); }
    return out;
  }

  // bulkRequest is the address and body that confirm, hide or restore the questions ids.
  function bulkRequest(action, ids) {
    if (action === 'confirm') { return { url: '/api/questions/confirm', body: { ids: ids } }; }
    return { url: '/api/hidden', body: { action: action, items: ids.map(function (id) { return { kind: 'question', id: id }; }) } };
  }

  // bulkText is the line after such a button: how many were done, and what was refused with the first reason.
  function bulkText(action, done, refused) {
    var n = done === 1 ? '1 question' : done + ' questions';
    var s = action === 'confirm' ? 'Confirmed ' + n + '.' : action === 'restore' ? 'Back on the board: ' + n + '.' :
      'Removed ' + n + ' from the board.';
    if (refused.length > 0) { s += ' ' + refused.length + ' refused: ' + refused[0].error; }
    return s;
  }

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { idsOf: idsOf, chunks: chunks, bulkRequest: bulkRequest, bulkText: bulkText, sendKey: sendKey, resultText: resultText, request: request, blocking: blocking, fragmentURL: fragmentURL };
  }
  if (typeof document === 'undefined') { return; }

  var drafts = {}; // what is typed in each box, by question id

  function token() {
    if (window.wavego && window.wavego.token) { return window.wavego.token; }
    var m = document.querySelector('meta[name="wavego-token"]');
    return m ? m.getAttribute('content') : '';
  }

  function restoreDrafts(root) {
    Array.prototype.forEach.call(root.querySelectorAll('.question'), function (q) {
      var id = q.getAttribute('data-id'), ta = q.querySelector('.q-input');
      if (ta && id && Object.prototype.hasOwnProperty.call(drafts, id) && ta.value === '') { ta.value = drafts[id]; }
    });
  }

  function setBadge(n) {
    var b = document.getElementById('questions-badge');
    if (!b) { return; }
    b.textContent = n > 0 ? String(n) : '';
    b.hidden = n <= 0;
    b.title = n === 1 ? 'a question waits on you' : n + ' questions wait on you';
  }

  function refreshBadge() {
    return fetch('/api/questions', { cache: 'no-store', headers: { Accept: 'application/json' } }).then(function (r) {
      return r.ok ? r.json() : null;
    }).then(function (d) { if (d) { setBadge(blocking(d)); } }, function () { /* tried again on the next tick */ });
  }

  // fill puts the fragment in each questions part; a part with no question stays hidden. A part that already
  // shows what the server answers is left alone, so a refresh never moves what is being read.
  function fill() {
    Array.prototype.forEach.call(document.querySelectorAll('[data-questions]'), function (sec) {
      var by = sec.getAttribute('data-questions');
      var u = fragmentURL(by, sec.getAttribute('data-' + by));
      if (!u || sec.querySelector('.q-input:focus')) { return; }
      fetch(u, { cache: 'no-store' }).then(function (r) { return r.ok ? r.text() : ''; }).then(function (html) {
        if (sec.querySelector('.q-input:focus')) { return; }
        if (sec.wavegoShown === html && (sec.wavegoEmpty || sec.firstElementChild)) { return; }
        var doc = new DOMParser().parseFromString(html, 'text/html');
        var any = doc.querySelector('.question') !== null;
        var parts = [];
        if (any) {
          var h = document.createElement('h2');
          h.textContent = 'Questions';
          parts.push(h);
          doc.querySelectorAll('.q-group').forEach(function (g) { if (g.querySelector('.question')) { parts.push(g); } });
        }
        sec.replaceChildren.apply(sec, parts.map(function (p) { return document.importNode(p, true); }));
        sec.hidden = !any;
        sec.wavegoShown = html;
        sec.wavegoEmpty = !any;
        restoreDrafts(sec);
      }, function () { /* tried again on the next refresh */ });
    });
  }

  function send(btn) {
    var item = btn.closest('.question'), box = btn.closest('.q-box');
    if (!item || !box || btn.disabled) { return; }
    var ta = box.querySelector('.q-input'), line = box.querySelector('.q-result');
    var req = request(btn.getAttribute('data-verdict'), btn.getAttribute('data-needs-text') === '1', ta ? ta.value : '',
      { textVerdict: btn.getAttribute('data-text-verdict') || '', noText: btn.getAttribute('data-no-text') === '1' });
    if (!req.body) {
      if (line) { line.textContent = req.why; }
      if (ta) { ta.focus(); }
      return;
    }
    var buttons = box.querySelectorAll('.q-send');
    buttons.forEach(function (b) { b.disabled = true; });
    if (line) { line.textContent = 'Asking wavego…'; }
    fetch(box.getAttribute('data-path'), {
      method: 'POST',
      cache: 'no-store',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json', 'X-Wavego-Token': token() },
      body: JSON.stringify(req.body)
    }).then(function (r) {
      return r.json().catch(function () { return null; }).then(function (b) {
        if (line) { line.textContent = resultText(r.ok, r.status, b); }
        if (r.ok) {
          delete drafts[item.getAttribute('data-id')];
          if (ta) { ta.value = ''; ta.disabled = true; }
          item.classList.add('q-answered');
          refreshBadge();
          return;
        }
        buttons.forEach(function (x) { x.disabled = false; });
      });
    }, function () {
      if (line) { line.textContent = 'The page could not reach wavego serve; nothing was sent.'; }
      buttons.forEach(function (x) { x.disabled = false; });
    });
  }

  // postJSON answers {ok, body}; it never rejects.
  function postJSON(url, body) {
    return fetch(url, {
      method: 'POST',
      cache: 'no-store',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json', 'X-Wavego-Token': token() },
      body: JSON.stringify(body)
    }).then(function (r) {
      return r.json().catch(function () { return null; }).then(function (b) {
        return { ok: r.ok, body: b || {}, error: r.ok ? '' : resultText(false, r.status, b) };
      });
    }, function () { return { ok: false, body: {}, error: 'The page could not reach wavego serve.' }; });
  }

  // runBulk sends the ids in as many requests as it takes, one after the other, and gives what was done and what
  // was refused; error is why it stopped early, or ''.
  function runBulk(action, ids) {
    var all = { done: [], refused: [], error: '' };
    return chunks(ids, 500).reduce(function (before, part) {
      return before.then(function () {
        if (all.error) { return; }
        var q = bulkRequest(action, part);
        return postJSON(q.url, q.body).then(function (r) {
          if (!r.ok) { all.error = r.error; return; }
          (r.body.done || []).forEach(function (d) { all.done.push(typeof d === 'string' ? d : d.id); });
          all.refused = all.refused.concat(r.body.refused || []);
        });
      });
    }, Promise.resolve()).then(function () { return all; });
  }

  // showDone shows or hides the questions a bulk button was done with; the next refresh brings the page's own state.
  function showDone(ids, gone) {
    ids.forEach(function (id) {
      var q = document.getElementById(id);
      if (q && q.classList.contains('question')) { q.hidden = gone; }
      if (gone) { delete drafts[id]; }
    });
  }

  function bulk(btn) {
    var box = btn.closest('.q-bulk'), line = box ? box.querySelector('.q-bulk-result') : null;
    var action = btn.getAttribute('data-bulk'), ids = idsOf(btn.getAttribute('data-ids'));
    if (!line || btn.disabled || ids.length === 0) { return; }
    btn.disabled = true;
    line.textContent = 'Asking wavego…';
    runBulk(action, ids).then(function (all) {
      btn.disabled = false;
      btn.hidden = all.done.length > 0;
      line.textContent = (all.done.length > 0 || !all.error ? bulkText(action, all.done.length, all.refused) + ' ' : '') + all.error;
      showDone(all.done, true);
      refreshBadge();
      if (action !== 'hide' || all.done.length === 0) { return; }
      var undo = document.createElement('button');
      undo.type = 'button';
      undo.className = 'btn btn-quiet btn-small';
      undo.textContent = 'Undo';
      undo.addEventListener('click', function () {
        undo.disabled = true;
        runBulk('restore', all.done).then(function (back) {
          line.textContent = back.error || bulkText('restore', back.done.length, back.refused);
          showDone(back.done, false);
          refreshBadge();
        });
      });
      line.appendChild(undo);
    });
  }

  // grow makes a text box as tall as its text where the browser does not (field-sizing).
  function grow(ta) {
    if (!ta.style || (window.CSS && CSS.supports && CSS.supports('field-sizing', 'content'))) { return; }
    ta.style.height = 'auto';
    ta.style.height = (ta.scrollHeight + 2) + 'px';
  }

  // Listeners on the document survive the shared refresh replacing the sections.
  document.addEventListener('click', function (ev) {
    var t = ev.target;
    if (!t || !t.classList) { return; }
    if (t.classList.contains('q-send')) { send(t); }
    if (t.classList.contains('q-bulk-do')) { bulk(t); }
    if (t.classList.contains('q-ask')) {
      var sure = t.nextElementSibling;
      if (sure && sure.classList.contains('q-bulk-do')) {
        sure.hidden = !sure.hidden;
        t.setAttribute('aria-expanded', sure.hidden ? 'false' : 'true');
      }
    }
  });
  document.addEventListener('keydown', function (ev) {
    var t = ev.target;
    if (!t || !t.classList || !t.classList.contains('q-input') || !sendKey(ev)) { return; }
    var item = t.closest('.question');
    var btn = item ? item.querySelector('.q-enter') : null;
    if (btn) { ev.preventDefault(); send(btn); }
  });
  document.addEventListener('input', function (ev) {
    var t = ev.target;
    if (!t || !t.classList || !t.classList.contains('q-input')) { return; }
    var item = t.closest('.question');
    if (item) { drafts[item.getAttribute('data-id')] = t.value; }
    grow(t);
  });

  var body = document.body;
  function period() {
    var live = body.getAttribute('data-live') === '1';
    return (live ? Number(body.getAttribute('data-poll-live')) || 3000 : Number(body.getAttribute('data-poll-idle')) || 15000);
  }
  function tick() {
    setTimeout(function () { refreshBadge().then(tick, tick); }, period());
  }

  if (window.wavego && window.wavego.onRefresh) {
    window.wavego.onRefresh(function () { restoreDrafts(document); fill(); });
  }
  fill();
  refreshBadge().then(tick, tick);
})();
