-- 000076: transactionally drop the legacy (dedup_key, occurred_at) unique
-- constraint/index on trader_wallet_event, matching by column set via
-- pg_constraint/pg_index. Retries on lock contention.

DO $$
DECLARE
  r record;
  attempt int := 0;
  max_attempts int := 10;
  legacy_cols name[] := ARRAY['dedup_key','occurred_at']::name[];
BEGIN
  PERFORM set_config('lock_timeout','2s',true);
  PERFORM set_config('statement_timeout','30s',true);
  LOOP
    BEGIN
      FOR r IN
        SELECT c.conname
        FROM pg_constraint c
        JOIN pg_class t ON t.oid=c.conrelid
        JOIN pg_namespace n ON n.oid=t.relnamespace
        WHERE n.nspname=current_schema() AND t.relname='trader_wallet_event'
          AND c.contype='u'
          AND (SELECT COALESCE(array_agg(a.attname ORDER BY a.attname), ARRAY[]::name[])
               FROM unnest(c.conkey) u(attnum)
               JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum=u.attnum)=legacy_cols
      LOOP
        EXECUTE format('ALTER TABLE trader_wallet_event DROP CONSTRAINT %I', r.conname);
      END LOOP;

      FOR r IN
        SELECT ic.relname AS idxname
        FROM pg_index ix
        JOIN pg_class ic ON ic.oid=ix.indexrelid
        JOIN pg_class tc ON tc.oid=ix.indrelid
        JOIN pg_namespace ns ON ns.oid=tc.relnamespace
        WHERE ns.nspname=current_schema() AND tc.relname='trader_wallet_event'
          AND ix.indisunique AND NOT ix.indisprimary
          AND NOT EXISTS (SELECT 1 FROM pg_constraint c WHERE c.conindid=ix.indexrelid)
          AND (SELECT COALESCE(array_agg(a.attname ORDER BY a.attname), ARRAY[]::name[])
               FROM unnest(ix.indkey::smallint[]) u(attnum)
               JOIN pg_attribute a ON a.attrelid=tc.oid AND a.attnum=u.attnum
               WHERE u.attnum>0)=legacy_cols
      LOOP
        EXECUTE format('DROP INDEX IF EXISTS %I', r.idxname);
      END LOOP;

      EXIT;
    EXCEPTION WHEN lock_not_available OR deadlock_detected THEN
      attempt := attempt + 1;
      IF attempt >= max_attempts THEN RAISE; END IF;
      PERFORM pg_sleep(1);
    END;
  END LOOP;
END $$;