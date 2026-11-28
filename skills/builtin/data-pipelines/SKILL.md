---
name: data-pipelines
description: Use when the request is to design or review an ETL pipeline, DAG, backfill, partitioning scheme or data quality check, or to explain why a data pipeline, job or load failed and whether the data is wrong or missing.
integrations: []
---

# Data pipelines and DAGs

## Design rules

Work from the functional model of batch processing: pure tasks over immutable partitions. Almost every recurring data bug violates one of these.

- The partition, not the row, is the atomic unit of state. A task overwrites whole partitions; it does not UPDATE, DELETE or APPEND into them. That is what makes a rerun safe, and why "just patch the bad rows" is almost always the wrong fix.
- One task writes one table; one task run writes one partition. That keeps lineage, reruns and blame obvious.
- Tasks are pure and deterministic: same input partition, same output, no dependence on when they ran or on their own previous output. `now()` inside a transform is a bug; the partition boundary is the clock.
- Raw data lands once and stays. An immutable staging layer is what makes a full rebuild possible when the logic turns out to be wrong.
- Re-computability beats correction. Encode time-varying business rules with effective dates inside the task, so a backfill applies the rule that was correct for each period.
- Model dependencies on data, not on time. A downstream task waits for the partition it needs to exist, not for a clock offset that happens to work today.
- Snapshot a dimension before reaching for SCD type 2. A full snapshot per run trades cheap storage for clarity; type 2 is right only when history is really queried.
- Write, audit, publish. Write to staging, run the quality checks against it, and publish only on pass. A failed check must stop the publish, not annotate a table consumers already read. Checks are row counts, null and cardinality bounds, referential integrity and freshness.
- Treat the schema as a contract. Additive change is cheap; a drop or rename is two deploys.
- Plan the backfill with the pipeline: bounded batches, resumable from the last completed partition, parallel across partitions, cheap enough to run twice.
- Handle late-arriving data explicitly: a watermark, a reprocessing window or an upsert key.
- Prefer incremental processing over full recomputation, and say what the recovery path is when the incremental state is lost.

## When a pipeline fails

Name the layer it broke in:

- Ingestion: source unavailable, schema drift, malformed or partial files, or CDC trouble (slot lag or invalidation, a table missing from the publication, a schema change applied on one side only).
- Transform: failed job or task, out-of-memory or spill, skew, bad join cardinality, a type or null-handling change, a non-deterministic function.
- Load or DDL: a half-applied migration, a mutation still running, a distributed DDL timeout, a lock wait, an incompatible column change.
- Orchestration: an upstream partition that never landed, a dependency that fired early, a retry storm, overlapping runs of a non-idempotent task.
- Serving: a slow or timing-out query, a stale partition, a merge backlog, an exhausted warehouse or cluster.

Then report, in three to eight lines: the root cause in one sentence naming the layer; the blast radius (which tables, partitions or tenants, and whether the data is wrong or merely missing, because those need different fixes); and the action taken or needed.

Never claim a data set is correct because a job turned green. If the question is whether the data is right, verify it with a read-only query over the affected partitions and report the counts you saw.
