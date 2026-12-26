// wavego page: Remove, its Undo, the bar of the picked rows, and Restore (v2.28 SPEC S1), loaded on every page. The
// parts "remove" and "pick" of templates/parts.html place the buttons (data-remove) and the checkboxes (data-pick),
// each with data-project and data-id; what goes away is the nearest [data-removable]. The server checks everything.
//
// Remove acts at once: the row folds into "Removed. Undo", which goes after 8 seconds or with the page's next
// refresh. A refresh that was on its way before the removal still has the row: every row added to the page is looked
// at before it is painted, and one just removed stays hidden. A refusal is shown in its row.
//
// wavego.removeItems(items) removes several things, [{kind, project, id}], for a page's own button ("Remove all"); it
// folds their rows and gives a promise of the server's answer {done, refused, status}.
(function () {
  'use strict';

  var UNDO_MS = 8000;   // how long Undo stays
  var STALE_MS = 30000; // how long an answer from before a removal may still arrive
  var MAX = 500;        // items in one request (hidden.go)
  var LOST = 'The page could not reach wavego serve; try again.';

  // keyOf names an item in the script; the project tells only plans and tickets apart, as in internal/hidden.
  function keyOf(it) {
    return [it.kind, it.kind === 'plan' || it.kind === 'ticket' ? it.project || '' : '', it.id].join('\n');
  }

  // itemOf reads the item of a button or checkbox, attr being the attribute with its kind.
  function itemOf(el, attr) {
    return { kind: el.getAttribute(attr), project: el.getAttribute('data-project') || '', id: el.getAttribute('data-id') || '' };
  }

  // chunks cuts a list into requests the server takes.
  function chunks(list, n) {
    var out = [];
    for (var i = 0; i < list.length; i += n) { out.push(list.slice(i, i + n)); }
    return out;
  }

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { keyOf: keyOf, itemOf: itemOf, chunks: chunks };
  }
  if (typeof document === 'undefined') { return; }

  var wavego = window.wavego = window.wavego || {};
  var gone = {};   // key -> until when a row of it that arrives is hidden
  var picked = {}; // key -> item
  var bar = null, trouble = ''; // the bar, and what went wrong at its last Remove

  function each(list, fn) { Array.prototype.forEach.call(list, fn); }

  // send posts one action, in as many requests as it needs, and joins the answers.
  function send(action, items) {
    var all = { done: [], refused: [], status: '' };
    return chunks(items, MAX).reduce(function (p, part) {
      return p.then(function () {
        return wavego.postJSON('/api/hidden', { action: action, items: part }).then(function (a) {
          all.done = all.done.concat(a.done || []);
          all.refused = all.refused.concat(a.refused || []);
          all.status = a.status || '';
        });
      });
    }, Promise.resolve()).then(function () { return all; });
  }

  function why(err) { return err && err.message && !(err instanceof TypeError) ? err.message : LOST; }

  // rowOf is what goes away with a button: the nearest [data-removable], else the row or list item around it.
  function rowOf(el) { return el.closest('[data-removable]') || el.closest('tr') || el.closest('li') || el.parentNode; }

  // rows are the rows of the page that carry an item, by its button or its checkbox.
  function rowsOf(root, key, attrs) {
    var out = [];
    attrs.forEach(function (attr) {
      each(root.querySelectorAll('[' + attr + ']'), function (el) {
        if (keyOf(itemOf(el, attr)) !== key) { return; }
        var row = rowOf(el);
        if (out.indexOf(row) < 0) { out.push(row); }
      });
    });
    return out;
  }

  // say shows a refusal in the row of a button, in place of an earlier one; '' takes it away.
  function say(row, near, text) {
    var old = row.querySelector('.remove-refusal');
    if (old) { old.parentNode.removeChild(old); }
    if (!text) { return; }
    var p = document.createElement('p');
    p.className = 'error remove-refusal';
    p.setAttribute('role', 'alert');
    p.textContent = text;
    (near && near.parentNode ? near.parentNode : row).appendChild(p);
  }

  // fold hides a row and puts a line in its place, with Undo when undo is given; the line and the row go after
  // UNDO_MS. The line's element fits where the row was: a row of a table, an item of a list, or a block.
  function fold(row, text, undo) {
    var tag = row.tagName === 'TR' || row.tagName === 'LI' ? row.tagName.toLowerCase() : 'div';
    var line = document.createElement(tag), box = line;
    if (tag === 'tr') {
      box = document.createElement('td');
      box.setAttribute('colspan', String(row.children.length || 1));
      line.appendChild(box);
    }
    line.className = 'removed-line';
    var words = document.createElement('span');
    words.setAttribute('role', 'status');
    words.textContent = text + ' ';
    box.appendChild(words);
    var timer = setTimeout(function () {
      [line, row].forEach(function (el) { if (el.parentNode) { el.parentNode.removeChild(el); } });
    }, UNDO_MS);
    if (undo) {
      var b = document.createElement('button');
      b.type = 'button';
      b.className = 'btn btn-small';
      b.textContent = 'Undo';
      b.addEventListener('click', function (ev) {
        ev.preventDefault();
        clearTimeout(timer);
        b.disabled = true;
        undo().then(function () {
          if (line.parentNode) { line.parentNode.removeChild(line); }
          row.hidden = false;
          var again = row.querySelector('[data-remove]');
          if (again) { again.disabled = false; again.focus({ preventScroll: true }); }
        }, function (err) {
          b.disabled = false;
          words.textContent = why(err) + ' ';
        });
      });
      box.appendChild(b);
      line.undoButton = b;
    }
    row.parentNode.insertBefore(line, row);
    row.hidden = true;
    return line;
  }

  // hide removes items. held says that the focus was on what asked for it; it then goes to the first Undo, as a
  // button that is disabled or gone loses it.
  function hide(items, held) {
    return send('hide', items).then(function (a) {
      a.done.forEach(function (it) {
        var key = keyOf(it);
        gone[key] = Date.now() + STALE_MS;
        delete picked[key];
        rowsOf(document, key, ['data-remove', 'data-pick']).forEach(function (row) {
          if (row.hidden) { return; }
          held = held || row.contains(document.activeElement);
          var line = fold(row, 'Removed.', function () {
            return send('restore', [it]).then(function () {
              delete gone[key];
              each(row.querySelectorAll('[data-pick]'), function (c) { c.checked = false; });
            });
          });
          if (held) { line.undoButton.focus(); held = false; }
        });
      });
      a.refused.forEach(function (it) {
        rowsOf(document, keyOf(it), ['data-remove', 'data-pick']).forEach(function (row) {
          say(row, row.querySelector('[data-remove]'), it.error);
        });
      });
      trouble = '';
      drawBar();
      return a;
    });
  }
  wavego.removeItems = hide;

  function removeOne(btn) {
    var row = rowOf(btn);
    say(row, btn, '');
    var held = document.activeElement === btn;
    btn.disabled = true;
    hide([itemOf(btn, 'data-remove')], held).then(function () { btn.disabled = false; }, function (err) {
      btn.disabled = false;
      say(row, btn, why(err));
    });
  }

  // ---- the bar of the picked rows

  function button(text, cls, fn) {
    var b = document.createElement('button');
    b.type = 'button';
    b.className = cls;
    b.textContent = text;
    b.addEventListener('click', fn);
    return b;
  }

  function makeBar() {
    bar = document.createElement('div');
    bar.className = 'pick-bar';
    bar.setAttribute('role', 'region');
    bar.setAttribute('aria-label', 'Selected rows');
    var words = document.createElement('span');
    words.setAttribute('role', 'status');
    bar.appendChild(words);
    bar.words = words;
    bar.go = button('Remove', 'btn btn-primary', function () {
      var items = Object.keys(picked).map(function (k) { return picked[k]; });
      var held = document.activeElement === bar.go;
      bar.go.disabled = true;
      hide(items, held).then(function () { bar.go.disabled = false; }, function (err) {
        bar.go.disabled = false;
        trouble = why(err);
        drawBar();
      });
    });
    bar.appendChild(bar.go);
    bar.appendChild(button('Clear', 'btn', function () {
      picked = {};
      trouble = '';
      each(document.querySelectorAll('[data-pick]'), function (c) { c.checked = false; });
      drawBar();
    }));
    document.body.appendChild(bar);
  }

  // drawBar shows how many rows are picked, and what went wrong; no bar without a picked row.
  function drawBar() {
    var n = Object.keys(picked).length;
    if (!bar) {
      if (!n) { return; }
      makeBar();
    }
    bar.hidden = n === 0;
    var text = n + ' selected' + (trouble ? '. ' + trouble : '');
    if (bar.words.textContent !== text) { bar.words.textContent = text; }
  }

  // ---- the Removed page

  function restore(items) {
    return send('restore', items).then(function (a) {
      a.done.forEach(function (it) {
        var key = keyOf(it);
        delete gone[key];
        rowsOf(document, key, ['data-restore']).forEach(function (row) { if (!row.hidden) { fold(row, 'Restored.', null); } });
      });
      return a;
    });
  }

  function restoreOne(btn) {
    var row = rowOf(btn);
    say(row, btn, '');
    btn.disabled = true;
    restore([itemOf(btn, 'data-restore')]).then(null, function (err) {
      btn.disabled = false;
      say(row, btn, why(err));
    });
  }

  // restoreAll asks in the button itself, and acts on the second click within UNDO_MS.
  function restoreAll(btn) {
    if (!btn.wavegoAsked) {
      var was = btn.textContent;
      btn.wavegoAsked = true;
      btn.textContent = btn.getAttribute('data-confirm') || 'Restore all?';
      setTimeout(function () { btn.wavegoAsked = false; btn.textContent = was; }, UNDO_MS);
      return;
    }
    var items = [];
    each(document.querySelectorAll('[data-restore="' + btn.getAttribute('data-restore-all') + '"]'), function (b) {
      if (!rowOf(b).hidden) { items.push(itemOf(b, 'data-restore')); }
    });
    if (!items.length) { return; }
    btn.disabled = true;
    say(btn.parentNode, btn, '');
    restore(items).then(null, function (err) {
      btn.disabled = false;
      say(btn.parentNode, btn, why(err));
    });
  }

  // ---- what a refresh brings

  // settle hides the rows of what was just removed, checks the boxes of what is picked, and forgets a picked row
  // that left the page. It runs after every change of the page, before it is painted.
  function settle() {
    var now = Date.now(), here = {};
    Object.keys(gone).forEach(function (k) { if (gone[k] < now) { delete gone[k]; } });
    ['data-remove', 'data-pick'].forEach(function (attr) {
      each(document.querySelectorAll('[' + attr + ']'), function (el) {
        var key = keyOf(itemOf(el, attr));
        if (gone[key]) {
          var row = rowOf(el);
          if (!row.hidden) { row.hidden = true; }
          return;
        }
        if (attr !== 'data-pick') { return; }
        here[key] = true;
        if (picked[key] && !el.checked) { el.checked = true; }
      });
    });
    Object.keys(picked).forEach(function (k) { if (!here[k]) { delete picked[k]; } });
    drawBar();
  }

  // Listeners on the document survive the shared refresh replacing the sections.
  document.addEventListener('click', function (ev) {
    var t = ev.target && ev.target.closest ? ev.target.closest('[data-remove], [data-restore], [data-restore-all]') : null;
    if (!t || t.disabled) { return; }
    ev.preventDefault(); // a button in a summary does not open it
    if (t.hasAttribute('data-remove')) { removeOne(t); } else if (t.hasAttribute('data-restore')) { restoreOne(t); } else { restoreAll(t); }
  });
  document.addEventListener('change', function (ev) {
    var t = ev.target;
    if (!t || !t.hasAttribute || !t.hasAttribute('data-pick')) { return; }
    var it = itemOf(t, 'data-pick');
    trouble = '';
    if (t.checked) { picked[keyOf(it)] = it; } else { delete picked[keyOf(it)]; }
    drawBar();
  });
  if (typeof MutationObserver !== 'undefined') {
    new MutationObserver(settle).observe(document.body, { childList: true, subtree: true });
  }
}());
