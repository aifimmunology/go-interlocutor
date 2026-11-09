# Security policy

## Reporting a vulnerability

Please do not open a public issue. Use GitHub's private vulnerability reporting
("Security" tab → "Report a vulnerability") on this repository. We aim to
acknowledge reports within 5 business days.

## Scope

interlocutor builds database queries from untrusted request input. Reports about
filter/sort/select handling, operator or SQL/NoSQL injection, response-leaking
of internal errors, or request-size handling are in scope. interlocutor
provides the hooks for authentication and authorization (`Authenticate`,
`Authorize`) and refuses to serve a resource until they are set or explicitly
skipped, but it does not implement an identity system; see docs/GUIDE.md.
Ways to bypass those gates are in scope.

## Supported versions

Pre-1.0: only the latest release receives fixes.
