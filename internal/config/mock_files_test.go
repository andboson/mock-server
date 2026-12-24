package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// mockTree creates mocks/{ok.txt,at.txt,...} and, next to mocks, secret.txt. It returns both folders and clears MOCK_FILES_DIR.
func mockTree(t *testing.T) (root, mocks string) {
	t.Helper()

	t.Setenv(mockFilesDirEnv, "")
	root = t.TempDir()
	mocks = filepath.Join(root, "mocks")
	require.NoError(t, os.MkdirAll(filepath.Join(mocks, "sub"), 0o700))
	for path, content := range map[string]string{
		filepath.Join(root, "secret.txt"):       "TOP-SECRET",
		filepath.Join(mocks, "ok.txt"):          "fine",
		filepath.Join(mocks, "at.txt"):          "@" + filepath.Join(root, "secret.txt"),
		filepath.Join(mocks, "sub", "deep.txt"): "deep",
	} {
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	require.NoError(t, os.Symlink("../secret.txt", filepath.Join(mocks, "out.txt")))
	require.NoError(t, os.Symlink("..", filepath.Join(mocks, "outdir")))
	require.NoError(t, os.Symlink("ok.txt", filepath.Join(mocks, "in.txt")))

	return root, mocks
}

// loadMock starts the config with one expectation from a file in folder, or from the variable when folder is empty.
func loadMock(t *testing.T, folder, mock string) (*Config, error) {
	t.Helper()

	data, err := json.Marshal([]map[string]string{{"path": "/x", "mock": mock}})
	require.NoError(t, err)

	t.Setenv(expectationsFile, "")
	t.Setenv(expectationsConfig, "")
	if folder == "" {
		t.Setenv(expectationsConfig, string(data))
	} else {
		file := filepath.Join(folder, "e.json")
		require.NoError(t, os.WriteFile(file, data, 0o600))
		t.Setenv(expectationsFile, file)
	}

	return NewConfig()
}

func Test_NewConfig_mockFileOutsideFolderStopsStartup(t *testing.T) {
	root, mocks := mockTree(t)
	t.Chdir(root)

	for name, path := range map[string]string{
		"absolute":            filepath.Join(root, "secret.txt"),
		"relative":            "secret.txt",
		"dot dot":             "mocks/../secret.txt",
		"dot dot, absolute":   mocks + "/../secret.txt",
		"symlink":             "mocks/out.txt",
		"through a directory": "mocks/outdir/secret.txt",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadMock(t, mocks, "@"+path)

			require.ErrorContains(t, err, path)
			require.ErrorContains(t, err, mocks)
			require.NotContains(t, err.Error(), "TOP-SECRET")
		})
	}
}

func Test_NewConfig_mockFileInsideFolderLoads(t *testing.T) {
	root, mocks := mockTree(t)
	t.Chdir(root)

	for path, want := range map[string]string{
		filepath.Join(mocks, "ok.txt"): "fine",
		"mocks/ok.txt":                 "fine",
		"./mocks/sub/deep.txt":         "deep",
		"mocks/in.txt":                 "fine",
		"mocks/at.txt":                 "@" + filepath.Join(root, "secret.txt"), // the text of a file is never a path
	} {
		t.Run(path, func(t *testing.T) {
			c, err := loadMock(t, mocks, "@"+path)

			require.NoError(t, err)
			require.Equal(t, want, c.Expectations()[0].MockResponse)
			require.Equal(t, "@"+path, c.Expectations()[0].FileSourceOriginal)
		})
	}
}

func Test_NewConfig_mockFilesDir(t *testing.T) {
	root, mocks := mockTree(t)
	t.Chdir(root)

	t.Run("replaces the folder of the expectations file", func(t *testing.T) {
		t.Setenv(mockFilesDirEnv, "mocks")
		c, err := loadMock(t, root, "@mocks/ok.txt")
		require.NoError(t, err)
		require.Equal(t, "fine", c.Expectations()[0].MockResponse)

		_, err = loadMock(t, root, "@secret.txt")
		require.ErrorContains(t, err, "secret.txt")
	})

	t.Run("widens it", func(t *testing.T) {
		t.Setenv(mockFilesDirEnv, root)
		c, err := loadMock(t, mocks, "@secret.txt")
		require.NoError(t, err)
		require.Equal(t, "TOP-SECRET", c.Expectations()[0].MockResponse)
	})

	t.Run("the variable alone uses the working directory", func(t *testing.T) {
		c, err := loadMock(t, "", "@mocks/ok.txt")
		require.NoError(t, err)
		require.Equal(t, "fine", c.Expectations()[0].MockResponse)

		t.Chdir(mocks)
		_, err = loadMock(t, "", "@../secret.txt")
		require.ErrorContains(t, err, "../secret.txt")
	})
}

func Test_NewConfig_folderReachedThroughSymlink(t *testing.T) {
	root, mocks := mockTree(t)
	link := filepath.Join(root, "link")
	require.NoError(t, os.Symlink("mocks", link))

	for _, tt := range []struct{ folder, path string }{{link, mocks}, {mocks, link}, {link, link}} {
		c, err := loadMock(t, tt.folder, "@"+filepath.Join(tt.path, "ok.txt"))
		require.NoError(t, err)
		require.Equal(t, "fine", c.Expectations()[0].MockResponse)

		_, err = loadMock(t, tt.folder, "@"+filepath.Join(tt.path, "out.txt"))
		require.Error(t, err)
	}
}

func Test_NewConfig_unreadableMockFileStopsStartup(t *testing.T) {
	_, mocks := mockTree(t)

	for _, path := range []string{filepath.Join(mocks, "missing.txt"), filepath.Join(mocks, "sub")} {
		_, err := loadMock(t, mocks, "@"+path)
		require.ErrorContains(t, err, path)
	}
}

func Test_NewConfig_sampleConfigs(t *testing.T) {
	t.Chdir("../..") // the README starts the server from the repo root
	t.Setenv(mockFilesDirEnv, "")
	t.Setenv(expectationsConfig, "")
	t.Setenv(expectationsFile, "./internal/testdata/expectations.json")

	c, err := NewConfig()
	require.NoError(t, err)
	require.Len(t, c.Expectations(), 6)

	// expectations.yaml names /app/data, where docker-compose.yaml mounts the folder.
	sample, err := os.ReadFile("internal/testdata/expectations.yaml")
	require.NoError(t, err)
	response, err := os.ReadFile("internal/testdata/test_response.json")
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "test_response.json"), response, 0o600))
	file := filepath.Join(dir, "expectations.yaml")
	require.NoError(t, os.WriteFile(file, bytes.ReplaceAll(sample, []byte("/app/data"), []byte(dir)), 0o600))
	t.Setenv(expectationsFile, file)

	c, err = NewConfig()
	require.NoError(t, err)
	require.Len(t, c.Expectations(), 6)
}
