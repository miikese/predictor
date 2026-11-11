DROP TRIGGER IF EXISTS predictions_immutable_update ON predictions;
DROP FUNCTION IF EXISTS reject_prediction_mutation();
DROP TABLE IF EXISTS predictions;
DROP TABLE IF EXISTS model_versions;
DROP TABLE IF EXISTS provider_sync_logs;
DROP TABLE IF EXISTS matches;
DROP TABLE IF EXISTS teams;
DROP TABLE IF EXISTS leagues;
DROP TABLE IF EXISTS data_providers;
