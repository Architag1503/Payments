# Milestone 6: Deterministic Split Payment Allocation Rules

## 1. Design Principles

1. **Zero Floating-Point Arithmetic**: All amounts are `int64` minor units. All percentage/rational calculations execute using Go's `math/big` (`big.Rat` / `big.Int`), never `float64`.
2. **Domain-Pure Engine**: `internal/escrow/split.go` has zero HTTP, SQL, or provider SDK dependencies and is independently unit-testable.
3. **Immutable Version Snapshots**: Editing a split configuration creates a new `split_configuration_versions` row (`version + 1`). Every payment/release snapshots `split_allocations` referencing the exact `split_config_id`, `split_config_version`, and `rule_snapshot` JSON used.
4. **Conservation Invariant**: For every allocation run on gross release amount $G$:
   $$\text{PlatformFee} + \sum_{i=1}^{n} \text{Allocation}_i = G$$

---

## 2. Supported Allocation Types & Configuration Validation

Each `split_configuration` specifies:
- `currency`: 3-letter ISO 4217 code (`EUR`, `GBP`, `INR`, `JPY`, `USD`) matching every linked beneficiary.
- `platform_fee_mode`: `none` | `deduct_before_split` | `allocate_in_split` (`platform_fee_bps` $0..10000$, `platform_fee_fixed_minor >= 0`).
- `rounding_mode`: `floor_with_remainder` (default) | `half_up_with_remainder`.
- `remainder_policy`: `first_priority` | `largest_share` | `designated_beneficiary` | `merchant`.
- `rules[]`: Ordered list of `(beneficiary_id, allocation_type, percentage_bps | percentage_exact, fixed_amount_minor, priority)`.

### Validation Rules
- Duplicate `beneficiary_id` within the same version is rejected (`422`).
- At most **one** `remainder` rule per configuration version.
- Every `fixed_amount_minor >= 0`, `percentage_bps` in `[0, 10000]`.
- Exact decimal percentages (`percentage_exact`, e.g., `"33.3333"`) must parse as exact rational values in `[0, 100]` with scale $\le 6$ decimal places.
- **Pure Percentage Rules** (no `fixed` rules, no `remainder` rule): sum of percentages MUST equal exactly `100%` (`10000 bps`).
- **Percentage + Remainder Rules**: sum of percentages MUST be $\le 100\%$.
- **Fixed Rules**: sum of fixed amounts is validated against the distributable amount at calculation time (`ErrOverAllocation` if `sum(fixed) > distributable`). If `sum(fixed) < distributable` and no `remainder` rule exists, `remainder_policy` must cleanly absorb the surplus (or reject if `exact_match`).

---

## 3. Deterministic Calculation Order (Pure & Mixed Mode)

When calculating an allocation on gross amount $G > 0$:

1. **Step 1 — Platform Fee (`deduct_before_split`)**:
   - If configured: $\text{Fee} = \text{roundHalfUp}(G \times \text{bps} / 10000) + \text{FixedFee}$.
   - If $\text{Fee} > G$, return `ErrOverAllocation` (`platform fee exceeds gross amount`).
   - $\text{Distributable} = G - \text{Fee}$.
2. **Step 2 — Fixed Allocations**:
   - Sort rules deterministically by `(priority ASC, beneficiary_id ASC)`.
   - Allocate each `fixed` rule's `fixed_amount_minor`.
   - Maintain running `fixedTotal`. If `fixedTotal > Distributable`, return `ErrOverAllocation`.
   - `percentageBase = Distributable - fixedTotal`.
3. **Step 3 — Percentage Allocations (over `percentageBase`)**:
   - If percentage rules exist, validate their sum $\le 100\%$, and if no `remainder` rule exists and `percentageBase > 0`, validate sum equals `100%` (unless a `remainder_policy` beneficiary is configured to take unallocated surplus).
   - For each `percentage` rule with fraction $p_i = \text{num}_i / \text{den}_i$:
     - Compute exact numerator $N_i = \text{percentageBase} \times \text{num}_i$.
     - Quotient $q_i = \lfloor N_i / \text{den}_i \rfloor$, fractional remainder $r_i = N_i \bmod \text{den}_i$.
     - Under `half_up_with_remainder`: if $2 r_i \ge \text{den}_i$ and `allocated + q_i + 1 <= Distributable`, increment $q_i$ by `1` (reducing later dust; if rounding up overshoots by 1 due to ties, tie-break deterministically so total never exceeds `Distributable`).
     - Under `floor_with_remainder`: take $q_i$, track $r_i$ for remainder dust distribution.
4. **Step 4 — Remainder & Minor-Unit Dust Assignment**:
   - `dust = Distributable - sum(fixed + percentage)`.
   - If a `remainder` rule is configured: `remainderShare = dust` (assigned entirely to that beneficiary).
   - Else if `dust > 0`:
     - Under `largest_share`: sort eligible recipients by `(fractional_remainder DESC, priority ASC, beneficiary_id ASC)` and distribute `+1` minor unit round-robin until `dust == 0`.
     - Under `first_priority`: give `dust` to the first rule in `(priority ASC, beneficiary_id ASC)`.
     - Under `designated_beneficiary` / `merchant`: add `dust` to the designated / merchant allocation.

---

## 4. Worked Examples

### Example 1: Scenario 3 — Percentage Split (INR 10,000 = `1,000,000` paise)
- Gross = `1000000`, Fee = `0`, Distributable = `1000000`.
- Beneficiary A: `50%` (`5000 bps`) $\rightarrow 500000$ paise (INR 5,000.00).
- Beneficiary B: `30%` (`3000 bps`) $\rightarrow 300000$ paise (INR 3,000.00).
- Merchant: `20%` (`2000 bps`) $\rightarrow 200000$ paise (INR 2,000.00).
- **Total**: $500000 + 300000 + 200000 = 1000000$ (exact).

### Example 2: 3-Way Equal Percentage Split on Odd Minor Units (USD $10.00 = `1000` cents)
- Beneficiaries A, B, C each `33.3333...%` (or `33.33%`, `33.33%`, `33.34%`, or `1/3` / `remainder`):
  - Suppose A = `33.33%` (`333`), B = `33.33%` (`333`), C = `remainder`:
    - A gets `333` cents, B gets `333` cents, C gets `1000 - 666 = 334` cents.
  - Suppose A = `33.3333%` (pri 1), B = `33.3333%` (pri 2), C = `33.3334%` (pri 3) under `floor_with_remainder` + `first_priority`:
    - Floors: `333`, `333`, `333` (sum = `999`, dust = `1`).
    - Priority 1 (A) receives `+1` $\rightarrow$ `334, 333, 333` (sum = `1000`).

### Example 3: Zero-Decimal Currency (`JPY 1001`)
- Beneficiary A `50%`, Beneficiary B `50%`, `floor_with_remainder` + `first_priority`:
  - `1001 * 5000 / 10000 = 500` remainder `5000`.
  - Floors: `500`, `500` (sum = `1000`, dust = `1`).
  - Priority 1 receives `+1` $\rightarrow$ `501 JPY` and `500 JPY` (sum = `1001 JPY`).

### Example 4: Mixed Fixed + Percentage + Remainder (INR 10,000 = `1,000,000` paise)
- Platform Fee: `200 bps` (2.00%) = `20,000` paise.
- Distributable = `980,000` paise.
- Fixed Beneficiary X (pri 1): `80,000` paise.
- Post-fixed pool = `900,000` paise.
- Percentage Beneficiary Y (pri 2): `50%` of post-fixed pool = `450,000` paise.
- Remainder Merchant (pri 3): `450,000` paise.
- **Total**: $20000 + 80000 + 450000 + 450000 = 1000000$.

### Example 5: Fixed Over-Allocation Rejection (Scenario 4)
- Distributable = `50000` paise (INR 500).
- Fixed A = `30000`, Fixed B = `30000` (sum = `60000 > 50000`).
- Engine rejects deterministically with `over_allocation` (`422 Unprocessable Entity`); zero partial writes occur.
