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
	yamlv3 "gopkg.in/yaml.v3"
)

const (
	expectationsConfig = "EXPECTATIONS_CONFIG_JSON"
	expectationsFile   = "EXPECTATIONS_FILE"
	proxyTargetEnv     = "PROXY_TARGET"
	corsAllowOriginEnv = "CORS_ALLOW_ORIGIN"
	mockFilesDirEnv    = "MOCK_FILES_DIR"
)

var (
	errUnsupportedExtension = errors.New("unsupported extension: use .json, .yaml or .yml")
	errEmptyJSON            = errors.New("empty JSON: expected an array of expectations")
	errTrailingData         = errors.New("unexpected data after the JSON array")
	errNullConfig           = errors.New("the config is null: expected an array of expectations")
	errExtraDocument        = errors.New("unexpected content after the first YAML document")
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

	dir := os.Getenv(mockFilesDirEnv)
	if dir == "" {
		dir = filepath.Dir(expectationsDataFile) // "." when no file is set
	}
	if err := c.loadMockFiles(dir); err != nil {
		return nil, err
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
		if err = checkYAML(data); err == nil {
			err = yaml.Unmarshal(data, &expectations)
		}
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

// loadMockFiles replaces each "@path" mock with the content of that file, which must be inside dir.
func (ec *Config) loadMockFiles(dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolving the mock files folder: %w", err)
	}

	for i := range ec.expectations {
		e := &ec.expectations[i]
		path, ok := strings.CutPrefix(e.MockResponse, "@")
		if !ok {
			continue
		}

		data, err := readInside(dir, path)
		if err != nil {
			return fmt.Errorf("mock file %s must be a readable file inside %s (%s changes the folder): %w", path, dir, mockFilesDirEnv, err)
		}
		e.FileSourceOriginal, e.MockResponse = e.MockResponse, string(data)
	}

	return nil
}

// readInside reads the file at path, refusing one outside dir, also through ".." or a symlink.
func readInside(dir, path string) ([]byte, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolving path: %w", err)
	}
	// Resolve both folders, so one reached through a symlink still compares equal; OpenInRoot checks the file itself.
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, fmt.Errorf("resolving folder: %w", err)
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return nil, fmt.Errorf("resolving path: %w", err)
	}
	rel, err := filepath.Rel(root, filepath.Join(parent, filepath.Base(abs)))
	if err != nil {
		return nil, fmt.Errorf("resolving path: %w", err)
	}

	f, err := os.OpenInRoot(root, rel)
	if err != nil {
		return nil, fmt.Errorf("opening: %w", err)
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("reading: %w", err)
	}

	return data, nil
}

// checkYAML rejects unknown fields, repeated keys, nulls and extra documents. It uses yaml.v3 because the
// strict mode of yaml.v2 also refuses overriding a merged key; values are still read by yaml.v2, as yaml.v3
// reads dates and yes/no differently.
func checkYAML(data []byte) error {
	if err := checkYAMLDocuments(data); err != nil {
		return err
	}

	dec := yamlv3.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	var decoded []*models.Expectation
	if err := dec.Decode(&decoded); err != nil && !errors.Is(err, io.EOF) { // EOF: an empty file holds no expectations
		return fmt.Errorf("decoding YAML: %w", err)
	}
	_, err := models.NonNull(decoded)

	return err
}

// checkYAMLDocuments rejects a null first document and any content after it; empty documents are fine.
func checkYAMLDocuments(data []byte) error {
	dec := yamlv3.NewDecoder(bytes.NewReader(data))

	for first := true; ; first = false {
		var doc yamlv3.Node
		if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("decoding YAML: %w", err)
		}

		root := doc.Content[0]
		isNull := root.ShortTag() == "!!null"

		switch {
		case isNull && root.Value == "": // an empty document, unlike a written null or ~
		case !first:
			return errExtraDocument
		case isNull:
			return errNullConfig
		}
	}
}

// decodeJSON decodes one JSON array of expectations, rejecting unknown fields, nulls and anything after it.
func decodeJSON(data []byte) ([]models.Expectation, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errEmptyJSON
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var decoded []*models.Expectation
	if err := dec.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("decoding JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errTrailingData
	}
	if decoded == nil {
		return nil, errNullConfig
	}

	return models.NonNull(decoded)
}
