---
stage: architecture
title: Architecture and test strategy
kind: report
requires: [spec]
keep: true
outputs:
  - handbook/adr/
  - handbook/foundation/
  - handbook/product/risks.md
---
Architecture for project {{.Project}}, from the approved {{.Spec}} and handbook/product/charter.md.

1. Run {{skill "ak:plan"}} "architecture and test strategy only for {{.Spec}}: stack, components, data model, interfaces, test pyramid, CI checks, definition of done; no implementation phases" --hard --no-tasks --skip-journal. It writes under plans/; keep that folder uncommitted.
2. Copy the result into the handbook files below, each with these sections as its "## " headings, in this order, filled from the result; keep a file that exists and add only the sections it lacks:
{{.HandbookDocs "architecture"}}
3. Write handbook/adr/NNNN-<slug>.md, one ADR per decision, in the format and index of handbook/adr/README.md, and link them from the Decisions section of architecture.md.
4. Draw the system diagram with {{skill "ak:diagram"}} --format svg --out handbook/foundation/architecture.svg and link it from the Components section of architecture.md.

Commit those paths ("docs(foundation): architecture and test strategy") and report done with architecture.md, test-strategy.md and risks.md as --output.
