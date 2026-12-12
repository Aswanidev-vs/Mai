# Direction — Mai docs landing (redo)

Supersedes the 2026-12-12 "plotter spine" direction, which the user rejected: too austere, too developer-tool, lost the old page's warmth and the portrait's presence. The old page's world is kept; its structure and craft are raised.

**Surface:** look (marketing/docs landing) with one operated moment (the voice demo)
**Genre:** AI companion / developer tool
**Audience and context:** privacy-minded developers and anime/AI-companion fans arriving from GitHub, desktop and phone
**Job in ten seconds:** feel a presence, understand she is local and voice-driven, want to talk to her

## Material

- Exists: the real portrait (`mai-pfp-github.png`), the five real pipeline stages, real tech names (Sherpa-ONNX, Silero VAD, Supertonic TTS, RobotGo, SQLite, ReAct), CLI commands, comparison rows, MIT licence, GitHub URL
- Missing: product screenshots, captured audio
- Route: build the voice-state visual in CSS/SVG/JS from the real pipeline; the demo reply is written, not recorded; no screenshot, no invented telemetry
- Never: fake live numbers, grey placeholders, a dashboard the product does not have, stock robots

## Dial

4 — spending the budget here: the hero presence and the one voice demo; keeping it quiet here: navigation, compare table, footer.

## Register

Notice (one artifact, delivered with room around it) borrowing the instrument's live state. The page is a meeting, not a feature list.

## Engine

Everything that shows state is drawn from one signal family: a ring and a waveform. Idle, listening, thinking, acting and replying differ only in the ring's radius and the waveform's amplitude, in the hero demo, the pipeline and the CTA. That rules out a second visual language (icons standing in for state, badges, glows that mean nothing).

## Coordinates

- Organizing principle: sequence as page — one greeting, wake to reply, then the evidence
- Structure archetype: cinematic split hero with a live transcript; asymmetric feature ledger; horizontal signal strip for the pipeline
- Type mechanism: Fraunces at two extremes (display 400–600 wonk, reading italic) plus DM Sans and system mono for figures
- Colour ground: warm violet night (the old page's world, refined), accent from Mai's violet, rose as the second voice, amber reserved for listening
- Motion or verb: one state machine driving ring and waveform; one orchestrated load; scroll reveals as a single fade-and-rise

## Three concepts

1. Restore the old page verbatim and polish spacing — rejected: the user asked for a redesign, and this is a reskin.
2. **Chosen:** the old world rebuilt around her presence: a live "wake her" demo in the hero, a signal-family engine across the page, features as an asymmetric ledger, the pipeline as a horizontal signal strip.
3. A full-screen conversational page where each scroll is a turn in a chat — rejected: hides the product's breadth and makes the visitor work to find the pipeline.

Swap test: replacing Mai with another assistant breaks the portrait-presence hero, the five-stage voice trace and the local-only comparison.

## Five lines

- **Product:** an offline, voice-driven AI companion that hears, reasons and acts on your machine
- **Character:** warm, present, precise
- **World:** a warm violet room at night, one screen, a voice with a face
- **Moments:** the hero's wake-and-reply demo; the signal strip
- **Signature:** the ring that changes state with her voice, reused everywhere state is shown

## Palette

| Token | Value | Role |
| --- | --- | --- |
| `--bg` | #0e0c14 | page, warm violet night |
| `--surface` | #16131f | panels |
| `--surface-2` | #1d1929 | raised rows |
| `--text` | #f4f1fa | primary |
| `--text-2` | #b9b3c9 | secondary |
| `--text-3` | #8b849e | muted |
| `--line` | rgba(244,241,250,0.10) | hairlines |
| `--violet` | #a67cff | Mai's voice, primary action |
| `--rose` | #f08cae | second voice, emphasis |
| `--amber` | #ffc27a | listening state only |

## Type

- Display: Fraunces, variable opsz/wght/wonk, 400–600, architectural and reading sizes
- Text: DM Sans 400/500
- Figures and meta: system monospace, tabular

## Suspended floor rules

- One accent on a few percent of the screen — suspended on this brand moment: the violet/rose glow around the portrait is the identity, confined to the hero and CTA.
- Ambient breathing glow on the portrait — kept, but it is the only ambient loop, and reduced motion stills it.
- Uppercase tracked labels — not used as decoration; mono labels stay lowercase readouts.

## Not this

- The plotter-spine version (rejected)
- Near-black with an acid-green accent
- Centred hero with two pill buttons and a logo strip
- Six identical rounded cards
- A fake dashboard or invented benchmarks

## Assumptions

- The user wants the old mood kept and the old structure improved, not a different brand
- "Sub-second", "1–3s", "3–10s samples" and similar claims are the project's own, retained, not re-verified
- The portrait is the only visual asset; everything else is built in code
