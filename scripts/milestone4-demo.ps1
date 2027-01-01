<#
.SYNOPSIS
    Repeatable Milestone 4 Smart Payment Routing demonstration script (Scenarios A-G)
    executed against the live 6-service Docker Compose stack on http://localhost:8080.
#>
$ErrorActionPreference = "Stop"
$Base = "http://localhost:8080"

function Invoke-Api {
    param(
        [string]$Method,
        [string]$Path,
        [string]$Token = "",
        [object]$Body = $null,
        [string]$IdemKey = ""
    )
    $headers = @{}
    if ($Token) { $headers["Authorization"] = "Bearer $Token" }
    if ($IdemKey) { $headers["Idempotency-Key"] = $IdemKey }
    $params = @{ Method = $Method; Uri = "$Base$Path"; Headers = $headers; UseBasicParsing = $true }
    if ($null -ne $Body) {
        $params["ContentType"] = "application/json"
        $params["Body"] = ($Body | ConvertTo-Json -Depth 10 -Compress)
    }
    try {
        $resp = Invoke-WebRequest @params
        return @{ Status = [int]$resp.StatusCode; Data = ($resp.Content | ConvertFrom-Json) }
    } catch {
        $r = $_.Exception.Response
        $code = [int]$r.StatusCode
        $txt = $_.ErrorDetails.Message
        if (-not $txt -and $null -ne $r) {
            $sr = New-Object System.IO.StreamReader($r.GetResponseStream())
            $txt = $sr.ReadToEnd()
        }
        $parsed = $null
        try { $parsed = $txt | ConvertFrom-Json } catch {}
        return @{ Status = $code; Raw = $txt; Data = $parsed }
    }
}

Write-Host "== Paynest Milestone 4 Live Sandbox Scenarios (A-G) =="

# 1. Register & login Admin and Merchant users (note: if running rapidly against default GATEWAY_IP_LIMIT=20, set GATEWAY_IP_LIMIT=200)
$suffix = [guid]::NewGuid().ToString("N").Substring(0, 8)
$adminEmail = "admin-$suffix@paynest.example"
$merchEmail = "merchant-$suffix@paynest.example"
$pass = "PaynestDemoPass!2026"

$null = Invoke-Api POST "/v1/auth/register" "" @{ email = $adminEmail; password = $pass }
$null = Invoke-Api POST "/v1/auth/register" "" @{ email = $merchEmail; password = $pass }

docker compose exec -T postgres psql -U auth_owner -d auth -c "UPDATE users SET roles = ARRAY['admin'] WHERE email = '$adminEmail';" | Out-Null

$adminTok = (Invoke-Api POST "/v1/auth/login" "" @{ email = $adminEmail; password = $pass }).Data.access_token
$merchTok = (Invoke-Api POST "/v1/auth/login" "" @{ email = $merchEmail; password = $pass }).Data.access_token
$merchWallet = (Invoke-Api POST "/v1/wallets" $merchTok @{ currency = "INR" } ([guid]::NewGuid().ToString())).Data
Write-Host "Created merchant INR wallet: $($merchWallet.id)"

# 2. Verify providers & configure circuit + platform priority policy
$provs = (Invoke-Api GET "/v1/providers" $adminTok).Data.providers
Write-Host "Registered providers: $(($provs | ForEach-Object { $_.capabilities.provider_code }) -join ', ')"

$null = Invoke-Api PUT "/v1/providers/sandbox_a/circuit-breaker" $adminTok @{
    failure_threshold = 3; failure_window = "60s"; open_duration = "6s"; half_open_max_probes = 2; recovery_success_threshold = 2
}
$null = Invoke-Api POST "/v1/providers/sandbox_a/circuit-breaker/reset" $adminTok @{ reason = "demo start reset" }
$null = Invoke-Api POST "/v1/providers/sandbox_b/circuit-breaker/reset" $adminTok @{ reason = "demo start reset" }

$null = Invoke-Api POST "/v1/routing/policies" $adminTok @{
    name = "demo-platform-priority-$suffix"; scope = "platform_default"; strategy = "priority"; activate = $true
    config = @{ enable_failover = $true; max_failover_attempts = 2 }
}

# Create reusable INR 1,000.00 payment link
$link = (Invoke-Api POST "/v1/payment-links" $merchTok @{
    amount = 100000; currency = "INR"; title = "M4 Demo"; allowed_methods = @("card", "upi"); reusable = $true
} ([guid]::NewGuid().ToString())).Data

function New-SessionPay([object]$payload) {
    $sess = (Invoke-Api POST "/v1/checkout/sessions" "" @{ payment_link_public_id = $link.public_id }).Data
    return Invoke-Api POST "/v1/checkout/sessions/$($sess.session.id)/pay" "" $payload ([guid]::NewGuid().ToString())
}

# Scenario A: Normal routing
$pA = (New-SessionPay @{ payment_method = "card"; region = "IN"; scenario = "success" }).Data
Write-Host "[Scenario A] status=$($pA.status) provider=$($pA.provider) attempts=$($pA.attempt_count)"

# Scenario B: Safe failover sandbox_a -> sandbox_b
$pB = (New-SessionPay @{ payment_method = "card"; region = "IN"; provider_scenarios = @{ sandbox_a = "unavailable"; sandbox_b = "success" } }).Data
Write-Host "[Scenario B] status=$($pB.status) provider=$($pB.provider) attempts=$($pB.attempt_count)"

# Scenario C: Open sandbox_a circuit -> automatic routing to sandbox_b
$null = New-SessionPay @{ payment_method = "card"; region = "IN"; provider_scenarios = @{ sandbox_a = "timeout"; sandbox_b = "success" } }
$null = New-SessionPay @{ payment_method = "card"; region = "IN"; provider_scenarios = @{ sandbox_a = "timeout"; sandbox_b = "success" } }
$cbC = (Invoke-Api GET "/v1/providers/sandbox_a/health" $adminTok).Data.circuit.state
$pC = (New-SessionPay @{ payment_method = "card"; region = "IN"; scenario = "success" }).Data
Write-Host "[Scenario C] sandbox_a_circuit=$cbC routed_provider=$($pC.provider) attempts=$($pC.attempt_count)"

# Scenario D: Recovery via HALF_OPEN probes -> CLOSED
Write-Host "[Scenario D] Waiting 7s for circuit open_duration to expire..."
Start-Sleep 7
$null = New-SessionPay @{ payment_method = "card"; region = "IN"; scenario = "success" }
$null = New-SessionPay @{ payment_method = "card"; region = "IN"; scenario = "success" }
$cbD = (Invoke-Api GET "/v1/providers/sandbox_a/health" $adminTok).Data.circuit.state
Write-Host "[Scenario D] sandbox_a_circuit_after_recovery=$cbD"

# Scenario E: Cost-aware routing
$null = Invoke-Api POST "/v1/providers/sandbox_a/fee-schedules" $adminTok @{ currency = "INR"; payment_method = "card"; percentage_bps = 250; fixed_fee = 500 }
$null = Invoke-Api POST "/v1/providers/sandbox_b/fee-schedules" $adminTok @{ currency = "INR"; payment_method = "card"; percentage_bps = 110; fixed_fee = 100 }
$costPol = (Invoke-Api POST "/v1/routing/policies" $merchTok @{
    name = "demo-cost-$suffix"; scope = "merchant_method"; payment_method = "card"; strategy = "cost"; activate = $true
    config = @{ enable_failover = $true; max_failover_attempts = 2 }
}).Data
$pE = (New-SessionPay @{ payment_method = "card"; region = "IN"; scenario = "success" }).Data
Write-Host "[Scenario E] cost_selected_provider=$($pE.provider) status=$($pE.status)"
$null = Invoke-Api POST "/v1/routing/policies/$($costPol.id)/deactivate" $merchTok @{ reason = "restore priority for Scenario F" }

# Scenario F: Unknown ambiguous timeout -> blocked failover -> VerifyPayment settles once
$pF = (New-SessionPay @{ payment_method = "card"; region = "IN"; provider_scenarios = @{ sandbox_a = "ambiguous_timeout"; sandbox_b = "success" } }).Data
Write-Host "[Scenario F] initial_status=$($pF.status) failure_code=$($pF.failure_code) provider=$($pF.provider)"
$vF = (Invoke-Api POST "/v1/payments/$($pF.id)/verify" $merchTok @{}).Data
Write-Host "[Scenario F] after_verify_status=$($vF.status) provider=$($vF.provider) tx=$($vF.internal_transaction_id)"

# Scenario G: No eligible providers -> clean rejection, no ledger movement
foreach ($c in @("sandbox_a", "sandbox_b", "sandbox_c", "sandbox")) {
    $null = Invoke-Api POST "/v1/providers/$c/disable" $adminTok
}
$rG = New-SessionPay @{ payment_method = "card"; region = "IN"; scenario = "success" }
Write-Host "[Scenario G] http_status=$($rG.Status) error_code=$($rG.Data.error.code)"
foreach ($c in @("sandbox_a", "sandbox_b", "sandbox_c", "sandbox")) {
    $null = Invoke-Api POST "/v1/providers/$c/enable" $adminTok
}

$bal = (Invoke-Api GET "/v1/wallets/$($merchWallet.id)/balance" $merchTok).Data
$analytics = (Invoke-Api GET "/v1/routing/analytics" $merchTok).Data
Write-Host "Final merchant balance: $($bal.balance) INR minor units | Total routing decisions: $($analytics.total_decisions) | Failover decisions: $($analytics.failover_decisions)"
