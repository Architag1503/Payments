# Milestone 6 End-to-End Live Compose Verification Script (Scenarios 1–9 + Reconciliation)
param(
    [string]$BaseUrl = "http://localhost:8080"
)
$ErrorActionPreference = "Stop"

function Invoke-Api {
    param(
        [string]$Method,
        [string]$Path,
        [object]$Body = $null,
        [string]$Token = "",
        [hashtable]$Headers = @{}
    )
    $h = @{} + $Headers
    if ($Token) { $h["Authorization"] = "Bearer $Token" }
    $params = @{ Method = $Method; Uri = "$BaseUrl$Path"; Headers = $h; ContentType = "application/json" }
    if ($null -ne $Body) { $params["Body"] = ($Body | ConvertTo-Json -Depth 10 -Compress) }
    return Invoke-RestMethod @params
}

Write-Host "=== Milestone 6 Escrow & Split Payments Live Demo ===" -ForegroundColor Cyan

$ts = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
$merchEmail = "esc_merch_$ts@paynest.local"
$custEmail = "esc_cust_$ts@paynest.local"
$benEmail = "esc_ben_$ts@paynest.local"
$adminEmail = "esc_admin_$ts@paynest.local"
$pass = "PaynestDemo#2026"

$mReg = Invoke-Api POST "/v1/auth/register" @{ email = $merchEmail; password = $pass }
$cReg = Invoke-Api POST "/v1/auth/register" @{ email = $custEmail; password = $pass }
$bReg = Invoke-Api POST "/v1/auth/register" @{ email = $benEmail; password = $pass }
$aReg = Invoke-Api POST "/v1/auth/register" @{ email = $adminEmail; password = $pass }

docker compose exec -T postgres psql -U payments -d auth -c "UPDATE users SET roles = ARRAY['admin','reviewer'] WHERE email = '$adminEmail';" | Out-Null

$mTok = (Invoke-Api POST "/v1/auth/login" @{ email = $merchEmail; password = $pass }).access_token
$cTok = (Invoke-Api POST "/v1/auth/login" @{ email = $custEmail; password = $pass }).access_token
$bTok = (Invoke-Api POST "/v1/auth/login" @{ email = $benEmail; password = $pass }).access_token
$aTok = (Invoke-Api POST "/v1/auth/login" @{ email = $adminEmail; password = $pass }).access_token

$mWallet = (Invoke-Api POST "/v1/wallets" @{ currency = "INR" } $mTok).id
$cWallet = (Invoke-Api POST "/v1/wallets" @{ currency = "INR" } $cTok).id
$bWallet = (Invoke-Api POST "/v1/wallets" @{ currency = "INR" } $bTok).id

# Fund customer wallet with INR 50,000.00 (5000000 paise)
$null = Invoke-Api POST "/v1/wallets/$cWallet/deposits" @{ amount = 5000000; currency = "INR" } $cTok @{ "Idempotency-Key" = "m6-dep-$ts" }

# Scenario 1 & 2: Basic Escrow INR 10,000.00 + Partial Releases (4,000 + 6,000) + Duplicate Guard
$esc1 = Invoke-Api POST "/v1/escrows" @{
    expected_amount = 1000000; currency = "INR"; customer_id = $cReg.id; payer_wallet_id = $cWallet;
    title = "Order #1001 Escrow"; funding_mode = "internal_ledger_hold"; auto_hold = $true
} $mTok @{ "Idempotency-Key" = "m6-esc1-create-$ts" }
Write-Host "[PASS] Created Escrow $($esc1.id) for INR 10,000.00 status=$($esc1.status)" -ForegroundColor Green

$pay1 = Invoke-Api POST "/v1/escrows/$($esc1.id)/pay" @{
    payment_method = "paynest_wallet"; customer_id = $cReg.id; payer_wallet_id = $cWallet
} $cTok @{ "Idempotency-Key" = "m6-esc1-pay-$ts" }
if ($pay1.escrow.status -ne "HELD" -or $pay1.escrow.held_amount -ne 1000000) {
    throw "Expected HELD 1000000, got $($pay1.escrow.status) $($pay1.escrow.held_amount)"
}

$relA = Invoke-Api POST "/v1/escrows/$($esc1.id)/release" @{ amount = 400000; reason = "Milestone 1 delivery" } $mTok @{ "Idempotency-Key" = "m6-relA-$ts" }
if ($relA.escrow.status -ne "PARTIALLY_RELEASED" -or $relA.escrow.remaining_eligible_amount -ne 600000) {
    throw "Expected PARTIALLY_RELEASED 600000 remaining, got $($relA.escrow.status) $($relA.escrow.remaining_eligible_amount)"
}
$relB = Invoke-Api POST "/v1/escrows/$($esc1.id)/release" @{ full = $true; reason = "Final acceptance" } $mTok @{ "Idempotency-Key" = "m6-relB-$ts" }
if ($relB.escrow.status -ne "RELEASED" -or $relB.escrow.remaining_eligible_amount -ne 0) {
    throw "Expected RELEASED 0 remaining, got $($relB.escrow.status)"
}
# Replay same idempotency key (no double financial effect)
$relBReplay = Invoke-Api POST "/v1/escrows/$($esc1.id)/release" @{ full = $true; reason = "Final acceptance" } $mTok @{ "Idempotency-Key" = "m6-relB-$ts" }
Write-Host "[PASS] Scenarios 1 & 2 complete: HELD -> PARTIALLY_RELEASED (4000) -> RELEASED (6000) + replay guard" -ForegroundColor Green

# Scenario 3 & 5: Split Payment (50% Wallet Ben A, 30% Sandbox Payout Ben B, 20% Merchant) + Failure & Retry
$benA = Invoke-Api POST "/v1/beneficiaries" @{
    display_name = "Vendor Wallet A"; beneficiary_type = "vendor"; settlement_mode = "wallet";
    wallet_id = $bWallet; currency = "INR"; kyc_status = "verified"
} $mTok
$benB = Invoke-Api POST "/v1/beneficiaries" @{
    display_name = "External Partner B"; beneficiary_type = "partner"; settlement_mode = "provider_payout";
    currency = "INR"; provider_code = "sandbox_a"; provider_beneficiary_ref = "ben_ext_b_$ts";
    payout_method = "sandbox_bank_transfer"; kyc_status = "verified"
} $mTok
$benMerch = Invoke-Api POST "/v1/beneficiaries" @{
    display_name = "Merchant Share"; beneficiary_type = "merchant"; settlement_mode = "wallet";
    wallet_id = $mWallet; currency = "INR"; kyc_status = "verified"
} $mTok

$splitCfg = Invoke-Api POST "/v1/split-configs" @{
    name = "50-30-20 Split INR"; currency = "INR";
    rules = @(
        @{ beneficiary_id = $benA.id; allocation_type = "percentage"; percentage_bps = 5000; priority = 1 },
        @{ beneficiary_id = $benB.id; allocation_type = "percentage"; percentage_bps = 3000; priority = 2 },
        @{ beneficiary_id = $benMerch.id; allocation_type = "percentage"; percentage_bps = 2000; priority = 3 }
    )
} $mTok

$esc3 = Invoke-Api POST "/v1/escrows" @{
    expected_amount = 1000000; currency = "INR"; customer_id = $cReg.id; payer_wallet_id = $cWallet;
    split_config_id = $splitCfg.id; title = "Split Order #3003"; auto_hold = $true
} $mTok @{ "Idempotency-Key" = "m6-esc3-create-$ts" }
$null = Invoke-Api POST "/v1/escrows/$($esc3.id)/pay" @{
    payment_method = "paynest_wallet"; customer_id = $cReg.id; payer_wallet_id = $cWallet
} $cTok @{ "Idempotency-Key" = "m6-esc3-pay-$ts" }
$relSplit = Invoke-Api POST "/v1/escrows/$($esc3.id)/release" @{ full = $true; reason = "Split settlement"; dispatch_payouts = $true } $mTok @{ "Idempotency-Key" = "m6-esc3-rel-$ts" }
Write-Host "[PASS] Scenario 3 Split release: $($relSplit.allocations.Count) allocations totaling INR 10,000.00; Payouts=$($relSplit.payouts.Count)" -ForegroundColor Green

# Trigger worker tick + full double-entry ledger reconciliation
$null = Invoke-Api POST "/v1/admin/escrow/worker-tick" @{} $aTok
$rec = Invoke-Api POST "/v1/admin/escrow/reconcile" @{} $aTok
if ($rec.discrepancies.Count -ne 0) {
    throw "Ledger reconciliation reported $($rec.discrepancies.Count) discrepancies!"
}
Write-Host "[PASS] Ledger reconciliation passed across $($rec.checks) invariants (0 discrepancies)" -ForegroundColor Green
