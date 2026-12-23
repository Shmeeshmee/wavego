// wavego page: the questions to the owner (v2.12 SPEC Q9). On every page it keeps the navigation's badge, the
// count of questions waiting on you, at the page's refresh period. It fills the questions part of the run
// page (above its report) and of the Tickets page from the view's fragment (/questions?part=list). And it sends every answer box:
// a click on its button, or Ctrl+Enter in its text, posts {text, verdict} with the page's token to the box's
// address and shows the answer in words under the box: what answering did, or why it was refused. What is
// typed in a box survives the page's refresh. The server checks everything.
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

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { sendKey: sendKey, resultText: resultText, request: request, blocking: blocking, fragmentURL: fragmentURL };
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

  // Listeners on the document survive the shared refresh replacing the sections.
  document.addEventListener('click', function (ev) {
    var t = ev.target;
    if (t && t.classList && t.classList.contains('q-send')) { send(t); }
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
