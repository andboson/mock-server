//go:build unix

package main

import (
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMain lets the test binary stand in for the server, so a real signal hits the real main.
func TestMain(m *testing.M) {
	if os.Getenv("TEST_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestMain_SIGTERMDrainsInFlightRequest(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	cmd := exec.CommandContext(t.Context(), os.Args[0])
	cmd.Env = append(os.Environ(),
		"TEST_RUN_MAIN=1",
		"SERVER_ADDR_HTTP="+addr,
		"EXPECTATIONS_FILE=",
		"HISTORY_LIMIT=",
		`EXPECTATIONS_CONFIG_JSON=[{"method":"GET","path":"/slow","status":200,"mock":"done","delay_ms":2000}]`,
	)
	cmd.Stderr = os.Stderr
	require.NoError(t, cmd.Start())

	get := func(path string) (string, error) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+path, nil)
		if err != nil {
			return "", err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)

		return string(body), err
	}

	require.Eventually(t, func() bool {
		_, err := get("/api/history")
		return err == nil
	}, 5*time.Second, 10*time.Millisecond, "server did not start")

	time.AfterFunc(500*time.Millisecond, func() { _ = cmd.Process.Signal(syscall.SIGTERM) })

	body, err := get("/slow")
	require.NoError(t, err)
	assert.Equal(t, "done", body)
	assert.NoError(t, cmd.Wait())
}
