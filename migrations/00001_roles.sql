-- +goose Up
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'api_user') THEN
        CREATE ROLE api_user WITH LOGIN PASSWORD 'api_password';
    END IF;
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'ledger_writer') THEN
        CREATE ROLE ledger_writer WITH LOGIN PASSWORD 'ledger_password';
    END IF;
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'risk_worker') THEN
        CREATE ROLE risk_worker WITH LOGIN PASSWORD 'risk_password';
    END IF;
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'reconciliation_worker') THEN
        CREATE ROLE reconciliation_worker WITH LOGIN PASSWORD 'reconciler_password';
    END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'reconciliation_worker') THEN
        DROP ROLE reconciliation_worker;
    END IF;
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'risk_worker') THEN
        DROP ROLE risk_worker;
    END IF;
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'ledger_writer') THEN
        DROP ROLE ledger_writer;
    END IF;
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'api_user') THEN
        DROP ROLE api_user;
    END IF;
END
$$;
-- +goose StatementEnd
