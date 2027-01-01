// k6 workload for Milestone 9 Financial Intelligence endpoints through the API gateway.
import http from 'k6/http';
import { check, fail } from 'k6';

const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080';
const PASSWORD = 'correct horse battery staple';
const TENANTS = 10;

export const options = {
  setupTimeout: '2m',
  scenarios: {
    intelligence_read_write: {
      executor: 'ramping-arrival-rate',
      startRate: 10,
      timeUnit: '1s',
      preAllocatedVUs: 20,
      maxVUs: 80,
      stages: [
        { duration: '15s', target: 40 },
        { duration: '30s', target: 40 },
        { duration: '10s', target: 0 },
      ],
    },
  },
  thresholds: {
    'http_req_failed{name:overview}': ['rate<0.01'],
    'http_req_duration{name:overview}': ['p(95)<200', 'p(99)<400'],
    'http_req_failed{name:budget_progress}': ['rate<0.01'],
    'http_req_duration{name:budget_progress}': ['p(95)<200', 'p(99)<400'],
    checks: ['rate>0.99'],
  },
  summaryTrendStats: ['med', 'p(95)', 'p(99)', 'max'],
};

function params(token, name, withIdemp = false) {
  const headers = { 'Content-Type': 'application/json' };
  if (token) headers.Authorization = `Bearer ${token}`;
  if (withIdemp) headers['Idempotency-Key'] = crypto.randomUUID();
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
    must(http.post(`${BASE_URL}/v1/wallets/${walletID}/deposits`, JSON.stringify({ amount: 5000000, currency: 'INR' }), params(token, 'deposit', true)), 201, 'deposit');
    const budgetID = must(http.post(`${BASE_URL}/v1/budgets`, JSON.stringify({
      name: `Load Budget ${i}`,
      currency: 'INR',
      limit_amount_minor: 2000000,
      period_type: 'monthly',
      timezone: 'Asia/Kolkata',
    }), params(token, 'create_budget', true)), 201, 'create_budget').json('id');
    const goalID = must(http.post(`${BASE_URL}/v1/savings-goals`, JSON.stringify({
      name: `Emergency Goal ${i}`,
      target_amount_minor: 10000000,
      currency: 'INR',
      funding_mode: 'tracking_only',
    }), params(token, 'create_goal', true)), 201, 'create_goal').json('goal.id');
    tenants.push({ token, budgetID, goalID });
  }
  return tenants;
}

export default function (tenants) {
  const t = tenants[Math.floor(Math.random() * tenants.length)];
  const r1 = http.get(`${BASE_URL}/v1/analytics/overview?period=current_month&tz=Asia/Kolkata`, params(t.token, 'overview'));
  check(r1, { 'overview 200': (r) => r.status === 200 });

  const r2 = http.get(`${BASE_URL}/v1/analytics/categories?period=current_month`, params(t.token, 'categories'));
  check(r2, { 'categories 200': (r) => r.status === 200 });

  const r3 = http.get(`${BASE_URL}/v1/budgets/${t.budgetID}/progress`, params(t.token, 'budget_progress'));
  check(r3, { 'budget_progress 200': (r) => r.status === 200 });

  const r4 = http.get(`${BASE_URL}/v1/savings-goals/${t.goalID}`, params(t.token, 'goal_progress'));
  check(r4, { 'goal_progress 200': (r) => r.status === 200 });
}

export function handleSummary(data) {
  const m = data.metrics;
  const ov = m['http_req_duration{name:overview}'].values;
  const bp = m['http_req_duration{name:budget_progress}'].values;
  const lines = [
    `iterations=${m.iterations.values.count}`,
    `overview: med=${ov.med.toFixed(1)}ms p95=${ov['p(95)'].toFixed(1)}ms p99=${ov['p(99)'].toFixed(1)}ms`,
    `budget_progress: med=${bp.med.toFixed(1)}ms p95=${bp['p(95)'].toFixed(1)}ms p99=${bp['p(99)'].toFixed(1)}ms`,
  ];
  return { stdout: lines.join('\n') + '\n' };
}
