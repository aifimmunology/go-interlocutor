# Releasing

The store modules require the root module at `v0.0.0` with a `replace` for local
development (and `go.work`). To release `vX.Y.Z`:

1. Tag the root module: `git tag vX.Y.Z && git push origin vX.Y.Z`.
2. In each of `store/sqlstore`, `store/mongostore`, `integration`:
   `go mod edit -require=github.com/aifimmunology/go-interlocutor@vX.Y.Z -dropreplace=github.com/aifimmunology/go-interlocutor`
   (the `integration` module also drops its replaces of the two store modules).
3. `GOWORK=off go mod tidy && GOWORK=off go test ./...` in each.
4. Commit, then tag the submodules: `git tag store/sqlstore/vX.Y.Z`,
   `store/mongostore/vX.Y.Z` and push.
5. Restore the replaces on the development branch.
6. Update `CHANGELOG.md`.
