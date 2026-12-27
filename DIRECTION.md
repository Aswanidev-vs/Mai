---
project: Mai docs landing
date: 2026-12-27
domain: marketing-and-commerce
surface: be moved / explore
tier: 3
status: active
dial: 3
move: letter
spatial_topology: editorial spread with pinned portrait and margin annotations
temperament: warm-tactile, playful-precise
value_key: high-key light
color_mode: multi-hue-expressive (portrait-derived)
palette_source: project materials (mai-pfp-github.png)
font_source: authored
type_class: sculptural editorial serif + humanist sans + functional mono
motion: damped paper-settle, one state machine
engine: an annotated letter from Mai, where one ink voice ribbon carries every state
borrowed_from: letterpress correspondence -> marginalia and pinned print, leaving behind parchment textures, wax seals, and faux handwriting
---

# Direction — Mai, a letter from her desk

**Supersedes** the 2026-12-12 "warm violet night / ring and waveform" direction at the user's request. That world put Mai inside a glowing orb on a dark SaaS night; this one lets her out onto the paper her own portrait already sits on.

**For / Context:** privacy-minded developers and anime/AI-companion fans arriving from GitHub on phone or desktop; first visit, deciding whether to run her.
**Job in 10s:** feel her presence, see that she is local and voice-driven, want to wake her.
**Core tension:** a living anime companion with warmth and presence vs. a credible offline engineering tool whose claims can be checked.

## Modal Clichés & Decision
- **Dark violet night + glowing ring** — depart: familiar companion chrome; the ring hid the portrait's own light.
- **Centered hero + pill CTAs + six equal cards** — reinterpret: keep the clear primary action and real capability list, compose them as an asymmetric spread with marginalia.
- **Feature dashboard / invented latency numbers** — depart: no fake telemetry; state real architecture instead.

## Concept Distribution (Selected vs. Explored)
1. [typicality: high] Polished dark split hero with glowing ring, ledger, signal strip, compare table — rejected: user asked for a new direction.
2. [typicality: med] **SELECTED — "a letter from Mai":** high-key warm paper spread, portrait as a pinned square print, one ink voice ribbon driving the operated demo, capabilities as numbered margin notes, terminal as a transcribed command card, CTA as an invitation. Moves 6/6 morphological axes (topology, info model, temperament, material, type, motion).
3. [typicality: low] Scroll-walked isometric room with clickable desk objects — rejected: only one real visual asset exists; would require invented product surfaces.

## Identity & Morphological Coordinates
- **Topology / Info model:** editorial spread + exhibition of real capabilities; the one operated moment is the wake-and-reply ribbon, not a dashboard.
- **Temperament / Material:** warm-tactile, playful-precise; paper and ink, portrait as a real print, no glow blobs.
- **Dial 3:** learn one signature moment (ribbon and pinned portrait); keep nav, terminal copy and comparison table familiar.
- **Engine:** everything here is an **annotated letter from Mai** — ink on her portrait's paper, with one voice ribbon whose amplitude and colour follow the real states (idle, listening, thinking, speaking). Rules out glowing orbs, status badges, and decoration that carries no state.
- **Signature detail:** the voice ribbon, reused in the hero demo and beside the pipeline.
- **Voice register:** warm, present, precise; refuses hype, fake benchmarks, and "seamless/elevate/unlock".

## Identity Isolation Firewall
- **Borrowed principle:** From letterpress correspondence, take *marginalia and figure-ground rest* — leaving behind parchment textures, wax seals, faux handwriting.
- **Alien sibling blocked:** dark neon gaming / crypto SaaS — zero leakage of (1) glowing radial blobs, (2) uppercase tracked capability tickers, (3) pill-on-glass card kits.

## Color, Type & Motion
- **Palette (portrait-derived; replaces the old dark tokens with explicit user approval):** `--paper #f6efe4`, `--paper-2 #ede4d6`, `--ink #241d29`, `--ink-2 #564b5d`, `--ink-3 #665a6e`, `--rule #7d7083`, `--rose #a8335c` (ribbon/primary action), `--rose-soft #f2c8d6`, `--violet #6b47bd` (eyes/second voice), `--violet-soft #d9ccf6`, `--amber #9a5518` (listening only). All 16 shipped pairs verified with `scripts/contrast.mjs` (WCAG 2.2 ≥4.5 body / ≥3 UI, APCA ≥60 body).
- **Typography:** authored from *warm, present, precise*. Soft high-contrast serif with real italic and optical sizing → **Newsreader** (display + italic); open-aperture humanist sans → **Karla** (body/UI); `ui-monospace` for copyable commands and aligned readouts only. Fluid `clamp()`.
- **Motion:** damped paper-settle; the one state machine drives ribbon amplitude and print tilt, never parallax or card lift. Frequent controls instant (<150ms); reduced motion shows the complete reply in static ink.

## Material, Proof & Navigation
- **Real material:** `mai-pfp-github.png`, real pipeline names, real setup commands, MIT licence, GitHub URL. **Missing:** product screenshots, recorded audio — never fake them; no `<1s` or "sub-second" claim (current measured Kitten/Pocket latency is multi-second).
- **Navigation & mobile re-composition:** sticky paper margin nav; at 375px the pinned portrait leads, then copy, then the ribbon demo, then stacked annotated notes; comparison table stays readable without horizontal scroll.
- **State risks:** no-JS / full-page render never hides content; skip link offscreen until focused; hero never clips under nav; reduced motion still shows the full reply.

## Checks & Assumptions
- **Swap test:** replacing Mai with another assistant breaks the pinned portrait, the letter's voice, and the ribbon demo.
- **Brand Fidelity Test:** portrait unchanged; ribbon rose and eye violet come from the portrait. Only the ground changes (dark violet night → portrait's warm paper), explicitly requested.
- **Anti-attractor check:** neither dark SaaS slop nor the previous ring-and-waveform house habit; no left-edge accent rails or diamond tickers.
- **Assumptions:** single high-key light theme; demo reply stays written, not recorded.
