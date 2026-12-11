---
key: <KEY>
title: <one line in your own words>
class: <small|medium|large|scope>
source: <where the request came from, such as "Jira <KEY>; chat 2026-12-10"; no names of private people, no contact details>
opened: <YYYY-MM-DD>
route: <fix|code+review|initiative:<slug>>
initiative: <slug, or "" when the request belongs to none>
---
## Request
What is asked and why, summarised in your own words. Quote only short phrases; never copy the brief whole, secrets, credentials or personal contact details.

## Scope and out of scope
What this request changes, and what it leaves for later or for another request.

## Parts touched
Modules, files, APIs, screens, jobs and data the change touches, each with its path. Flag every path that matches review.paths as a risk area that gets an independent review. Add a warning here when the request touches files that a commit on the base branch changed in the last 48 hours, whatever its ticket.

## Compatibility
What changes for the running product: APIs, data, permissions, integrations, background jobs, and behaviour users rely on today.

## Migration and rollback
"None", or the steps (expand, backfill, switch, contract), who approves them, and how each step is undone.

## Changelog line
One sentence for the product's users, or "internal" when users see no change.

## Verification
The commands to run, as the repository's own (pnpm lint), and the acceptance criteria that prove the request is met.
