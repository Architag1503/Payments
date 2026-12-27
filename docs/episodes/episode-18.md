# Episode 18 — Multi-Currency and FX

1. **What was implemented**: Added `internal/fx` (fixed-point `Rate`, ISO 4217 currency exponents including `JPY: 0` & `KWD: 3`, exact `math/big.Int` `Convert`/`Cost`/`Fee`, `devrates.json` provider), `000007_fx` migration (`fx_quotes`, `fx_clearing` & `fx_fees` system accounts), wallet REST endpoints (`POST /v1/fx/quotes`, `POST /v1/fx/conversions`), and 4-entry double-entry FX postings.
2. **Why the feature is required**: Floating-point arithmetic introduces binary rounding errors on real money, and cross-currency conversions require balanced per-currency ledger entries through clearing/fee accounts plus locked expiring quotes.
3. **Architecture & design decisions**:
   - `fx.Rate` is an `int64` count of ten-billionths (`RateDecimals = 10`); `Convert` and `Cost` use `math/big.Int` `QuoRem` with directional rounding (`Down` for payouts, `Up` for charges/fees) so fractional cents never leak.
   - Because each currency must sum to zero independently in `check_transaction_balanced`, conversions post 4 entries: customer sell debit <-> `fx_clearing` sell credit, `fx_clearing` buy debit <-> customer buy credit (plus fee credit to `fx_fees`).
4. **Important files**:
   - `internal/fx/{rate,convert,provider,fx_test}.go`, `devrates.json`
   - `db/wallet/migrations/000007_fx.up.sql`, `db/wallet/queries/fx.sql`
   - `internal/wallet/{fx,fx_test,http}.go`, `api/fx.http`
5. **Important Go concepts**: `math/big.Int`, custom `encoding.TextMarshaler`/`TextUnmarshaler` on `fx.Rate` keeping JSON rates as exact decimal strings, custom `sqlc` Go type override (`fx_quotes.rate -> fx.Rate`).
6. **Commands executed**:
   - `git merge --ff-only origin/ep18`, `make migrate-up` (wallet v7), `go vet ./...`, `make test`, `go test -race -count=1 -v ./internal/fx/... ./internal/wallet/...`
7. **Tests performed**: `TestParseRate`, `TestConvert` (8 subtests), `TestCost` (3 subtests), `TestFee`, `TestQuote` (7 subtests), `TestTwoEntryConversionIsUnbalanced`, `TestConvertOnce`, `TestConvertRefuses` all passed under `-race`.
8. **Common errors & solutions**: None; `sqlc` override mapped `numeric(20,10)` directly into `fx.Rate` cleanly.
9. **Relevant interview questions**: Why does a two-currency conversion need four ledger entries instead of two? Why serialize FX rates as strings in JSON?
10. **Git commit hash**: `b8694b7` (`b8694b79919fb7d0ecbbe4867f1f89fe8357d27d`)
