package modelprovider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

func fetchOpenCSGUsage(ctx context.Context, client *http.Client, planEndpoint, balanceEndpoint, token string) *AccountUsage {
	resp, err := requestAccountUsage(ctx, client, planEndpoint, token)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return fetchAccountUsage(ctx, client, "opencsg", balanceEndpoint, token)
	case http.StatusOK:
		usage, hasPlan := decodeOpenCSGPlanUsage(json.NewDecoder(io.LimitReader(resp.Body, 128<<10)), time.Now().UTC())
		if hasPlan {
			if usage != nil && usage.Remaining != nil && *usage.Remaining == 0 {
				if balance := fetchAccountUsage(ctx, client, "opencsg", balanceEndpoint, token); balance != nil {
					return balance
				}
			}
			return usage
		}
		return fetchAccountUsage(ctx, client, "opencsg", balanceEndpoint, token)
	default:
		return nil
	}
}

// The boolean distinguishes an absent subscription from an existing subscription or an invalid response.
func decodeOpenCSGPlanUsage(data *json.Decoder, now time.Time) (*AccountUsage, bool) {
	var response struct {
		Message string          `json:"msg"`
		Data    json.RawMessage `json:"data"`
	}
	var plans []struct {
		LatestPlanVersion struct {
			Name string `json:"plan_name"`
		} `json:"latest_plan_version"`
		LatestPeriod *struct {
			EndAt       int64 `json:"end_at"`
			ModelsUsage []struct {
				QuotaTokens   float64 `json:"quota_tokens"`
				UsedTokens    float64 `json:"used_tokens"`
				QuotaRequests float64 `json:"quota_request_count"`
				UsedRequests  float64 `json:"used_request_count"`
			} `json:"models_usage"`
		} `json:"latest_period"`
	}
	if data.Decode(&response) != nil {
		return nil, true
	}
	// The gateway omits data when the accounting service returns a nil list.
	if len(response.Data) == 0 && response.Message == "OK" {
		return nil, false
	}
	if json.Unmarshal(response.Data, &plans) != nil {
		return nil, true
	}
	var usage *AccountUsage
	for _, plan := range plans {
		period := plan.LatestPeriod
		if period == nil || period.EndAt <= now.Unix() {
			continue
		}
		for _, model := range period.ModelsUsage {
			// Each model and each metering dimension has an independent limit.
			for _, quota := range [][2]float64{{model.QuotaTokens, model.UsedTokens}, {model.QuotaRequests, model.UsedRequests}} {
				total, used := quota[0], quota[1]
				if total <= 0 || used < 0 {
					continue
				}
				remaining := max(0, total-used)
				if usage == nil || remaining/total < *usage.Remaining / *usage.Total {
					usage = &AccountUsage{
						Kind: "quota", Plan: plan.LatestPlanVersion.Name, Remaining: &remaining, Total: &total,
						ResetAt:   time.Unix(period.EndAt, 0).UTC().Format(time.RFC3339),
						UpdatedAt: now.Format(time.RFC3339),
					}
				}
			}
		}
	}
	return usage, len(plans) > 0
}
