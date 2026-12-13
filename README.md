# issuepost

*[日本語版 README](README.ja.md)*

One place for the issues your apps hear about.

Several apps, one ledger. Each app posts what it hears — a crash it detected itself, or a
bug, request, question or note a person typed — to a single endpoint. The ledger keeps them
all in one table, tells you who is waiting on whom, and shows you where the trouble is
concentrated.

> **Status: server and case CLI implemented in Go (Go 1.22).** This repository contains a
> report ingestion server (`cmd/issuepost`) and a case CLI (`issuepost case show` /
> `issuepost case set`). Running the server requires a TOML configuration (`-config`) and a
> reachable MariaDB database (attachments and notifications are optional). Case CLI commands
> require a running service and operator credentials (`ISSUEPOST_URL`, `ISSUEPOST_TOKEN`).
> Prebuilt release binaries and production deployment are not yet published.
>
> To inspect the command-line flags from source without a database, build with
> `go build ./cmd/issuepost` and run the resulting binary with `-h`.
>
> The contract and schema are documented in **[docs/design.md](docs/design.md)** and
> **[sql/](sql/)**. **The design document is written in Japanese**; its §2 carries a
> **Japanese / stored identifier / English** mapping table for origin, kind, status, approval
> state, link type and the two dates — **the stored values are ASCII identifiers and are never
> translated**, so that table and the schema in `sql/` are usable without reading Japanese.

## The problem

You run more than one internal application. Each one grows its own way of hearing about
problems: a chat thread here, a spreadsheet there, an error log nobody reads. The same
report gets a different number in each system, a different set of statuses, and a different
notion of "done". Nobody can answer "how many things are stuck, and on whom?" without
asking three people.

Splitting it further does not help. **One case is one thing, so it should live in one place.**

## The shape

- **Each app posts its own reports.** No app collects for another. The ledger stores what it
  receives without reshaping it.
- **One table for four kinds.** A crash the system detected, a bug a person reported, a
  feature request, a question — these are attributes of one record, not four systems.
  Keeping them together is what makes the numbers readable: *a screen with many questions
  is not broken, it is unclear.*
- **Context comes from the app, not the reporter.** Screen, environment, version and URL are
  attached automatically. The person writes what happened, nothing else.
- **Duplicates add a person, not a number.** The second report of the same thing joins the
  first. How many people hit it becomes the priority signal.
- **Links, not copies.** A record can point at the commit that fixed it and the document that
  explains it.
- **Failing to send is never silent.** If a report cannot reach the ledger, the app says so
  on the spot and keeps the text on screen. It does not queue the report, and it never tells
  the user "received" when nothing was stored. The ledger issues the case number, so a
  failed post has no number to show.

## Ingest

Apps authenticate with a bearer token, optionally restricted by source address. One endpoint,
same payload shape for every app and every kind of report.

## Current implementation and references

- **Implemented in source**: report ingestion server (`cmd/issuepost`, `-config <path>`) and
  operator case CLI (`issuepost case show` / `issuepost case set`), targeting Go 1.22.
- **Design and schema**: see **[docs/design.md](docs/design.md)** and **[sql/](sql/)**.
- **Minimal local check (no DB required)**: `go build ./cmd/issuepost` then run the binary
  with `-h` (or run `go test ./...`). Starting the server requires a TOML configuration and
  MariaDB; `case` subcommands require a running server and operator credentials.
- **Not yet published**: prebuilt distribution packages and production deployment procedures
  are not yet verified or released. Issues and discussion are welcome.

## License

Apache License 2.0. See [LICENSE](LICENSE).
