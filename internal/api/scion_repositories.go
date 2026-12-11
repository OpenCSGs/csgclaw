package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"csgclaw/internal/apps"
)

type scionRepositoryEntry struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type scionRepositoryPage struct {
	Items         []scionRepositoryEntry `json:"items"`
	NextPageToken string                 `json:"next_page_token,omitempty"`
}

var scionRepositoryClient = &http.Client{
	Timeout:       15 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (h *Handler) handleAgentScionRepositories(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)
	agentID, ok := h.requireConnectorAgent(w, r)
	if !ok {
		return
	}
	account := h.scionAccountFor(r.URL.Query().Get("resource_id"))
	if account.Token == "" {
		writeCodedAPIError(w, http.StatusUnauthorized, "scion_account_required", "Connect your Scion account first")
		return
	}
	bindings, err := h.apps.List(r.Context(), agentID)
	if err != nil {
		writeConnectorError(w, err)
		return
	}
	for _, binding := range bindings {
		if binding.AppID != "scion" || binding.Kind != apps.KindCLI || !binding.Enabled ||
			!binding.Authorized || binding.Status != "connected" || binding.ScionRepository != "" {
			continue
		}
		page, err := listScionRepositories(r.Context(), scionRepositoryClient, account.Token, r.URL.Query().Get("page_token"))
		if err != nil {
			writeScionRepositoryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, page)
		return
	}
	writeCodedAPIError(w, http.StatusConflict, "scion_agent_account_required", "Enable Scion account access for this agent first")
}

func writeScionRepositoryError(w http.ResponseWriter, err error) {
	if errors.Is(err, errScionAccountRequired) {
		writeCodedAPIError(w, http.StatusUnauthorized, "scion_account_required", "Reconnect your Scion account")
		return
	}
	writeCodedAPIError(w, http.StatusBadGateway, "scion_repositories_unavailable", "Scion repositories are unavailable")
}

func checkScionAccount(ctx context.Context, token string) error {
	response, err := requestScionRepositories(ctx, scionRepositoryClient, token, url.Values{"pageSize": {"1"}})
	if err != nil {
		return err
	}
	return response.Body.Close()
}

func listScionRepositories(ctx context.Context, client *http.Client, token, pageToken string) (scionRepositoryPage, error) {
	query := url.Values{"pageSize": {"100"}}
	if pageToken != "" {
		query.Set("pageToken", pageToken)
	}
	response, err := requestScionRepositories(ctx, client, token, query)
	if err != nil {
		return scionRepositoryPage{}, err
	}
	defer response.Body.Close()
	var payload struct {
		Repos []struct {
			Name string `json:"name"`
		} `json:"repos"`
		NextPageToken string `json:"nextPageToken"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload); err != nil {
		return scionRepositoryPage{}, err
	}
	page := scionRepositoryPage{Items: make([]scionRepositoryEntry, 0, len(payload.Repos)), NextPageToken: payload.NextPageToken}
	for _, repo := range payload.Repos {
		repositoryURL := scionOrigin + "/" + repo.Name
		if name := scionTaskRepository(repositoryURL); name != "" && name == repo.Name {
			page.Items = append(page.Items, scionRepositoryEntry{Name: name, URL: repositoryURL})
		}
	}
	return page, nil
}

func requestScionRepositories(ctx context.Context, client *http.Client, token string, query url.Values) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, scionOrigin+"/api/v1/repos?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusOK {
		return response, nil
	}
	_ = response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized {
		return nil, errScionAccountRequired
	}
	return nil, fmt.Errorf("Scion repository list returned HTTP %d", response.StatusCode)
}
