ALTER TABLE predictions
    ADD COLUMN generation_source TEXT NOT NULL DEFAULT 'manual'
    CHECK (generation_source IN ('manual', 'scheduled'));

CREATE UNIQUE INDEX predictions_scheduled_match_model_idx
    ON predictions (match_id, model_version_id)
    WHERE generation_source = 'scheduled';

CREATE INDEX predictions_generated_at_idx
    ON predictions (generated_at DESC);
