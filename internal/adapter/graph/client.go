package graph

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"auto-backup/internal/domain"
	"auto-backup/internal/usecase"
)

const (
	defaultGraphRoot   = "https://graph.microsoft.com/v1.0"
	defaultLoginRoot   = "https://login.microsoftonline.com"
	largeFileThreshold = 4 * 1024 * 1024 // Microsoft Graph simple-upload limit
	chunkSize          = 5 * 1024 * 1024 // multiple of 320 KiB
)

type Client struct {
	graphRoot string
	loginRoot string
}

func NewClient() *Client {
	return &Client{
		graphRoot: defaultGraphRoot,
		loginRoot: defaultLoginRoot,
	}
}

func (c *Client) getAccessToken(env domain.EnvMap) (string, error) {
	tenantID := env.Get("TENANT_ID")
	clientID := env.Get("CLIENT_ID")
	clientSecret := env.Get("CLIENT_SECRET")
	if tenantID == "" || clientID == "" || clientSecret == "" {
		return "", fmt.Errorf("TENANT_ID, CLIENT_ID, and CLIENT_SECRET are required")
	}

	tokenURL := fmt.Sprintf("%s/%s/oauth2/v2.0/token", c.loginRoot, url.PathEscape(tenantID))
	form := url.Values{}
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("scope", "https://graph.microsoft.com/.default")
	form.Set("grant_type", "client_credentials")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.PostForm(tokenURL, form)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("token request HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", err
	}
	if parsed.AccessToken == "" {
		return "", fmt.Errorf("token response missing access_token")
	}
	return parsed.AccessToken, nil
}

func (c *Client) getJSON(reqURL, token string) (map[string]any, error) {
	req, err := http.NewRequest(http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Graph GET %s HTTP %d: %s", reqURL, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func escapeRemotePath(remotePath string) (string, error) {
	trimmed := strings.Trim(strings.TrimSpace(remotePath), "/")
	if trimmed == "" {
		return "", fmt.Errorf("remote path cannot be empty")
	}
	segs := strings.Split(trimmed, "/")
	escaped := make([]string, 0, len(segs))
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("invalid segment %q in remote path %q", seg, remotePath)
		}
		escaped = append(escaped, url.PathEscape(seg))
	}
	return strings.Join(escaped, "/"), nil
}

func (c *Client) uploadSmallFile(token, driveID, remotePath, filePath string) (map[string]any, error) {
	escapedPath, err := escapeRemotePath(remotePath)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}

	putURL := fmt.Sprintf("%s/drives/%s/root:/%s:/content", c.graphRoot, url.PathEscape(driveID), escapedPath)
	req, err := http.NewRequest(http.MethodPut, putURL, f)
	if err != nil {
		return nil, err
	}
	req.ContentLength = info.Size()
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/octet-stream")

	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("small upload HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) uploadLargeFile(token, driveID, remotePath, filePath string) (map[string]any, error) {
	escapedPath, err := escapeRemotePath(remotePath)
	if err != nil {
		return nil, err
	}
	sessionURL := fmt.Sprintf("%s/drives/%s/root:/%s:/createUploadSession", c.graphRoot, url.PathEscape(driveID), escapedPath)
	payload, _ := json.Marshal(map[string]any{
		"item": map[string]string{
			"@microsoft.graph.conflictBehavior": "replace",
		},
	})

	req, err := http.NewRequest(http.MethodPost, sessionURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	sessionBody, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("createUploadSession HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(sessionBody)))
	}

	var session struct {
		UploadURL string `json:"uploadUrl"`
	}
	if err := json.Unmarshal(sessionBody, &session); err != nil || session.UploadURL == "" {
		return nil, fmt.Errorf("createUploadSession response missing uploadUrl")
	}

	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	fileSize := info.Size()

	chunkClient := &http.Client{Timeout: 180 * time.Second}
	buf := make([]byte, chunkSize)
	var result map[string]any
	var start int64

	for start < fileSize {
		n, readErr := io.ReadFull(f, buf)
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			return nil, readErr
		}
		if n == 0 {
			break
		}
		chunk := buf[:n]
		end := start + int64(n) - 1

		putReq, err := http.NewRequest(http.MethodPut, session.UploadURL, bytes.NewReader(chunk))
		if err != nil {
			return nil, err
		}
		putReq.ContentLength = int64(n)
		putReq.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, fileSize))

		putResp, err := chunkClient.Do(putReq)
		if err != nil {
			return nil, err
		}
		putBody, readBodyErr := io.ReadAll(putResp.Body)
		_ = putResp.Body.Close()
		if readBodyErr != nil {
			return nil, readBodyErr
		}
		if putResp.StatusCode < 200 || putResp.StatusCode >= 300 {
			return nil, fmt.Errorf("chunk upload HTTP %d: %s", putResp.StatusCode, strings.TrimSpace(string(putBody)))
		}
		start += int64(n)
		if len(putBody) > 0 {
			var parsed map[string]any
			if err := json.Unmarshal(putBody, &parsed); err == nil {
				result = parsed
			}
		}
	}
	return result, nil
}

func (c *Client) uploadFile(env domain.EnvMap, log usecase.Logger, driveID, remotePath, filePath string, maxRetries int) (map[string]any, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		token, err := c.getAccessToken(env)
		if err == nil {
			var res map[string]any
			if info.Size() > largeFileThreshold {
				res, err = c.uploadLargeFile(token, driveID, remotePath, filePath)
			} else {
				res, err = c.uploadSmallFile(token, driveID, remotePath, filePath)
			}
			if err == nil {
				return res, nil
			}
		}
		lastErr = err
		log.Log("upload", fmt.Sprintf("WARNING: Upload attempt %d/%d failed: %v", attempt, maxRetries, err))
		time.Sleep(time.Duration(5*attempt) * time.Second)
	}
	return nil, lastErr
}

func (c *Client) ResolveSharePointDriveID(env domain.EnvMap, token string) (string, error) {
	hostname := strings.TrimSpace(env.Get("SHAREPOINT_HOSTNAME"))
	sitePath := strings.TrimSpace(env.Get("SHAREPOINT_SITE_PATH"))
	if hostname == "" || sitePath == "" {
		return "", fmt.Errorf("SHAREPOINT_HOSTNAME and SHAREPOINT_SITE_PATH are required when SharePoint upload is enabled")
	}
	if strings.ContainsAny(hostname, "/?# \t\r\n") {
		return "", fmt.Errorf("invalid SHAREPOINT_HOSTNAME %q", hostname)
	}
	escapedSitePath, err := escapeRemotePath(sitePath)
	if err != nil {
		return "", fmt.Errorf("invalid SHAREPOINT_SITE_PATH: %w", err)
	}

	siteURL := fmt.Sprintf("%s/sites/%s:/%s", c.graphRoot, url.PathEscape(hostname), escapedSitePath)
	siteData, err := c.getJSON(siteURL, token)
	if err != nil {
		return "", err
	}
	siteID, _ := siteData["id"].(string)
	if siteID == "" {
		return "", fmt.Errorf("SharePoint site response missing id")
	}

	driveURL := fmt.Sprintf("%s/sites/%s/drive", c.graphRoot, url.PathEscape(siteID))
	driveData, err := c.getJSON(driveURL, token)
	if err != nil {
		return "", err
	}
	driveID, _ := driveData["id"].(string)
	if driveID == "" {
		return "", fmt.Errorf("SharePoint drive response missing id")
	}
	return driveID, nil
}

func (c *Client) ResolveOneDriveDriveID(env domain.EnvMap, token string) (string, error) {
	if explicit := strings.TrimSpace(env.Get("ONEDRIVE_DRIVE_ID")); explicit != "" {
		return explicit, nil
	}
	user := strings.TrimSpace(env.Get("ONEDRIVE_USER"))
	if user == "" {
		return "", fmt.Errorf("ONEDRIVE_USER (email/UPN of the tenant user) is required, or set ONEDRIVE_DRIVE_ID explicitly")
	}

	driveURL := fmt.Sprintf("%s/users/%s/drive", c.graphRoot, url.PathEscape(user))
	driveData, err := c.getJSON(driveURL, token)
	if err != nil {
		return "", err
	}
	driveID, _ := driveData["id"].(string)
	if driveID == "" {
		return "", fmt.Errorf("OneDrive response missing id")
	}
	return driveID, nil
}

type SharePointUploader struct {
	client *Client
}

func NewSharePointUploader(client *Client) *SharePointUploader {
	return &SharePointUploader{client: client}
}

func (u *SharePointUploader) Name() string { return "sharepoint" }

func buildRemotePath(folder, subDir, fileName string) string {
	var parts []string
	for _, p := range []string{folder, subDir} {
		if p = strings.Trim(strings.TrimSpace(p), "/"); p != "" {
			parts = append(parts, p)
		}
	}
	parts = append(parts, fileName)
	return strings.Join(parts, "/")
}

func (u *SharePointUploader) Upload(env domain.EnvMap, filePath, subDir string, log usecase.Logger) (string, error) {
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		log.Log("upload", fmt.Sprintf("ERROR: File not found: %s", absPath))
		return "", err
	}

	remotePath := buildRemotePath(env.Get("SHAREPOINT_FOLDER"), subDir, filepath.Base(absPath))

	token, err := u.client.getAccessToken(env)
	if err != nil {
		log.Log("upload", fmt.Sprintf("ERROR: Upload failed for %s: %v", filepath.Base(absPath), err))
		return "", err
	}
	driveID, err := u.client.ResolveSharePointDriveID(env, token)
	if err != nil {
		log.Log("upload", fmt.Sprintf("ERROR: Upload failed for %s: %v", filepath.Base(absPath), err))
		return "", err
	}
	res, err := u.client.uploadFile(env, log, driveID, remotePath, absPath, 3)
	if err != nil {
		log.Log("upload", fmt.Sprintf("ERROR: Upload failed for %s: %v", filepath.Base(absPath), err))
		return "", err
	}
	log.Log("upload", fmt.Sprintf("INFO: Uploaded %s -> SharePoint %s (%d bytes)", filepath.Base(absPath), remotePath, info.Size()))
	if webURL, ok := res["webUrl"].(string); ok && webURL != "" {
		return webURL, nil
	}
	return "uploaded", nil
}

type OneDriveUploader struct {
	client *Client
}

func NewOneDriveUploader(client *Client) *OneDriveUploader {
	return &OneDriveUploader{client: client}
}

func (u *OneDriveUploader) Name() string { return "onedrive" }

func (u *OneDriveUploader) Upload(env domain.EnvMap, filePath, subDir string, log usecase.Logger) (string, error) {
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		log.Log("upload", fmt.Sprintf("ERROR: File not found: %s", absPath))
		return "", err
	}

	remotePath := buildRemotePath(env.GetOrDefault("ONEDRIVE_FOLDER", "AutoBackup"), subDir, filepath.Base(absPath))

	token, err := u.client.getAccessToken(env)
	if err != nil {
		log.Log("upload", fmt.Sprintf("ERROR: OneDrive upload failed for %s: %v", filepath.Base(absPath), err))
		return "", err
	}
	driveID, err := u.client.ResolveOneDriveDriveID(env, token)
	if err != nil {
		log.Log("upload", fmt.Sprintf("ERROR: OneDrive upload failed for %s: %v", filepath.Base(absPath), err))
		return "", err
	}
	target := domain.FirstNonEmpty(env.Get("ONEDRIVE_USER"), env.Get("ONEDRIVE_DRIVE_ID"))
	log.Log("upload", fmt.Sprintf("INFO: Resolved OneDrive drive %s for user '%s'", driveID, target))

	res, err := u.client.uploadFile(env, log, driveID, remotePath, absPath, 3)
	if err != nil {
		log.Log("upload", fmt.Sprintf("ERROR: OneDrive upload failed for %s: %v", filepath.Base(absPath), err))
		return "", err
	}
	log.Log("upload", fmt.Sprintf("INFO: Uploaded %s -> OneDrive %s (%d bytes)", filepath.Base(absPath), remotePath, info.Size()))
	if webURL, ok := res["webUrl"].(string); ok && webURL != "" {
		return webURL, nil
	}
	return "uploaded", nil
}
