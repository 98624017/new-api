# Quality Guidelines

> Code quality standards for backend development.

---

## Overview

<!--
Document your project's quality standards here.

Questions to answer:
- What patterns are forbidden?
- What linting rules do you enforce?
- What are your testing requirements?
- What code review standards apply?
-->

(To be filled by the team)

---

## Forbidden Patterns

<!-- Patterns that should never be used and why -->

(To be filled by the team)

---

## Required Patterns

### Scenario: Distributed API Key Self-Service Rate Limits

#### 1. Scope / Trigger

- Trigger: an endpoint uses `TokenAuthReadOnly()` so externally distributed API keys can query or mutate their own state without a user session.
- Applies when many token records may share one owner account or reach new-api through one reverse-proxy IP.

#### 2. Signatures

- Authentication: `middleware.TokenAuthReadOnly()` populates `id`, `token_id`, and `token_key`.
- Pre-authentication protection: `middleware.TokenAuthAttemptRateLimit()` limits attempts by client IP independently of the global API rate-limit switch.
- Token-scoped limits: `middleware.TokenSearchRateLimit()` and `middleware.TokenCriticalRateLimit()`.
- Self-service routes: `GET /api/log/token` and `POST /api/token/redeem`.

#### 3. Contracts

- `TokenAuthAttemptRateLimit()` must run before token authentication on public API-key self-service endpoints.
- Token authentication must run before a token-scoped rate limiter.
- The limiter key must contain `token_id`; neither client IP nor `user_id` identifies a distributed key.
- `GET /api/log/token` remains scoped to the authenticated `token_id` and supports `p`, `page_size`, `start_timestamp`, and `end_timestamp`.
- Billing summaries remain token-scoped while `DisplayTokenStatEnabled` is enabled.

#### 4. Validation & Error Matrix

- Missing or invalid API key within the pre-authentication IP budget -> authentication error without reading a token-scoped bucket.
- Repeated authentication attempts from one IP past the independent budget -> HTTP 429 even when the global API limiter is disabled.
- Two valid tokens with the same `user_id` and client IP -> independent request budgets.
- Repeated requests from one token past its configured budget -> HTTP 429 for that token only.
- Log time range with no matching current-token rows -> successful empty array.
- For managed keys, reject malformed, negative or reversed timestamp ranges with HTTP 400. An omitted or zero bound remains open. Equal timestamps are valid. Keep invalid credentials and storage failures distinct from invalid query parameters.

#### 5. Good/Base/Bad Cases

- Good: `TokenAuthAttemptRateLimit(), TokenAuthReadOnly(), TokenSearchRateLimit(), controller.GetLogByKey`.
- Base: two tokens owned by one administrator can each query their own records.
- Bad: `CriticalRateLimit(), TokenAuthReadOnly()` because reverse-proxy users share the IP bucket.
- Bad: a user-scoped limiter because all distributed tokens may share the administrator `user_id`.

#### 6. Tests Required

- Middleware regression proving two `token_id` values under one `user_id` have independent buckets.
- Middleware regression proving the pre-authentication IP limiter remains active when the global API limiter is disabled.
- Controller regression proving pagination and timestamps do not leak rows from another token.
- Existing invalid-token and redemption transaction tests must remain green.

#### 7. Wrong vs Correct

##### Wrong

```go
apiRouter.POST("/token/redeem", middleware.CriticalRateLimit(), middleware.TokenAuthReadOnly(), controller.TokenRedeem)
```

##### Correct

```go
apiRouter.POST("/token/redeem", middleware.TokenAuthAttemptRateLimit(), middleware.TokenAuthReadOnly(), middleware.TokenCriticalRateLimit(), controller.TokenRedeem)
```

### Scenario: Task Adaptor Channel-Specific Request And Billing Contracts

#### 1. Scope / Trigger

- Trigger: a task adaptor supports more than one upstream channel or request shape, especially when billing depends on fields from the client request body.
- Applies to task relay adapters under `relay/channel/task/**`.

#### 2. Signatures

- Channel identity must come from `relay/common.RelayInfo.ChannelMeta.ChannelType` during adaptor initialization.
- Billing entry point: `EstimateBilling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64`.
- Request conversion entry point: `BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error)`.

#### 3. Contracts

- Every channel-specific request-body format needs an explicit channel guard before reading format-only fields.
- If a field can trigger extra billing, the same channel path must also forward or otherwise consume that field.
- Video seconds pricing is enabled by exact public model ID in `billing_setting.billing_mode`. Only an adaptor that forwards the supported inputs and effective generation duration can provide `PrepareVideoSecondBilling`.
- Meter and forward the same normalized HS content items. Check both duration aliases before either can be used as a multiplier.

#### 4. Validation & Error Matrix

- Unreadable reference video, invalid duration, or incompatible media fields: reject before dispatch.
- No references: bill generated seconds. Unconfigured models use their existing pricing.
- An incompatible adaptor or per-call override on a metered model returns `invalid_video_pricing`.

#### 5. Good/Base/Bad Cases

- Good: meter `reference_videos[]` or video items in `content[]` and forward the original references.
- Base: record generated and reference seconds on the task snapshot. Reuse the measurement across channel retries.
- On a retry, keep the public unit price and reserve any increase in the new group's quote before dispatch. If settlement fails, persist the amount actually collected in both the task and the consume log.
- Bad: infer the pricing policy from a provider name or model prefix.

#### 6. Tests Required

- Verify input clips of 1.2 and 2.2 seconds plus 3 generated seconds cost 8 seconds for either input shape.
- Verify the forwarded duration is 3, images and audio contribute zero, unavailable media fails before dispatch, and the public-model setting survives channel mapping.
- Verify a failed higher-price retry never creates another upstream task and that a failed settlement refunds precisely the recorded debit.

#### 7. Wrong vs Correct

Wrong: `ceil(sum(referenceDurations))`. Correct: `sum(ceil(duration) for each reference)`.

---

### Scenario: Legacy Task Result URL Classification In Frontend Views

#### 1. Scope / Trigger

- Trigger: a frontend view consumes `dto.TaskDto.status`, `fail_reason`, or `result_url` to render task results or failure states.
- Applies to task logs, task detail dialogs, result links, and any destructive/error styling derived from these fields.

#### 2. Signatures

- Backend compatibility source: `func (t *model.Task) GetResultURL() string`.
- DTO projection: `func relay.TaskModel2Dto(task *model.Task) *dto.TaskDto`.
- Default frontend classifier: `getTaskFailureReason(status: string, failReason?: string, resultUrl?: string): string`.

#### 3. Contracts

- New tasks store their result URL in `Task.PrivateData.ResultURL`; legacy tasks may store a successful video URL in `Task.FailReason`.
- `TaskModel2Dto` uses `GetResultURL()`, so a legacy successful task can legitimately return the same non-empty value in both `fail_reason` and `result_url`.
- When `status === SUCCESS` and the trimmed values are equal, frontend views must treat the value as a result URL: hide the failure section and do not apply failure styling.
- Failed tasks must keep displaying `fail_reason`, even if it equals `result_url`; successful tasks with distinct non-empty values must also preserve the distinct failure/warning text.
- Result links and video proxy behavior remain available when the duplicate legacy failure value is hidden.

#### 4. Validation & Error Matrix

- `SUCCESS` + equal non-empty trimmed values -> no visible failure reason and no destructive detail-entry style.
- `SUCCESS` + distinct non-empty values -> show `fail_reason`; keep `result_url` as a result.
- `FAILURE` + equal values -> show `fail_reason` because status takes precedence over legacy-result compatibility.
- Any status + empty/whitespace-only `fail_reason` -> no visible failure reason.

#### 5. Good/Base/Bad Cases

- Good: derive failure text once with `getTaskFailureReason` and reuse it for both detail content and failure styling.
- Base: a modern successful task has `result_url` populated and an empty `fail_reason`; render only the result.
- Bad: use `Boolean(task.fail_reason)` as the failure predicate, because legacy successful video tasks then appear failed.

#### 6. Tests Required

- Unit test that `SUCCESS` with equal URLs, including whitespace differences, returns no failure text.
- Regression test that `FAILURE` with equal values still returns the complete failure text.
- Unit test that `SUCCESS` with distinct failure and result values preserves the failure text.
- UI consumers must use the same classifier for the failure section and destructive styling.

#### 7. Wrong vs Correct

##### Wrong

```ts
const isFailed = Boolean(task.fail_reason?.trim())
```

##### Correct

```ts
const failureReason = getTaskFailureReason(
  task.status,
  task.fail_reason,
  task.result_url
)
const isFailed = Boolean(failureReason)
```

---

### Scenario: Dual Frontend Operational Mutation Contracts

#### 1. Scope / Trigger

- Trigger: a backend write operation is moved from a generic resource-edit endpoint to a dedicated operational endpoint or permission.
- Applies when `web/default` and `web/classic` both expose the affected operation, even if one frontend is deprecated upstream but remains embedded locally.

#### 2. Signatures

- Generic channel edit: `PUT /api/channel/`; request data must not contain `status`.
- Single channel status mutation: `POST /api/channel/:id/status` with `{ "status": 1 | 2 }`.
- Default wrapper: `web/default/src/features/channels/api.ts::updateChannelStatus`.
- Classic wrapper: `web/classic/src/services/channel.js::updateChannelStatus`.
- Classic page normalizer: `getValidChannelPage(requestedPage, total, pageSize)`.

#### 3. Contracts

- Status `1` means enabled and status `2` means manually disabled; auto-disabled status is not a valid manual mutation target.
- The generic edit endpoint rejects a request that contains `status`; callers must not rely on partial model updates for operational state.
- Both embedded frontends must migrate in the same change when a shared backend write contract changes.
- The status endpoint response `data` is a change flag, not a channel object. Frontends must not read `data.status` from it.
- After a successful status mutation, views with server-side filters or grouped rows must refresh from the server instead of mutating a caller-owned row object.
- A filtered refresh must normalize its controlled page to `min(max(1, requestedPage), max(1, ceil(total / pageSize)))`. If a non-empty result moved to an earlier last page, reload that page; if `total` is zero, render an empty first page without another request.
- Apply the same page normalization to both ordinary list and search endpoints so a status mutation cannot leave either view on an out-of-range page.

#### 4. Validation & Error Matrix

- `PUT /api/channel/` with `status` -> business failure with invalid parameters; persisted status remains unchanged.
- `POST /api/channel/:id/status` with status `1` or `2` -> success; cache and proxy-client state are refreshed by the backend.
- Status endpoint with status `0`, `3`, or malformed JSON -> invalid parameters.
- Status API business failure -> frontend displays the backend message and keeps the current list state.
- Status API success -> frontend reloads the active pagination, search, type, and status-filter query.
- Filtered total shrinks from 11 to 10 at page size 10 while page 2 is active -> set page 1 and reload page 1.
- Filtered total becomes 0 while any later page is active -> set page 1, show an empty result, and do not issue a redundant page request.

#### 5. Good/Base/Bad Cases

- Good: both frontends call a named status API wrapper, assert the dedicated POST contract, and refresh filtered list data after success; controlled pagination reloads the final valid page when totals shrink.
- Base: priority and weight continue through the generic edit endpoint because they remain configuration fields.
- Bad: one frontend sends `{ id, status }` to `PUT /api/channel/`, treats the status response boolean as a channel model, or keeps the requested page after `total` makes it invalid.

#### 6. Tests Required

- Backend regression proving the generic edit endpoint rejects `status`.
- Backend validation test accepting only enabled and manually disabled status values.
- Frontend API tests for both status values, asserting the exact URL, POST method, and `{ status }` payload.
- Frontend pagination tests covering a still-valid page, a total that moves the last item to an earlier page, and a zero-result query.
- Build every locally embedded frontend after changing a shared backend write contract.

#### 7. Wrong vs Correct

##### Wrong

```js
await API.put('/api/channel/', { id, status: 2 });
record.status = response.data.data.status;
```

##### Correct

```js
await updateChannelStatus(id, 2);
await refresh();

// In both list response handlers:
const validPage = getValidChannelPage(page, total, pageSize);
if (validPage !== page) {
  setActivePage(validPage);
  if (total > 0) await loadChannels(validPage, pageSize);
  return;
}
```

---

## Testing Requirements

<!-- What level of testing is expected -->

(To be filled by the team)

### Scenario: Replayable Customization Chain And Embedded Dual Frontends

#### 1. Scope / Trigger

- Follow [Verification Baselines](../../../AGENTS.md#verification-baselines) for local changes and reviews. Use [incremental replay](../../../patches/README.md#选择验证基线) to check changed patches. The full gate below applies when full verification is due.
- Applies to `patches/*.patch`, `scripts/verify_patches.sh`, `web/default`, `web/classic`, `web/shared`, and Go builds that embed frontend `dist` directories.

#### 2. Signatures

- Full gate: `make verify-patches`.
- Locked upstream input: `PATCH_BASE_REF`, defaulted in `scripts/verify_patches.sh`.
- Frontend install: `bun install --cwd web --frozen-lockfile`.
- Required frontend outputs: `web/default/dist` and `web/classic/dist` before `go build ./...`.
- Shared lock cache key: `FRONTEND_LOCK_STORAGE_KEY` from `web/shared/frontend-lock`.

#### 3. Contracts

- Full replay applies all numbered patches in order to `PATCH_BASE_REF` and must reproduce every patch-owned path byte for byte from the integration tree.
- Patch application alone is not success. The replay tree must install locked Bun dependencies, test shared frontend state, build both frontends, compile Go, and run customization regressions.
- `web/classic` must explicitly pin `date-fns@2.30.0` and `date-fns-tz@1.3.8` while `web/default` uses its newer dependency line. Do not rely on Bun workspace hoisting to select a compatible transitive version.
- Build `web/default` and `web/classic` in sequence to limit peak memory. Run `go build ./...` after both builds succeed because Go `embed` consumes both output trees.
- Parallel Go regression groups must not execute the same package in two processes.
- Default frontend cache cleanup must preserve `FRONTEND_LOCK_STORAGE_KEY`; default and classic share one unlock record across frontend switches.

#### 4. Validation & Error Matrix

- Source or test change without its customization patch -> fail before replay.
- Patch applies but a new source file is absent from the patch -> final-tree comparison or build must fail.
- Classic resolves `date-fns-tz@1.3.8` against `date-fns@4` -> classic build must fail; restore the explicit classic pin and lockfile.
- Either frontend `dist` is missing -> Go build is invalid and must not start.
- A frontend build exits non-zero -> stop before the next build. A parallel Go regression exits non-zero -> collect all started jobs, then fail the gate.
- Default cache initialization deletes the shared lock key -> the cache regression must fail because switching frontends would require an unexpected second unlock.

#### 5. Good/Base/Bad Cases

- Good: update code, its numbered patch, and customization documentation; replay from the locked upstream base; compare final paths; build and test the replay tree.
- Base: documentation-only task delivery outside a customization may remain outside the numbered patch chain, but must not change runtime behavior.
- Bad: accept `git apply --check` as sufficient evidence, build Go before frontend assets exist, or let two parallel commands test the same Go package.

#### 6. Tests Required

- Run `timeout 120s make verify-patches` without another replay competing for build resources to check the full-gate time budget.
- Assert all numbered patches apply in order and replay-owned paths equal the integration tree.
- Run `web/shared/frontend-lock.test.ts`, `web/default/src/lib/frontend-cache.test.ts`, `web/classic/src/services/channel.test.js`, and `common/totp_test.go`; assert the shared unlock survives default cache initialization, Classic uses the dedicated channel-status endpoint, and backup-code generation retains its quantity, visible format, and batch-uniqueness contract.
- Build `web/default` and `web/classic`, then run `go build ./...`.
- Run the numbered customization regression groups and assert every background job exit status is collected.

#### 7. Wrong vs Correct

##### Wrong

```bash
git apply --check patches/*.patch
go build ./...
```

```ts
const PRESERVED_LOCAL_STORAGE_KEYS = new Set(['user', 'uid'])
```

##### Correct

```bash
timeout 120s make verify-patches
```

```ts
import { FRONTEND_LOCK_STORAGE_KEY } from '../../../shared/frontend-lock'

const PRESERVED_LOCAL_STORAGE_KEYS = new Set([
  'user',
  'uid',
  FRONTEND_LOCK_STORAGE_KEY,
])
```

---

## Code Review Checklist

<!-- What reviewers should check -->

(To be filled by the team)
