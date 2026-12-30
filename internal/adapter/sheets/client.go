package sheets

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	httpClient *http.Client
}

func NewClient() *Client {
	return &Client{
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *Client) ListProjects(url, clientID, token string) ([]string, error) {
	data, err := c.fetch(url, clientID, token, map[string]any{"action": "list"})
	if err != nil {
		return nil, err
	}
	var projects []string
	if rawList, ok := data["projects"].([]any); ok {
		for _, item := range rawList {
			projects = append(projects, fmt.Sprint(item))
		}
	}
	return projects, nil
}

func (c *Client) GetProjectEnv(url, clientID, token, worksheet string) (map[string]any, error) {
	data, err := c.fetch(url, clientID, token, map[string]any{"action": "get", "project": worksheet})
	if err != nil {
		return nil, err
	}
	rawEnv, ok := data["env"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("Apps Script response missing 'env' object")
	}
	return rawEnv, nil
}

func (c *Client) fetch(url, clientID, token string, payload map[string]any) (map[string]any, error) {
	bodyMap := make(map[string]any, len(payload)+2)
	for k, v := range payload {
		bodyMap[k] = v
	}
	bodyMap["client_id"] = clientID
	bodyMap["token"] = token

	bodyBytes, err := json.Marshal(bodyMap)
	if err != nil {
		return nil, err
	}

	resp, err := c.httpClient.Post(url, "application/json", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Apps Script HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}

	var data map[string]any
	if err := json.Unmarshal(respBytes, &data); err != nil {
		return nil, fmt.Errorf("Apps Script response was not valid JSON (check Web App URL and deployment settings): %w", err)
	}
	ok, _ := data["ok"].(bool)
	if !ok {
		errMsg := "Unknown error"
		if s, exists := data["error"].(string); exists && s != "" {
			errMsg = s
		}
		return nil, fmt.Errorf("Google Sheet sync failed: %s", errMsg)
	}
	return data, nil
}
