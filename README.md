# issuepost

*[日本語版 README](README.ja.md)*

One place for the issues your apps hear about.

Several apps, one ledger. Each app posts what it hears — a crash it detected itself, or a
bug, request, question or note a person typed — to a single endpoint. The ledger keeps them
all in one table, tells you who is waiting on whom, and shows you where the trouble is
concentrated.

> **Status: design done, nothing implemented.** The contract four applications will build
> against is written down in **[docs/design.md](docs/design.md)** — the record, the configurable
> vocabularies, the ingest endpoint, tokens and visibility, the screens, and how long attachments
> live. The schema it maps to is in **[sql/](sql/)**. Read those before the code exists.
>
> **That design document is written in Japanese**, because the people
> implementing against it read Japanese; an English version will follow once the design has
> stopped moving. Its §2 carries a **Japanese / stored identifier / English** mapping table for
> origin, kind, status, approval state, link type and the two dates — **the stored values are
> ASCII identifiers and are never translated**, so that table is usable without reading Japanese.
> The schema in `sql/` is likewise readable on its own.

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

## Status and roadmap

The design has landed: see **[docs/design.md](docs/design.md)**. Next is a reference
implementation and a dashboard. Issues and discussion are welcome — the design document is
the right thing to argue with.

## License

Apache License 2.0. See [LICENSE](LICENSE).
