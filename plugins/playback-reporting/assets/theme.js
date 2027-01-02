/* 与 NovaEmby Web 实时同步明暗主题、界面密度与主题色变量（同源 iframe 自动跟随，独立窗口可手动切换） */
(function () {
  var VARS = [
    '--bg', '--bg-elev', '--surface', '--surface-2', '--surface-3',
    '--text', '--text-2', '--text-3', '--border', '--border-strong',
    '--accent', '--accent-contrast', '--accent-soft',
    '--danger', '--danger-soft', '--success', '--success-soft',
    '--warning', '--warning-soft', '--shadow', '--font', '--font-mono'
  ];

  var root = document.documentElement;
  var inIframe = false;
  try {
    inIframe = window.self !== window.top && !!window.parent && !!window.parent.document;
  } catch (_) {
    inIframe = false;
  }

  function emitThemeChange() {
    window.dispatchEvent(new CustomEvent('pr:theme-changed'));
  }

  function syncFromParent() {
    try {
      var pRoot = window.parent.document.documentElement;
      if (!pRoot) return false;
      var theme = pRoot.getAttribute('data-theme');
      if (theme === 'dark' || theme === 'light') {
        root.setAttribute('data-theme', theme);
      }
      var density = pRoot.getAttribute('data-density');
      if (density) {
        root.setAttribute('data-density', density);
      } else {
        root.removeAttribute('data-density');
      }
      var cs = window.parent.getComputedStyle(pRoot);
      for (var i = 0; i < VARS.length; i++) {
        var name = VARS[i];
        var val = cs.getPropertyValue(name);
        if (val && val.trim()) {
          root.style.setProperty(name, val.trim());
        }
      }
      emitThemeChange();
      return true;
    } catch (_) {
      return false;
    }
  }

  function applyStandaloneTheme(mode) {
    if (mode !== 'dark' && mode !== 'light') {
      mode = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
    }
    root.setAttribute('data-theme', mode);
    try { localStorage.setItem('pr.standalone_theme', mode); } catch (_) {}
    emitThemeChange();
  }

  window.__PRTheme = {
    inIframe: inIframe,
    toggle: function () {
      var next = root.getAttribute('data-theme') === 'dark' ? 'light' : 'dark';
      applyStandaloneTheme(next);
    },
    current: function () {
      return root.getAttribute('data-theme') === 'dark' ? 'dark' : 'light';
    },
    cssVar: function (name, fallback) {
      var v = getComputedStyle(root).getPropertyValue(name);
      return (v && v.trim()) || fallback;
    }
  };

  if (inIframe && syncFromParent()) {
    document.addEventListener('DOMContentLoaded', function () {
      document.body.classList.add('in-iframe');
    });
    try {
      var mo = new MutationObserver(function () { syncFromParent(); });
      mo.observe(window.parent.document.documentElement, {
        attributes: true,
        attributeFilter: ['data-theme', 'data-density', 'style', 'class']
      });
    } catch (_) {}
  } else {
    var saved = '';
    try { saved = localStorage.getItem('pr.standalone_theme') || ''; } catch (_) {}
    applyStandaloneTheme(saved);
    if (window.matchMedia) {
      window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', function () {
        var cur = '';
        try { cur = localStorage.getItem('pr.standalone_theme') || ''; } catch (_) {}
        if (!cur) applyStandaloneTheme('');
      });
    }
  }
})();
