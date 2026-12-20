// timeline.js fills <section id="timeline" data-run="…"> on the run page with the fragment
// GET /runs/<run>/timeline (the summary, the forecast and the timeline drawn by the server as SVG), and asks
// for it again after every refresh of the page. It draws nothing itself.
(function () {
  "use strict";

  var html = ""; // the last fragment shown, put back at once when a refresh empties the section
  var seq = 0;   // the latest request; an older answer is dropped

  function section() { return document.getElementById("timeline"); }

  function load() {
    var sec = section();
    if (!sec || !sec.getAttribute("data-run")) return;
    if (!sec.firstElementChild && html) sec.innerHTML = html;
    var mine = ++seq;
    var url = "/runs/" + encodeURIComponent(sec.getAttribute("data-run")) + "/timeline";
    fetch(url, { headers: { Accept: "text/html" }, credentials: "same-origin", cache: "no-store" })
      .then(function (res) { return res.text(); })
      .then(function (text) {
        if (mine !== seq) return;
        html = text;
        var now = section();
        if (now) now.innerHTML = text;
      })
      .catch(function () {
        var now = section();
        if (mine === seq && now && !html) {
          now.innerHTML = '<div class="panel"><h2>Timeline</h2><p class="empty">The timeline could not be loaded; the page will try again at its next refresh.</p></div>';
        }
      });
  }

  if (window.wavego && typeof window.wavego.onRefresh === "function") {
    window.wavego.onRefresh(function () { load(); });
  }
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", load);
  } else {
    load();
  }
})();
