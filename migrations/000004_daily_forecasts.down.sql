DROP INDEX IF EXISTS predictions_generated_at_idx;
DROP INDEX IF EXISTS predictions_scheduled_match_model_idx;
ALTER TABLE predictions DROP COLUMN IF EXISTS generation_source;
