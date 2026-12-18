export type ApiError = {
  status: number;
  message: string;
  code?: string;
  billingURL?: string;
  publishedTemplateId?: string;
  filePath?: string;
  fileName?: string;
  skillName?: string;
  maxFileBytes?: number;
};

export type ApiRequestOptions = Omit<RequestInit, "body"> & {
  body?: BodyInit | null;
  json?: unknown;
};

const absoluteURLPattern: RegExp = /^[a-zA-Z][a-zA-Z0-9+.-]*:/;

export async function request<T>(path: string, options: ApiRequestOptions = {}): Promise<T> {
  return (await requestWithResponse<T>(path, options)).data;
}

export async function requestWithResponse<T>(
  path: string,
  options: ApiRequestOptions = {},
): Promise<{ data: T; headers: Headers }> {
  const { json, ...requestOptions } = options;
  const headers = new Headers(requestOptions.headers);
  let body = requestOptions.body;

  if (json !== undefined) {
    body = JSON.stringify(json);
  }

  if (body && !(body instanceof FormData) && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }
  if (!headers.has("Accept")) {
    headers.set("Accept", "application/json");
  }

  const response = await fetch(resolveRequestPath(path), {
    ...requestOptions,
    body,
    headers,
  });

  if (!response.ok) {
    throw await apiErrorFromResponse(response);
  }

  if (response.status === 204) {
    return { data: undefined as T, headers: response.headers };
  }

  const text = await response.text();
  if (!text.trim()) {
    return { data: undefined as T, headers: response.headers };
  }
  return { data: JSON.parse(text) as T, headers: response.headers };
}

export async function requestText(path: string, options: ApiRequestOptions = {}): Promise<string> {
  const { json, ...requestOptions } = options;
  const headers = new Headers(requestOptions.headers);
  let body = requestOptions.body;

  if (json !== undefined) {
    body = JSON.stringify(json);
  }

  if (body && !(body instanceof FormData) && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }
  if (!headers.has("Accept")) {
    headers.set("Accept", "text/plain");
  }

  const response = await fetch(resolveRequestPath(path), {
    ...requestOptions,
    body,
    headers,
  });

  if (!response.ok) {
    throw await apiErrorFromResponse(response);
  }

  if (response.status === 204) {
    return "";
  }

  return response.text();
}

export function resolveRequestPath(path: string): string {
  const value = String(path || "").trim();
  if (!value || value.startsWith("#") || value.startsWith("//") || absoluteURLPattern.test(value)) {
    return value;
  }
  return value.replace(/^\/+/, "");
}

export function get<T>(path: string, options: ApiRequestOptions = {}): Promise<T> {
  return request<T>(path, options);
}

export function post<T>(path: string, json?: unknown, options: ApiRequestOptions = {}): Promise<T> {
  return request<T>(path, { ...options, method: "POST", json });
}

export function put<T>(path: string, json?: unknown, options: ApiRequestOptions = {}): Promise<T> {
  return request<T>(path, { ...options, method: "PUT", json });
}

export function patch<T>(path: string, json?: unknown, options: ApiRequestOptions = {}): Promise<T> {
  return request<T>(path, { ...options, method: "PATCH", json });
}

export function del<T>(path: string, options: ApiRequestOptions = {}): Promise<T> {
  return request<T>(path, { ...options, method: "DELETE" });
}

export function errorMessage(error: unknown, fallback = ""): string {
  if (error && typeof error === "object" && "message" in error) {
    const value = (error as { message?: unknown }).message;
    if (typeof value === "string" && value.trim()) {
      return value;
    }
  }
  if (error instanceof Error && error.message.trim()) {
    return error.message;
  }
  return fallback;
}

export function apiErrorCode(error: unknown): string {
  if (!error || typeof error !== "object" || !("code" in error)) {
    return "";
  }
  const code = (error as { code?: unknown }).code;
  return typeof code === "string" ? code.trim() : "";
}

export function apiErrorBillingURL(error: unknown): string {
  if (!error || typeof error !== "object" || !("billingURL" in error)) {
    return "";
  }
  const value = (error as { billingURL?: unknown }).billingURL;
  if (typeof value !== "string") {
    return "";
  }
  try {
    const parsed = new URL(value);
    return (parsed.protocol === "https:" || parsed.protocol === "http:") && !parsed.username && !parsed.password
      ? parsed.toString()
      : "";
  } catch (_) {
    return "";
  }
}

export async function readResponseText(response: Response | null | undefined): Promise<string> {
  if (!response) {
    return "";
  }
  try {
    return (await response.text()).trim();
  } catch (_) {
    return "";
  }
}

export async function apiErrorFromResponse(response: Response): Promise<ApiError> {
  const raw = (await readResponseText(response)) || response.statusText;
  return apiErrorFromText(response.status, raw);
}

export function apiErrorFromText(status: number, raw: string): ApiError {
  try {
    const payload = JSON.parse(raw) as {
      error?: {
        billing_url?: unknown;
        code?: unknown;
        message?: unknown;
        published_template_id?: unknown;
        file_path?: unknown;
        file_name?: unknown;
        skill_name?: unknown;
        max_file_bytes?: unknown;
      };
    };
    const code = typeof payload?.error?.code === "string" ? payload.error.code.trim() : "";
    const message = typeof payload?.error?.message === "string" ? payload.error.message.trim() : "";
    const billingURL = typeof payload?.error?.billing_url === "string" ? payload.error.billing_url.trim() : "";
    if (code || message) {
      const error: ApiError = {
        status,
        code: code || undefined,
        message: message || code,
      };
      if (billingURL) {
        error.billingURL = billingURL;
      }
      const publishedTemplateId = String(payload?.error?.published_template_id ?? "").trim();
      if (publishedTemplateId) {
        error.publishedTemplateId = publishedTemplateId;
      }
      if (typeof payload.error?.file_path === "string") {
        error.filePath = payload.error.file_path;
      }
      if (typeof payload.error?.file_name === "string") {
        error.fileName = payload.error.file_name;
      }
      if (typeof payload.error?.skill_name === "string") {
        error.skillName = payload.error.skill_name;
      }
      if (typeof payload.error?.max_file_bytes === "number") {
        error.maxFileBytes = payload.error.max_file_bytes;
      }
      return error;
    }
  } catch {
    // Preserve legacy text error responses.
  }
  return { status, message: raw };
}
