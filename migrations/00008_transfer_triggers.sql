-- +goose Up
-- +goose StatementBegin
CREATE FUNCTION validate_transfer_transition()
RETURNS trigger AS $$
BEGIN
    IF OLD.status = NEW.status THEN
        NEW.updated_at = now();
        RETURN NEW;
    END IF;

    IF OLD.status = 'pending' AND NEW.status IN ('posted', 'failed') THEN
        NEW.updated_at = now();
        RETURN NEW;
    END IF;

    IF OLD.status = 'posted' AND NEW.status = 'reversed' THEN
        NEW.updated_at = now();
        RETURN NEW;
    END IF;

    RAISE EXCEPTION 'illegal transfer transition: % -> %', OLD.status, NEW.status;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER transfer_state_machine
BEFORE UPDATE OF status ON transfers
FOR EACH ROW
EXECUTE FUNCTION validate_transfer_transition();

-- +goose StatementBegin
CREATE FUNCTION assert_posted_transfer_balanced()
RETURNS trigger AS $$
DECLARE
    debits bigint;
    credits bigint;
    cnt bigint;
BEGIN
    IF NEW.status <> 'posted' THEN
        RETURN NEW;
    END IF;

    SELECT
        COUNT(*),
        COALESCE(SUM(amount_minor) FILTER (WHERE direction = 'debit'), 0),
        COALESCE(SUM(amount_minor) FILTER (WHERE direction = 'credit'), 0)
    INTO cnt, debits, credits
    FROM ledger_entries
    WHERE transfer_id = NEW.id;

    IF cnt < 2 OR debits <> credits OR debits <= 0 THEN
        RAISE EXCEPTION 'unbalanced transfer % (count=%, debits=%, credits=%)', NEW.id, cnt, debits, credits;
    END IF;

    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER transfer_posted_balanced
AFTER INSERT OR UPDATE OF status ON transfers
DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW
EXECUTE FUNCTION assert_posted_transfer_balanced();

-- +goose Down
DROP TRIGGER IF EXISTS transfer_posted_balanced ON transfers;
DROP FUNCTION IF EXISTS assert_posted_transfer_balanced();
DROP TRIGGER IF EXISTS transfer_state_machine ON transfers;
DROP FUNCTION IF EXISTS validate_transfer_transition();
