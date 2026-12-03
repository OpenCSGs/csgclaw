package modelprovider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

func fetchOpenCSGModelQuotas(ctx context.Context, client *http.Client, endpoint, token string) *AccountUsage {
	resp, err := requestAccountUsage(ctx, client, endpoint, token)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	return decodeOpenCSGModelQuotas(json.NewDecoder(io.LimitReader(resp.Body, 128<<10)), time.Now().UTC())
}

func decodeOpenCSGModelQuotas(data *json.Decoder, now time.Time) *AccountUsage {
	var response struct {
		Data json.RawMessage `json:"data"`
	}
	var plans []struct {
		LatestPlanVersion struct {
			Name string `json:"plan_name"`
		} `json:"latest_plan_version"`
		LatestPeriod *struct {
			EndAt       int64 `json:"end_at"`
			ModelsUsage []struct {
				ModelID       string  `json:"model_id"`
				QuotaTokens   float64 `json:"quota_tokens"`
				UsedTokens    float64 `json:"used_tokens"`
				QuotaRequests float64 `json:"quota_request_count"`
				UsedRequests  float64 `json:"used_request_count"`
			} `json:"models_usage"`
		} `json:"latest_period"`
	}
	if data.Decode(&response) != nil || json.Unmarshal(response.Data, &plans) != nil {
		return nil
	}
	result := &AccountUsage{ModelQuotas: make(map[string]*AccountUsage)}
	var earliestEnd int64
	for _, plan := range plans {
		period := plan.LatestPeriod
		if period == nil || period.EndAt <= now.Unix() {
			continue
		}
		for _, model := range period.ModelsUsage {
			if model.ModelID == "" {
				continue
			}
			// Each metering dimension has an independent limit.
			for _, quota := range [][2]float64{{model.QuotaTokens, model.UsedTokens}, {model.QuotaRequests, model.UsedRequests}} {
				total, used := quota[0], quota[1]
				if total <= 0 || used < 0 {
					continue
				}
				remaining := max(0, total-used)
				if earliestEnd == 0 || period.EndAt < earliestEnd {
					earliestEnd = period.EndAt
				}
				usage := result.ModelQuotas[model.ModelID]
				if usage == nil || remaining/total < *usage.Remaining / *usage.Total {
					result.ModelQuotas[model.ModelID] = &AccountUsage{
						Kind: "quota", Plan: plan.LatestPlanVersion.Name, Remaining: &remaining, Total: &total,
						ResetAt:   time.Unix(period.EndAt, 0).UTC().Format(time.RFC3339),
						UpdatedAt: now.Format(time.RFC3339),
					}
				}
			}
		}
	}
	if len(result.ModelQuotas) == 0 {
		return nil
	}
	result.ResetAt = time.Unix(earliestEnd, 0).UTC().Format(time.RFC3339)
	return result
}
