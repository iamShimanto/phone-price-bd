// ByteFlyo Shop — tiny client script: theme toggle + toasts.
// No framework, no tracking. Theme is stored in localStorage; default is
// the operating system's preference (handled by the CSS media query).

(function () {
  var root = document.documentElement;
  var KEY = "ppbd-theme";

  // Apply a stored theme choice on load (system default when none stored).
  try {
    var saved = localStorage.getItem(KEY);
    if (saved === "dark" || saved === "light") {
      root.setAttribute("data-theme", saved);
    }
  } catch (e) { /* private mode: theme just follows the system */ }

  function currentTheme() {
    var t = root.getAttribute("data-theme");
    if (t) return t;
    return window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  }

  var toggle = document.getElementById("theme-toggle");
  if (toggle) {
    toggle.addEventListener("click", function () {
      var next = currentTheme() === "dark" ? "light" : "dark";
      root.setAttribute("data-theme", next);
      try { localStorage.setItem(KEY, next); } catch (e) { /* ignore */ }
    });
  }

  // Toast: showToast("message") shows a pill at the bottom for 3.5s.
  var toastEl = document.getElementById("toast");
  var timer = null;
  window.showToast = function (msg) {
    if (!toastEl || !msg) return;
    toastEl.textContent = msg;
    toastEl.classList.add("show");
    if (timer) clearTimeout(timer);
    timer = setTimeout(function () { toastEl.classList.remove("show"); }, 3500);
  };

  // HTMX: the server sends {"toast": "..."} via HX-Trigger after actions
  // such as setting a launch alert.
  if (window.htmx) {
    document.body.addEventListener("htmx:afterRequest", function (e) {
      var trigger = e.detail && e.detail.xhr && e.detail.xhr.getResponseHeader("HX-Trigger");
      if (!trigger) return;
      try {
        var data = JSON.parse(trigger);
        if (data && data.toast) window.showToast(data.toast);
      } catch (err) { /* not a JSON trigger */ }
    });
  }
})();
