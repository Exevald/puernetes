-- +goose Up
ALTER TABLE workspace DROP CONSTRAINT workspace_nlp_mode_check;
ALTER TABLE workspace ADD CONSTRAINT workspace_nlp_mode_check
    CHECK (nlp_mode IN ('OFF','SHADOW','AI_SHADOW','CHAT_AUTO'));

-- +goose Down
UPDATE workspace SET nlp_mode='OFF' WHERE nlp_mode IN ('AI_SHADOW','CHAT_AUTO');
ALTER TABLE workspace DROP CONSTRAINT workspace_nlp_mode_check;
ALTER TABLE workspace ADD CONSTRAINT workspace_nlp_mode_check
    CHECK (nlp_mode IN ('OFF','SHADOW'));
