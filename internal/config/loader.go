package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"go.yaml.in/yaml/v3"
)

// Load reads, parses, normalizes, and validates a configuration file.
func Load(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("open configuration %q: %w", path, err)
	}
	defer file.Close()

	cfg, err := Parse(file)
	if err != nil {
		return Config{}, fmt.Errorf("load configuration %q: %w", path, err)
	}
	return cfg, nil
}

// Parse decodes one strict YAML document, applies defaults, and validates it.
// Unknown fields and multiple documents are rejected intentionally so
// spelling mistakes cannot silently change deployment behavior.
func Parse(reader io.Reader) (Config, error) {
	if reader == nil {
		return Config{}, &SyntaxError{Err: errors.New("configuration input is nil")}
	}
	data, err := io.ReadAll(io.LimitReader(reader, MaxFileSize+1))
	if err != nil {
		return Config{}, fmt.Errorf("read configuration: %w", err)
	}
	if len(data) > MaxFileSize {
		return Config{}, &SyntaxError{Err: fmt.Errorf("configuration exceeds the %d-byte size limit", MaxFileSize)}
	}

	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)

	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		if errors.Is(err, io.EOF) {
			return Config{}, &SyntaxError{Err: errors.New("configuration file is empty")}
		}
		return Config{}, &SyntaxError{Err: fmt.Errorf("decode YAML: %w", err)}
	}

	var extra any
	if err := decoder.Decode(&extra); err == nil {
		return Config{}, &SyntaxError{Err: errors.New("multiple YAML documents are not supported")}
	} else if !errors.Is(err, io.EOF) {
		return Config{}, &SyntaxError{Err: fmt.Errorf("decode trailing YAML: %w", err)}
	}

	cfg = cfg.WithDefaults()
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
