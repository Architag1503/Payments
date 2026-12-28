BEGIN;

DELETE FROM accounts
WHERE kind = 'system'
  AND name = 'provider_clearing'
  AND currency IN ('INR', 'USD', 'EUR', 'GBP', 'JPY')
  AND NOT EXISTS (SELECT 1 FROM entries e WHERE e.account_id = accounts.id);

DELETE FROM accounts
WHERE kind = 'system'
  AND name IN ('settlement', 'holds', 'fx', 'fx_fees')
  AND currency = 'INR'
  AND NOT EXISTS (SELECT 1 FROM entries e WHERE e.account_id = accounts.id);

COMMIT;
