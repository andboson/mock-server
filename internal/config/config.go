package config

import (
	"encoding/json"
	"fmt"
	"os"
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
			return nil, fmt.Errorf("loading expectations from file: %w", err)
		}
	}

	expectationsData := os.Getenv(expectationsConfig)
	if expectationsData != "" {
		if err := c.ParseExpectations([]byte(expectationsData)); err != nil {
			return nil, fmt.Errorf("parsing expectations from env: %w", err)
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

func (ec *Config) ParseExpectations(data []byte) error {
	var expectations []models.Expectation
	err := json.Unmarshal(data, &expectations)
	if err != nil {
		return fmt.Errorf("unmarshaling expectations: %w", err)
	}

	ec.expectations = append(ec.expectations, expectations...)
	return nil
}

func (ec *Config) LoadExpectationsFromFile(fileName string) error {
	data, err := os.ReadFile(fileName)
	if err != nil {
		return fmt.Errorf("reading expectations file: %w", err)
	}

	var expectations []models.Expectation

	if strings.HasSuffix(fileName, ".yaml") || strings.HasSuffix(fileName, ".yml") {
		if err := yaml.Unmarshal(data, &expectations); err != nil {
			return fmt.Errorf("loading expectations from file: %w", err)
		}
	}

	if strings.HasSuffix(fileName, ".json") {
		if err := json.Unmarshal(data, &expectations); err != nil {
			return fmt.Errorf("loading expectations from file: %w", err)
		}
	}

	ec.expectations = append(ec.expectations, expectations...)
	return nil
}
