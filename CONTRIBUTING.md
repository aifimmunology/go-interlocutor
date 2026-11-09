# Contributing

Thanks for helping. Please open an issue before large changes.

## Layout

This repository is several Go modules tied together by `go.work`:

| module | contents |
|---|---|
| `.` | core, `store/memory`, `storetest` (depends only on `google/uuid`) |
| `store/sqlstore` | GORM v2 store |
| `store/mongostore` | MongoDB store (official v2 driver) |
| `integration` | end-to-end tests across all stores |

## Tests

```sh
go test -race ./...                         # core + memory store
for m in store/sqlstore store/mongostore integration; do (cd $m && go test -race ./...); done
```

Database-backed tests are skipped unless their variables are set:

```sh
INTERLOCUTOR_MONGO_URI=mongodb://localhost:27017
INTERLOCUTOR_MYSQL_DSN='root@tcp(127.0.0.1:3306)/interlocutor_test?parseTime=true&loc=UTC'
INTERLOCUTOR_POSTGRES_DSN='postgres://postgres:pw@127.0.0.1:5432/interlocutor_test'
```

New stores must pass `storetest.Run`. Security-relevant changes (anything that
touches filter, sort or select handling) need a test in `harden_test.go` or
`integration/hostile_test.go`.

## Style

`gofmt`, `go vet`, and no new dependencies in the root module without
discussion. By contributing you agree your work is licensed under the
repository's BSD-3-Clause license.
