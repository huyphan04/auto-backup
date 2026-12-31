package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var (
	goEnvKeyRe       = regexp.MustCompile(`(?:Get|GetOrDefault|Bool)\("([A-Z_]+)"`)
	templateEnvKeyRe = regexp.MustCompile(`key:\s*'([A-Z_]+)'`)
)

func TestSheetTemplateMatchesGoKeys(t *testing.T) {
	notInSheet := map[string]bool{
		"GSHEET_SYNC_URL":   true,
		"GSHEET_CLIENT_ID":  true,
		"GSHEET_SYNC_TOKEN": true,
		"GSHEET_WORKSHEET":  true,
		"INSTALL_DIR":       true,
		"SERVICE_USER":      true,
		"UNIT_SERVICE":      true,
		"UNIT_TIMER":        true,
		"BACKUP_FILE_NAME":  true, // legacy fallback
	}
	noteOnly := map[string]bool{}

	goKeys, err := scanGoEnvKeys("internal")
	if err != nil {
		t.Fatalf("scan Go keys: %v", err)
	}
	templateKeys, err := scanTemplateKeys(filepath.Join("templates", "Code.gs"))
	if err != nil {
		t.Fatalf("scan template keys: %v", err)
	}

	var missingInTemplate []string
	for k := range goKeys {
		if notInSheet[k] {
			continue
		}
		if !templateKeys[k] {
			missingInTemplate = append(missingInTemplate, k)
		}
	}
	sort.Strings(missingInTemplate)

	var unusedInGo []string
	for k := range templateKeys {
		if noteOnly[k] {
			continue
		}
		if !goKeys[k] {
			unusedInGo = append(unusedInGo, k)
		}
	}
	sort.Strings(unusedInGo)

	if len(missingInTemplate) > 0 {
		t.Errorf("keys read by Go but missing from templates/Code.gs SERVER_TEMPLATE: %v", missingInTemplate)
	}
	if len(unusedInGo) > 0 {
		t.Errorf("keys in templates/Code.gs SERVER_TEMPLATE not read by Go: %v", unusedInGo)
	}
}

func scanGoEnvKeys(root string) (map[string]bool, error) {
	keys := make(map[string]bool)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range goEnvKeyRe.FindAllSubmatch(data, -1) {
			keys[string(m[1])] = true
		}
		return nil
	})
	return keys, err
}

func scanTemplateKeys(path string) (map[string]bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]bool)
	for _, m := range templateEnvKeyRe.FindAllSubmatch(data, -1) {
		keys[string(m[1])] = true
	}
	return keys, nil
}
