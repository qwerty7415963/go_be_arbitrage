DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1
    FROM pg_constraint c JOIN pg_class t ON t.oid=c.conrelid
    WHERE t.relname='trader_wallet_event' AND c.contype='u'
      AND (SELECT COALESCE(array_agg(a.attname ORDER BY a.attname), ARRAY[]::name[])
           FROM unnest(c.conkey) u(attnum)
           JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum=u.attnum)=
          ARRAY['dedup_key','occurred_at']::name[]
  ) THEN
    ALTER TABLE trader_wallet_event
      ADD CONSTRAINT dedup_key_occurred_at_key
      UNIQUE (dedup_key, occurred_at);
  END IF;
END $$;