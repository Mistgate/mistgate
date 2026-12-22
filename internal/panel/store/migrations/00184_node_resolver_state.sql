-- What the panel knows of each node's resolver: the agent's latest report (StatsBatch.resolver, protojson) and the counts
-- of each hour (StatsBatch.resolver_counters). The report is kept apart from node_live, which goes when the link drops:
-- whether the node is ready must not move with the link. state_since: since when mode, check and error_code of the report
-- are as they are. The hours are kept 48 h.

-- +goose Up
CREATE TABLE node_resolver (
    node_id     TEXT    PRIMARY KEY REFERENCES node (id) ON DELETE CASCADE,
    report_json TEXT    NOT NULL CHECK (json_valid(report_json)),
    reported_at INTEGER NOT NULL,
    state_since INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE node_resolver_hour (
    node_id         TEXT    NOT NULL REFERENCES node (id) ON DELETE CASCADE,
    hour_start      INTEGER NOT NULL CHECK (hour_start % 3600 = 0),
    queries         INTEGER NOT NULL,
    cache_hits      INTEGER NOT NULL,
    blocked         INTEGER NOT NULL,
    fallbacks       INTEGER NOT NULL,
    servfail        INTEGER NOT NULL,
    queries_per_min INTEGER NOT NULL,
    counted_at      INTEGER NOT NULL,
    PRIMARY KEY (node_id, hour_start)
) STRICT, WITHOUT ROWID;

-- +goose Down
DROP TABLE node_resolver_hour;
DROP TABLE node_resolver;
