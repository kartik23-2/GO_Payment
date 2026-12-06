import http from 'k6/http';
import { check } from 'k6';
import { uuidv4 } from 'https://jslib.k6.io/k6-utils/1.4.0/index.js';

export const options = {
  vus: __ENV.VUS ? parseInt(__ENV.VUS) : 25,
  iterations: __ENV.ITERATIONS ? parseInt(__ENV.ITERATIONS) : 100,
};

const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080';
const TOKEN = __ENV.JWT_TOKEN || '';
const FROM_ACCOUNT = __ENV.FROM_ACCOUNT || '';
const TO_ACCOUNT = __ENV.TO_ACCOUNT || '';

export default function () {
  const payload = JSON.stringify({
    from_account_id: FROM_ACCOUNT,
    to_account_id: TO_ACCOUNT,
    amount_minor: 10000,
    currency: 'INR',
  });

  const res = http.post(`${BASE_URL}/v1/transfers`, payload, {
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${TOKEN}`,
      'Idempotency-Key': `k6-contention-${uuidv4()}`,
    },
  });

  check(res, {
    'status is accepted or rejected for insufficient funds': (r) =>
      r.status === 202 || r.status === 201 || r.status === 422,
  });
}
