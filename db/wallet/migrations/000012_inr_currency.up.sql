BEGIN;

-- Add INR system accounts alongside existing USD/EUR/GBP/JPY accounts so INR
-- wallets, deposits, holds, FX, and payment links use balanced double-entry ledger rows.
INSERT INTO accounts (kind, name, currency, normal_balance) VALUES
    ('system', 'settlement', 'INR', 'debit'),
    ('system', 'holds', 'INR', 'credit'),
    ('system', 'fx', 'INR', 'credit'),
    ('system', 'fx_fees', 'INR', 'credit')
ON CONFLICT (name, currency) WHERE kind = 'system' DO NOTHING;

-- External payment provider clearing accounts hold receivables collected by
-- third-party/sandbox gateways until settled into merchant wallets.
INSERT INTO accounts (kind, name, currency, normal_balance) VALUES
    ('system', 'provider_clearing', 'INR', 'debit'),
    ('system', 'provider_clearing', 'USD', 'debit'),
    ('system', 'provider_clearing', 'EUR', 'debit'),
    ('system', 'provider_clearing', 'GBP', 'debit'),
    ('system', 'provider_clearing', 'JPY', 'debit')
ON CONFLICT (name, currency) WHERE kind = 'system' DO NOTHING;

COMMIT;
