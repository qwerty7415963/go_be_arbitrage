-- Rollback Strategy Bot P3: live sessions + durable state + outbox.

DROP TABLE IF EXISTS strategy_intent_outbox;
DROP TABLE IF EXISTS strategy_events;
DROP TABLE IF EXISTS strategy_checkpoints;
DROP TABLE IF EXISTS strategy_sessions;
