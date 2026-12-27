(function () {
  var body = document.body;

  // ---------- toast ----------
  var toastEl = document.getElementById('toast'), toastTimer;
  function toast(msg) {
    toastEl.textContent = msg;
    toastEl.classList.add('show');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(function () { toastEl.classList.remove('show'); }, 3500);
  }
  body.addEventListener('htmx:responseError', function (e) {
    if (e.detail.requestConfig.verb !== 'get') toast(e.detail.xhr.responseText || 'That didn\'t work');
  });

  // ---------- autosave ----------
  // Answers are saved as you type, so the buzzer (or a refresh) loses nothing.
  var saveTimer, dirty = false;
  function save() {
    clearTimeout(saveTimer);
    var sheet = document.getElementById('sheet');
    if (!sheet || !dirty) return;
    dirty = false;
    var form = new URLSearchParams();
    sheet.querySelectorAll('input').forEach(function (i) { form.set(i.name, i.value); });
    fetch(sheet.dataset.save, { method: 'POST', body: form, keepalive: true })
      .catch(function () { // offline for a moment: try again shortly
        dirty = true;
        clearTimeout(saveTimer);
        saveTimer = setTimeout(save, 1500);
      });
  }
  document.addEventListener('input', function (e) {
    if (!e.target.closest('#sheet')) return;
    dirty = true;
    clearTimeout(saveTimer);
    saveTimer = setTimeout(save, 400);
  });
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Enter' || e.isComposing || !e.target.closest('#sheet')) return;
    e.preventDefault();
    var inputs = Array.from(document.querySelectorAll('#sheet .line input'));
    var next = inputs[inputs.indexOf(e.target) + 1];
    if (next) next.focus(); else e.target.blur();
  });

  // ---------- timer ----------
  // The server owns the clock; this only shows it, corrected for clock skew.
  var offset = 0, buzzed = 0;
  function sync() {
    var t = document.querySelector('.timer');
    if (t) offset = Number(t.dataset.now) - Date.now();
  }
  function tick() {
    var t = document.querySelector('.timer');
    if (!t) return;
    var dl = Number(t.dataset.deadline);
    var secs = Math.max(0, Math.ceil((dl - Date.now() - offset) / 1000));
    t.textContent = Math.floor(secs / 60) + ':' + String(secs % 60).padStart(2, '0');
    t.classList.toggle('low', secs <= 10);
    if (secs === 0 && buzzed !== dl) {
      buzzed = dl;
      save();
      document.querySelectorAll('#sheet .line input').forEach(function (i) { i.readOnly = true; });
      toast('Time! Pens down.');
    }
  }
  sync();
  tick();
  setInterval(tick, 250);

  // ---------- redraws ----------
  // The setup screen is redrawn when others change it; keep a half-typed house
  // category and its cursor.
  var kept = null;
  body.addEventListener('htmx:beforeRequest', function (e) {
    if (e.detail.elt.id === 'game' && document.hidden) e.preventDefault();
  });
  body.addEventListener('htmx:beforeSwap', function (e) {
    if (e.detail.target.id !== 'game') return;
    var i = document.getElementById('house-text');
    var added = /\/house$/.test(e.detail.pathInfo.requestPath);
    kept = i && { value: added ? '' : i.value, focus: document.activeElement === i, at: i.selectionStart };
  });
  body.addEventListener('htmx:afterSwap', function (e) {
    if (e.detail.target.id !== 'game') return;
    var i = document.getElementById('house-text');
    if (i && kept) {
      i.value = kept.value;
      if (kept.focus) { i.focus(); i.setSelectionRange(kept.at, kept.at); }
    }
    kept = null;
    sync();
    tick();
  });
  document.addEventListener('visibilitychange', function () {
    if (document.hidden) { save(); return; }
    var g = document.getElementById('game');
    if (g && window.htmx) htmx.trigger(g, 'refresh');
  });

  // ---------- home ----------
  // Name and code share one form, whose Enter key would otherwise mean Create.
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Enter' || e.target.id !== 'code') return;
    e.preventDefault();
    e.target.form.querySelector('[formaction="/join"]').click();
  });

  // ---------- invite link ----------
  document.addEventListener('click', function (e) {
    var b = e.target.closest('#copy-link');
    if (!b) return;
    var url = location.origin + b.dataset.path;
    if (navigator.clipboard) {
      navigator.clipboard.writeText(url).then(function () { toast('Invite link copied'); }, function () { prompt('Copy this link:', url); });
    } else {
      prompt('Copy this link:', url);
    }
  });
})();
