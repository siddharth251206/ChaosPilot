# ChaosPilot UX review

## What the review covered

The starting point was the uncommitted Next.js frontend, including the route handlers, mode selection, navigation, client components, experiment definitions and existing tests. No project screenshots were supplied. I captured the existing production UI in Chrome at 1440 × 900 and 390 × 900. I reviewed the overview, library, replay, playground, academy and architecture views in Demo. Lab findings about populated records come from source inspection. This is a design review, not a study of users.

## Priorities

| Severity | Finding and impact | Change |
| --- | --- | --- |
| Critical | Direct incident and report routes called the Go API even in offline Demo. | Return a mode-aware explanation before fetching, including on incident deep links. Test with a fetch spy. |
| Critical | Unknown targets counted as down, missing incident responses yielded zero active badges and report failures could read as empty history. | Preserve unknown values, show incomplete results explicitly and separate retry guidance from empty searches. |
| High | Demo showed a row of unavailable metrics, a live topology and an empty chart before any replay. Its first viewport looked like a failed installation. | Start with a recorded failure and one primary action. Keep the operational snapshot for connected Lab users. |
| High | Exp 019 had a partial badge beside a verified outcome, exact-looking stage values and mixed time origins. The summary supports window means, not all of those stage readings. | Label evidence quality independently. Show log averages and identify the injection boundary. Keep recovered sources and exclusions visible below the replay. |
| High | Mobile navigation hid learning routes to the right. The archive table hid replay actions. The architecture map cropped nodes and the lesson index took most of the screen. | Use an expandable menu, linked records and native lesson and component selectors. Keep the full pannable map. |
| Medium | Tiny subdued labels, duplicated safety text, API paths and raw settings competed with the learning task. | Increase text contrast and size. Group technical material in disclosures. Keep the CLI warning next to the command. |
| Medium | Time and error percentages shared chart axes, playback speed looked like measured time and selected controls often relied on color. | Separate units, label seconds per step, add pressed/current semantics, visible focus and reduced motion. |

## Navigation and first visit

Demo starts at Lab overview. Experiment groups Playground and Library. Learn groups Academy and Architecture. Lab retains Inspect with Operations, Incidents and Reliability reports. Server configuration selects the mode. A disconnected Lab offers a retry alongside the same archived lesson without changing mode.

1. Start with the question about slow payments. Trace Order → Toxiproxy → Payment and identify where the response waits.
2. Enter Exp 019 paused. Compare 1.11 ms before the fault with 997.55 ms during it. Ask why a successful HTTP response can still be a reliability problem.
3. Step through detection, investigation and operator approval. Pause after removal and predict whether one fast request proves recovery.
4. Inspect the verification window. Three qualifying observations followed twelve ignored observations. Read the source limitations before interpreting 155.3 seconds as a single run.
5. Compare with Exp 022, where the runner documents anomaly clearance. Follow the Academy for verification mechanics, or compare timeout and disconnect in Playground. Exp 023 is a useful counterexample because the baseline failed before injection.

## Layout concepts

```text
Desktop overview
┌ Navigation ┬ Reliability lab                        All experiments ┐
│ Start      │ Historical replay · 019                               │
│ Experiment │ What happens when…       Order → proxy → Payment       │
│ Learn      │ [Start guided replay]             +1,000 ms            │
│            ├─────────────────────────┬──────────────────────────────┤
│            │ Compare / learn / trace │ Selected historical runs     │
└────────────┴─────────────────────────┴──────────────────────────────┘

Phone replay
  Brand      Demo · Offline     Menu
  Historical replay · run
  Title and expandable outcome
  Playback controls and scrubber
  Current step and explanation
  Window comparison or snapshots
  [Next step]   Academy
  Stage index, timings and sources
```

## Page decisions and next iteration

| Surface | Implemented | Follow-up acceptance check |
| --- | --- | --- |
| Operations | Single recovery path on full disconnection, independent signals on partial availability | Use a connected stack to check stale samples, one missing scrape and more than 100 incidents. |
| Explorer and detail | Filter errors stay separate from zero matches. Episode selection keeps investigation, recovery and audit scoped. | With real paginated data, verify long IDs and focus return when changing episodes. |
| Reports | Show missing episode requests alongside available reports. Keep bounded scope visible. | Test one failed report among several real records. Keep aggregate claims out until supported. |
| Playground | Expected effects beside archived outcomes. Settings and local command expand separately. | Check whether beginners can predict HTTP 504 versus 502 before reading the outcomes. |
| Library | Scenario and evidence filters, clear action on empty results, linked phone rows | Test locating an incomplete run and a failed baseline without knowing their IDs. |
| Replay | Guided 019, independent controls, contextual definitions and a clearance comparison | Check every other curated stage snapshot against raw evidence before making precision claims. |
| Academy | Compact mobile lesson switcher and keyboard-operable simulations | Test starting with dependency failures versus the existing histogram exercise. |
| Architecture | Flow filters, accessible SVG buttons and a mobile alternative for all nodes | Verify screen-reader reading order and map panning at high zoom. |

## Visual system

Use #0A0E14 for the canvas, #10161F for panels, #151D29 for raised controls and #2C394B for dividers. Body copy uses pale slate, supporting text #ADBBCD and secondary metadata #98AABD. Amber marks the primary action and selected navigation. Blue links identify exploration. Use explicit labels alongside rose for failures, green for verified outcomes and violet for replay context.

Use system sans for explanations and monospace for values, IDs and compact labels. The scale moves from 12 px metadata to 14–16 px body copy, 18–20 px sections and 25–32 px page titles. Reserve larger type for the opening question. Keep 16–24 px between related blocks, 32–36 px between sections and 12 px panel corners. Use focus outlines, semantic links, native form controls and text equivalents for diagrams. Keep tables for comparison, sequences for incidents and charts for measured differences.

## Implementation order

1. **Delivered, P0** — guard Demo reads, preserve incomplete data and add regression tests.
2. **Delivered, P1** — reorganize navigation, introduce the first-run path, guide Exp 019 and improve evidence labeling.
3. **Delivered, P2** — adapt small screens, disclose advanced settings, refine chart units and verify browser interactions.
4. **Pending, P1 before a public evidence showcase** — validate other replay snapshots against source files and review populated Lab screens with the local services running.
5. **Pending, P2** — test with beginners and operators, a screen reader, 200% zoom and physical touch devices. Record whether users can distinguish anomaly clearance from resolution without prompting.

## Browser evidence

[Original overview](../evidence/phase11-ux/before1440.png) · [New overview](../evidence/phase11-ux/after1440.png) · [Phone overview](../evidence/phase11-ux/after390.png) · [Guided replay](../evidence/phase11-ux/after1440experiments-experiment-019.png) · [Phone architecture](../evidence/phase11-ux/after390architecture.png)

Before captures use reduced image density. The browser viewport dimensions were unchanged.
