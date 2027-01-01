# Milestone 8 Live Compose / Gateway End-to-End Verification Script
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

Write-Host "=== Milestone 8 Disputes & Chargebacks Live E2E Demo ===" -ForegroundColor Cyan

$ts = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
$pass = "PaynestDemo#2026"
$merchEmail = "m8_merch_$ts@paynest.local"
$custEmail  = "m8_cust_$ts@paynest.local"
$opsEmail   = "m8_ops_$ts@paynest.local"

$mReg = Invoke-Api POST "/v1/auth/register" @{ email = $merchEmail; password = $pass }
$cReg = Invoke-Api POST "/v1/auth/register" @{ email = $custEmail; password = $pass }
$oReg = Invoke-Api POST "/v1/auth/register" @{ email = $opsEmail; password = $pass }

docker compose exec -T postgres psql -U payments -d auth -c "UPDATE users SET roles = ARRAY['admin','reviewer'] WHERE email = '$opsEmail';" | Out-Null

$mTok = (Invoke-Api POST "/v1/auth/login" @{ email = $merchEmail; password = $pass }).access_token
$cTok = (Invoke-Api POST "/v1/auth/login" @{ email = $custEmail; password = $pass }).access_token
$oTok = (Invoke-Api POST "/v1/auth/login" @{ email = $opsEmail; password = $pass }).access_token

$mWallet = (Invoke-Api POST "/v1/wallets" @{ currency = "INR" } $mTok).id
$cWallet = (Invoke-Api POST "/v1/wallets" @{ currency = "INR" } $cTok).id
Invoke-Api POST "/v1/wallets/$cWallet/deposits" @{ amount = 5000000; currency = "INR" } $cTok @{ "Idempotency-Key" = "m8dep-$ts" } | Out-Null

$link = Invoke-Api POST "/v1/payment-links" @{ title = "M8 Dispute Demo Order"; amount = 500000; currency = "INR"; allowed_methods = @("paynest_wallet"); merchant_wallet_id = $mWallet } $mTok @{ "Idempotency-Key" = "m8lnk-$ts" }
$sess = Invoke-Api POST "/checkout/$($link.public_id)/sessions" @{} "" @{ "Idempotency-Key" = "m8sess-$ts" }
$pay  = Invoke-Api POST "/v1/checkout-sessions/$($sess.session.id)/pay" @{ payment_method = "paynest_wallet"; payer_wallet_id = $cWallet } $cTok @{ "Idempotency-Key" = "m8pay-$ts" }
Write-Host "Settled payment $($pay.payment.id) for INR 5,000" -ForegroundColor Green

$disp = Invoke-Api POST "/v1/disputes" @{
    payment_id = $pay.payment.id
    normalized_reason = "product_not_received"
    amount = 500000
    currency = "INR"
    description = "Demo internal customer dispute"
    internal_review_hours = 24
} $cTok @{ "Idempotency-Key" = "m8disp-$ts" }
$dId = $disp.dispute.id
Write-Host "Opened internal dispute $dId (status=$($disp.dispute.status))" -ForegroundColor Green

Invoke-Api PATCH "/v1/disputes/$dId/workflow" @{ action = "start_review"; reason = "Investigating courier tracking" } $oTok | Out-Null
Invoke-Api POST "/v1/disputes/$dId/notes" @{ visibility = "merchant_visible"; body = "Please confirm delivery receipt" } $oTok | Out-Null
$res = Invoke-Api POST "/v1/disputes/$dId/resolve" @{ outcome = "RESOLVED_INTERNALLY"; reason = "Customer confirmed package receipt" } $oTok
Write-Host "Resolved internal dispute $dId -> status=$($res.status) outcome=$($res.outcome)" -ForegroundColor Green

$sum = Invoke-Api GET "/v1/disputes/metrics" $null $oTok
Write-Host "Operational metrics summary -> open=$($sum.open_count) total_inr=$($sum.disputed_amount_by_currency.INR)" -ForegroundColor Cyan
