// Bundled connect page. Runs only from the local app origin; the only IPC it
// can call is what capabilities/main-local.json grants. All dynamic text is
// written with textContent (eslint forbids innerHTML).
(function () {
  "use strict";
  const invoke = window.__TAURI__.core.invoke;
  const form = document.getElementById("form");
  const input = document.getElementById("server");
  const error = document.getElementById("error");
  const submit = document.getElementById("submit");
  const version = document.getElementById("version");

  function showError(message) {
    error.textContent = message;
    error.hidden = !message;
  }

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    showError("");
    submit.disabled = true;
    try {
      // On success the shell navigates this window to the server.
      await invoke("set_server_url", { url: input.value });
    } catch (e) {
      showError(e && e.message ? e.message : "Could not save the server URL.");
      submit.disabled = false;
    }
  });

  async function init() {
    const params = new URLSearchParams(window.location.search);
    const prefill = params.get("prefill");
    try {
      const current = await invoke("get_server_url");
      input.value = prefill || current || "";
      const info = await invoke("app_info");
      version.textContent = "Herbie Desktop " + info.version;
    } catch {
      showError("Could not load settings.");
    }
    input.focus();
    await invoke("report_ready").catch(() => {});
  }

  init();
})();
