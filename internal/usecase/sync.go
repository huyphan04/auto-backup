package usecase

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"

	"auto-backup/internal/domain"
)

type SyncOptions struct {
	Worksheet     string
	URL           string
	ClientID      string
	Token         string
	GenerateToken bool
	EnvFile       string
	CacheFile     string
	List          bool
	DryRun        bool
	Quiet         bool
}

type TokenResult struct {
	ClientID  string
	Token     string
	TokenHash string
}

type SyncResult struct {
	GeneratedToken *TokenResult
	Projects       []string
	Worksheet      string
	OldEnv         domain.EnvMap
	NewEnv         domain.EnvMap
	Diff           domain.EnvDiff
	CacheFile      string
	BackupPath     string
	DryRun         bool
}

type SyncService struct {
	store  EnvStore
	sheets SheetClient
}

func NewSyncService(store EnvStore, sheets SheetClient) *SyncService {
	return &SyncService{
		store:  store,
		sheets: sheets,
	}
}

func GenerateClientToken() (token, tokenHash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	token = hex.EncodeToString(buf)
	sum := sha256.Sum256([]byte(token))
	tokenHash = "sha256:" + hex.EncodeToString(sum[:])
	return token, tokenHash, nil
}

func (s *SyncService) Sync(opts SyncOptions) (*SyncResult, error) {
	if opts.GenerateToken {
		token, tokenHash, err := GenerateClientToken()
		if err != nil {
			return nil, err
		}
		clientID := strings.TrimSpace(opts.ClientID)
		if clientID == "" {
			clientID = "<your-client-id>"
		}
		return &SyncResult{
			GeneratedToken: &TokenResult{
				ClientID:  clientID,
				Token:     token,
				TokenHash: tokenHash,
			},
		}, nil
	}

	envFile, _ := filepath.Abs(opts.EnvFile)
	cacheFile := opts.CacheFile
	if cacheFile == "" {
		cacheFile = filepath.Join(filepath.Dir(envFile), ".env.cache")
	}
	cacheFile, _ = filepath.Abs(cacheFile)

	bootstrap, err := s.store.Read(envFile)
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", envFile, err)
	}
	existingCache, err := s.store.Read(cacheFile)
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", cacheFile, err)
	}

	procEnv := s.store.ProcessEnv()
	url := domain.FirstNonEmpty(opts.URL, procEnv.Get("GSHEET_SYNC_URL"), bootstrap.Get("GSHEET_SYNC_URL"))
	clientID := domain.FirstNonEmpty(opts.ClientID, procEnv.Get("GSHEET_CLIENT_ID"), bootstrap.Get("GSHEET_CLIENT_ID"))
	token := domain.FirstNonEmpty(opts.Token, procEnv.Get("GSHEET_SYNC_TOKEN"), bootstrap.Get("GSHEET_SYNC_TOKEN"))

	if url == "" {
		return nil, fmt.Errorf("GSHEET_SYNC_URL is required (pass --url or set in .env)")
	}
	if clientID == "" {
		return nil, fmt.Errorf("GSHEET_CLIENT_ID is required (pass --client-id or set in .env)")
	}
	if token == "" {
		return nil, fmt.Errorf("GSHEET_SYNC_TOKEN is required (pass --token or set in .env)")
	}

	if opts.List {
		projects, err := s.sheets.ListProjects(url, clientID, token)
		if err != nil {
			return nil, err
		}
		return &SyncResult{Projects: projects}, nil
	}

	worksheet := domain.FirstNonEmpty(opts.Worksheet, procEnv.Get("GSHEET_WORKSHEET"), bootstrap.Get("GSHEET_WORKSHEET"))
	if worksheet == "" {
		return nil, fmt.Errorf("worksheet name is required (pass --worksheet <name> or set GSHEET_WORKSHEET in .env)")
	}

	rawEnv, err := s.sheets.GetProjectEnv(url, clientID, token, worksheet)
	if err != nil {
		return nil, err
	}

	validated, err := domain.ValidateEnvEntries(rawEnv)
	if err != nil {
		return nil, err
	}
	if validated["BACKUP_PROJECT_NAME"] == "" {
		validated["BACKUP_PROJECT_NAME"] = worksheet
	}

	diff := domain.ComputeDiff(existingCache, validated)
	res := &SyncResult{
		Worksheet: worksheet,
		OldEnv:    existingCache,
		NewEnv:    validated,
		Diff:      diff,
		CacheFile: cacheFile,
		DryRun:    opts.DryRun,
	}

	if opts.DryRun {
		return res, nil
	}

	content := domain.RenderEnvContent(worksheet, validated)
	backupPath, err := s.store.WriteAtomic(cacheFile, []byte(content), 0o600, true)
	if err != nil {
		return nil, err
	}
	res.BackupPath = backupPath
	return res, nil
}
