/* Mai motion layer — progressive enhancement over the luminous aperture page.
   Runs only when GSAP is available. Content is visible by default. */
(function () {
  'use strict';

  function ready(fn) {
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', fn, { once: true });
    } else {
      fn();
    }
  }

  ready(function () {
    if (!window.gsap) return;
    var gsap = window.gsap;
    if (window.ScrollTrigger) gsap.registerPlugin(window.ScrollTrigger);
    var SplitText = window.SplitText;

    var reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)');

    var ctx = gsap.context(function () {
      var mm = gsap.matchMedia();

      mm.add(
        {
          reduceMotion: '(prefers-reduced-motion: reduce)',
          desktop: '(min-width: 981px)',
        },
        function (context) {
          var isReduced = context.conditions.reduceMotion;
          var dur = isReduced ? 0 : 1;
          var ease = 'power3.out';

          /* --- Hero entrance --- */
          var aperture = document.querySelector('.aperture');
          var glow = document.querySelector('.aperture-glow');
          var title = document.querySelector('.hero-title');
          var eyebrow = document.querySelector('.stage .eyebrow');
          var lede = document.querySelector('.stage .lede');
          var actions = document.querySelector('.stage .actions');
          var facts = document.querySelector('.stage .facts');

          if (aperture) {
            gsap.fromTo(aperture,
              { opacity: 0, scale: 0.86 },
              { opacity: 1, scale: 1, duration: dur * 1.1, ease: 'back.out(1.4)', delay: 0.15 }
            );
          }
          if (glow) {
            gsap.fromTo(glow,
              { opacity: 0, scale: 0.6 },
              { opacity: 1, scale: 1, duration: dur * 1.6, ease: 'sine.out', delay: 0.1 }
            );
          }
          if (eyebrow) {
            gsap.fromTo(eyebrow, { opacity: 0, y: 12 }, { opacity: 1, y: 0, duration: dur * 0.6, delay: 0.05 });
          }
          if (title) {
            if (SplitText) {
              var split = new SplitText(title, { type: 'lines,words' });
              gsap.fromTo(split.lines,
                { opacity: 0, yPercent: 110 },
                { opacity: 1, yPercent: 0, duration: dur * 0.9, stagger: 0.08, ease: ease, delay: 0.2 }
              );
            } else {
              gsap.fromTo(title, { opacity: 0, y: 24 }, { opacity: 1, y: 0, duration: dur * 0.8, delay: 0.2 });
            }
          }
          if (lede) {
            gsap.fromTo(lede, { opacity: 0, y: 16 }, { opacity: 1, y: 0, duration: dur * 0.7, delay: 0.45 });
          }
          if (actions) {
            gsap.fromTo(actions.children, { opacity: 0, y: 12 }, { opacity: 1, y: 0, duration: dur * 0.6, stagger: 0.1, delay: 0.55 });
          }
          if (facts) {
            gsap.fromTo(facts, { opacity: 0 }, { opacity: 1, duration: dur * 0.8, delay: 0.7 });
          }

          /* --- Aperture parallax on scroll (desktop only) --- */
          if (aperture && window.ScrollTrigger && context.conditions.desktop) {
            gsap.to(aperture, {
              yPercent: -12,
              ease: 'none',
              scrollTrigger: {
                trigger: '.stage',
                start: 'top top',
                end: 'bottom top',
                scrub: 0.6,
              },
            });
          }

          /* --- Section headlines reveal --- */
          document.querySelectorAll('.section .h2').forEach(function (h) {
            if (SplitText) {
              var s = new SplitText(h, { type: 'lines' });
              gsap.fromTo(s.lines,
                { opacity: 0, yPercent: 60 },
                {
                  opacity: 1, yPercent: 0, duration: dur * 0.8, stagger: 0.06, ease: ease,
                  scrollTrigger: window.ScrollTrigger ? { trigger: h, start: 'top 82%', toggleActions: 'play none none none' } : undefined,
                }
              );
            } else {
              gsap.fromTo(h, { opacity: 0, y: 20 }, { opacity: 1, y: 0, duration: dur * 0.7,
                scrollTrigger: window.ScrollTrigger ? { trigger: h, start: 'top 82%' } : undefined });
            }
          });

          /* --- Ledger entries stagger reveal --- */
          var entries = document.querySelectorAll('.entry');
          if (entries.length) {
            gsap.fromTo(entries,
              { opacity: 0, y: 24 },
              {
                opacity: 1, y: 0, duration: dur * 0.7, stagger: 0.08, ease: ease,
                scrollTrigger: window.ScrollTrigger ? { trigger: '.ledger', start: 'top 80%' } : undefined,
              }
            );
          }

          /* --- Pipeline steps reveal --- */
          var steps = document.querySelectorAll('.step');
          if (steps.length) {
            gsap.fromTo(steps,
              { opacity: 0, y: 20 },
              {
                opacity: 1, y: 0, duration: dur * 0.6, stagger: 0.1, ease: ease,
                scrollTrigger: window.ScrollTrigger ? { trigger: '.pipeline', start: 'top 80%' } : undefined,
              }
            );
          }

          /* --- Terminal & table reveal --- */
          ['.terminal', '.table-wrap', '.cta-copy'].forEach(function (sel) {
            var el = document.querySelector(sel);
            if (!el) return;
            gsap.fromTo(el,
              { opacity: 0, y: 24 },
              {
                opacity: 1, y: 0, duration: dur * 0.7, ease: ease,
                scrollTrigger: window.ScrollTrigger ? { trigger: el, start: 'top 82%' } : undefined,
              }
            );
          });

          /* --- Ribbon wrap fade-in (never touch strokeDash, main.js owns the path) --- */
          var ribbonWrap = document.querySelector('.ribbon-wrap');
          if (ribbonWrap) {
            gsap.fromTo(ribbonWrap, { opacity: 0 }, { opacity: 1, duration: dur * 0.9, delay: 0.7 });
          }

          return function () { /* cleanup handled by context.revert() */ };
        }
      );
    });

    // Expose context for potential external cleanup
    window.__maiMotionCtx = ctx;
  });
})();
