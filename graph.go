package main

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
)

const (
	graphRoot          = "https://graph.microsoft.com/v1.0"
	largeFileThreshold = 4 * 1024 * 1024 // Microsoft Graph simple-upload limit
	chunkSize          = 5 * 1024 * 1024 // multiple of 320 KiB
)

func getAccessToken() (string, error) {
	tenantID := os.Getenv("TENANT_ID")
	clientID := os.Getenv("CLIENT_ID")
	clientSecret := os.Getenv("CLIENT_SECRET")
	if tenantID == "" || clientID == "" || clientSecret == "" {
		return "", fmt.Errorf("TENANT_ID, CLIENT_ID, and CLIENT_SECRET are required")
	}

	tokenURL := fmt.Sprintf("https://login.microsoftonline.com/%s/oauth2/v2.0/token", tenantID)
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

func graphGetJSON(reqURL, token string) (map[string]any, error) {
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

func uploadSmallFile(token, driveID, remotePath, filePath string) (map[string]any, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}

	putURL := fmt.Sprintf("%s/drives/%s/root:/%s:/content", graphRoot, driveID, remotePath)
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

func uploadLargeFile(token, driveID, remotePath, filePath string) (map[string]any, error) {
	sessionURL := fmt.Sprintf("%s/drives/%s/root:/%s:/createUploadSession", graphRoot, driveID, remotePath)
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

func uploadFile(logPath, driveID, remotePath, filePath string, maxRetries int) (map[string]any, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		token, err := getAccessToken()
		if err == nil {
			var res map[string]any
			if info.Size() > largeFileThreshold {
				res, err = uploadLargeFile(token, driveID, remotePath, filePath)
			} else {
				res, err = uploadSmallFile(token, driveID, remotePath, filePath)
			}
			if err == nil {
				return res, nil
			}
		}
		lastErr = err
		appendLog(logPath, "upload", fmt.Sprintf("WARNING: Upload attempt %d/%d failed: %v", attempt, maxRetries, err))
		time.Sleep(time.Duration(5*attempt) * time.Second)
	}
	return nil, lastErr
}

func resolveSharePointDriveID(token string) (string, error) {
	hostname := envOrDefault("SHAREPOINT_HOSTNAME", "havasgroupvncom.sharepoint.com")
	sitePath := envOrDefault("SHAREPOINT_SITE_PATH", "/sites/BACKUP_PRD")

	siteURL := fmt.Sprintf("%s/sites/%s:%s", graphRoot, hostname, sitePath)
	siteData, err := graphGetJSON(siteURL, token)
	if err != nil {
		return "", err
	}
	siteID, _ := siteData["id"].(string)
	if siteID == "" {
		return "", fmt.Errorf("SharePoint site response missing id")
	}

	driveURL := fmt.Sprintf("%s/sites/%s/drive", graphRoot, siteID)
	driveData, err := graphGetJSON(driveURL, token)
	if err != nil {
		return "", err
	}
	driveID, _ := driveData["id"].(string)
	if driveID == "" {
		return "", fmt.Errorf("SharePoint drive response missing id")
	}
	return driveID, nil
}

func resolveOneDriveDriveID(token string) (string, error) {
	if explicit := strings.TrimSpace(os.Getenv("ONEDRIVE_DRIVE_ID")); explicit != "" {
		return explicit, nil
	}
	user := strings.TrimSpace(os.Getenv("ONEDRIVE_USER"))
	if user == "" {
		return "", fmt.Errorf("ONEDRIVE_USER (email/UPN of the tenant user) is required, or set ONEDRIVE_DRIVE_ID explicitly")
	}

	driveURL := fmt.Sprintf("%s/users/%s/drive", graphRoot, user)
	driveData, err := graphGetJSON(driveURL, token)
	if err != nil {
		return "", err
	}
	driveID, _ := driveData["id"].(string)
	if driveID == "" {
		return "", fmt.Errorf("OneDrive response missing id")
	}
	return driveID, nil
}

func uploadSharePoint(logPath, filePath string) (string, error) {
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		appendLog(logPath, "upload", fmt.Sprintf("ERROR: File not found: %s", absPath))
		return "", err
	}

	folder := strings.Trim(envOrDefault("SHAREPOINT_FOLDER", "HDBANK/PRD"), "/")
	remotePath := filepath.Base(absPath)
	if folder != "" {
		remotePath = folder + "/" + remotePath
	}

	token, err := getAccessToken()
	if err != nil {
		appendLog(logPath, "upload", fmt.Sprintf("ERROR: Upload failed for %s: %v", filepath.Base(absPath), err))
		return "", err
	}
	driveID, err := resolveSharePointDriveID(token)
	if err != nil {
		appendLog(logPath, "upload", fmt.Sprintf("ERROR: Upload failed for %s: %v", filepath.Base(absPath), err))
		return "", err
	}
	res, err := uploadFile(logPath, driveID, remotePath, absPath, 3)
	if err != nil {
		appendLog(logPath, "upload", fmt.Sprintf("ERROR: Upload failed for %s: %v", filepath.Base(absPath), err))
		return "", err
	}
	appendLog(logPath, "upload", fmt.Sprintf("INFO: Uploaded %s -> SharePoint %s (%d bytes)", filepath.Base(absPath), remotePath, info.Size()))
	if webURL, ok := res["webUrl"].(string); ok && webURL != "" {
		return webURL, nil
	}
	return "uploaded", nil
}

func uploadOneDrive(logPath, filePath string) (string, error) {
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		appendLog(logPath, "upload", fmt.Sprintf("ERROR: File not found: %s", absPath))
		return "", err
	}

	folder := strings.Trim(envOrDefault("ONEDRIVE_FOLDER", "AutoBackup"), "/")
	remotePath := filepath.Base(absPath)
	if folder != "" {
		remotePath = folder + "/" + remotePath
	}

	token, err := getAccessToken()
	if err != nil {
		appendLog(logPath, "upload", fmt.Sprintf("ERROR: OneDrive upload failed for %s: %v", filepath.Base(absPath), err))
		return "", err
	}
	driveID, err := resolveOneDriveDriveID(token)
	if err != nil {
		appendLog(logPath, "upload", fmt.Sprintf("ERROR: OneDrive upload failed for %s: %v", filepath.Base(absPath), err))
		return "", err
	}
	target := firstNonEmpty(os.Getenv("ONEDRIVE_USER"), os.Getenv("ONEDRIVE_DRIVE_ID"))
	appendLog(logPath, "upload", fmt.Sprintf("INFO: Resolved OneDrive drive %s for user '%s'", driveID, target))

	res, err := uploadFile(logPath, driveID, remotePath, absPath, 3)
	if err != nil {
		appendLog(logPath, "upload", fmt.Sprintf("ERROR: OneDrive upload failed for %s: %v", filepath.Base(absPath), err))
		return "", err
	}
	appendLog(logPath, "upload", fmt.Sprintf("INFO: Uploaded %s -> OneDrive %s (%d bytes)", filepath.Base(absPath), remotePath, info.Size()))
	if webURL, ok := res["webUrl"].(string); ok && webURL != "" {
		return webURL, nil
	}
	return "uploaded", nil
}

func cmdUploadSharePoint(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: auto-backup upload-sharepoint <path-to-file>")
	}
	loadEnvDefaults(defaultCachePath())
	loadEnvDefaults(defaultEnvPath())
	logPath, _ := resolveLogFile()
	webURL, err := uploadSharePoint(logPath, args[0])
	if err != nil {
		return err
	}
	fmt.Println(webURL)
	return nil
}

func cmdUploadOneDrive(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: auto-backup upload-onedrive <path-to-file>")
	}
	loadEnvDefaults(defaultCachePath())
	loadEnvDefaults(defaultEnvPath())
	logPath, _ := resolveLogFile()
	webURL, err := uploadOneDrive(logPath, args[0])
	if err != nil {
		return err
	}
	fmt.Println(webURL)
	return nil
}
