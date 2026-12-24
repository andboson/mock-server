package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/andboson/mock-server/v2/internal/models"

	"gopkg.in/yaml.v2"
)

const (
	expectationsConfig = "EXPECTATIONS_CONFIG_JSON"
	expectationsFile   = "EXPECTATIONS_FILE"
	proxyTargetEnv     = "PROXY_TARGET"
	corsAllowOriginEnv = "CORS_ALLOW_ORIGIN"
)

var (
	errUnsupportedExtension = errors.New("unsupported extension: use .json, .yaml or .yml")
	errEmptyJSON            = errors.New("empty JSON: expected an array of expectations")
	errTrailingData         = errors.New("unexpected data after the JSON array")
)

type Config struct {
	expectations []models.Expectation
	proxyTarget  string
	corsOrigin   string
}

func NewConfig() (*Config, error) {
	c := &Config{
		expectations: make([]models.Expectation, 0),
	}

	expectationsDataFile := os.Getenv(expectationsFile)
	if expectationsDataFile != "" {
		if err := c.LoadExpectationsFromFile(expectationsDataFile); err != nil {
			return nil, fmt.Errorf("loading %s: %w", expectationsFile, err)
		}
	}

	expectationsData := os.Getenv(expectationsConfig)
	if expectationsData != "" {
		if err := c.ParseExpectations([]byte(expectationsData)); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", expectationsConfig, err)
		}
	}

	c.proxyTarget = os.Getenv(proxyTargetEnv)
	c.corsOrigin = os.Getenv(corsAllowOriginEnv)

	return c, nil
}

// CORSAllowOrigin returns the CORS_ALLOW_ORIGIN value verbatim; empty means the
// server default ("*") applies.
func (c *Config) CORSAllowOrigin() string {
	return c.corsOrigin
}

// ProxyTarget returns the PROXY_TARGET value; empty means record/proxy mode
// is off.
func (c *Config) ProxyTarget() string {
	return c.proxyTarget
}

func (c *Config) Expectations() []models.Expectation {
	return c.expectations
}

// ParseExpectations appends the expectations of a JSON array.
func (ec *Config) ParseExpectations(data []byte) error {
	expectations, err := decodeJSON(data)
	if err != nil {
		return err
	}

	ec.expectations = append(ec.expectations, expectations...)

	return nil
}

// LoadExpectationsFromFile appends the expectations of a JSON or YAML file, chosen by its extension.
func (ec *Config) LoadExpectationsFromFile(fileName string) error {
	data, err := os.ReadFile(fileName)
	if err != nil {
		return fmt.Errorf("reading expectations file: %w", err)
	}

	var expectations []models.Expectation

	switch strings.ToLower(filepath.Ext(fileName)) {
	case ".yaml", ".yml":
		err = yaml.UnmarshalStrict(data, &expectations)
	case ".json":
		expectations, err = decodeJSON(data)
	default:
		err = errUnsupportedExtension
	}
	if err != nil {
		return fmt.Errorf("expectations file %s: %w", fileName, err)
	}

	ec.expectations = append(ec.expectations, expectations...)

	return nil
}

// decodeJSON decodes one JSON array of expectations, rejecting unknown fields and anything after it.
func decodeJSON(data []byte) ([]models.Expectation, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errEmptyJSON
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var expectations []models.Expectation
	if err := dec.Decode(&expectations); err != nil {
		return nil, fmt.Errorf("decoding JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errTrailingData
	}

	return expectations, nil
}
