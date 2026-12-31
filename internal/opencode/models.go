package opencode

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// ModelInfo — модель из каталога /models.
type ModelInfo struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// ModelDrift — результат сравнения моделей конфига и upstream.
type ModelDrift struct {
	ConfigModels   []string `json:"config_models"`
	UpstreamModels []string `json:"upstream_models"`
	Added          []string `json:"added"`
	Removed        []string `json:"removed"`
	Drifted        bool     `json:"drifted"`
}

type modelsResponse struct {
	Data   []ModelInfo `json:"data"`
	Models []ModelInfo `json:"models"`
}

// FetchUpstreamModels запрашивает GET <baseURL>/models с dual-auth заголовками.
func FetchUpstreamModels(ctx context.Context, baseURL, apiKey string, client *http.Client) ([]ModelInfo, error) {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	url := strings.TrimRight(baseURL, "/") + "/models"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "opencode/2.0.21")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("запрос /models: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream /models вернул %d", resp.StatusCode)
	}
	var mr modelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&mr); err != nil {
		return nil, fmt.Errorf("декод /models: %w", err)
	}
	models := mr.Data
	if len(models) == 0 {
		models = mr.Models
	}
	out := make([]ModelInfo, 0, len(models))
	seen := map[string]bool{}
	for _, m := range models {
		id := strings.TrimSpace(m.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, m)
	}
	return out, nil
}

// CompareModels сравнивает списки и находит дрейф (Zen Model Drift Detection).
func CompareModels(configModels, upstreamModels []string) ModelDrift {
	d := ModelDrift{
		ConfigModels:   append([]string{}, configModels...),
		UpstreamModels: append([]string{}, upstreamModels...),
	}
	cfg := map[string]bool{}
	for _, id := range configModels {
		cfg[id] = true
	}
	up := map[string]bool{}
	for _, id := range upstreamModels {
		up[id] = true
		if !cfg[id] {
			d.Added = append(d.Added, id)
		}
	}
	for _, id := range configModels {
		if !up[id] {
			d.Removed = append(d.Removed, id)
		}
	}
	d.Drifted = len(d.Added) > 0 || len(d.Removed) > 0
	return d
}
