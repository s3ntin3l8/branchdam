package ocr

import (
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v3"
)

// TestDeployConfigMatchesPaddleX guards deploy/ocr/ocr_config.yaml against the
// startup crash it already had once: `paddlex --serve` reads
// config["pipeline_name"], and the OCR pipeline reads config["text_type"], so
// a missing key exits the container before it can answer /health. Nothing else
// in the repo or CI parses this file, so the assertions here are the only
// thing that catches that regression.
func TestDeployConfigMatchesPaddleX(t *testing.T) {
	path := filepath.Join("..", "..", "deploy", "ocr", "ocr_config.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	var cfg struct {
		PipelineName string `yaml:"pipeline_name"`
		TextType     string `yaml:"text_type"`
		SubModules   struct {
			TextDetection struct {
				ModelName string `yaml:"model_name"`
			} `yaml:"TextDetection"`
			TextRecognition struct {
				ModelName string `yaml:"model_name"`
			} `yaml:"TextRecognition"`
		} `yaml:"SubModules"`
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}

	if cfg.PipelineName != "OCR" {
		t.Errorf("pipeline_name = %q, want %q", cfg.PipelineName, "OCR")
	}
	if cfg.TextType == "" {
		t.Error(`text_type is empty; the OCR pipeline reads config["text_type"]`)
	}
	if cfg.SubModules.TextDetection.ModelName == "" {
		t.Error("SubModules.TextDetection.model_name is empty")
	}
	if cfg.SubModules.TextRecognition.ModelName == "" {
		t.Error("SubModules.TextRecognition.model_name is empty")
	}
}
