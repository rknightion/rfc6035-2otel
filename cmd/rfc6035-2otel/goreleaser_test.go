package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"go.yaml.in/yaml/v4"
)

type goreleaserConfig struct {
	Checksum struct {
		NameTemplate string `yaml:"name_template"`
	} `yaml:"checksum"`
	Signs []struct {
		Cmd       string   `yaml:"cmd"`
		Signature string   `yaml:"signature"`
		Args      []string `yaml:"args"`
		Artifacts string   `yaml:"artifacts"`
		Output    bool     `yaml:"output"`
	} `yaml:"signs"`
}

func TestGoReleaserSignsChecksumManifestOnly(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", ".goreleaser.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	var cfg goreleaserConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}

	if cfg.Checksum.NameTemplate == "" {
		t.Fatal("checksum.name_template must be set")
	}
	if len(cfg.Signs) != 1 {
		t.Fatalf("len(signs) = %d, want 1 (checksum manifest only)", len(cfg.Signs))
	}

	sign := cfg.Signs[0]
	if sign.Cmd != "cosign" {
		t.Errorf("signs[0].cmd = %q, want %q", sign.Cmd, "cosign")
	}
	if sign.Signature != "${artifact}.sigstore.json" {
		t.Errorf("signs[0].signature = %q, want %q", sign.Signature, "${artifact}.sigstore.json")
	}
	wantArgs := []string{"sign-blob", "--bundle=${signature}", "${artifact}", "--yes"}
	if !slices.Equal(sign.Args, wantArgs) {
		t.Errorf("signs[0].args = %v, want %v", sign.Args, wantArgs)
	}
	if sign.Artifacts != "checksum" {
		t.Errorf("signs[0].artifacts = %q, want %q", sign.Artifacts, "checksum")
	}
	if !sign.Output {
		t.Error("signs[0].output = false, want true")
	}
}
