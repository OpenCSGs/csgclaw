import { useEffect, useState, type ReactNode } from "react";
import type { TranslateFn } from "@/models/conversations";
import {
  latestModelRetries,
  progressToolAction,
  progressToolStatus,
  succeededProgressTool,
  turnProgressFailed,
  type ModelRequestStatus,
  type ModelRetry,
  type TurnProgress,
} from "@/models/turnProgress";
import styles from "./TurnProgress.module.css";

const causes: Record<string, string> = {
  connection: "modelRequestConnection",
  dns: "modelRequestDNS",
  refused: "modelRequestRefused",
  local_refused: "modelRequestLocalRefused",
  rate_limit: "modelRequestRateLimit",
  timeout: "modelRequestTimeout",
  tls_timeout: "modelRequestTLSTimeout",
  rejected: "modelRequestRejected",
  stream_interrupted: "modelRequestInterrupted",
  server: "modelRequestServerError",
};
const sources: Record<string, string> = {
  client: "modelRequestSourceClient",
  gateway: "modelRequestSourceGateway",
  upstream: "modelRequestSourceUpstream",
  model: "modelRequestSourceModel",
};

const rateLimitSources: Record<string, string> = {
  gateway: "modelRequestRateLimitGateway",
  upstream: "modelRequestRateLimitUpstream",
  unknown: "modelRequestRateLimitUnknown",
};

const gatewayRateLimitCodes: Record<string, string> = {
  capacity_exceeded: "modelRequestRateLimitCapacity",
  queue_full: "modelRequestRateLimitQueueFull",
  user_g_rate_limit_exceeded: "modelRequestRateLimitUserGlobal",
  user_rate_limit_exceeded: "modelRequestRateLimitUserModel",
  token_plan_quota_exceeded: "modelRequestRateLimitTokenPlanQuota",
};

const retryOutcomes = {
  recovered: "modelRequestRetryRecovered",
  failed: "modelRequestRetryFailed",
  stopped: "modelRequestRetryStopped",
};

function requestReason(
  status: Pick<ModelRequestStatus, "category" | "source" | "code" | "http_status">,
  t: TranslateFn,
) {
  if (status.code === "model_idle_timeout") return t("modelRequestIdleTimeout");
  const gatewayRateLimit =
    status.category === "rate_limit" && status.source === "gateway" && status.code
      ? gatewayRateLimitCodes[status.code]
      : undefined;
  const rateLimit =
    status.category === "rate_limit" ? (gatewayRateLimit ?? rateLimitSources[status.source]) : undefined;
  if (status.http_status === 401) return t("modelRequestAuth");
  if (status.http_status === 402) return t("modelRequestBalance");
  const reason = rateLimit
    ? t(rateLimit)
    : `${t(sources[status.source] ?? "modelRequestSourceGateway")} · ${t(
        causes[status.category] ?? "modelRequestServerError",
      )}`;
  return status.http_status && status.http_status >= 400 ? `${reason} (${status.http_status})` : reason;
}

function retryOutcome(retry: ModelRetry, t: TranslateFn) {
  const values = { attempt: retry.attempt, total: retry.max_attempts };
  if (retry.outcome === "failed" && retry.failure) {
    // The failed attempt can fail for a different reason than the one that scheduled it.
    const reason = requestReason(retry.failure, t);
    if (reason !== requestReason(retry, t)) return t("modelRequestRetryFailedWithReason", { ...values, reason });
  }
  return t((retry.outcome && retryOutcomes[retry.outcome]) || "modelRequestRetryRecorded", values);
}

export function ModelRetryHistory({
  retries,
  current,
  t,
}: {
  retries?: ModelRetry[];
  current?: ModelRequestStatus;
  t: TranslateFn;
}) {
  const groups = latestModelRetries(retries ?? []);
  const matched = current ? groups.findIndex((retry) => retry.request_id === current.request_id) : -1;
  const last = groups.at(-1);
  const currentIndex =
    current && matched < 0 && last && !last.request_id && last.attempt === current.attempt
      ? groups.length - 1
      : matched;
  if (!groups.length && !current) return null;
  return (
    <section className={styles.modelRetryHistory} aria-label={t("modelRequestRetryHistory")}>
      <ol>
        {groups.map((retry, index) => (
          <li key={retry.request_id ?? index}>
            {current && index === currentIndex ? (
              <ModelRetryStatus status={current} t={t} />
            ) : (
              <>
                {requestReason(retry, t)} · {retryOutcome(retry, t)}
              </>
            )}
          </li>
        ))}
        {current && currentIndex < 0 ? (
          <li key={current.request_id}>
            <ModelRetryStatus status={current} t={t} />
          </li>
        ) : null}
      </ol>
    </section>
  );
}

export function ModelRetryStatus({
  status,
  controls,
  t,
}: {
  status: ModelRequestStatus;
  controls?: ReactNode;
  t: TranslateFn;
}) {
  const retryAt = Date.parse(status.retry_at ?? "");
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!Number.isFinite(retryAt)) return;
    const timer = window.setInterval(() => setNow(Date.now()), 250);
    return () => window.clearInterval(timer);
  }, [retryAt]);
  if (status.state === "queued")
    return (
      <div className={styles.modelRetryStatus}>
        <span role="status">{t("modelRequestQueueHint")}</span>
        {controls}
      </div>
    );
  const seconds = Number.isFinite(retryAt) ? Math.max(0, Math.ceil((retryAt - Math.max(now, Date.now())) / 1000)) : 0;
  return (
    <div className={styles.modelRetryStatus}>
      <span role="status">
        {requestReason(status, t)} ·{" "}
        {t(seconds ? "modelRequestRetryWaiting" : "modelRequestRetrying", {
          attempt: status.attempt ?? "?",
          total: status.max_attempts ?? "?",
          seconds,
        })}
      </span>
      {controls}
    </div>
  );
}

function RuntimeExitDetails({ progress, t }: { progress: TurnProgress; t: TranslateFn }) {
  const exit = progress.runtime_exit;
  if (!exit || typeof exit.at !== "string" || !Number.isFinite(Date.parse(exit.at))) return null;
  let last;
  let completed = 0;
  let total = 0;
  for (const item of progress.items) {
    if (item.kind === "tool" && item.tool) {
      last = item.tool;
      total++;
      if (succeededProgressTool(progressToolStatus(last.status, last.exit_code))) completed++;
    }
  }
  const action = last ? t(`progressAction_${progressToolAction(last)}`) : "";
  return (
    <details className={styles.exitDetails}>
      <summary>{t("runtimeExitDetails")}</summary>
      <div>
        <time dateTime={exit.at}>{t("runtimeExitAt", { time: new Date(exit.at).toLocaleString() })}</time>
        {typeof exit.pid === "number" && exit.pid > 0 ? <span>PID {exit.pid}</span> : null}
        {typeof exit.version === "string" && /^\d+\.\d+\.\d+$/.test(exit.version) ? (
          <span>Codex {exit.version}</span>
        ) : null}
      </div>
      {last
        ? t("runtimeExitLastTool", {
            completed,
            total,
            tool: action.startsWith("progressAction_") ? t("progressAction_tool") : action,
          })
        : null}
    </details>
  );
}

export function TurnFailure({ progress, t }: { progress: TurnProgress; t: TranslateFn }) {
  if (!turnProgressFailed(progress)) return null;
  if (progress.status === "interrupted" || (progress.runtime_exit && progress.error)) {
    return (
      <>
        <p className={styles.modelRequestFailed} role="status">
          {progress.error || t("progressInterruptedBeforeFinish")}
        </p>
        {progress.runtime_exit ? <RuntimeExitDetails progress={progress} t={t} /> : null}
      </>
    );
  }
  const status = progress.model_request;
  // Older histories may have only Codex's terminal HTTP text. It identifies
  // the status, but does not identify who enforced the limit.
  if (!status && /exceeded retry limit, last status:\s*429\b/i.test(progress.error ?? "")) {
    return (
      <p role="status" className={styles.modelRequestFailed} title={progress.error}>
        {t("modelRequestRateLimit")} (429) · {t("modelRequestRateLimitUnknown")}
      </p>
    );
  }
  const wait = status?.retry_after_seconds;
  const limit = status?.retry_wait_limit_seconds;
  const directFeedback =
    status?.state === "failed" &&
    (status.code === "unsupported_encrypted_reasoning_input" ||
      status.code === "unsupported_web_search_history" ||
      status.code === "auto_routing_too_many_tools");
  if (directFeedback) {
    const requestId = status.gateway_request_id || status.request_id;
    return (
      <p className={styles.modelRequestFailed} role="status">
        {t(`errors.${status.code}`)}
        {requestId ? ` ${t("modelRequestId", { id: requestId })}` : null}
      </p>
    );
  }
  return (
    <p className={styles.modelRequestFailed} role="status">
      {status?.state === "failed"
        ? `${t("modelRequestFailed")} · ${requestReason(status, t)}`
        : progress.error || t("progressStatus_failed")}
      {status?.state === "failed" && wait && limit
        ? ` · ${t("modelRequestRetryWaitLimit", { seconds: wait, limit })}`
        : null}
      {status?.state === "failed" && status.retry_budget_seconds
        ? ` · ${t("modelRequestRetryBudget", { seconds: status.retry_budget_seconds })}`
        : null}
      {status?.state === "failed" && status.attempt && status.attempt > 1
        ? ` · ${t("modelRequestAttempts", { count: status.attempt })}`
        : null}
    </p>
  );
}
