CREATE TABLE IF NOT EXISTS user_notification_preferences (
    user_id              UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    liquidation_warnings BOOLEAN NOT NULL DEFAULT TRUE,
    order_algo_fills     BOOLEAN NOT NULL DEFAULT TRUE,
    deposits_withdrawals BOOLEAN NOT NULL DEFAULT TRUE,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
