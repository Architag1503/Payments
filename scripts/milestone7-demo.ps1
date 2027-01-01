# Milestone 7 End-to-End Live Compose Verification Script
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

Write-Host "=== Milestone 7 Enterprise Approval Workflow & Maker-Checker Demo ===" -ForegroundColor Cyan

$ts = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
$pass = "PaynestDemo#2026"
$merchEmail = "apv_merch_$ts@paynest.local"
$custEmail  = "apv_cust_$ts@paynest.local"
$chkEmail   = "apv_chk_$ts@paynest.local"
$mgrEmail   = "apv_mgr_$ts@paynest.local"
$snrEmail   = "apv_snr_$ts@paynest.local"
$admEmail   = "apv_adm_$ts@paynest.local"

$mReg = Invoke-Api POST "/v1/auth/register" @{ email = $merchEmail; password = $pass }
$cReg = Invoke-Api POST "/v1/auth/register" @{ email = $custEmail; password = $pass }
$kReg = Invoke-Api POST "/v1/auth/register" @{ email = $chkEmail; password = $pass }
$gReg = Invoke-Api POST "/v1/auth/register" @{ email = $mgrEmail; password = $pass }
$sReg = Invoke-Api POST "/v1/auth/register" @{ email = $snrEmail; password = $pass }
$aReg = Invoke-Api POST "/v1/auth/register" @{ email = $admEmail; password = $pass }

docker compose exec -T postgres psql -U payments -d auth -c "UPDATE users SET roles = ARRAY['admin','reviewer'] WHERE email = '$admEmail';" | Out-Null

$mTok = (Invoke-Api POST "/v1/auth/login" @{ email = $merchEmail; password = $pass }).access_token
$cTok = (Invoke-Api POST "/v1/auth/login" @{ email = $custEmail; password = $pass }).access_token
$kTok = (Invoke-Api POST "/v1/auth/login" @{ email = $chkEmail; password = $pass }).access_token
$gTok = (Invoke-Api POST "/v1/auth/login" @{ email = $mgrEmail; password = $pass }).access_token
$sTok = (Invoke-Api POST "/v1/auth/login" @{ email = $snrEmail; password = $pass }).access_token
$aTok = (Invoke-Api POST "/v1/auth/login" @{ email = $admEmail; password = $pass }).access_token

$merchID = $mReg.id
$mWallet = (Invoke-Api POST "/v1/wallets" @{ currency = "INR" } $mTok).id
$cWallet = (Invoke-Api POST "/v1/wallets" @{ currency = "INR" } $cTok).id
Invoke-Api POST "/v1/wallets/$cWallet/deposits" @{ amount = 5000000; currency = "INR" } $cTok @{ "Idempotency-Key" = "dep-$ts" } | Out-Null

# Enroll RBAC members
Invoke-Api PUT "/v1/merchants/$merchID/memberships" @{ user_id = $merchID; role_name = "merchant_owner" } $mTok | Out-Null
Invoke-Api PUT "/v1/merchants/$merchID/memberships" @{ user_id = $kReg.id; role_name = "finance_checker" } $mTok | Out-Null
Invoke-Api PUT "/v1/merchants/$merchID/memberships" @{ user_id = $gReg.id; role_name = "finance_manager" } $mTok | Out-Null
Invoke-Api PUT "/v1/merchants/$merchID/memberships" @{ user_id = $sReg.id; role_name = "senior_approver" } $mTok | Out-Null

# Configure sequential 2-stage policy for escrow releases >= INR 10,000
Invoke-Api POST "/v1/approval-policies" @{
    merchant_id = $merchID; name = "Two-Level High Value Release"; operation_type = "escrow.release"
    currency = "INR"; min_amount_minor = 1000000; priority = 10; stage_mode = "sequential"
    approval_ttl_seconds = 3600; activate = $true
    stages = @(
        @{ stage_order = 1; name = "Manager Signoff"; allowed_roles = @("finance_manager"); min_approvals = 1 },
        @{ stage_order = 2; name = "Senior Signoff";  allowed_roles = @("senior_approver"); min_approvals = 1 }
    )
} $mTok | Out-Null

# Create & fund escrow for INR 10,000 (1,000,000 minor)
$esc = Invoke-Api POST "/v1/escrows" @{ currency = "INR"; expected_amount = 1000000; merchant_wallet_id = $mWallet; description = "M7 demo" } $mTok @{ "Idempotency-Key" = "esc-$ts" }
Invoke-Api POST "/v1/escrows/$($esc.id)/pay" @{ payment_method = "paynest_wallet"; payer_wallet_id = $cWallet } $cTok @{ "Idempotency-Key" = "pay-$ts" } | Out-Null

# Trigger release -> gated (202 APPROVAL_REQUIRED)
$gate = Invoke-Api POST "/v1/escrows/$($esc.id)/release" @{ full = $true; reason = "Approve shipment" } $mTok @{ "Idempotency-Key" = "rel-$ts" }
$reqId = $gate.approval_request_id
Write-Host "Release gated cleanly -> ApprovalRequestID: $reqId (status=$($gate.approval_request.status))" -ForegroundColor Green

# Stage 1 approve (Finance Manager) -> IN_REVIEW
Invoke-Api POST "/v1/approval-requests/$reqId/approve" @{ reason = "Stage 1 OK" } $gTok @{ "Idempotency-Key" = "st1-$ts" } | Out-Null
# Stage 2 approve (Senior Approver) -> EXECUTION_QUEUED
Invoke-Api POST "/v1/approval-requests/$reqId/approve" @{ reason = "Stage 2 OK" } $sTok @{ "Idempotency-Key" = "st2-$ts" } | Out-Null
# Worker dispatch
Invoke-Api POST "/v1/admin/approval-worker/tick" $null $aTok | Out-Null
$detail = Invoke-Api GET "/v1/approval-requests/$reqId" $null $mTok
Write-Host "Final Approval Status: $($detail.request.status) ExecutionRef: $($detail.execution.result_ref)" -ForegroundColor Green

# Reconcile ledger invariants
$rec = Invoke-Api POST "/v1/admin/escrow/reconcile" $null $aTok
Write-Host "Ledger reconciliation discrepancies: $($rec.discrepancies.Count)" -ForegroundColor Green
