/* Mai — one aperture, one voice ribbon, one state machine. No framework. */
(function () {
  'use strict';

  var reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)');
  var toggle = document.getElementById('mobileToggle');
  var links = document.getElementById('navLinks');

  /* --- Navigation --- */
  function setMenu(open) {
    links.classList.toggle('is-open', open);
    toggle.setAttribute('aria-expanded', String(open));
    toggle.setAttribute('aria-label', open ? 'Close menu' : 'Open menu');
  }
  if (toggle && links) {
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
  }

  /* --- Voice ribbon: the single signal family, driven by the demo state --- */
  var wakeBtn = document.getElementById('wakeBtn');
  var transcript = document.getElementById('transcript');
  var stateLabel = document.getElementById('stateLabel');
  var youText = document.getElementById('youText');
  var maiText = document.getElementById('maiText');
  var ribbonPath = document.getElementById('ribbonPath');
  var ribbonNote = document.getElementById('ribbonNote');
  var timers = [];
  var frame = 0;
  var amplitude = 2;
  var targetAmplitude = 2;
  var phase = 0;

  var reply = 'I heard you. I run right here on your machine, so nothing you said left this room. What should I open?';
  var notes = {
    idle: 'waiting',
    listening: 'hearing you',
    thinking: 'working it out',
    speaking: 'talking'
  };

  function later(fn, ms) { timers.push(setTimeout(fn, ms)); }
  function clearTimers() {
    timers.forEach(clearTimeout);
    timers = [];
    if (frame) cancelAnimationFrame(frame);
    frame = 0;
  }

  function drawRibbon() {
    if (!ribbonPath) return;
    var width = 1000;
    var mid = 28;
    var d = '';
    for (var x = 0; x <= width; x += 10) {
      var env = Math.sin(Math.PI * x / width);
      var y = mid + env * amplitude * (
        0.62 * Math.sin(x * 0.024 + phase) +
        0.28 * Math.sin(x * 0.061 - phase * 1.7) +
        0.10 * Math.sin(x * 0.11 + phase * 0.6)
      );
      d += (x === 0 ? 'M' : 'L') + x + ' ' + y.toFixed(1) + ' ';
    }
    ribbonPath.setAttribute('d', d.trim());
  }

  function tick() {
    amplitude += (targetAmplitude - amplitude) * 0.08;
    phase += 0.09;
    drawRibbon();
    frame = requestAnimationFrame(tick);
  }

  function setState(name) {
    if (!transcript) return;
    transcript.setAttribute('data-state', name);
    if (stateLabel) { stateLabel.textContent = name; stateLabel.setAttribute('data-live', name); }
    if (ribbonNote) ribbonNote.textContent = notes[name];
    targetAmplitude = name === 'speaking' ? 21 : name === 'listening' ? 12 : name === 'thinking' ? 6 : 2;
  }

  function type(text) {
    if (!maiText) return;
    maiText.textContent = '';
    var caret = document.createElement('span');
    caret.className = 'caret';
    caret.setAttribute('aria-hidden', 'true');
    maiText.appendChild(caret);
    var i = 0;
    (function step() {
      if (i >= text.length) { caret.remove(); return; }
      caret.before(document.createTextNode(text.charAt(i)));
      i += 1;
      later(step, 26);
    })();
  }

  function finishWake() {
    setState('idle');
    if (wakeBtn) {
      wakeBtn.disabled = false;
      wakeBtn.classList.remove('is-listening');
      var label = wakeBtn.querySelector('.btn-label');
      if (label) label.textContent = 'Wake again';
    }
  }

  function wake() {
    if (!wakeBtn || wakeBtn.disabled) return;
    clearTimers();
    wakeBtn.disabled = true;
    wakeBtn.classList.add('is-listening');
    if (youText) youText.textContent = '\u201CMai, are you there?\u201D';
    if (maiText) maiText.textContent = '';
    setState('listening');
    drawRibbon();

    if (reduceMotion.matches) {
      setState('speaking');
      amplitude = targetAmplitude;
      drawRibbon();
      if (maiText) maiText.textContent = reply;
      finishWake();
      return;
    }

    frame = requestAnimationFrame(tick);
    later(function () { setState('thinking'); }, 850);
    later(function () { setState('speaking'); type(reply); }, 1650);
    later(finishWake, 1650 + reply.length * 26 + 1200);
  }

  if (wakeBtn && transcript && ribbonPath && stateLabel && youText && maiText) {
    setState('idle');
    drawRibbon();
    wakeBtn.addEventListener('click', wake);
  }

  /* --- Copy the setup commands --- */
  var copyBtn = document.getElementById('copyBtn');
  var cmdText = document.getElementById('cmdText');
  var copyTimer;

  function flashCopy(label) {
    if (!copyBtn) return;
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
    var ok = false;
    try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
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

  /* --- Scroll reveal (CSS fallback; GSAP takes over for JS users) --- */
  if ('IntersectionObserver' in window && !reduceMotion.matches && !window.gsap) {
    var reveals = document.querySelectorAll('.reveal');
    var io = new IntersectionObserver(function (entries) {
      entries.forEach(function (e) {
        if (e.isIntersecting) {
          e.target.classList.add('is-visible');
          io.unobserve(e.target);
        }
      });
    }, { threshold: 0.12, rootMargin: '0px 0px -40px 0px' });
    reveals.forEach(function (el) { io.observe(el); });
  } else {
    document.querySelectorAll('.reveal').forEach(function (el) { el.classList.add('is-visible'); });
  }
})();
