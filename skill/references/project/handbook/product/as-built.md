---
built-on: <merge base of this branch with the base branch (git merge-base HEAD <base>)>
---
# As built

_Two or three sentences, written in the language of the repository's docs: this file describes how the product behaves today, as the code shows it, not as it was once asked for; each statement cites its evidence, and it changes in the same pull request as the behaviour it describes._

| Area | Today |
|---|---|
| Users and access | _one line_ |
| Features | _one line_ |
| Data | _one line_ |
| Integrations | _one line_ |
| Limits and known issues | _one line_ |

## Users and access

_Who uses the product, how they sign in and what each role may do._

### _Group, such as Sign-in_

- _One short statement of how it behaves today._
  Evidence: `src/auth/login.ts:42`, `prisma/schema.prisma:12-30`

## Features

_What the product does today, one bullet per behaviour a user relies on, grouped by area._

### _Group, such as Orders_

- _One short statement._
  Evidence: `src/orders/service.ts:42`

## Data

_The main entities, where they are stored and what changes them._

### _Group, such as Orders_

- _One short statement._
  Evidence: `prisma/schema.prisma:52,238`

## Integrations

_The external services, APIs, webhooks and background jobs, what triggers each and what it changes._

### _Group, such as Payments_

- _One short statement._
  Evidence: `src/payments/webhook.ts:10-30`

## Limits and known issues

_Behaviour that surprises users, limits, and failures known today._

| Limit or issue | Impact | Evidence |
|---|---|---|
| _What surprises users or fails today_ | _Who it affects_ | `src/export.ts:12` or không rõ |
