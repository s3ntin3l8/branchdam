package settings

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/config"
)

func TestLLMFieldsAreEditableAndLive(t *testing.T) {
	want := map[string]bool{
		"llm.enabled": false, "llm.baseUrl": false, "llm.model": false,
		"llm.apiKey": true, "llm.summaries.enabled": false, "llm.summaries.concurrency": false,
	}
	seen := map[string]bool{}
	for _, f := range Fields() {
		if !strings.HasPrefix(f.Key, "llm.") {
			continue
		}
		secret, ok := want[f.Key]
		if !ok {
			t.Errorf("unexpected llm field %s", f.Key)
			continue
		}
		seen[f.Key] = true
		if !f.Editable || f.Apply != ApplyLive || f.Group != "LLM" {
			t.Errorf("%s: editable=%v apply=%v group=%q, want editable, live, LLM", f.Key, f.Editable, f.Apply, f.Group)
		}
		if f.Secret != secret {
			t.Errorf("%s: secret=%v, want %v", f.Key, f.Secret, secret)
		}
	}
	for k := range want {
		if !seen[k] {
			t.Errorf("field %s is not registered", k)
		}
	}
	base, _ := Lookup("llm.baseUrl")
	if !base.EmptyMeansUnset {
		t.Error("llm.baseUrl must treat empty as unset")
	}
	for _, bad := range []string{"ftp://ollama", "ollama:11434", "http://user:pw@ollama:11434", "http://ollama:11434?x=1"} {
		if base.Validate(bad) == nil {
			t.Errorf("llm.baseUrl accepted %q", bad)
		}
	}
	for _, ok := range []string{"", "http://ollama:11434", "https://api.example.com/v1"} {
		if err := base.Validate(ok); err != nil {
			t.Errorf("llm.baseUrl rejected %q: %v", ok, err)
		}
	}
}

func TestLLMSettingsLiveWithEncryptedKey(t *testing.T) {
	ctx := context.Background()
	database := testDB(t)
	base := config.Config{LLM: config.LLM{BaseURL: "http://from-yaml:11434", Model: "yaml-model"}}
	store, err := NewStore(ctx, database, base, testBox(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	// config.yaml values stay the defaults underneath.
	if got := store.Effective().LLM.Model; got != "yaml-model" {
		t.Errorf("model = %q, want the config.yaml default", got)
	}
	if err := store.Apply(ctx, map[string]any{
		"llm.enabled": true, "llm.baseUrl": "http://ollama:11434", "llm.model": "qwen2.5:7b",
		"llm.apiKey": "sk-secret", "llm.summaries.enabled": true,
	}, nil, "tester"); err != nil {
		t.Fatal(err)
	}
	eff := store.Effective().LLM
	if !eff.Enabled || eff.BaseURL != "http://ollama:11434" || eff.Model != "qwen2.5:7b" || eff.APIKey != "sk-secret" || !eff.Summaries.Enabled {
		t.Errorf("effective LLM = %+v", eff)
	}
	rows, err := database.Reader.ListAppSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Key == "llm.apiKey" && (row.IsSecret == 0 || strings.Contains(row.Value, "sk-secret")) {
			t.Errorf("llm.apiKey stored unencrypted: %+v", row)
		}
	}
	// Moving the endpoint without the key is refused; with it, accepted.
	err = store.Apply(ctx, map[string]any{"llm.baseUrl": "https://api.example.com"}, nil, "tester")
	if !errors.Is(err, ErrInvalidInput) {
		t.Errorf("baseUrl change without key: err = %v, want ErrInvalidInput", err)
	}
	if err := store.Apply(ctx, map[string]any{"llm.baseUrl": "https://api.example.com", "llm.apiKey": "sk-new"}, nil, "tester"); err != nil {
		t.Errorf("baseUrl change with key: %v", err)
	}
}

func TestLLMSummaryConcurrencyRange(t *testing.T) {
	f, ok := Lookup("llm.summaries.concurrency")
	if !ok {
		t.Fatal("llm.summaries.concurrency is not registered")
	}
	for _, bad := range []int{-1, 0, 9} {
		if f.Validate(bad) == nil {
			t.Errorf("accepted %d", bad)
		}
	}
	for _, ok := range []int{1, 8} {
		if err := f.Validate(ok); err != nil {
			t.Errorf("rejected %d: %v", ok, err)
		}
	}
	if got := f.Get(&config.Config{}); got != 1 {
		t.Errorf("unset concurrency reads %v, want 1", got)
	}
}
