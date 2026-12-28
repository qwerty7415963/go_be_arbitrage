DO $$
BEGIN
    IF to_regclass('trader_fill_buffer_old') IS NOT NULL THEN
        IF (SELECT count(*) FROM trader_fill_buffer_old) = 0 THEN
            DROP TABLE trader_fill_buffer_old;
        ELSE
            RAISE EXCEPTION 'trader_fill_buffer_old is not empty; refusing to drop';
        END IF;
    END IF;
END $$;
