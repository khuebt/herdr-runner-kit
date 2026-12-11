---
key: {{.Key}}
title: {{.Title}}
class: {{.Class}}
source: {{.Source}}
opened: {{.Opened}}
route: {{.Route}}
initiative: {{.Initiative}}
---
## Request
Phase {{.Phase.ID}} of initiative {{.Initiative}}: {{.Phase.Title}}. The approved delta pack {{.Pack}} is the spec of this phase; this card is its part of that pack.

## Scope and out of scope
What the pack's phase {{.Phase.ID}} delivers, within its scope section. Out of scope: the other phases of the pack{{range .Phases}}{{if ne .ID $.Phase.ID}}, {{.ID}} ({{.Ticket}}){{end}}{{end}}.

## Parts touched
{{range .Phase.Paths}}- `{{.}}`
{{else}}- The files the pack names for phase {{.Phase.ID}}.
{{end}}
## Compatibility
As the pack's section "Compatibility with the live release" says for this phase.{{if .Phase.Flag}} The work stays behind the feature flag `{{.Phase.Flag}}`.{{end}}

## Migration and rollback
{{if .Phase.Migration}}This phase changes a schema or data: follow the pack's sections "Migration order" and "Rollback" for {{.Phase.ID}}, keeping every step reversible.{{else}}None for the data; roll back as the pack's section "Rollback" says for {{.Phase.ID}}.{{end}}

## Changelog line
internal, unless this phase changes what users see: then one sentence for them.

## Verification
The checks the pack names for phase {{.Phase.ID}}, and the repository's own checks.
