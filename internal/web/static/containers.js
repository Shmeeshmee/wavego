// containers.js fills <section id="containers" data-run="…" data-pkg="…"> with the containers panel, the
// fragment GET /runs/<run>/<pkg>/containers (data-pkg="" asks for every package of the run as "all"). A link
// in the panel with data-containers-url opens a log, switches to errors only or closes the log; the panel is
// asked again after every refresh of the page, with the log that is open.
(function () {
  "use strict";

  var current = ""; // the panel's address with the open log, "" for the list alone
  var html = "";    // the last panel shown, put back at once when a refresh empties the section
  var seq = 0;     // the latest request; an older answer is dropped

  function section() { return document.getElementById("containers"); }

  function base(sec) {
    var pkg = sec.getAttribute("data-pkg") || "all";
    return "/runs/" + encodeURIComponent(sec.getAttribute("data-run") || "") + "/" + encodeURIComponent(pkg) + "/containers";
  }

  // Only an address of this panel is ever fetched.
  function ours(sec, url) {
    return typeof url === "string" && url.indexOf(base(sec)) === 0;
  }

  function show(sec, text) {
    var old = sec.querySelector("pre.log");
    var atEnd = !old || old.scrollTop + old.clientHeight >= old.scrollHeight - 4;
    var top = old ? old.scrollTop : 0;
    sec.innerHTML = text;
    var pre = sec.querySelector("pre.log");
    if (pre) pre.scrollTop = atEnd ? pre.scrollHeight : top;
  }

  function load() {
    var sec = section();
    if (!sec || !sec.getAttribute("data-run")) return;
    if (!sec.firstElementChild && html) show(sec, html);
    var mine = ++seq;
    var url = current && ours(sec, current) ? current : base(sec);
    fetch(url, { headers: { Accept: "text/html" }, credentials: "same-origin", cache: "no-store" })
      .then(function (res) { return res.text(); })
      .then(function (text) {
        if (mine !== seq) return;
        html = text;
        var now = section();
        if (now) show(now, text);
      })
      .catch(function () {
        var now = section();
        if (mine === seq && now && !html) {
          now.innerHTML = '<div class="panel"><h2>Containers</h2><p class="empty">The containers could not be loaded; the page will try again at its next refresh.</p></div>';
        }
      });
  }

  document.addEventListener("click", function (ev) {
    var sec = section();
    var a = ev.target && ev.target.closest ? ev.target.closest("[data-containers-url]") : null;
    if (!sec || !a || !sec.contains(a)) return;
    var url = a.getAttribute("data-containers-url");
    if (!ours(sec, url)) return;
    ev.preventDefault();
    current = url === base(sec) ? "" : url;
    load();
  });

  if (window.wavego && typeof window.wavego.onRefresh === "function") {
    window.wavego.onRefresh(function () { load(); });
  }
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", load);
  } else {
    load();
  }
})();
