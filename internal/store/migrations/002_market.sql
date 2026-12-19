-- The market an account trades. No account can exist before this migration:
-- it came with the first version of the bot that creates any.
ALTER TABLE accounts ADD COLUMN market_id integer NOT NULL;
