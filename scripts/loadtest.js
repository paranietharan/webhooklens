import http from "k6/http";
import { check, sleep } from "k6";

// Usage:
//   ENDPOINT_ID=<id> BASE_URL=http://localhost:8080 k6 run scripts/loadtest.js
const BASE_URL = __ENV.BASE_URL || "http://localhost:8080";
const ENDPOINT_ID = __ENV.ENDPOINT_ID || "";
const AUTH_TOKEN = __ENV.AUTH_TOKEN || "";

export const options = {
  stages: [
    { duration: "15s", target: 25 },
    { duration: "30s", target: 100 },
    { duration: "15s", target: 0 },
  ],
  thresholds: {
    http_req_duration: ["p(95)<150", "p(99)<300"],
    http_req_failed: ["rate<0.01"],
  },
};

export default function () {
  if (!ENDPOINT_ID) {
    throw new Error("ENDPOINT_ID environment variable is required");
  }

  const payload = JSON.stringify({
    event: "order.settled",
    order_id: `ord_${__VU}_${__ITER}`,
    amount: 4250,
    currency: "USD",
    timestamp: new Date().toISOString(),
  });

  const headers = {
    "Content-Type": "application/json",
    "Idempotency-Key": `idem-${__VU}-${__ITER}`,
  };
  if (AUTH_TOKEN) {
    headers["Authorization"] = `Bearer ${AUTH_TOKEN}`;
  }

  const res = http.post(`${BASE_URL}/w/${ENDPOINT_ID}`, payload, { headers });
  check(res, {
    "accepted (202)": (r) => r.status === 202,
  });
  sleep(0.05);
}
