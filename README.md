# moderation-service

Reader reports (posts, comments, users) and user sanctions (suspensions, bans).

```sh
go run ./cmd/migrate up
go run ./cmd/api
go run ./cmd/worker
```

Env: base env + `JWKS_URL`. Produces `moderation.v1` (identity revokes sessions on `UserSanctioned`); consumes `content.post.v1`, `engagement.v1` (who wrote what) and `account.purge.v1`.

- One open report per reader per target; at most 20 open reports per reader; nobody reports themselves.
- Moderators (`moderator` or `admin` role) resolve reports, but never a report about themselves.
- Suspensions are 1–365 days; a permanent ban, or changing/lifting one, needs `admin`.
- The worker lifts expired suspensions every minute and emits `SanctionLifted`.
- Purge keeps reports as an audit trail but forgets the reporter.

Layout is DDD: `internal/domain` (incl. `domain/shared/{ddd,errs}`), `internal/application`, `internal/infrastructure` (incl. `pgxx`, `kafkax`, `outbox`, `inbox`, ...), `internal/interfaces` (incl. `grpcx`), `internal/app` (incl. `boot`, `config`, `runx`). Contracts (`proto/` → `gen/`, `internal/infrastructure/topics`) come from the `contracts` repo via `contracts/scripts/sync-proto.sh`; do not edit those here.
