# interlocutor

A small, generic framework for CRUD REST services in Go. Describe a record as a
struct, give it a `Store`, and interlocutor serves list / filter / sort / page / create /
sparse-update / delete endpoints, ETag concurrency control, and an OpenAPI
document — on plain `net/http`.

```go
type Widget struct {
	ID   string `json:"id" interlocutor:"id"`
	Name string `json:"name" validate:"required"`
	Size int    `json:"size"`
	ETag string `json:"etag" interlocutor:"etag"`
}

router := interlocutor.NewRouter()
router.Mount(interlocutor.NewResource("widgets", memory.New[Widget]()).
	Authenticate(authn). // 401 on failure
	Authorize(authz))    // 403 on failure
http.ListenAndServe(":8080", router)
```

Resources are **secure by default**: until you call `Authenticate` and `Authorize`
(or explicitly opt out with `AllowAnonymous()` / `SkipAuthorize()`), every
request is answered `401`/`403` with a message saying what is missing.

```
GET    /widgets?size=3&_sort=-name&page_size=20&page_number=2
POST   /widgets
GET    /widgets/{id}                       ETag, If-None-Match → 304
PUT    /widgets/{id}                       sparse; If-Match → 412 on mismatch
DELETE /widgets/{id}
POST   /widgets/filter                     {"filter": {"size": {"$gte": 3, "$lt": 9}}}
GET    /openapi.json    GET /ping
```

Query parameters: `_sort` (prefix `-` for descending, repeatable), `page_size`,
`page_number`, `index`, `select` (repeatable), `case_insensitive`, `_count`,
`distinct_field`, `field_names`. Any other parameter is an equality filter on
that field. Filter operators: `$eq $ne $gt $gte $lt $lte $in $nin`.
Filter, sort and select field names are checked against the struct, so
clients can't reach columns you didn't expose. List and query responses are
capped at 1000 records per request by default (`MaxPageSize`); clients page
with `page_number`.

## Install

```
go get github.com/aifimmunology/go-interlocutor                    # core + in-memory store
go get github.com/aifimmunology/go-interlocutor/store/sqlstore     # GORM (MySQL, Postgres, SQLite…)
go get github.com/aifimmunology/go-interlocutor/store/mongostore   # MongoDB
```

The core module depends only on `github.com/google/uuid`; each database store
is its own module, so you only download the drivers you use.

## Stores

| package | backend |
|---|---|
| `store/memory` | in-memory (tests, prototypes) |
| `store/sqlstore` | any GORM v2 dialect: MySQL, Postgres, SQLite… |
| `store/mongostore` | MongoDB via the official v2 driver |

A `Store[T]` is five methods (`Create`, `Get`, `Update`, `Delete` — which returns the deleted record atomically — and `Find`) plus
optional `Counter` and `Distincter`. Write your own and prove it with
`storetest.Run`, the conformance suite all three built-ins pass.

## Customizing

```go
interlocutor.NewResource("widgets", store).
	Forbid(interlocutor.OpDelete).
	Authenticate(func(r *http.Request) (*http.Request, error) { ... }). // plain error => 401
	Authorize(func(r *http.Request, op interlocutor.Operation) error { ... }). // plain error => 403
	Preprocess(func(r *http.Request) error { ... }).
	Postprocess(func(r *http.Request, w *Widget) error { w.Secret = ""; return nil }).
	AfterDelete(func(r *http.Request, deleted *Widget) error { ... }).
	Validate(func(op interlocutor.Operation, w *Widget) error { ... }).
	StoreFunc(func(r *http.Request) (interlocutor.Store[Widget], error) { ... }). // per-tenant stores
	MaxPageSize(500).   // default 1000; 0 removes the cap
	MaxBodyBytes(1<<20). // default 4 MiB
	Use(otelhttp.NewMiddleware("widgets")).
	Handle("POST /{id}/archive", archiveHandler) // gated by Authenticate/Authorize too
```

### Request lifecycle

For each request: middleware (`Use`) → `Authenticate` → `Authorize` →
`Preprocess` → store call → `Postprocess` / `AfterDelete` → response.

- `Postprocess` runs on every record about to be returned (get, create, update,
  and each item of a list or query) and may modify it in place, e.g. to conceal
  fields. It does not run for `_count` / `distinct_field` responses, for `304`s
  or for deletes. It runs after the write, so an error there fails the response
  but does not undo the write.
- `AfterDelete` receives the record exactly as it was removed, e.g. to notify
  another service. `Store.Delete` returns the deleted record atomically (Mongo
  `FindOneAndDelete`; SQL: locked read and delete in one transaction; the memory
  store under its mutex), so there is no extra read and no window for a concurrent
  change. The record is already gone when the hook runs: if the hook returns an
  error the client gets an error but the delete is **not** rolled back. If the
  notification must not be lost, enqueue it durably (a transactional outbox)
  rather than calling out inline.

## Status

Pre-1.0: the API may still change. Licensed under the [3-Clause BSD license](LICENSE).
See the [guide](docs/GUIDE.md) for models, filters, errors, security notes and
embedding interlocutor in an existing router.

## Development

See [CONTRIBUTING.md](CONTRIBUTING.md) for running the database-backed tests.
