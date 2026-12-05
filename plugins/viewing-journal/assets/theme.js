(() => {
  const key = "novaemby.viewing-journal.theme";
  const root = document.documentElement;
  if (window.self !== window.top) root.dataset.embedded = "";
  function apply(value) {
    const light = value === "light";
    root.dataset.theme = light ? "light" : "dark";
    document.querySelector('meta[name="theme-color"]').content = light ? "#f3f5f9" : "#15181e";
    const button = document.getElementById("theme");
    if (!button) return;
    button.textContent = light ? "深色" : "浅色";
    button.setAttribute("aria-label", light ? "切换到深色" : "切换到浅色");
  }
  let saved;
  try { saved = localStorage.getItem(key); } catch {}
  apply(saved || (matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark"));
  window.journalTheme = {
    sync() { apply(root.dataset.theme); },
    toggle() {
      const next = root.dataset.theme === "light" ? "dark" : "light";
      apply(next);
      try { localStorage.setItem(key, next); } catch {}
    },
  };
})();
