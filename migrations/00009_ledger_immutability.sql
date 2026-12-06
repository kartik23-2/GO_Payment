-- +goose Up
-- +goose StatementBegin
CREATE FUNCTION reject_ledger_mutation()
RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'ledger entries are immutable';
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER ledger_no_update
BEFORE UPDATE OR DELETE ON ledger_entries
FOR EACH ROW
EXECUTE FUNCTION reject_ledger_mutation();

-- +goose Down
DROP TRIGGER IF EXISTS ledger_no_update ON ledger_entries;
DROP FUNCTION IF EXISTS reject_ledger_mutation();
