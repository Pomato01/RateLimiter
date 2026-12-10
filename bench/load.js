import http from 'k6/http';
import { Counter } from 'k6/metrics';

const VUS = parseInt(__ENV.VUS || '100');
const DURATION = __ENV.DURATION || '15s';
const SCENARIO = __ENV.SCENARIO || 'allow';
const TARGET = __ENV.TARGET || 'http://127.0.0.1:8080/api/hello';

export const options = {
  scenarios: {
    load: { executor: 'constant-vus', vus: VUS, duration: DURATION },
  },
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
};

// 200 and 429 are both expected outcomes; only other statuses count as failures.
http.setResponseCallback(http.expectedStatuses(200, 429));

const c200 = new Counter('status_200');
const c429 = new Counter('status_429');
const cOther = new Counter('status_other');

export default function () {
  const key =
    SCENARIO === 'deny' ? 'hot' : `bench-${Math.floor(Math.random() * 1000)}`;
  const res = http.get(TARGET, { headers: { 'X-Bench-Key': key } });
  if (res.status === 200) c200.add(1);
  else if (res.status === 429) c429.add(1);
  else cOther.add(1);
}

function val(metric, k) {
  if (!metric) return 0;
  const v = metric.values || metric;
  return v[k] || 0;
}

export function handleSummary(data) {
  const m = data.metrics;
  const out = {
    reqs: val(m.http_reqs, 'count'),
    rps: val(m.http_reqs, 'rate'),
    avg: val(m.http_req_duration, 'avg'),
    p95: val(m.http_req_duration, 'p(95)'),
    p99: val(m.http_req_duration, 'p(99)'),
    max: val(m.http_req_duration, 'max'),
    c200: val(m.status_200, 'count'),
    c429: val(m.status_429, 'count'),
    other: val(m.status_other, 'count'),
  };
  return {
    [__ENV.OUT || 'results/raw/last.json']: JSON.stringify(out, null, 2),
    stdout: `  ${out.reqs} reqs, ${Math.round(out.rps)} req/s, p99 ${out.p99.toFixed(2)} ms\n`,
  };
}