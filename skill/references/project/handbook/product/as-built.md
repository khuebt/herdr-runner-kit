---
built-on: <merge base of this branch with the base branch (git merge-base HEAD <base>)>
---
# As built

How the product behaves today, as the code shows it, not as it was once asked for. One statement per line, each ending with its evidence: `Evidence:` followed by the paths that show it in backticks, such as Evidence: `src/orders/service.ts:42`, `prisma/schema.prisma`. Write "không rõ" for what the repository does not show. Update this file in the same pull request as a change that alters what it says, set built-on to the merge base of your branch with the base branch, and commit this file last; `hrk project adopt stale` names the sections whose evidence files changed since the commit that last changed this file.

## Users and access

_Who uses the product, how they sign in and what each role may do, each statement with its evidence._

## Features

_What the product does today, one line per behaviour a user relies on, each with its evidence._

## Data

_The main entities, where they are stored and what changes them, each with its evidence._

## Integrations

_The external services, APIs, webhooks and background jobs, what triggers each and what it changes, each with its evidence._

## Limits and known issues

_Behaviour that surprises users, limits, and failures known today, each with its evidence or "không rõ"._
