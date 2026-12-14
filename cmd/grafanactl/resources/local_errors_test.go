package resources_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/grafana/grafanactl/cmd/grafanactl/resources"
	"github.com/stretchr/testify/require"
)

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestResourceCommandsLocalErrors(t *testing.T) {
	// A custom URL scheme keeps bootdata discovery offline and routes resource
	// requests through the fake client-go transport below.
	t.Setenv("GRAFANA_SERVER", "fixture://grafana")
	t.Setenv("GRAFANA_ORG_ID", "1")
	t.Setenv("GRAFANA_STACK_ID", "0")
	t.Setenv("GRAFANA_TOKEN", "")
	t.Setenv("GRAFANA_USER", "")
	t.Setenv("GRAFANA_PASSWORD", "")

	const dashboard = `{"apiVersion":"dashboard.grafana.app/v1alpha1","kind":"Dashboard","metadata":{"name":"writable"},"spec":{"title":"Fixture"}}`
	const blocked = `{"apiVersion":"dashboard.grafana.app/v1alpha1","kind":"Dashboard","metadata":{"name":"blocked"},"spec":{"title":"Fixture"}}`

	var created atomic.Int64
	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	http.DefaultTransport = fixtureTransport(func(req *http.Request) (*http.Response, error) {
		status := http.StatusOK
		var body string
		switch {
		case req.URL.Scheme != "fixture":
			return nil, fmt.Errorf("unexpected scheme: %s", req.URL.Scheme)
		case req.URL.Path == "/api":
			body = `{"kind":"APIVersions","apiVersion":"v1","versions":[]}`
		case req.URL.Path == "/apis":
			body = `{"kind":"APIGroupList","apiVersion":"v1","groups":[{"name":"dashboard.grafana.app","versions":[{"groupVersion":"dashboard.grafana.app/v1alpha1","version":"v1alpha1"}],"preferredVersion":{"groupVersion":"dashboard.grafana.app/v1alpha1","version":"v1alpha1"}}]}`
		case req.URL.Path == "/apis/dashboard.grafana.app/v1alpha1":
			body = `{"kind":"APIResourceList","apiVersion":"v1","groupVersion":"dashboard.grafana.app/v1alpha1","resources":[{"name":"dashboards","kind":"Dashboard","namespaced":true,"verbs":["get","list","create","update"]}]}`
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/dashboards/writable"):
			status = http.StatusNotFound
			body = `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`
		case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/dashboards"):
			if req.URL.Query().Get("dryRun") != "All" {
				return nil, fmt.Errorf("expected dry run, got %s", req.URL)
			}
			created.Add(1)
			status = http.StatusCreated
			body = dashboard
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/dashboards"):
			body = `{"kind":"DashboardList","apiVersion":"dashboard.grafana.app/v1alpha1","items":[` + dashboard + "," + blocked + "]}"
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})

	fixtures := t.TempDir()
	config := filepath.Join(fixtures, "config.yaml")
	require.NoError(t, os.WriteFile(config, []byte("current-context: test\ncontexts:\n  test:\n    grafana:\n      server: fixture://grafana\n      org-id: 1\n"), 0600))
	valid := filepath.Join(fixtures, "resource.json")
	missing := filepath.Join(fixtures, "missing.json")
	require.NoError(t, os.WriteFile(valid, []byte(dashboard), 0600))

	run := func(t *testing.T, args ...string) (string, error) {
		t.Helper()
		cmd := resources.Command()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		out := &bytes.Buffer{}
		cmd.SetOut(out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(append([]string{"--config", config}, args...))
		err := cmd.ExecuteContext(t.Context())
		return out.String(), err
	}

	t.Run("push", func(t *testing.T) {
		for _, mode := range []string{"fail", "ignore"} {
			t.Run(mode, func(t *testing.T) {
				before := created.Load()
				out, err := run(t, "push", "--on-error", mode, "--dry-run", "--path", missing, "--path", valid)
				if mode == "fail" {
					require.EqualError(t, err, "push encountered 1 local error(s) and 0 remote error(s)")
				} else {
					require.NoError(t, err)
				}
				require.Equal(t, before+1, created.Load(), "the valid file was pushed")
				require.Contains(t, out, "⚠")
				require.Contains(t, out, "1 resources pushed, 1 errors")
			})
		}

		out, err := run(t, "push", "--dry-run", "--path", valid)
		require.NoError(t, err)
		require.Contains(t, out, "✔")
		require.Contains(t, out, "1 resources pushed, 0 errors")
	})

	t.Run("validate", func(t *testing.T) {
		for _, outputFormat := range []string{"json", "text"} {
			t.Run(outputFormat, func(t *testing.T) {
				before := created.Load()
				out, err := run(t, "validate", "--path", missing, "--path", valid, "-o", outputFormat)
				require.EqualError(t, err, "validate encountered 1 local error(s) and 0 remote error(s)")
				require.Equal(t, before+1, created.Load(), "the valid file was validated")
				if outputFormat == "json" {
					require.JSONEq(t, `{"failures":[]}`, out)
				} else {
					require.Empty(t, out)
				}
			})
		}
	})

	t.Run("pull", func(t *testing.T) {
		outDir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(outDir, "Dashboard", "blocked.json"), 0700))

		out, err := run(t, "pull", "--path", outDir, "-o", "json")
		require.EqualError(t, err, "pull encountered 1 local error(s) and 0 remote error(s)")
		require.FileExists(t, filepath.Join(outDir, "Dashboard", "writable.json"))
		require.Contains(t, out, "⚠")
		require.Contains(t, out, "1 resources pulled, 1 errors")

		out, err = run(t, "pull", "--path", t.TempDir(), "-o", "json")
		require.NoError(t, err)
		require.Contains(t, out, "✔")
		require.Contains(t, out, "2 resources pulled, 0 errors")
	})
}
