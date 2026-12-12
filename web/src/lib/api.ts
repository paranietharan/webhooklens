import type {
  DeliveryAttempt,
  Endpoint,
  ForwardingTarget,
  PaginatedLogsResponse,
  ReplayResult,
  SignatureProvider,
  User,
  WebhookDelivery,
} from "@/types/api";

export const API_BASE_URL =
  process.env.NEXT_PUBLIC_API_URL?.replace(/\/$/, "") || "http://localhost:8080";

async function request<T>(
  path: string,
  options: RequestInit = {},
  token?: string
): Promise<T> {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    ...(options.headers as Record<string, string>),
  };
  if (token) {
    headers["Authorization"] = `Bearer ${token}`;
  }

  const res = await fetch(`${API_BASE_URL}${path}`, {
    ...options,
    headers,
  });

  const payload = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(payload.error || `Request failed with HTTP ${res.status}`);
  }
  return payload as T;
}

export const api = {
  login: (email: string, password: string) =>
    request<{ token: string; user: User }>("/api/auth/login", {
      method: "POST",
      body: JSON.stringify({ email, password }),
    }),

  register: (firstName: string, lastName: string, email: string, password: string) =>
    request<{ message: string }>("/api/auth/register", {
      method: "POST",
      body: JSON.stringify({
        first_name: firstName,
        last_name: lastName,
        email,
        password,
      }),
    }),

  me: (token: string) => request<User>("/api/auth/me", {}, token),

  listEndpoints: (token: string) => request<Endpoint[]>("/api/endpoints", {}, token),

  createEndpoint: (
    token: string,
    body: {
      name: string;
      require_auth?: boolean;
      signature_provider?: SignatureProvider;
      signature_header?: string;
      signature_secret?: string;
      idempotency_header?: string;
      rate_limit_rpm?: number;
      retention_days?: number;
    }
  ) =>
    request<Endpoint>(
      "/api/endpoints",
      { method: "POST", body: JSON.stringify(body) },
      token
    ),

  toggleActive: (token: string, endpointId: string) =>
    request<Endpoint>(
      `/api/endpoints/${endpointId}/toggle-active`,
      { method: "POST" },
      token
    ),

  regenerateToken: (token: string, endpointId: string) =>
    request<Endpoint>(
      `/api/endpoints/${endpointId}/regenerate-token`,
      { method: "POST" },
      token
    ),

  deleteEndpoint: (token: string, endpointId: string) =>
    request<{ message: string }>(
      `/api/endpoints/${endpointId}`,
      { method: "DELETE" },
      token
    ),

  listLogs: (token: string, endpointId: string, limit = 50, cursor?: string) => {
    const params = new URLSearchParams({ limit: String(limit) });
    if (cursor) params.set("cursor", cursor);
    return request<PaginatedLogsResponse>(
      `/api/endpoints/${endpointId}/logs?${params.toString()}`,
      {},
      token
    );
  },

  clearLogs: (token: string, endpointId: string) =>
    request<{ message: string }>(
      `/api/endpoints/${endpointId}/logs`,
      { method: "DELETE" },
      token
    ),

  createStreamTicket: (token: string, endpointId: string) =>
    request<{ ticket: string; expires_in: number }>(
      `/api/endpoints/${endpointId}/stream-ticket`,
      { method: "POST" },
      token
    ),

  replayLog: (
    token: string,
    endpointId: string,
    logId: string,
    targetUrl: string,
    timeoutSeconds = 10
  ) =>
    request<ReplayResult>(
      `/api/endpoints/${endpointId}/logs/${logId}/replay`,
      {
        method: "POST",
        body: JSON.stringify({
          target_url: targetUrl,
          timeout_seconds: timeoutSeconds,
        }),
      },
      token
    ),

  listTargets: (token: string, endpointId: string) =>
    request<ForwardingTarget[]>(`/api/endpoints/${endpointId}/targets`, {}, token),

  createTarget: (
    token: string,
    endpointId: string,
    body: {
      name: string;
      target_url: string;
      timeout_seconds?: number;
      max_retries?: number;
    }
  ) =>
    request<ForwardingTarget>(
      `/api/endpoints/${endpointId}/targets`,
      { method: "POST", body: JSON.stringify(body) },
      token
    ),

  deleteTarget: (token: string, endpointId: string, targetId: string) =>
    request<{ message: string }>(
      `/api/endpoints/${endpointId}/targets/${targetId}`,
      { method: "DELETE" },
      token
    ),

  listDeliveries: (token: string, endpointId: string, status?: string) => {
    const query = status ? `?status=${encodeURIComponent(status)}` : "";
    return request<WebhookDelivery[]>(
      `/api/endpoints/${endpointId}/deliveries${query}`,
      {},
      token
    );
  },

  listDeliveryAttempts: (token: string, endpointId: string, deliveryId: string) =>
    request<DeliveryAttempt[]>(
      `/api/endpoints/${endpointId}/deliveries/${deliveryId}/attempts`,
      {},
      token
    ),

  retryDeadLetter: (token: string, endpointId: string, deliveryId: string) =>
    request<WebhookDelivery>(
      `/api/endpoints/${endpointId}/deliveries/${deliveryId}/retry`,
      { method: "POST" },
      token
    ),
};
