package local_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/grafana/grafanactl/internal/format"
	"github.com/grafana/grafanactl/internal/resources"
	"github.com/grafana/grafanactl/internal/resources/local"
	"github.com/stretchr/testify/require"
)

func TestFSReader_ReadWithFailures(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "folder.json")
	dashboard := filepath.Join(dir, "dashboard.json")
	badJSON := filepath.Join(dir, "bad.json")
	badFormat := filepath.Join(dir, "unsupported.txt")
	missing := filepath.Join(dir, "missing.json")
	require.NoError(t, os.WriteFile(folder, []byte(`{"apiVersion":"folder.grafana.app/v0alpha1","kind":"Folder","metadata":{"name":"folder"}}`), 0600))
	require.NoError(t, os.WriteFile(dashboard, []byte(`{"apiVersion":"dashboard.grafana.app/v1alpha1","kind":"Dashboard","metadata":{"name":"dashboard"}}`), 0600))
	require.NoError(t, os.WriteFile(badJSON, []byte("{"), 0600))
	require.NoError(t, os.WriteFile(badFormat, []byte("unsupported"), 0600))

	t.Run("success", func(t *testing.T) {
		reader := local.FSReader{Decoders: format.Codecs()}
		dst := resources.NewResources()
		failures, err := reader.ReadWithFailures(t.Context(), dst, nil, []string{folder, dashboard})
		require.NoError(t, err)
		require.Zero(t, failures)
		require.Equal(t, 2, dst.Len())
	})

	t.Run("continue on error", func(t *testing.T) {
		reader := local.FSReader{Decoders: format.Codecs(), MaxConcurrentReads: 4}
		dst := resources.NewResources()
		failures, err := reader.ReadWithFailures(t.Context(), dst, nil, []string{missing, dir})
		require.NoError(t, err)
		require.Equal(t, 3, failures)
		require.Equal(t, 2, dst.Len())
	})

	t.Run("abort", func(t *testing.T) {
		reader := local.FSReader{Decoders: format.Codecs(), StopOnError: true}
		dst := resources.NewResources()
		failures, err := reader.ReadWithFailures(t.Context(), dst, nil, []string{missing, folder})
		require.ErrorIs(t, err, os.ErrNotExist)
		require.Zero(t, failures)
		require.Zero(t, dst.Len())
	})
}
