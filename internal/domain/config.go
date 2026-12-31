package domain

import (
	"sort"
	"strings"
)

var (
	sensitiveTokens   = []string{"PASS", "SECRET", "TOKEN", "KEY", "URI", "WEBHOOK"}
	shellSpecialChars = " \t$`\"';&|#*?()<>\\"
)

// EnvMap holds configuration key-value pairs without touching global process state.
type EnvMap map[string]string

func (e EnvMap) Get(key string) string {
	if e == nil {
		return ""
	}
	return e[key]
}

func (e EnvMap) GetOrDefault(key, def string) string {
	if v, ok := e[key]; ok && v != "" {
		return v
	}
	return def
}

func (e EnvMap) Bool(key string, def bool) bool {
	raw := strings.TrimSpace(e.Get(key))
	if raw == "" {
		return def
	}
	return strings.EqualFold(raw, "true")
}

// MergeEnv returns a new EnvMap merging layers in order (later layers win).
func MergeEnv(layers ...EnvMap) EnvMap {
	out := make(EnvMap)
	for _, layer := range layers {
		for k, v := range layer {
			out[k] = v
		}
	}
	return out
}

func UnquoteEnvValue(value string) string {
	if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
		inner := value[1 : len(value)-1]
		return strings.ReplaceAll(inner, "'\\''", "'")
	}
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		return value[1 : len(value)-1]
	}
	return value
}

func FormatEnvValue(value string) string {
	if strings.ContainsAny(value, shellSpecialChars) {
		escaped := strings.ReplaceAll(value, "'", "'\\''")
		return "'" + escaped + "'"
	}
	return value
}

func IsSensitiveKey(key string) bool {
	upper := strings.ToUpper(key)
	for _, tok := range sensitiveTokens {
		if strings.Contains(upper, tok) {
			return true
		}
	}
	return false
}

func MaskValue(key, value string) string {
	if IsSensitiveKey(key) {
		if value != "" {
			return "***"
		}
		return ""
	}
	return value
}

func FirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// CollectSecrets returns unique non-empty secret values from env sorted longest-first.
func CollectSecrets(env EnvMap) []string {
	seen := make(map[string]bool)
	var out []string
	for k, v := range env {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		if IsSensitiveKey(k) {
			seen[trimmed] = true
			out = append(out, trimmed)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return len(out[i]) > len(out[j])
	})
	return out
}

func RedactSecrets(msg string, secrets []string) string {
	out := msg
	for _, s := range secrets {
		if s != "" {
			out = strings.ReplaceAll(out, s, "***")
		}
	}
	return out
}
