-- +goose Up
-- ADR-0012：审计分层保留天数（分开 GC）、GC 执行状态以及外部采集外发（OTLP / Langfuse）配置。

ALTER TABLE gateway_settings
    ADD COLUMN retention_long_days INTEGER NOT NULL DEFAULT 180
        CHECK (retention_long_days >= 0 AND retention_long_days <= 3650),
    ADD COLUMN retention_short_days INTEGER NOT NULL DEFAULT 3
        CHECK (retention_short_days >= 0 AND retention_short_days <= 3650);

CREATE TABLE audit_gc_status (
    id                    INTEGER     PRIMARY KEY CHECK (id = 1),
    last_run_at           TIMESTAMPTZ,
    last_trigger          TEXT        NOT NULL DEFAULT '' CHECK (last_trigger IN ('', 'scheduled', 'manual')),
    last_status           TEXT        NOT NULL DEFAULT 'idle' CHECK (last_status IN ('idle', 'running', 'succeeded', 'failed')),
    last_deleted_long     BIGINT      NOT NULL DEFAULT 0,
    last_deleted_short    BIGINT      NOT NULL DEFAULT 0,
    last_deleted_payloads BIGINT      NOT NULL DEFAULT 0,
    last_duration_ms      BIGINT      NOT NULL DEFAULT 0,
    last_error_type       TEXT        NOT NULL DEFAULT '',
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO audit_gc_status (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

CREATE TABLE telemetry_settings (
    id                         INTEGER     PRIMARY KEY CHECK (id = 1),
    mode                       TEXT        NOT NULL DEFAULT 'disabled' CHECK (mode IN ('disabled', 'otlp', 'langfuse')),
    export_scope               TEXT        NOT NULL DEFAULT 'hit_only' CHECK (export_scope IN ('hit_only', 'all')),
    include_payloads           BOOLEAN     NOT NULL DEFAULT true,
    max_payload_bytes          INTEGER     NOT NULL DEFAULT 262144 CHECK (max_payload_bytes >= 1024 AND max_payload_bytes <= 1048576),
    otlp_endpoint              TEXT        NOT NULL DEFAULT '',
    otlp_signal                TEXT        NOT NULL DEFAULT 'traces' CHECK (otlp_signal IN ('traces', 'logs')),
    otlp_encoding              TEXT        NOT NULL DEFAULT 'protobuf' CHECK (otlp_encoding IN ('protobuf', 'json')),
    otlp_headers_ciphertext    BYTEA,
    otlp_header_names          TEXT[]      NOT NULL DEFAULT '{}',
    langfuse_base_url          TEXT        NOT NULL DEFAULT '',
    langfuse_public_key        TEXT        NOT NULL DEFAULT '',
    langfuse_secret_ciphertext BYTEA,
    langfuse_export_scores     BOOLEAN     NOT NULL DEFAULT false,
    key_version                INTEGER     NOT NULL DEFAULT 1,
    version                    BIGINT      NOT NULL DEFAULT 0,
    updated_at                 TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO telemetry_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

-- +goose Down
DROP TABLE telemetry_settings;
DROP TABLE audit_gc_status;
ALTER TABLE gateway_settings
    DROP COLUMN retention_short_days,
    DROP COLUMN retention_long_days;
