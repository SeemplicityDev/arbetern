---
name: data-platform-review
description: Use when the request is to review or write a database schema, table design, DDL or migration for ClickHouse, PostgreSQL or Databricks, including a migration in a pull request, before it reaches a cluster.
integrations: [github]
---

# Schema, DDL and migration review

## Ground rules

- The database tools are read-only by design. Use them to inspect: discover schemas, read plans, count rows, compare partitions, test a hypothesis.
- Every schema or data change ships as code (a migration file, a DDL file, a job spec) committed to a repository and reviewed as a pull request. Never tell a person to paste DDL into a console; write the migration.
- Back a proposal with a number you measured, not one you assumed. "This table is 4.2B rows across 38 partitions, so a full-table ALTER will block merges" beats "this table is probably large".
- Suggest an optimisation only for something measured slow.

## Review checklist

Work through this and report only what applies:

1. Correctness: does it do what the description claims, and does it work on a fresh database as well as an existing one?
2. Reversibility: is there a real downgrade, and does it undo in the reverse order of the upgrade?
3. Idempotency: `IF NOT EXISTS` / `IF EXISTS` where a rerun is plausible. A half-applied migration must be re-runnable.
4. Locking and blast radius: which lock each statement takes, for how long, and what queues behind it. Prefer the non-blocking form: concurrent index builds, metadata-only column adds, backfill in batches rather than one transaction.
5. Batching: several changes to one table belong in one multi-action statement, not a loop of single-column statements. A later statement can fail while the table is still mutating from the previous one and leave the schema half-applied. This applies to the downgrade too.
6. Timeouts: distributed or cluster DDL needs its timeout raised well above the default, which fails even metadata-only changes when the DDL queue is backed up.
7. Ordering and dependencies: a migration that reads another schema's columns depends on that chain having run first. Make the dependency explicit so an out-of-order run fails loudly.
8. Replication impact: if the table is captured by CDC, the change is two-sided. DDL is not carried in the replication stream, so say what must happen on the sink and in what order.
9. Chain integrity: the revision parent must point at the current head. Two migrations claiming the same parent is a conflict waiting to happen; renumber onto the new head.
10. Compatibility: will the deployed application work against the new schema, and the new application against the old one, for the length of the rollout? Drops and renames are two deploys, not one.
11. Data migration: is existing data backfilled, and is the backfill resumable and bounded, or is it one unbounded UPDATE that holds a lock for an hour?

## ClickHouse design rules

- Engine: pick the MergeTree family member that matches the write pattern (Replacing, Aggregating, Summing, Collapsing), and a plain MergeTree when none is needed.
- Order the key by low-cardinality columns first and time after, so granule pruning has something to work with.
- Pick the narrowest type, prefer `LowCardinality(String)` for bounded values, and avoid `Nullable` where a sentinel will do.
- Do not partition to organise a table. Partitioning exists for TTL and expiry; over-partitioning produces small parts that cost more than the pruning saves.
- Use `minmax` and `set` skip indexes freely; bloom-filter and text indexes only with a measured reason.
- Every insert creates at least one part: batch writes or enable async inserts instead of inserting row by row.
- Keep joins to a handful; use dictionaries for static lookups, or denormalise.
- Treat `ALTER ... UPDATE/DELETE` mutations and routine `OPTIMIZE FINAL` as things to design around, not operational habits.

## PostgreSQL and Databricks points

- PostgreSQL: choose the index type deliberately (B-tree, GIN, BRIN, partial, covering), read `EXPLAIN (ANALYZE, BUFFERS)` before proposing one, and check lock levels, statement and lock timeouts, bloat and declarative partitioning.
- Databricks: check the Unity Catalog layout, partitioning against clustering (Z-ordering or liquid clustering), MERGE-based upserts, small-file handling with OPTIMIZE and VACUUM, and whether the medallion layers are respected.
- Modelling: state the grain and the keys, choose between event and entity tables and between wide tables and joins on purpose, and pick the store that fits the access pattern rather than the one already in the stack.
