---
project: Mai docs landing
date: 2026-12-28
domain: marketing-and-commerce
surface: be moved / explore
tier: 3
status: active
dial: 4
move: aperture
spatial_topology: layered theatrical stage (atmosphere, portrait aperture, foreground copy)
temperament: exuberant-chromatic, precise
value_key: high-key light with portrait chiaroscuro
color_mode: multi-hue-expressive (portrait-derived)
palette_source: project materials (mai-pfp-github.png)
font_source: brand/system tokens (Newsreader + Karla, inherited)
type_class: sculptural editorial serif at extreme scale + humanist sans + functional mono
motion: fluid cinematic + damped spring, one state machine
engine: Mai as a luminous aperture — one motivated light source, one voice ribbon, one breath
borrowed_from: stage lighting & photography -> figure emerging from a single motivated source, leaving behind lens flares, bokeh, and cinematic black bars
---

# Direction — Mai, a luminous aperture

**Supersedes** the 2026-12-27 "letter from her desk" direction at the user's request ("creative as possible"). That world put Mai on paper; this one lets her be the light the page is drawn toward.

**For / Context:** privacy-minded developers and anime/AI-companion fans from GitHub, phone or desktop, first visit. High-key, airy, luminous.

**Job in 10s:** feel her presence as a living light, see she is local and voice-driven, want to wake her.

**Core tension:** a living anime companion with warmth and presence vs. a credible offline engineering tool whose claims can be checked.

## Modal Clichés & Decision
- **Dark violet night + glowing ring** — depart: still off-brand; the ring hid the portrait's light.
- **Centered hero + pill CTAs + six equal cards** — depart: no bento, no equal cards; asymmetric stage with a real capability ledger.
- **Feature dashboard / invented latency numbers** — depart: no fake telemetry; state real architecture.

## Concept Distribution
1. [typicality: high] Polished dark split hero with ring, ledger, signal strip, compare table — rejected: still the old neon habit.
2. [typicality: med] Refined letter-on-paper with pinned print and margin notes — rejected: user asked for a more creative pass; this is the previous direction.
3. [typicality: low] **SELECTED — "Mai as a luminous aperture":** high-key daylight ground, portrait as a breathing aperture that sources the page's light, one voice ribbon threading hero → demo → pipeline, capabilities as an open ledger, scroll-revealed. Moves 6/6 morphological axes (topology, info model, temperament, material, type scale, motion).

## Identity & Morphological Coordinates
- **Topology / Info model:** layered theatrical stage; story entry + exhibition of real capabilities; the operated moment is the wake-and-reply ribbon.
- **Temperament / Material:** exuberant-chromatic, precise; light/optics/atmosphere — sunlit, airy, no glow blobs or glass.
- **Dial 4:** learn one signature structure (aperture + threading ribbon) and richer choreography; keep nav, terminal and comparison familiar and instant.
- **Engine:** everything here is **drawn toward Mai's light** — one motivated source (the portrait), one voice ribbon whose amplitude and colour follow idle, listening, thinking, speaking. Rules out glowing orbs, status badges, decoration carrying no state, and the previous paper texture.
- **Signature detail:** the voice ribbon, reused as a vertical thread connecting hero, demo, and pipeline.
- **Voice register:** warm, present, precise; refuses hype, fake benchmarks, "seamless/elevate/unlock".

## Identity Isolation Firewall
- **Borrowed principle:** From stage lighting, take *figure emerging from a single motivated source and charged negative space* — leaving behind lens flares, bokeh, black bars, and cinematic chrome.
- **Alien sibling blocked:** dark neon gaming / crypto SaaS — zero leakage of (1) glowing radial blobs, (2) uppercase tracked capability tickers, (3) pill-on-glass card kits. Also blocked: the previous cream-paper editorial house style (no parchment, ruled ledgers, or dossier stamps).

## Color, Type & Motion
- **Palette (portrait-derived; ground shifts to luminous daylight with user approval):** `--bg oklch(0.975 0.006 60)` (warm daylight), `--bg-2 oklch(0.95 0.012 50)`, `--ink #1a1620`, `--ink-2 #4a4255`, `--ink-3 #6b6278`, `--rule #8a8196`, `--rose #a8335c`, `--rose-glow oklch(0.72 0.16 12)` (atmosphere only), `--violet #6b47bd`, `--violet-soft #e2dbfa`, `--amber #9a5518`. Rose and violet come from the portrait.
- **Typography:** brand-owned **Newsreader** (display, optical sizing, 400–700) + **Karla** (body/UI) + `ui-monospace` for commands/readouts; Newsreader pushed to extreme scale (clamp 48–112px) with deliberate weight shifts; fluid `clamp()`.
- **Motion:** fluid cinematic settle + damped spring on the aperture; ribbon state machine; scroll-revealed sections via IntersectionObserver; frequent controls instant; reduced motion shows the complete reply in static ink.

## Material, Proof & Navigation
- **Real material:** `mai-pfp-github.png`, real pipeline names, real commands, MIT licence, GitHub URL. **Missing:** screenshots, recorded audio — never fake them; no `<1s` / "sub-second" claim.
- **Navigation / mobile:** thin luminous nav; at 375px portrait leads, then copy, ribbon demo, stacked ledger, readable comparison without horizontal scroll.
- **State risks:** no-JS / full-page render never hides content; skip link offscreen until focused; hero never clips under nav; reduced motion still shows the full reply.

## Checks & Assumptions
- **Swap test:** replacing Mai breaks the aperture light, ribbon thread, and portrait.
- **Brand Fidelity:** portrait unchanged; rose and violet come from it. Ground shifts to luminous daylight, explicitly requested ("creative as possible").
- **Anti-attractor:** neither dark SaaS slop nor the prior paper house style; no accent rails or diamond tickers.
- **Assumptions:** single high-key light theme; demo reply stays written, not recorded.
