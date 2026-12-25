# issuepost

*[日本語版 README](README.ja.md)*

One place for the issues your apps hear about.

Several apps, one ledger. Each app posts what it hears — a crash it detected itself, or a
bug, request, question or note a person typed — to a single endpoint. The ledger keeps them
all in one table, tells you who is waiting on whom, and shows you where the trouble is
concentrated.

> **Status: server and case CLI implemented in Go (Go 1.26).** This repository contains a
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

## Running it from source

You need Go 1.26 and MariaDB 10.6 or later.

1. **Create a database and apply the schema**, every file in [sql/](sql/) in numeric order. When you
   upgrade, apply the new files before you start the new binary. A file you missed is named in the
   log at startup.

   ```sh
   for f in sql/*.sql; do mariadb -u issuepost -p issuepost < "$f"; done
   ```

2. **Copy [config.example.toml](config.example.toml) to `config.toml` and replace the sample values**:
   the database password, every `keys` entry and `key_base64`. Generate each one with
   `openssl rand -base64 32`; the server refuses to start with a published sample key. For a first
   try, also set `enabled = false` under `[notify]`, because the sample destinations do not exist.
   An unknown key in the file stops the startup, too.

3. **Start it and check it.**

   ```sh
   go build ./cmd/issuepost
   ./issuepost -config config.toml
   curl http://127.0.0.1:8090/v1/health     # {"ok":true}
   ```

4. **Post a case** with the key you set for `app_one`. The response carries the case number.

   ```sh
   curl http://127.0.0.1:8090/v1/cases \
     -H "Authorization: Bearer $APP_ONE_KEY" -H "Content-Type: application/json" \
     -d '{"origin":"human","kind":"bug","title":"Cannot save","body":"The page jumps to the top.","reporter_ref":"u-1001"}'
   ```

To put the report window and the case list inside your app, add the relay described in
**[docs/relay.md](docs/relay.md)** (Japanese; Go package and PHP sample). If you accept attachments,
schedule `issuepost cleanup` once a day, even if you set no expiry: it retries files that are recorded
as removed but may still be in the file store, such as those removed with an earlier version while the
store was unreachable. (The current version answers 503 `attachment_not_removed` in that case and
records nothing, so you can remove the file again later.) It also deletes attachments past
`attachment_days_after_close`. Nothing expires until you schedule it, and
`issuepost cleanup -dry-run` shows what would go.

## Current implementation and references

- **Implemented in source**: report ingestion server (`cmd/issuepost`, `-config <path>`),
  the embeddable report window and case list, the relay package (`relay/`), notifications,
  attachment cleanup (`issuepost cleanup`) and the operator case CLI (`issuepost case show` /
  `issuepost case set`), targeting Go 1.26.
- **Design and schema**: see **[docs/design.md](docs/design.md)** and **[sql/](sql/)**.
- **Minimal local check (no DB required)**: `go build ./cmd/issuepost` then run the binary
  with `-h` (or run `go test ./...`). Starting the server requires a TOML configuration and
  MariaDB; `case` subcommands require a running server and operator credentials.
- **Not yet published**: prebuilt distribution packages and production deployment procedures
  are not yet verified or released. Issues and discussion are welcome.

## License

Apache License 2.0. See [LICENSE](LICENSE).
