// Bundled offline screen. Shown instead of a blank webview error page when
// the configured server does not answer. Local origin only; the IPC it can
// call is what capabilities/main-local.json grants. All dynamic text is
// written with textContent (eslint forbids innerHTML).
(function () {
  "use strict";
  var invoke = window.__TAURI__.core.invoke;
  var host = document.getElementById("server-host");
  var retry = document.getElementById("retry");
  var change = document.getElementById("change");
  var error = document.getElementById("error");
  var version = document.getElementById("version");

  function showError(message) {
    error.textContent = message;
    error.hidden = !message;
  }

  retry.addEventListener("click", function () {
    showError("");
    retry.disabled = true;
    invoke("retry_connection")
      .then(function () {
        // Success: the shell has already navigated this window to the server.
      })
      .catch(function (e) {
        showError(
          e && e.message ? e.message : "Still unreachable. Try again later."
        );
        retry.disabled = false;
      });
  });

  change.addEventListener("click", function () {
    // The connect page with change=1 skips its auto-continue.
    window.location.href = "/index.html?change=1";
  });

  function init() {
    var server = new URLSearchParams(window.location.search).get("server");
    if (server) host.textContent = server;
    invoke("app_info")
      .then(function (info) {
        version.textContent = "Herbie Desktop " + info.version;
      })
      .catch(function () {});
    invoke("report_ready").catch(function () {});
  }

  init();
})();
