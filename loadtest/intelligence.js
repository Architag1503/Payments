// k6 workload for Milestone 9 Financial Intelligence endpoints through the API gateway.
// Exercises analytics overview, cash-flow, paginated transactions, category breakdown,
// spending report, CSV export, budget progress, savings goals, idempotent contributions,
// and concurrent ingestion alongside read queries while validating response correctness.
import http from 'k6/http';
import { check, fail } from 'k6';

const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080';
const PASSWORD = 'correct horse battery staple';
const TENANTS = 30;

export const options = {
  setupTimeout: '3m',
  scenarios: {
    analytics_queries: {
      executor: 'ramping-arrival-rate',
      startRate: 8,
      timeUnit: '1s',
      preAllocatedVUs: 20,
      maxVUs: 80,
      stages: [
        { duration: '15s', target: 30 },
        { duration: '30s', target: 30 },
        { duration: '10s', target: 0 },
      ],
      exec: 'queryAnalytics',
    },
    concurrent_ingestion: {
      executor: 'constant-arrival-rate',
      rate: 5,
      timeUnit: '1s',
      duration: '55s',
      preAllocatedVUs: 8,
      maxVUs: 30,
      exec: 'ingestActivity',
    },
  },
  thresholds: {
    'http_req_failed{name:overview}': ['rate<0.01'],
    'http_req_duration{name:overview}': ['p(95)<250', 'p(99)<500'],
    'http_req_failed{name:cash_flow}': ['rate<0.01'],
    'http_req_duration{name:cash_flow}': ['p(95)<300', 'p(99)<600'],
    'http_req_failed{name:transactions}': ['rate<0.01'],
    'http_req_duration{name:transactions}': ['p(95)<300', 'p(99)<600'],
    'http_req_failed{name:spending}': ['rate<0.01'],
    'http_req_duration{name:spending}': ['p(95)<300', 'p(99)<600'],
    'http_req_failed{name:categories}': ['rate<0.01'],
    'http_req_duration{name:categories}': ['p(95)<300', 'p(99)<600'],
    'http_req_failed{name:budget_progress}': ['rate<0.01'],
    'http_req_duration{name:budget_progress}': ['p(95)<250', 'p(99)<500'],
    'http_req_failed{name:goal_progress}': ['rate<0.01'],
    'http_req_duration{name:goal_progress}': ['p(95)<250', 'p(99)<500'],
    'http_req_failed{name:export_csv}': ['rate<0.01'],
    'http_req_duration{name:export_csv}': ['p(95)<600', 'p(99)<1200'],
    'http_req_failed{name:concurrent_transfer}': ['rate<0.01'],
    'http_req_duration{name:concurrent_transfer}': ['p(95)<400', 'p(99)<800'],
    checks: ['rate>0.99'],
  },
  summaryTrendStats: ['med', 'p(95)', 'p(99)', 'max'],
};

function params(token, name, idempKey = '') {
  const headers = { 'Content-Type': 'application/json' };
  if (token) headers.Authorization = `Bearer ${token}`;
  if (idempKey === 'auto') {
    headers['Idempotency-Key'] = crypto.randomUUID();
  } else if (idempKey) {
    headers['Idempotency-Key'] = idempKey;
  }
  return { headers, tags: { name } };
}

function must(res, expected, label) {
  if (!check(res, { [`${label}: ${expected}`]: (r) => r.status === expected })) {
    fail(`${label}: got ${res.status}, want ${expected}: ${res.body}`);
  }
  return res;
}

export function setup() {
  const run = Date.now();
  const tenants = [];

  for (let i = 0; i < TENANTS; i++) {
    const email = `intel-load-${run}-${i}@example.com`;
    must(http.post(`${BASE_URL}/v1/auth/register`, JSON.stringify({ email, password: PASSWORD }), params(null, 'register')), 201, 'register');
    const token = must(http.post(`${BASE_URL}/v1/auth/login`, JSON.stringify({ email, password: PASSWORD }), params(null, 'login')), 200, 'login').json('access_token');
    const walletID = must(http.post(`${BASE_URL}/v1/wallets`, JSON.stringify({ currency: 'INR' }), params(token, 'wallet')), 201, 'wallet').json('id');
    must(http.post(`${BASE_URL}/v1/wallets/${walletID}/deposits`, JSON.stringify({ amount: 5000000, currency: 'INR' }), params(token, 'deposit', 'auto')), 201, 'deposit');

    const budgetRes = must(http.post(`${BASE_URL}/v1/budgets`, JSON.stringify({
      name: `Load Budget ${i}`,
      currency: 'INR',
      limit_amount_minor: 2000000,
      period_type: 'monthly',
      timezone: 'Asia/Kolkata',
    }), params(token, 'create_budget', 'auto')), 201, 'create_budget');
    const budgetID = budgetRes.json('id');
    if (!budgetID) {
      fail(`budget id missing in response: ${budgetRes.body}`);
    }

    const goalRes = must(http.post(`${BASE_URL}/v1/savings-goals`, JSON.stringify({
      name: `Emergency Goal ${i}`,
      target_amount_minor: 10000000,
      currency: 'INR',
      funding_mode: 'tracking_only',
    }), params(token, 'create_goal', 'auto')), 201, 'create_goal');
    const goalID = goalRes.json('goal.id');
    if (!goalID) {
      fail(`goal.id missing in response: ${goalRes.body}`);
    }

    // Verify idempotent contribution replay prevents duplicate goal credit.
    const contribKey = `intel-k6-contrib-${run}-${i}`;
    const c1 = http.post(
      `${BASE_URL}/v1/savings-goals/${goalID}/contributions`,
      JSON.stringify({ amount_minor: 50000, contribution_mode: 'tracking_only', note: 'k6-seed' }),
      params(token, 'seed_contrib', contribKey),
    );
    must(c1, 201, 'seed_contrib');
    const c2 = http.post(
      `${BASE_URL}/v1/savings-goals/${goalID}/contributions`,
      JSON.stringify({ amount_minor: 50000, contribution_mode: 'tracking_only', note: 'k6-seed' }),
      params(token, 'seed_contrib_replay', contribKey),
    );
    if (!check(c2, {
      'contrib replay no dup debit': (r) => (r.status === 200 || r.status === 201) &&
        r.json('goal.saved_amount_minor') === 50000 &&
        r.json('contribution.id') === c1.json('contribution.id'),
    })) {
      fail(`idempotent contribution replay failed: status=${c2.status} body=${c2.body}`);
    }

    tenants.push({ token, walletID, budgetID, goalID });
  }

  // Seed initial cross-tenant transfers so analytics read models have real transactions.
  for (let i = 0; i < TENANTS; i++) {
    const next = tenants[(i + 1) % TENANTS];
    must(http.post(`${BASE_URL}/v1/transfers`, JSON.stringify({
      from: tenants[i].walletID,
      to: next.walletID,
      amount: 10000,
      currency: 'INR',
    }), params(tenants[i].token, 'seed_transfer', 'auto')), 202, 'seed_transfer');
  }

  return tenants;
}

export function queryAnalytics(tenants) {
  const t = tenants[Math.floor(Math.random() * tenants.length)];

  const r1 = http.get(`${BASE_URL}/v1/analytics/overview?period=current_month&tz=Asia/Kolkata`, params(t.token, 'overview'));
  check(r1, {
    'overview schema': (r) => {
      if (r.status !== 200) return false;
      const b = r.json();
      return Boolean(b && b.tenant_id && b.window && Array.isArray(b.by_currency));
    },
  });

  const rcf = http.get(`${BASE_URL}/v1/analytics/cash-flow?period=current_month&granularity=daily&tz=Asia/Kolkata`, params(t.token, 'cash_flow'));
  check(rcf, {
    'cash_flow schema': (r) => {
      if (r.status !== 200) return false;
      const b = r.json();
      return Boolean(b && typeof b.formula === 'string' && Array.isArray(b.by_currency) && Array.isArray(b.time_series));
    },
  });

  const rtx = http.get(`${BASE_URL}/v1/analytics/transactions?period=current_month&limit=20&offset=0`, params(t.token, 'transactions'));
  check(rtx, {
    'transactions schema': (r) => {
      if (r.status !== 200) return false;
      const b = r.json();
      return Boolean(b && Array.isArray(b.summary) && Array.isArray(b.items));
    },
  });

  const rsp = http.get(`${BASE_URL}/v1/analytics/spending?period=current_month`, params(t.token, 'spending'));
  check(rsp, {
    'spending schema': (r) => {
      if (r.status !== 200) return false;
      const b = r.json();
      return Boolean(b && Array.isArray(b.by_currency) && Array.isArray(b.category_breakdown));
    },
  });

  const r2 = http.get(`${BASE_URL}/v1/analytics/categories?period=current_month`, params(t.token, 'categories'));
  check(r2, {
    'categories schema': (r) => {
      if (r.status !== 200) return false;
      const b = r.json();
      return Boolean(b && Array.isArray(b.categories));
    },
  });

  const r3 = http.get(`${BASE_URL}/v1/budgets/${t.budgetID}/progress`, params(t.token, 'budget_progress'));
  check(r3, {
    'budget progress accurate': (r) => {
      if (r.status !== 200) return false;
      const b = r.json();
      return b && b.budget_id === t.budgetID && b.limit_amount_minor === 2000000 && b.utilization_pct >= 0;
    },
  });

  const r4 = http.get(`${BASE_URL}/v1/savings-goals/${t.goalID}`, params(t.token, 'goal_progress'));
  check(r4, {
    'goal progress accurate': (r) => {
      if (r.status !== 200) return false;
      const b = r.json();
      return b && b.goal && b.goal.id === t.goalID && b.saved_amount_minor === 50000 && b.target_amount_minor === 10000000;
    },
  });

  // Periodic CSV export check (every ~5th iteration) to cover export under load without saturating bandwidth.
  if (__ITER % 5 === 0) {
    const rex = http.get(`${BASE_URL}/v1/analytics/export?period=current_month&format=csv`, params(t.token, 'export_csv'));
    check(rex, {
      'export csv valid': (r) => r.status === 200 &&
        String(r.headers['Content-Type'] || '').includes('text/csv') &&
        r.body.startsWith('occurred_at_utc,fact_key,'),
    });
  }
}

export function ingestActivity(tenants) {
  const i = Math.floor(Math.random() * tenants.length);
  const j = (i + 1) % tenants.length;
  const rTx = http.post(`${BASE_URL}/v1/transfers`, JSON.stringify({
    from: tenants[i].walletID,
    to: tenants[j].walletID,
    amount: 500,
    currency: 'INR',
  }), params(tenants[i].token, 'concurrent_transfer', 'auto'));
  check(rTx, { 'concurrent transfer 202': (r) => r.status === 202 });
}

export function handleSummary(data) {
  const m = data.metrics;
  const fmt = (name) => {
    const d = m[`http_req_duration{name:${name}}`];
    const f = m[`http_req_failed{name:${name}}`];
    if (!d) return `${name}: n/a`;
    const errRate = f ? (f.values.rate * 100).toFixed(2) : '0.00';
    return `${name}: p50=${d.values.med.toFixed(1)}ms p95=${d.values['p(95)'].toFixed(1)}ms p99=${d.values['p(99)'].toFixed(1)}ms max=${d.values.max.toFixed(1)}ms err=${errRate}%`;
  };
  const totalReqs = m.http_reqs ? m.http_reqs.values.count : 0;
  const rps = m.http_reqs ? m.http_reqs.values.rate.toFixed(1) : '0.0';
  const lines = [
    '',
    `intelligence loadtest: iterations=${m.iterations.values.count} reqs=${totalReqs} throughput=${rps}/s checks_pass=${(m.checks.values.rate * 100).toFixed(2)}%`,
    fmt('overview'),
    fmt('cash_flow'),
    fmt('transactions'),
    fmt('spending'),
    fmt('categories'),
    fmt('budget_progress'),
    fmt('goal_progress'),
    fmt('export_csv'),
    fmt('concurrent_transfer'),
    '',
  ];
  for (const [name, metric] of Object.entries(m)) {
    for (const [rule, { ok }] of Object.entries(metric.thresholds || {})) {
      lines.push(`${ok ? '✓' : '✗'} ${name}: ${rule}`);
    }
  }
  return { stdout: lines.join('\n') + '\n' };
}
