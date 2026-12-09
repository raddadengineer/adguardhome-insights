package home

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/AdguardTeam/golibs/osutil/executil"
	"github.com/AdguardTeam/golibs/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseBuildVersionAndCompareSemver(t *testing.T) {
	up, ins, ok := parseBuildVersion("v1.0.0+insights.0.3.2.d9d5f9d")
	assert.True(t, ok)
	assert.Equal(t, "v1.0.0", up)
	assert.Equal(t, "v0.3.2", ins)

	up, ins, ok = parseBuildVersion("v1.0.0+insights.0.4.0-rc1.abc123")
	assert.True(t, ok)
	assert.Equal(t, "v1.0.0", up)
	assert.Equal(t, "v0.4.0-rc1", ins)

	up, ins, ok = parseBuildVersion("v1.0.0")
	assert.False(t, ok)
	assert.Equal(t, "v1.0.0", up)
	assert.Equal(t, "", ins)

	assert.Greater(t, compareSemver("v1.0.1", "v1.0.0"), 0)
	assert.Greater(t, compareSemver("v0.4.0", "v0.3.2"), 0)
	assert.Greater(t, compareSemver("v0.4.0", "v0.4.0-rc1"), 0)
	assert.Equal(t, 0, compareSemver("v1.0.0", "1.0.0"))
}

func makeMockTarGz(t *testing.T, scriptBody string) (archive []byte, shaHex string) {
	t.Helper()

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	hdr := &tar.Header{
		Name: "AdGuardHome/AdGuardHome",
		Mode: 0o755,
		Size: int64(len(scriptBody)),
	}
	require.NoError(t, tw.WriteHeader(hdr))
	_, err := tw.Write([]byte(scriptBody))
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())

	archive = buf.Bytes()
	sum := sha256.Sum256(archive)

	return archive, hex.EncodeToString(sum[:])
}

func TestInsightsUpdater_CheckScenarios(t *testing.T) {
	workDir := t.TempDir()
	execPath := filepath.Join(workDir, "AdGuardHome")
	require.NoError(t, os.WriteFile(execPath, []byte("current"), 0o755))

	upstreamStatus := http.StatusOK
	upstreamPayload := map[string]string{}
	insightsStatus := http.StatusOK
	insightsPayload := map[string]string{}

	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(upstreamStatus)
		_ = json.NewEncoder(w).Encode(upstreamPayload)
	}))
	defer upSrv.Close()

	insSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(insightsStatus)
		_ = json.NewEncoder(w).Encode(insightsPayload)
	}))
	defer insSrv.Close()

	newU := func(curVer string) *insightsUpdater {
		return newInsightsUpdater(insightsUpdaterConfig{
			client:         upSrv.Client(),
			logger:         slog.Default(),
			cmdCons:        executil.SystemCommandConstructor{},
			currentVersion: curVer,
			goos:           runtime.GOOS,
			goarch:         runtime.GOARCH,
			workDir:        workDir,
			execPath:       execPath,
			upstreamURL:    upSrv.URL,
			insightsURL:    insSrv.URL,
			inContainer:    func() bool { return false },
		})
	}

	dlKey := "download_" + platformAssetKey(runtime.GOOS, runtime.GOARCH, "", "")
	insDlKey := fmt.Sprintf("download_%s_%s", runtime.GOOS, runtime.GOARCH)
	insSHAKey := fmt.Sprintf("sha256_%s_%s", runtime.GOOS, runtime.GOARCH)
	validSHA := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	t.Run("up_to_date", func(t *testing.T) {
		upstreamPayload = map[string]string{
			"version":          "v1.0.0",
			"announcement_url": "https://example.test/up/v1.0.0",
			dlKey:              upSrv.URL + "/up.tar.gz",
		}
		insightsPayload = map[string]string{
			"version":          "v1.0.0+insights.0.4.0.deadbee",
			"insights_version": "v0.4.0",
			"upstream_version": "v1.0.0",
			"announcement_url": "https://example.test/ins/v0.4.0",
			insDlKey:           insSrv.URL + "/ins.tar.gz",
			insSHAKey:          validSHA,
		}

		vi, info, err := newU("v1.0.0+insights.0.4.0.deadbee").Check(testutil.ContextWithTimeout(t, 5*time.Second), true)
		require.NoError(t, err)
		assert.False(t, info.UpstreamUpdateAvailable)
		assert.False(t, info.InsightsUpdateAvailable)
		assert.True(t, info.InsightsIncludesLatestUpstr)
		assert.False(t, vi.CanAutoUpdate == 1)
		assert.Equal(t, "v1.0.0+insights.0.4.0.deadbee", vi.NewVersion)
	})

	t.Run("insights_only_update", func(t *testing.T) {
		vi, info, err := newU("v1.0.0+insights.0.3.2.cafe123").Check(testutil.ContextWithTimeout(t, 5*time.Second), true)
		require.NoError(t, err)
		assert.False(t, info.UpstreamUpdateAvailable)
		assert.True(t, info.InsightsUpdateAvailable)
		assert.True(t, info.CanAutoUpdateInsights)
		assert.True(t, info.InsightsIncludesLatestUpstr)
		assert.Equal(t, "v1.0.0+insights.0.4.0.deadbee", vi.NewVersion)
	})

	t.Run("upstream_and_insights_both_updated", func(t *testing.T) {
		upstreamPayload = map[string]string{
			"version":          "v1.0.1",
			"announcement_url": "https://example.test/up/v1.0.1",
			dlKey:              upSrv.URL + "/up.tar.gz",
		}
		insightsPayload = map[string]string{
			"version":          "v1.0.1+insights.0.5.0.f00ba12",
			"insights_version": "v0.5.0",
			"upstream_version": "v1.0.1",
			"announcement_url": "https://example.test/ins/v0.5.0",
			insDlKey:           insSrv.URL + "/ins.tar.gz",
			insSHAKey:          validSHA,
		}

		_, info, err := newU("v1.0.0+insights.0.3.2.cafe123").Check(testutil.ContextWithTimeout(t, 5*time.Second), true)
		require.NoError(t, err)
		assert.True(t, info.UpstreamUpdateAvailable)
		assert.True(t, info.InsightsUpdateAvailable)
		assert.True(t, info.InsightsIncludesLatestUpstr)
		assert.True(t, info.CanAutoUpdateInsights)
	})

	t.Run("upstream_ahead_of_insights", func(t *testing.T) {
		upstreamPayload = map[string]string{
			"version":          "v1.0.2",
			"announcement_url": "https://example.test/up/v1.0.2",
			dlKey:              upSrv.URL + "/up.tar.gz",
		}
		insightsPayload = map[string]string{
			"version":          "v1.0.0+insights.0.4.0.deadbee",
			"insights_version": "v0.4.0",
			"upstream_version": "v1.0.0",
			"announcement_url": "https://example.test/ins/v0.4.0",
			insDlKey:           insSrv.URL + "/ins.tar.gz",
			insSHAKey:          validSHA,
		}

		_, info, err := newU("v1.0.0+insights.0.4.0.deadbee").Check(testutil.ContextWithTimeout(t, 5*time.Second), true)
		require.NoError(t, err)
		assert.True(t, info.UpstreamUpdateAvailable)
		assert.False(t, info.InsightsUpdateAvailable)
		assert.False(t, info.InsightsIncludesLatestUpstr)
		assert.True(t, info.CanAutoUpdateUpstream)
	})

	t.Run("partial_failure_resilience", func(t *testing.T) {
		upstreamStatus = http.StatusInternalServerError
		defer func() { upstreamStatus = http.StatusOK }()

		_, info, err := newU("v1.0.0+insights.0.3.2.cafe123").Check(testutil.ContextWithTimeout(t, 5*time.Second), true)
		require.NoError(t, err)
		assert.NotEmpty(t, info.UpstreamError)
		assert.Empty(t, info.InsightsError)
		assert.True(t, info.InsightsUpdateAvailable)
	})
}

func TestInsightsUpdater_ApplyVerification(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell mock script test runs on Unix")
	}

	insArchive, insSHA := makeMockTarGz(t, "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'AdGuard Home, version v1.0.1+insights.0.4.0.abc123'; fi\nexit 0\n")
	upArchive, _ := makeMockTarGz(t, "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'AdGuard Home, version v1.0.1'; fi\nexit 0\n")

	var serveSHA string
	dlKey := "download_" + platformAssetKey(runtime.GOOS, runtime.GOARCH, "", "")
	insDlKey := fmt.Sprintf("download_%s_%s", runtime.GOOS, runtime.GOARCH)
	insSHAKey := fmt.Sprintf("sha256_%s_%s", runtime.GOOS, runtime.GOARCH)

	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()

	mux.HandleFunc("/up/version.json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"version":          "v1.0.1",
			"announcement_url": "https://example.test/up",
			dlKey:              srv.URL + "/up.tar.gz",
		})
	})
	mux.HandleFunc("/up.tar.gz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(upArchive)
	})
	mux.HandleFunc("/ins/version.json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"version":          "v1.0.1+insights.0.4.0.abc123",
			"insights_version": "v0.4.0",
			"upstream_version": "v1.0.1",
			"announcement_url": "https://example.test/ins",
			insDlKey:           srv.URL + "/ins.tar.gz",
			insSHAKey:          serveSHA,
		})
	})
	mux.HandleFunc("/ins.tar.gz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(insArchive)
	})

	setupUpdater := func(t *testing.T) (*insightsUpdater, string, string) {
		t.Helper()
		dir := t.TempDir()
		execPath := filepath.Join(dir, "AdGuardHome")
		stockBak := filepath.Join(dir, "AdGuardHome.stock.bak")
		confPath := filepath.Join(dir, "AdGuardHome.yaml")
		manifest := filepath.Join(dir, ".insights-overlay.env")

		require.NoError(t, os.WriteFile(execPath, []byte("#!/bin/sh\necho 'AdGuard Home, version v1.0.0+insights.0.3.2.deadbee'\n"), 0o755))
		require.NoError(t, os.WriteFile(stockBak, []byte("#!/bin/sh\necho 'AdGuard Home, version v1.0.0'\n"), 0o755))
		require.NoError(t, os.WriteFile(confPath, []byte("schema_version: 29\n"), 0o644))
		require.NoError(t, os.WriteFile(manifest, []byte("INSIGHTS_STATE=installed\nINSIGHTS_VERSION=v1.0.0+insights.0.3.2.deadbee\n"), 0o644))

		u := newInsightsUpdater(insightsUpdaterConfig{
			client:         srv.Client(),
			logger:         slog.Default(),
			cmdCons:        executil.SystemCommandConstructor{},
			currentVersion: "v1.0.0+insights.0.3.2.deadbee",
			goos:           runtime.GOOS,
			goarch:         runtime.GOARCH,
			workDir:        dir,
			confPath:       confPath,
			execPath:       execPath,
			upstreamURL:    srv.URL + "/up/version.json",
			insightsURL:    srv.URL + "/ins/version.json",
			inContainer:    func() bool { return false },
		})

		return u, execPath, stockBak
	}

	t.Run("bad_sha256_rejected_without_touching_binary", func(t *testing.T) {
		serveSHA = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
		u, execPath, _ := setupUpdater(t)
		before, err := os.ReadFile(execPath)
		require.NoError(t, err)

		err = u.Apply(testutil.ContextWithTimeout(t, 10*time.Second), "insights")
		require.ErrorContains(t, err, "SHA-256 mismatch")

		after, err := os.ReadFile(execPath)
		require.NoError(t, err)
		assert.Equal(t, before, after)
	})

	t.Run("valid_insights_update_replaces_binary_and_manifest", func(t *testing.T) {
		serveSHA = insSHA
		u, execPath, stockBak := setupUpdater(t)

		err := u.Apply(testutil.ContextWithTimeout(t, 10*time.Second), "insights")
		require.NoError(t, err)

		binData, err := os.ReadFile(execPath)
		require.NoError(t, err)
		assert.Contains(t, string(binData), "v1.0.1+insights.0.4.0.abc123")

		bakData, err := os.ReadFile(stockBak)
		require.NoError(t, err)
		assert.Contains(t, string(bakData), "v1.0.0")
		assert.NotContains(t, string(bakData), "v1.0.1")

		mfData, err := os.ReadFile(filepath.Join(filepath.Dir(execPath), ".insights-overlay.env"))
		require.NoError(t, err)
		assert.Contains(t, string(mfData), "v1.0.1+insights.0.4.0.abc123")
	})

	t.Run("upstream_update_refreshes_stock_backup", func(t *testing.T) {
		serveSHA = insSHA
		u, execPath, stockBak := setupUpdater(t)

		err := u.Apply(testutil.ContextWithTimeout(t, 10*time.Second), "upstream")
		require.NoError(t, err)

		binData, err := os.ReadFile(execPath)
		require.NoError(t, err)
		assert.Contains(t, string(binData), "v1.0.1")
		assert.NotContains(t, string(binData), "insights")

		bakData, err := os.ReadFile(stockBak)
		require.NoError(t, err)
		assert.Contains(t, string(bakData), "v1.0.1")
	})
}
