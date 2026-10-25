-- +goose Up
-- The whole schema as of the first release. Earlier development migrations
-- were squashed into this one before anything reached production.
--
-- Money is an exact integer count of the currency's minor unit (sen, cents).
-- Never use REAL/DOUBLE PRECISION (inexact) or MONEY (depends on lc_monetary).

CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- Currencies the app can hold money in. minor_unit is the ISO 4217 number
-- of decimal places, so amounts can be stored as integers of the minor unit.
CREATE TABLE currencies (
    code       CHAR(3)  PRIMARY KEY CHECK (code ~ '^[A-Z]{3}$'),
    minor_unit SMALLINT NOT NULL CHECK (minor_unit BETWEEN 0 AND 4)
);

INSERT INTO currencies (code, minor_unit) VALUES
    ('IDR', 2),
    ('USD', 2),
    ('SGD', 2),
    ('MYR', 2),
    ('EUR', 2),
    ('JPY', 0);

CREATE TABLE users (
    id         UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    email      TEXT        NOT NULL UNIQUE CHECK (email = lower(email)),
    name       TEXT        NOT NULL,
    -- The public id other users pay: shown as a QR code and typed in by
    -- hand. Never the uuid above, which is the demo sign-in credential.
    wallet_id  TEXT        NOT NULL UNIQUE DEFAULT lpad(floor(random() * 1e10)::bigint::text, 10, '0')
        CONSTRAINT users_wallet_id_check CHECK (wallet_id ~ '^[0-9]{10}$'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- User main accounts (one per user and currency) and one system "master"
-- account per currency, through which all money enters and leaves the
-- system. balance_minor must always equal SUM(transactions.amount_minor)
-- for the account, so every write updates both in one database transaction.
CREATE TABLE accounts (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       UUID        REFERENCES users (id),
    kind          TEXT        NOT NULL,
    currency      CHAR(3)     NOT NULL REFERENCES currencies (code),
    balance_minor BIGINT      NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT accounts_kind_check CHECK (kind IN ('main', 'master')),
    CONSTRAINT accounts_owner_check CHECK ((kind = 'main') = (user_id IS NOT NULL)),
    -- Only the master account may go negative: minus the money in circulation.
    CONSTRAINT accounts_balance_check CHECK (kind = 'master' OR balance_minor >= 0),
    UNIQUE (user_id, kind, currency),
    -- Target for the composite foreign key on transactions.
    UNIQUE (id, currency)
);
CREATE UNIQUE INDEX accounts_one_master_per_currency ON accounts (currency) WHERE kind = 'master';

-- Double-entry: every movement of money is one journal entry with exactly
-- two postings (transactions rows), out of one account and into another,
-- summing to zero. transactions_entry_balanced enforces it at commit.
CREATE TABLE journal_entries (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    --   transfer    user to user
    --   top_up      master to a user (money entering the system)
    --   withdrawal  a user to master (money leaving the system)
    kind         TEXT        NOT NULL CONSTRAINT journal_entries_kind_check CHECK (kind IN ('transfer', 'top_up', 'withdrawal')),
    currency     CHAR(3)     NOT NULL REFERENCES currencies (code),
    amount_minor BIGINT      NOT NULL CHECK (amount_minor > 0),
    -- The sending user, for transfers; NULL for operator entries.
    initiated_by UUID        REFERENCES users (id),
    created_at   TIMESTAMPTZ NOT NULL
);

CREATE TABLE transactions (
    id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    entry_id        UUID        NOT NULL REFERENCES journal_entries (id),
    account_id      UUID        NOT NULL,
    -- Shown in the account's history: the other party ("Sarah Wijaya", "Top up").
    name            TEXT        NOT NULL,
    description     TEXT        NOT NULL,
    kind            TEXT        NOT NULL CHECK (kind IN ('in', 'out')),
    -- Signed: negative for money out.
    amount_minor    BIGINT      NOT NULL CHECK (amount_minor <> 0),
    currency        CHAR(3)     NOT NULL REFERENCES currencies (code),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- The client's Idempotency-Key, on the sender's posting of a transfer.
    -- Redis is the first line against duplicates; the unique constraint
    -- below is the backstop if Redis loses a key. Other rows keep NULL
    -- (NULLs never conflict).
    idempotency_key TEXT,
    CONSTRAINT transactions_sign_matches_kind CHECK ((kind = 'out') = (amount_minor < 0)),
    -- A transaction's currency must match its account's currency.
    CONSTRAINT transactions_account_fkey FOREIGN KEY (account_id, currency) REFERENCES accounts (id, currency),
    CONSTRAINT transactions_account_idempotency_key UNIQUE (account_id, idempotency_key)
);
-- Lists and their cursor paging: one account's rows, newest first.
CREATE INDEX transactions_account_created_at_idx ON transactions (account_id, created_at DESC, id DESC);
-- Finding an entry's two postings (the balance check, reconciling).
CREATE INDEX transactions_entry_idx ON transactions (entry_id);
-- Searching by name (?q= on /v1/transactions) is an ILIKE '%text%', which no
-- btree can serve: for a rare term the list query would walk the user's whole
-- history. A trigram index finds the matches directly. SearchTransactions is
-- always planned with the actual search text (see pgStore.SearchTransactions),
-- so short or common terms still walk the index above instead.
CREATE INDEX transactions_name_trgm_idx ON transactions USING gin (name gin_trgm_ops);

-- Runs at commit for every inserted posting: its entry must have exactly
-- two postings, in the entry's currency, of the entry's amount, summing to
-- zero. A transaction that writes only one leg can't commit.
-- +goose StatementBegin
CREATE FUNCTION check_entry_balanced() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    postings  INT;
    total     BIGINT;
    largest   BIGINT;
    currencies INT;
    entry     journal_entries%ROWTYPE;
BEGIN
    SELECT * INTO entry FROM journal_entries WHERE id = NEW.entry_id;
    SELECT count(*), COALESCE(SUM(amount_minor), 0), MAX(amount_minor), count(DISTINCT currency)
    INTO postings, total, largest, currencies
    FROM transactions WHERE entry_id = NEW.entry_id;
    IF postings <> 2 OR total <> 0 OR largest <> entry.amount_minor
       OR currencies <> 1 OR NEW.currency <> entry.currency THEN
        RAISE EXCEPTION 'journal entry % is unbalanced: % postings summing to %', NEW.entry_id, postings, total
            USING ERRCODE = 'check_violation', CONSTRAINT = 'transactions_entry_balanced';
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER transactions_entry_balanced
    AFTER INSERT ON transactions
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION check_entry_balanced();

-- +goose Down
DROP TABLE transactions;
DROP FUNCTION check_entry_balanced;
DROP TABLE journal_entries;
DROP TABLE accounts;
DROP TABLE users;
DROP TABLE currencies;
