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

**Supersedes** the 2026-12-12 "warm violet night / ring and waveform" direction at the user's request. That world put Mai inside a glowing orb on dark SaaS night; this one lets her onto the paper her own portrait sits on.

**For / Context:** privacy-minded developers and anime/AI-companion fans from GitHub, phone or desktop, first visit.
**Job in 10s:** feel her presence, see she is local and voice-driven, want to wake her.
**Core tension:** a living anime companion with warmth and presence vs. a credible offline engineering tool whose claims can be checked.

## Modal Clichés & Decision
- **Dark violet night + glowing ring** — depart: familiar companion chrome; the ring hid the portrait's light.
- **Centered hero + pill CTAs + six equal cards** — reinterpret: keep the clear action and real capability list, compose as an asymmetric spread with marginalia.
- **Feature dashboard / invented latency numbers** — depart: no fake telemetry; state real architecture.

## Concept Distribution
1. [typicality: high] Polished dark split hero with ring, ledger, signal strip, compare table — rejected: user asked for a new direction.
2. [typicality: med] **SELECTED — "a letter from Mai":** warm paper spread, portrait as a pinned square print, one ink voice ribbon driving the operated demo, numbered margin notes, transcribed command card, invitation CTA. Moves 6/6 morphological axes.
3. [typicality: low] Scroll-walked isometric room with clickable objects — rejected: one real visual asset; would require invented product surfaces.

## Identity & Morphological Coordinates
- **Topology / Info model:** editorial spread + exhibition of real capabilities; the one operated moment is the wake-and-reply ribbon.
- **Temperament / Material:** warm-tactile, playful-precise; paper and ink, portrait as a print, no glow blobs.
- **Dial 3:** learn one signature moment (ribbon and pinned print); keep nav, terminal and comparison familiar.
- **Engine:** everything here is an **annotated letter from Mai** — ink on her portrait's paper, with one voice ribbon whose amplitude and colour follow idle, listening, thinking, speaking. Rules out glowing orbs, status badges, and decoration carrying no state.
- **Signature detail:** the voice ribbon, reused in the hero demo and beside the pipeline.
- **Voice register:** warm, present, precise; refuses hype, fake benchmarks, "seamless/elevate/unlock".

## Identity Isolation Firewall
- **Borrowed principle:** From letterpress correspondence, take *marginalia and figure-ground rest* — leaving behind parchment, wax seals, faux handwriting.
- **Alien sibling blocked:** dark neon gaming / crypto SaaS — zero leakage of (1) glowing radial blobs, (2) uppercase tracked capability tickers, (3) pill-on-glass card kits.

## Color, Type & Motion
- **Palette (portrait-derived; replaces old dark tokens with user approval):** `--paper #f6efe4`, `--paper-2 #ede4d6`, `--ink #241d29`, `--ink-2 #564b5d`, `--ink-3 #665a6e`, `--rule #7d7083`, `--rose #a8335c` (ribbon/action), `--rose-soft #f2c8d6`, `--violet #6b47bd` (eyes/second voice), `--violet-soft #d9ccf6`, `--amber #9a5518` (listening only). All 16 shipped pairs verified with `scripts/contrast.mjs`.
- **Typography:** authored from *warm, present, precise* → **Newsreader** (display + italic, optical sizing) + **Karla** (body/UI), `ui-monospace` for commands and aligned readouts only; fluid `clamp()`.
- **Motion:** damped paper-settle; one state machine drives ribbon amplitude and print tilt, never parallax or card lift. Frequent controls instant; reduced motion shows the complete reply in static ink.

## Material, Proof & Navigation
- **Real material:** `mai-pfp-github.png`, real pipeline names, real commands, MIT licence, GitHub URL. **Missing:** screenshots, recorded audio — never fake them; no `<1s` / "sub-second" claim (measured Kitten/Pocket latency is multi-second).
- **Navigation / mobile:** sticky paper margin nav; at 375px portrait leads, then copy, ribbon demo, stacked notes, readable comparison without horizontal scroll.
- **State risks:** no-JS / full-page render never hides content; skip link offscreen until focused; hero never clips under nav; reduced motion still shows the full reply.

## Checks & Assumptions
- **Swap test:** replacing Mai breaks the pinned portrait, letter voice, and ribbon demo.
- **Brand Fidelity:** portrait unchanged; rose and violet come from it. Only the ground changes, explicitly requested.
- **Anti-attractor:** neither dark SaaS slop nor the prior ring-and-waveform habit; no accent rails or diamond tickers.
- **Assumptions:** single high-key light theme; demo reply stays written, not recorded.
