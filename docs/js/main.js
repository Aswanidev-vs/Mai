/* Mai — one greeting, one signal family. No framework. */
(function () {
  'use strict';

  var reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)');
  var nav = document.getElementById('nav');
  var toggle = document.getElementById('mobileToggle');
  var links = document.getElementById('navLinks');

  /* --- Nav --- */
  function syncNav() {
    nav.classList.toggle('scrolled', window.scrollY > 8);
  }
  window.addEventListener('scroll', syncNav, { passive: true });
  syncNav();

  function setMenu(open) {
    links.classList.toggle('is-open', open);
    toggle.setAttribute('aria-expanded', String(open));
    toggle.setAttribute('aria-label', open ? 'Close menu' : 'Open menu');
  }
  toggle.addEventListener('click', function () {
    setMenu(!links.classList.contains('is-open'));
  });
  links.addEventListener('click', function (event) {
    if (event.target.closest('a')) setMenu(false);
  });
  document.addEventListener('keydown', function (event) {
    if (event.key === 'Escape') setMenu(false);
  });
  window.addEventListener('resize', function () {
    if (window.innerWidth > 640) setMenu(false);
  });

  /* --- Wake her: one state machine, reused by ring and transcript --- */
  var wakeBtn = document.getElementById('wakeBtn');
  var stage = document.getElementById('stage');
  var stateLabel = document.getElementById('stateLabel');
  var youText = document.getElementById('youText');
  var maiText = document.getElementById('maiText');
  var transcript = document.querySelector('.transcript');
  var timers = [];
  var reply = 'I heard you. I run right here on your machine, so nothing you said left this room. What should I open?';

  function later(fn, ms) {
    timers.push(setTimeout(fn, ms));
  }

  function clearTimers() {
    timers.forEach(clearTimeout);
    timers = [];
  }

  function setState(name) {
    stage.setAttribute('data-state', name);
    stateLabel.textContent = name;
    stateLabel.setAttribute('data-live', name);
    transcript.classList.toggle('is-speaking', name === 'speaking');
  }

  function type(text) {
    maiText.textContent = '';
    var caret = document.createElement('span');
    caret.className = 'caret';
    caret.setAttribute('aria-hidden', 'true');
    maiText.appendChild(caret);
    var i = 0;
    (function step() {
      if (i >= text.length) {
        caret.remove();
        return;
      }
      caret.before(document.createTextNode(text.charAt(i)));
      i += 1;
      later(step, 26);
    })();
  }

  function wake() {
    if (wakeBtn.disabled) return;
    clearTimers();
    wakeBtn.disabled = true;
    wakeBtn.classList.add('is-listening');
    youText.textContent = '“Mai, are you there?”';
    maiText.textContent = '';
    setState('listening');

    if (reduceMotion.matches) {
      setState('idle');
      maiText.textContent = reply;
      wakeBtn.disabled = false;
      wakeBtn.classList.remove('is-listening');
      wakeBtn.querySelector('.btn-label').textContent = 'Wake again';
      return;
    }

    later(function () {
      setState('thinking');
    }, 900);

    later(function () {
      setState('speaking');
      type(reply);
    }, 1800);

    later(function () {
      setState('idle');
      wakeBtn.disabled = false;
      wakeBtn.classList.remove('is-listening');
      wakeBtn.querySelector('.btn-label').textContent = 'Wake again';
    }, 1800 + reply.length * 26 + 1400);
  }

  if (wakeBtn && stage && stateLabel && youText && maiText && transcript) {
    wakeBtn.addEventListener('click', wake);
  }

  /* --- Copy the setup commands --- */
  var copyBtn = document.getElementById('copyBtn');
  var cmdText = document.getElementById('cmdText');
  var copyTimer;

  function flashCopy(label) {
    copyBtn.textContent = label;
    clearTimeout(copyTimer);
    copyTimer = setTimeout(function () { copyBtn.textContent = 'Copy'; }, 1800);
  }

  function fallbackCopy(text) {
    var field = document.createElement('textarea');
    field.value = text;
    field.setAttribute('readonly', '');
    field.style.position = 'fixed';
    field.style.opacity = '0';
    document.body.appendChild(field);
    field.select();
    var ok = document.execCommand('copy');
    field.remove();
    return ok;
  }

  if (copyBtn && cmdText) {
    copyBtn.addEventListener('click', function () {
      var text = cmdText.textContent.trim();
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(
          function () { flashCopy('Copied'); },
          function () { flashCopy(fallbackCopy(text) ? 'Copied' : 'Select it'); }
        );
      } else {
        flashCopy(fallbackCopy(text) ? 'Copied' : 'Select it');
      }
    });
  }

  /* --- One reveal, shared by every section --- */
  var revealTargets = document.querySelectorAll(
    '.head, .f, .step, .terminal, .table, .cta-copy, .cta-stage'
  );

  if (reduceMotion.matches || !('IntersectionObserver' in window)) {
    revealTargets.forEach(function (el) { el.classList.add('in'); });
  } else {
    var observer = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) {
        if (entry.isIntersecting) {
          entry.target.classList.add('in');
          observer.unobserve(entry.target);
        }
      });
    }, { threshold: 0.1, rootMargin: '0px 0px -40px 0px' });

    revealTargets.forEach(function (el) {
      el.classList.add('reveal');
      observer.observe(el);
    });
  }
})();
