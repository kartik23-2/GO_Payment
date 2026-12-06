import http from 'k6/http';
import { check } from 'k6';

export const options = {
  vus: __ENV.VUS ? parseInt(__ENV.VUS) : 20,
  iterations: __ENV.ITERATIONS ? parseInt(__ENV.ITERATIONS) : 50,
};

const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080';
const TOKEN = __ENV.JWT_TOKEN || '';
const FROM_ACCOUNT = __ENV.FROM_ACCOUNT || '';
const TO_ACCOUNT = __ENV.TO_ACCOUNT || '';
const SHARED_KEY = __ENV.IDEMPOTENCY_KEY || 'k6-retry-storm-1';

export default function () {
  const payload = JSON.stringify({
    from_account_id: FROM_ACCOUNT,
    to_account_id: TO_ACCOUNT,
    amount_minor: 5000,
    currency: 'INR',
  });

  const res = http.post(`${BASE_URL}/v1/transfers`, payload, {
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${TOKEN}`,
      'Idempotency-Key': SHARED_KEY,
    },
  });

  check(res, {
    'status is 202, 201, or 409 conflict while in progress': (r) =>
      r.status === 202 || r.status === 201 || r.status === 409,
  });
}
