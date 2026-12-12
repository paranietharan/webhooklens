export type SignatureProvider = "none" | "custom" | "github" | "stripe" | "shopify";
export type SignatureStatus = "valid" | "invalid" | "unverified";
export type DeliveryStatus = "pending" | "processing" | "delivered" | "retrying" | "dead_letter";

export interface User {
  id: string;
  first_name: string;
  last_name: string;
  email: string;
  is_verified: boolean;
  created_at: string;
}

export interface Endpoint {
  id: string;
  user_id: string;
  name: string;
  require_auth: boolean;
  auth_token?: string;
  is_active: boolean;
  signature_provider: SignatureProvider;
  signature_header?: string;
  signature_secret?: string;
  signature_tolerance_seconds: number;
  idempotency_header?: string;
  idempotency_ttl_seconds: number;
  rate_limit_rpm: number;
  retention_days: number;
  created_at: string;
}

export interface WebhookLog {
  id: string;
  endpoint_id: string;
  method: string;
  headers: Record<string, string | string[]>;
  query_params: Record<string, string | string[]>;
  body?: string;
  ip_address: string;
  signature_status: SignatureStatus;
  idempotency_key?: string;
  is_duplicate: boolean;
  trace_id?: string;
  received_at: string;
}

export interface PaginatedLogsResponse {
  data: WebhookLog[];
  pagination: {
    limit: number;
    has_more: boolean;
    next_cursor?: string;
  };
}

export interface ForwardingTarget {
  id: string;
  endpoint_id: string;
  name: string;
  target_url: string;
  is_active: boolean;
  timeout_seconds: number;
  max_retries: number;
  custom_headers: Record<string, string>;
  created_at: string;
  updated_at: string;
}

export interface WebhookDelivery {
  id: string;
  webhook_log_id: string;
  endpoint_id: string;
  target_id: string;
  target_url: string;
  status: DeliveryStatus;
  attempt_count: number;
  max_attempts: number;
  next_attempt_at: string;
  last_status_code?: number;
  last_error?: string;
  trace_id?: string;
  created_at: string;
  updated_at: string;
}

export interface DeliveryAttempt {
  id: string;
  delivery_id: string;
  attempt_number: number;
  status_code?: number;
  latency_ms: number;
  response_body?: string;
  error_message?: string;
  created_at: string;
}

export interface ReplayResult {
  log_id: string;
  target_url: string;
  success: boolean;
  status_code?: number;
  latency_ms: number;
  headers?: Record<string, string[]>;
  response_body?: string;
  error?: string;
}
