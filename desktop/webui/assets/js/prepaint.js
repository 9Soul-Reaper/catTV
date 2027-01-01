// Pre-paint theme: runs synchronously before the stylesheet so the first
// paint already uses the stored theme/accent and never flashes white.
// Extracted from an inline <script> so the page can ship a strict CSP.
(function () {
  try {
    var t = localStorage.getItem('mj-theme') || 'dark';
    var dark = t !== 'light';
    document.documentElement.dataset.theme = dark ? 'dark' : 'light';
    if (!localStorage.getItem('mj-theme')) document.documentElement.dataset.theme = 'dark';
    var a = localStorage.getItem('mj-accent');
    if (a) document.documentElement.dataset.accent = a;
    var g = localStorage.getItem('mj-glass');
    if (g) document.documentElement.style.setProperty('--glass-scale', g);
  } catch (e) {}
})();
