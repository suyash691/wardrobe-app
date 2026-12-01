document.addEventListener('submit', function (e) {
  var f = e.target;
  if (f.dataset && f.dataset.confirm && !window.confirm(f.dataset.confirm)) {
    e.preventDefault();
  }
});

document.addEventListener('change', function (e) {
  var el = e.target;
  if (!el.matches) return;
  if (el.matches('[data-autosubmit]') && el.form) {
    el.form.submit();
  }
  if (el.matches('[data-check-all]') && el.form) {
    var name = el.getAttribute('data-check-all');
    el.form.querySelectorAll('input[type=checkbox][name="' + name + '"]').forEach(function (box) {
      box.checked = el.checked;
    });
  }
});

document.addEventListener('click', function (e) {
  var el = e.target.closest && e.target.closest('[data-print]');
  if (el) window.print();
  document.querySelectorAll('details.menu[open]').forEach(function (menu) {
    if (!menu.contains(e.target)) menu.removeAttribute('open');
  });
});

document.addEventListener('keydown', function (e) {
  if (e.key !== 'Escape') return;
  document.querySelectorAll('details.menu[open]').forEach(function (menu) {
    menu.removeAttribute('open');
    menu.querySelector('summary').focus();
  });
});

if ('serviceWorker' in navigator) {
  navigator.serviceWorker.register('/sw.js').then(function (reg) {
    if (navigator.onLine && reg.active) reg.active.postMessage('replay');
  }).catch(function () {});
  window.addEventListener('online', function () {
    navigator.serviceWorker.ready.then(function (reg) { if (reg.active) reg.active.postMessage('replay'); });
  });
}
