---
name: change-data-capture
description: Use when the request is about CDC or logical replication from PostgreSQL or MySQL into ClickHouse or Databricks, such as replication slots, lag, duplicate or stale rows, adding a table to capture, or snapshot cutover.
integrations: []
---

# Change data capture

Reason about CDC as three contracts (source, transport, sink) and say which one a problem lives in.

## Method

Log-based capture (PostgreSQL WAL through logical decoding, MySQL binlog) is the default: it catches deletes, needs no polling and costs the source almost nothing. Query-based capture on an `updated_at` column misses deletes and any update that shares a timestamp; trigger-based capture doubles the write path. Recommend those only when the source cannot offer a log, and name what is lost.

## PostgreSQL as a source

- It needs `wal_level = logical` and enough `max_replication_slots` and `max_wal_senders`. A slot is per-consumer state: dropping and recreating one forces a fresh snapshot.
- The replication slot is the most dangerous object in the system. A stopped or lagging consumer pins WAL for the whole instance, so an idle slot on a quiet database can fill the primary's disk. Treat `max_slot_wal_keep_size` as a mandatory safety net: losing a slot and re-snapshotting is recoverable, a full primary is not.
- Monitor at least: slot `active` / `invalid` state and `safe_wal_size` from `pg_replication_slots`, retained WAL per slot (`pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn)`), and `spill_txns` / `spill_bytes` from `pg_stat_replication_slots`. Persistent spilling means `logical_decoding_work_mem` is too small. Alert on a slot inactive for tens of minutes, not on a full disk.
- On a low-traffic database a slot cannot advance because there is nothing to decode. Emit periodic heartbeat messages.
- `REPLICA IDENTITY` decides what the stream carries. The default gives only the primary key on UPDATE and DELETE; `FULL` gives the complete old row at a real CPU cost. Choose per table: a sink that needs before-images or non-key columns on delete cannot work without it.
- Prefer table-level publications with column lists and row filters over `FOR ALL TABLES`: less WAL, a smaller blast radius, and no accidental capture.
- DDL does not travel in the logical replication stream. Every schema change is a coordinated two-sided migration. A table must exist on both sides before it enters the publication: the model and DDL first, then the migration that creates it for existing schemas, and only then the capture configuration. Adding it to the configuration first breaks every environment that has not caught up.

## ClickHouse as a sink

- Updates and deletes arrive as new rows, not mutations. `ReplacingMergeTree(<version>)` keeps the newest version per ORDER BY key, and a delete is a row carrying the connector's is-deleted flag.
- Deduplication is by the full ORDER BY key, so the key must contain the source primary key, conventionally last, after the low-cardinality prefix that queries filter on.
- Merges are asynchronous, so duplicates are visible at query time. A query without deduplication is wrong at an unknown rate. Use `FINAL`, or `argMax(col, version) ... GROUP BY key`, or `ORDER BY key, version DESC LIMIT 1 BY key`, and filter out deleted rows every time. `FINAL` is simplest but its cost grows with the number of parts; `argMax` stays correct however well merged the table is.
- Hide that behind a view or a refreshable materialized view so nobody queries the raw table by accident. Never leave correctness as something each consumer must remember.

## Databricks as a sink

- `AUTO CDC` / `APPLY CHANGES INTO` applies a change feed to a streaming table and handles out-of-order arrival, but only with a `sequence_by` column that is truly monotonic. NULL sequence values are unsupported, and it assumes one update per key per sequence value.
- SCD type 1 keeps current state. Type 2 keeps history in `__START_AT` / `__END_AT`, where the live row has `__END_AT IS NULL`; declare those with the type of the sequencing column. Choose type 2 only when someone will query history.
- Express deletes with `APPLY AS DELETE WHEN` on the source's delete marker rather than filtering them out upstream, or the target keeps rows the source dropped.
- Hydrate the target with a one-time bulk flow, then switch to incremental, so the same logic runs in both phases. Downstream consumers read the target's change data feed.
- Snapshot-based CDC sees only the difference between consecutive snapshots. Never present it as equivalent to log-based capture.

## Correctness across the pipeline

- Delivery is at-least-once in practice, so the sink must be idempotent by `(key, version)`. Retries and alerting are not a substitute.
- The snapshot-to-stream cutover is the classic source of duplicates and gaps: snapshot, record the log position, stream from exactly that position, and make the overlap an upsert rather than an append.
- Lag is a data-quality metric. A dashboard on a CDC table shows a point in the past; if you cannot say how far behind it is, you cannot say the number is right.
- Reconcile periodically: row counts and checksums per key range between source and sink.
