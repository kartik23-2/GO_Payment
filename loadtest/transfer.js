import http from 'k6/http';
import { check } from 'k6';
import { uuidv4 } from 'https://jslib.k6.io/k6-utils/1.4.0/index.js';

export const options = {
  vus: __ENV.VUS ? parseInt(__ENV.VUS) : 10,
  duration: __ENV.DURATION || '15s',
  thresholds: {
    http_req_failed: ['rate<0.01'],
    http_req_duration: ['p(95)<250'],
  },
};

const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080';
const TOKEN = __ENV.JWT_TOKEN || '';
const FROM_ACCOUNTS = (__ENV.FROM_ACCOUNTS || '').split(',').filter(Boolean);
const TO_ACCOUNT = __ENV.TO_ACCOUNT || '';

export default function () {
  const fromAccount = FROM_ACCOUNTS[__VU % FROM_ACCOUNTS.length] || __ENV.FROM_ACCOUNT;
  const payload = JSON.stringify({
    from_account_id: fromAccount,
    to_account_id: TO_ACCOUNT,
    amount_minor: 100,
    currency: 'INR',
  });

  const res = http.post(`${BASE_URL}/v1/transfers`, payload, {
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${TOKEN}`,
      'Idempotency-Key': `k6-transfer-${uuidv4()}`,
    },
  });

  check(res, {
    'status is 202 or 201': (r) => r.status === 202 || r.status === 201,
  });
}
