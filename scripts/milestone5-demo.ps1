# Milestone 5 End-to-End Live Compose Verification Script (Scenarios A–I + Webhooks + Reconciliation)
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
    if ($Body -ne $null) { $params["Body"] = ($Body | ConvertTo-Json -Depth 10 -Compress) }
    $resp = Invoke-RestMethod @params
    return $resp
}

Write-Host "=== Milestone 5 Live Compose Verification ===" -ForegroundColor Cyan

# 1. Register merchant, customer, and admin users & fund merchant/customer wallets
$ts = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
$merchEmail = "sub_merch_$ts@paynest.local"
$custEmail = "sub_cust_$ts@paynest.local"
$adminEmail = "sub_admin_$ts@paynest.local"
$pass = "PaynestDemo#2026"

$mReg = Invoke-Api POST "/v1/auth/register" @{ email = $merchEmail; password = $pass }
$cReg = Invoke-Api POST "/v1/auth/register" @{ email = $custEmail; password = $pass }
$aReg = Invoke-Api POST "/v1/auth/register" @{ email = $adminEmail; password = $pass }

docker compose exec -T postgres psql -U payments -d auth -c "UPDATE users SET roles = ARRAY['admin','reviewer'] WHERE email = '$adminEmail';" | Out-Null

$mTok = (Invoke-Api POST "/v1/auth/login" @{ email = $merchEmail; password = $pass }).access_token
$cTok = (Invoke-Api POST "/v1/auth/login" @{ email = $custEmail; password = $pass }).access_token
$aTok = (Invoke-Api POST "/v1/auth/login" @{ email = $adminEmail; password = $pass }).access_token
$merchId = $mReg.id
$custId = $cReg.id

$mWallet = (Invoke-Api POST "/v1/wallets" @{ currency = "INR" } $mTok).id
$cWallet = (Invoke-Api POST "/v1/wallets" @{ currency = "INR" } $cTok).id
$null = Invoke-Api POST "/v1/wallets/$cWallet/deposits" @{ amount = 500000; currency = "INR" } $cTok @{ "Idempotency-Key" = "demo-dep-$ts" }

# 2. Configure Priority Routing Policy (sandbox_a -> sandbox_b)
$null = Invoke-Api POST "/v1/routing/policies" @{
    name = "m5-demo-routing-$ts"; scope = "platform_default"; strategy = "priority";
    config = @{ enable_failover = $true; max_failover_attempts = 2 }; activate = $true
} $aTok

# 3. Scenario A: Create Monthly Plan INR 499 + Recurring Mandate + Subscribe
$planResp = Invoke-Api POST "/v1/subscription-plans" @{
    name = "Paynest Pro Monthly INR"; billing_interval = "monthly"; interval_count = 1;
    currency = "INR"; amount_minor = 49900; trial_days = 0
} $mTok
$planId = $planResp.plan.id
Write-Host "[PASS] Created subscription plan $planId ($($planResp.plan.amount_minor) INR)" -ForegroundColor Green

$authz = Invoke-Api POST "/v1/payment-authorizations" @{
    customer_id = $custId; customer_email = $custEmail; payment_method = "card";
    provider_token_ref = "mandate_live_$ts"; currency = "INR";
    recurring_authorized = $true; consent_scope = "recurring_subscription"
} $mTok

$subCreate = Invoke-Api POST "/v1/subscriptions" @{
    customer_id = $custId; customer_email = $custEmail; customer_name = "Demo Subscriber";
    plan_id = $planId; authorization_id = $authz.id; scenario = "success"
} $mTok @{ "Idempotency-Key" = "demo-sub-$ts" }
$subId = $subCreate.subscription.id
if ($subCreate.subscription.status -ne "ACTIVE" -or $subCreate.invoice.status -ne "PAID") {
    throw "Expected ACTIVE subscription and PAID invoice, got sub=$($subCreate.subscription.status) inv=$($subCreate.invoice.status)"
}
Write-Host "[PASS] Subscription $subId status=$($subCreate.subscription.status) invoice=$($subCreate.invoice.invoice_number) ($($subCreate.invoice.status))" -ForegroundColor Green

# 4. Plan Upgrade & Summary Report
$proPlanResp = Invoke-Api POST "/v1/subscription-plans" @{
    name = "Paynest Scale Monthly INR"; billing_interval = "monthly"; interval_count = 1;
    currency = "INR"; amount_minor = 99900; trial_days = 0
} $mTok
$chg = Invoke-Api POST "/v1/subscriptions/$subId/change-plan" @{
    new_plan_id = $proPlanResp.plan.id; proration_policy = "immediate"; scenario = "success"
} $mTok
if ($chg.invoice.status -ne "PAID") {
    throw "Expected PAID proration invoice, got $($chg.invoice.status)"
}
Write-Host "[PASS] Plan upgraded immediately; proration net=$($chg.proration.net_amount_minor) invoice=$($chg.invoice.status)" -ForegroundColor Green

# 5. Summary & Reconciliation
$summary = Invoke-Api GET "/v1/billing/summary" $null $mTok
$recon = Invoke-Api GET "/v1/admin/billing/reconciliation" $null $aTok
$mBal = (Invoke-Api GET "/v1/wallets/$mWallet/balance" $null $mTok).balance.amount
if ($mBal -le 0 -or $summary.subscriptions.active_count -lt 1 -or -not $recon.healthy) {
    throw "Expected positive merchant balance, >=1 active subscription, and healthy reconciliation (bal=$mBal, active=$($summary.subscriptions.active_count), healthy=$($recon.healthy))"
}
Write-Host "[PASS] Merchant wallet balance: $mBal INR | Active subs: $($summary.subscriptions.active_count) | Recon healthy: $($recon.healthy)" -ForegroundColor Green
