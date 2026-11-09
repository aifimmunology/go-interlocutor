# interlocutor guide

## Records

A record is a struct with an ID. Fields are exposed by their `json` names.

```go
type Widget struct {
	ID    uuid.UUID `json:"id" interlocutor:"id"`                  // required; see below
	Name  string    `json:"name" validate:"required"`        // must be non-zero on create
	Owner string    `json:"owner" validate:"woco"`           // write-once: ignored on update
	Size  int       `json:"size"`
	ETag  string    `json:"etag" interlocutor:"etag"`              // optional; enables conditional requests
}
```

- **ID**: mark one field `interlocutor:"id"`, or name it with JSON name `id`. Strings,
  integers, and `encoding.TextMarshaler`/`TextUnmarshaler` types such as
  `uuid.UUID` work. String and UUID ids are generated when absent; numeric ids
  are left to the store.
- **ETag**: a string field tagged `interlocutor:"etag"`. interlocutor sets a fresh value on
  every create and update; clients cannot set it.
- **Tags**: `validate:"required"` (create; checked in nested structs too),
  `validate:"woco"` (write once), `validate:"-"` (skip), `description:"..."`
  (OpenAPI). Combine with commas: `validate:"required,woco"`.
- Custom validation: implement `Validate()`, `ValidateCreate()` or
  `ValidateUpdate()` on `*T`; the operation-specific one wins. On update they
  see only the fields present in the request.

## Endpoints

| | |
|---|---|
| `GET /path` | list; query parameters below |
| `POST /path` | create → `201`, `Location`, `ETag` |
| `GET /path/{id}` | read; `If-None-Match` → `304` |
| `PUT /path/{id}` | **sparse** update: only keys present in the body change, so `0`, `false` and `""` can be written. `id`, `etag` and `woco` fields are ignored. `If-Match` → `412` when stale |
| `DELETE /path/{id}` | `204` |
| `POST /path/filter` | body `{"filter": {...}}`; same paging parameters |

Query parameters: `_sort` (repeatable; `-` prefix = descending), `page_size`,
`page_number` (1-based), `index` (extra offset), `select` (repeatable),
`case_insensitive`, `_count` (→ `{"count": n}`), `distinct_field`
(→ `{"uniqueValues": [...]}`), `field_names`. Any other parameter is an
equality filter. Lists are capped at `DefaultMaxPageSize` (1000) unless you set
`MaxPageSize`.

## Filters

```json
{"filter": {"status": "open", "size": {"$gte": 3, "$lt": 9}, "tag": {"$in": ["a", "b"]}}}
```

Operators: `$eq $ne $gt $gte $lt $lte $in $nin`; nothing else. Field names and
sort/select/distinct names must exist on the struct (dotted paths reach into
nested structs and maps; the SQL store supports top-level fields only). Values
are converted to the field's Go type, so `"2024-01-02T00:00:00Z"` becomes a
`time.Time`. Anything unknown or malformed is a `400`.

## Errors

`{"code": "not_found", "message": "..."}`. Return `interlocutor.NotFound`,
`BadRequest`, `Unauthorized`, `Forbidden`, `Conflict`, `PreconditionFailed`,
`ValidationFailed`, ... from stores and hooks. Any other error is logged and
reported as an opaque `500`.

## Security

interlocutor does not know your users, but it will not serve a resource until you
have decided how it is protected. Every `Resource` is fail-closed:

| Configuration | Result |
|---|---|
| no `Authenticate`, no `AllowAnonymous()` | every request gets `401` and a message naming the missing call |
| authenticated (or anonymous) but no `Authorize`, no `SkipAuthorize()` | every request gets `403` and a message naming the missing call |
| `Authenticate` fails with a plain error | `401`, the error text as the message |
| `Authorize` fails with a plain error | `403`, the error text as the message |

Order per request: middleware (`Use`), `Authenticate`, `Authorize`, `Preprocess`,
then the store. `Authorize(func(r, op) error)` receives the operation
(`OpList`, `OpGet`, `OpCreate`, `OpUpdate`, `OpDelete`, `OpQuery`, or `OpCustom`
for routes added with `Handle`) and sees whatever `Authenticate` put in the
request context. Returning an `*Error` (e.g. `interlocutor.Wrap(err,
interlocutor.KindInternal, ...)`) bypasses the 401/403 mapping, so an outage of
your identity provider need not look like a bad password. Custom `Handle` routes
pass through the same gates.

Opting out is deliberate and visible in code: `AllowAnonymous()` skips
authentication, `SkipAuthorize()` skips authorization. Mounting a resource that
lacks both also logs a warning. The built-in `/ping` and `/openapi.json` routes
are not gated; use `WithoutBuiltins()` if the API description is sensitive.

What interlocutor also does for you: only declared struct fields can be filtered,
sorted or selected; operators are allow-listed; SQL values are always bound
parameters; request bodies are size-limited (`MaxBodyBytes`); list size is
capped. Report vulnerabilities as described in [SECURITY.md](../SECURITY.md).

## Embedding in another router

`Router` is an `http.Handler`. `Router.Matches(r)` reports whether interlocutor has a
route for a request, so you can attach it to an existing router (gorilla/mux,
chi, ...) and migrate one resource at a time:

```go
pr := interlocutor.NewRouter(interlocutor.WithoutBuiltins()) // keep your own /ping, /openapi
pr.Mount(interlocutor.NewResource("widgets", store).Authenticate(authn).Authorize(authz))
// register your other routes first, then:
legacy.MatcherFunc(func(r *http.Request, _ *mux.RouteMatch) bool { return pr.Matches(r) }).Handler(pr)
// serve the generated document wherever you like: pr.OpenAPI()
```

## Writing a Store

Implement `interlocutor.Store[T]` (and optionally `Counter`, `Distincter`), then run
the conformance suite. Note that `Delete` must return the removed record
atomically (e.g. `DELETE ... RETURNING`, `FindOneAndDelete`, or a locked read
plus delete in one transaction); the suite includes a concurrent-delete check.

```go
func TestConformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T) interlocutor.Store[storetest.Item] { return mystore.New[storetest.Item](...) })
}
```
