# Changelog

## store/sqlstore v0.0.2 (2026-12-16)
- sqlstore: fix intermittent "database is locked" / "table is locked" errors on
  SQLite when `Delete` or `Update` ran concurrently (read-to-write lock
  upgrade deadlock). These are now serialized per store on SQLite. For file
  databases, set `_pragma=busy_timeout(...)` and WAL in the DSN.

## Unreleased
- `Authenticate` (401) and `Authorize` (403) hooks. Resources are fail-closed:
  without both, or an explicit `AllowAnonymous()` / `SkipAuthorize()`, every
  request is refused with an explanatory message. Custom `Handle` routes are gated too.
- `AfterDelete` hook receives the deleted record. `Store.Delete` now returns it
  atomically (`(*T, error)`), implemented by all three stores and checked by
  the conformance suite, including a concurrent-delete test.
- Initial release: `Resource[T]`, `Store[T]`, a net/http `Router`, OpenAPI 3
  generation, ETag concurrency, sparse updates.
- Stores: in-memory, GORM v2 (`store/sqlstore`; SQLite, MySQL, Postgres) and
  MongoDB (`store/mongostore`), all checked by the `storetest` conformance suite.
- Hardened filter handling: field and operator allow-lists, strict value types,
  no operator keys inside literal values; default page-size cap (`MaxPageSize`).
- `Router.Matches`, `Router.OpenAPI`, `WithoutBuiltins` for embedding in an
  existing router.
- Core module depends only on `google/uuid`; database stores are separate modules.
