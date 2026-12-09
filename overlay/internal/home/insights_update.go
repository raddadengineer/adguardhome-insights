package home

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AdguardTeam/AdGuardHome/internal/aghalg"
	"github.com/AdguardTeam/AdGuardHome/internal/aghos"
	"github.com/AdguardTeam/AdGuardHome/internal/updater"
	"github.com/AdguardTeam/golibs/errors"
	"github.com/AdguardTeam/golibs/ioutil"
	"github.com/AdguardTeam/golibs/osutil/executil"
)

const (
	defaultUpstreamVersionURL = "https://static.adtidy.org/adguardhome/release/version.json"
	defaultInsightsVersionURL = "https://github.com/raddadengineer/adguardhome-insights/releases/latest/download/version.json"

	envUpstreamVersionURL = "ADGUARD_UPSTREAM_VERSION_URL"
	envInsightsVersionURL = "ADGUARD_INSIGHTS_VERSION_URL"

	insightsVersionCheckPeriod = time.Hour
	maxVersionJSONBytes        = 64 * 1024
	maxUpdateArchiveBytes      = 32 * 1024 * 1024

	errInvalidUpdateTarget errors.Error = "invalid update target"
	errNoUpdateAvailable   errors.Error = "no update available for target"
)

// InsightsUpdateInfo describes both upstream AdGuard Home and Insights release
// state compared to the currently running binary.
type InsightsUpdateInfo struct {
	CurrentUpstreamVersion       string `json:"current_upstream_version"`
	CurrentInsightsVersion       string `json:"current_insights_version,omitempty"`
	LatestUpstreamVersion        string `json:"latest_upstream_version,omitempty"`
	UpstreamAnnouncementURL      string `json:"upstream_announcement_url,omitempty"`
	UpstreamUpdateAvailable      bool   `json:"upstream_update_available"`
	LatestInsightsVersion        string `json:"latest_insights_version,omitempty"`
	LatestInsightsUpstreamVer    string `json:"latest_insights_upstream_version,omitempty"`
	LatestInsightsFullVersion    string `json:"latest_insights_full_version,omitempty"`
	InsightsAnnouncementURL      string `json:"insights_announcement_url,omitempty"`
	InsightsUpdateAvailable      bool   `json:"insights_update_available"`
	InsightsIncludesLatestUpstr  bool   `json:"insights_includes_latest_upstream"`
	CanAutoUpdateInsights        bool   `json:"can_autoupdate_insights"`
	CanAutoUpdateUpstream        bool   `json:"can_autoupdate_upstream"`
	ReapplyCommand               string `json:"reapply_command,omitempty"`
	UpstreamError                string `json:"upstream_error,omitempty"`
	InsightsError                string `json:"insights_error,omitempty"`
}

type insightsUpdaterConfig struct {
	client         *http.Client
	logger         *slog.Logger
	cmdCons        executil.CommandConstructor
	currentVersion string
	goos           string
	goarch         string
	goarm          string
	gomips         string
	workDir        string
	confPath       string
	execPath       string
	upstreamURL    string
	insightsURL    string
	inContainer    func() bool
}

type insightsUpdater struct {
	mu sync.Mutex

	client      *http.Client
	logger      *slog.Logger
	cmdCons     executil.CommandConstructor
	inContainer func() bool

	currentVersion string
	goos           string
	goarch         string
	goarm          string
	gomips         string

	workDir     string
	confPath    string
	execPath    string
	upstreamURL string
	insightsURL string

	prevCheckTime       time.Time
	prevVersionInfo     updater.VersionInfo
	prevInsightsInfo    *InsightsUpdateInfo
	latestUpstreamURL   string
	latestUpstreamVer   string
	latestInsightsURL   string
	latestInsightsSHA   string
	latestInsightsFullV string
}

func newInsightsUpdater(conf insightsUpdaterConfig) *insightsUpdater {
	upstreamURL := strings.TrimSpace(conf.upstreamURL)
	if upstreamURL == "" {
		upstreamURL = strings.TrimSpace(os.Getenv(envUpstreamVersionURL))
	}
	if upstreamURL == "" {
		upstreamURL = defaultUpstreamVersionURL
	}

	insightsURL := strings.TrimSpace(conf.insightsURL)
	if insightsURL == "" {
		insightsURL = strings.TrimSpace(os.Getenv(envInsightsVersionURL))
	}
	if insightsURL == "" {
		insightsURL = defaultInsightsVersionURL
	}

	client := conf.client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}

	inContainerFn := conf.inContainer
	if inContainerFn == nil {
		inContainerFn = detectContainerEnvironment
	}

	return &insightsUpdater{
		client:         client,
		logger:         conf.logger,
		cmdCons:        conf.cmdCons,
		inContainer:    inContainerFn,
		currentVersion: conf.currentVersion,
		goos:           conf.goos,
		goarch:         conf.goarch,
		goarm:          conf.goarm,
		gomips:         conf.gomips,
		workDir:        conf.workDir,
		confPath:       conf.confPath,
		execPath:       conf.execPath,
		upstreamURL:    upstreamURL,
		insightsURL:    insightsURL,
	}
}

func detectContainerEnvironment() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		return true
	}

	return false
}

func normalizeVersionTag(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "v") && !strings.HasPrefix(v, "V") {
		return "v" + v
	}

	return "v" + v[1:]
}

func parseBuildVersion(ver string) (upstreamVer, insightsVer string, isInsights bool) {
	ver = strings.TrimSpace(ver)
	if ver == "" {
		return "", "", false
	}

	if base, rest, ok := strings.Cut(ver, "+insights."); ok {
		isInsights = true
		upstreamVer = normalizeVersionTag(base)

		parts := strings.Split(rest, ".")
		switch {
		case len(parts) >= 4:
			insightsVer = normalizeVersionTag(strings.Join(parts[:len(parts)-1], "."))
		case len(parts) == 3 && isAllDigits(parts[0]):
			insightsVer = normalizeVersionTag(rest)
		default:
			insightsVer = ""
		}

		return upstreamVer, insightsVer, isInsights
	}

	if base, _, ok := strings.Cut(ver, "+"); ok {
		return normalizeVersionTag(base), "", false
	}

	return normalizeVersionTag(ver), "", false
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return true
}

type semverCore struct {
	nums [3]int
	pre  string
}

func parseSemverCore(s string) (sc semverCore, ok bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if base, _, hasPlus := strings.Cut(s, "+"); hasPlus {
		s = base
	}
	if core, pre, hasPre := strings.Cut(s, "-"); hasPre {
		s = core
		sc.pre = pre
	}

	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return semverCore{}, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return semverCore{}, false
		}
		sc.nums[i] = n
	}

	return sc, true
}

func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}

	ap := strings.Split(a, ".")
	bp := strings.Split(b, ".")
	for i := range max(len(ap), len(bp)) {
		if i >= len(ap) {
			return -1
		}
		if i >= len(bp) {
			return 1
		}
		aNum, aIsNum := strconv.Atoi(ap[i])
		bNum, bIsNum := strconv.Atoi(bp[i])
		switch {
		case aIsNum == nil && bIsNum == nil:
			if aNum != bNum {
				if aNum > bNum {
					return 1
				}
				return -1
			}
		case aIsNum == nil:
			return -1
		case bIsNum == nil:
			return 1
		default:
			if cmp := strings.Compare(ap[i], bp[i]); cmp != 0 {
				return cmp
			}
		}
	}

	return 0
}

func compareSemver(a, b string) int {
	sa, oka := parseSemverCore(a)
	sb, okb := parseSemverCore(b)
	if !oka || !okb {
		ca := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(a), "v"), "V")
		cb := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(b), "v"), "V")

		return strings.Compare(ca, cb)
	}

	for i := range 3 {
		if sa.nums[i] != sb.nums[i] {
			if sa.nums[i] > sb.nums[i] {
				return 1
			}

			return -1
		}
	}

	return comparePrerelease(sa.pre, sb.pre)
}

func platformAssetKey(goos, goarch, goarm, gomips string) string {
	switch {
	case goarch == "arm" && goarm != "":
		return fmt.Sprintf("%s_%sv%s", goos, goarch, goarm)
	case (goarch == "mips" || goarch == "mips64" || goarch == "mips64le" || goarch == "mipsle") && gomips != "":
		return fmt.Sprintf("%s_%s_%s", goos, goarch, gomips)
	default:
		return fmt.Sprintf("%s_%s", goos, goarch)
	}
}

func (u *insightsUpdater) insightsAssetKey() string {
	if u.goarch == "arm" && u.goarm != "" {
		return fmt.Sprintf("%s_armv%s", u.goos, u.goarm)
	}

	return fmt.Sprintf("%s_%s", u.goos, u.goarch)
}

func canWriteExecutableDir(execPath string) bool {
	if execPath == "" {
		return false
	}

	dir := filepath.Dir(execPath)
	f, err := os.CreateTemp(dir, ".agh-update-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)

	return true
}

func cloneInsightsInfo(in *InsightsUpdateInfo) *InsightsUpdateInfo {
	if in == nil {
		return nil
	}
	cp := *in

	return &cp
}

func (u *insightsUpdater) fetchVersionJSON(ctx context.Context, rawURL string) (map[string]string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("constructing request to %s: %w", rawURL, err)
	}

	resp, err := u.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("requesting %s: %w", rawURL, err)
	}
	defer func() { err = errors.WithDeferred(err, resp.Body.Close()) }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("requesting %s: status %d", rawURL, resp.StatusCode)
	}

	body, err := io.ReadAll(ioutil.LimitReader(resp.Body, maxVersionJSONBytes))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", rawURL, err)
	}

	out := map[string]string{}
	if err = json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", rawURL, err)
	}

	return out, nil
}

// Check queries upstream AdGuard Home and Insights release manifests and
// returns combined version info.
func (u *insightsUpdater) Check(
	ctx context.Context,
	forceRecheck bool,
) (updater.VersionInfo, *InsightsUpdateInfo, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	if !forceRecheck && u.prevInsightsInfo != nil && time.Since(u.prevCheckTime) < insightsVersionCheckPeriod {
		return u.prevVersionInfo, cloneInsightsInfo(u.prevInsightsInfo), nil
	}

	var (
		wg          sync.WaitGroup
		upstreamMap map[string]string
		upstreamErr error
		insightsMap map[string]string
		insightsErr error
	)

	wg.Add(2)
	go func() {
		defer wg.Done()
		upstreamMap, upstreamErr = u.fetchVersionJSON(ctx, u.upstreamURL)
	}()
	go func() {
		defer wg.Done()
		insightsMap, insightsErr = u.fetchVersionJSON(ctx, u.insightsURL)
	}()
	wg.Wait()

	if upstreamErr != nil && insightsErr != nil {
		return updater.VersionInfo{}, nil, fmt.Errorf(
			"checking upstream (%w) and insights (%v) updates failed",
			upstreamErr,
			insightsErr,
		)
	}

	curUpstr, curInsights, isInsights := parseBuildVersion(u.currentVersion)
	inContainer := u.inContainer()
	canWrite := !inContainer && canWriteExecutableDir(u.execPath)

	reapplyCmd := "sudo adguardhome-insights update"
	if inContainer {
		reapplyCmd = "docker compose pull && docker compose up -d"
	}

	info := &InsightsUpdateInfo{
		CurrentUpstreamVersion: curUpstr,
		CurrentInsightsVersion: curInsights,
		ReapplyCommand:         reapplyCmd,
	}

	var nextUpstrURL, nextUpstrVer string
	if upstreamErr != nil {
		info.UpstreamError = upstreamErr.Error()
		if u.logger != nil {
			u.logger.WarnContext(ctx, "upstream version check failed", "error", upstreamErr)
		}
	} else {
		nextUpstrVer = normalizeVersionTag(upstreamMap["version"])
		info.LatestUpstreamVersion = nextUpstrVer
		info.UpstreamAnnouncementURL = upstreamMap["announcement_url"]
		if nextUpstrVer != "" && curUpstr != "" && compareSemver(nextUpstrVer, curUpstr) > 0 {
			info.UpstreamUpdateAvailable = true
		}

		dlKey := "download_" + platformAssetKey(u.goos, u.goarch, u.goarm, u.gomips)
		nextUpstrURL = upstreamMap[dlKey]
		info.CanAutoUpdateUpstream = info.UpstreamUpdateAvailable && canWrite && nextUpstrURL != ""
	}

	var nextInsURL, nextInsSHA, nextInsFullVer string
	if insightsErr != nil {
		info.InsightsError = insightsErr.Error()
		if u.logger != nil {
			u.logger.WarnContext(ctx, "insights version check failed", "error", insightsErr)
		}
	} else {
		nextInsFullVer = strings.TrimSpace(insightsMap["version"])
		latestInsVer := normalizeVersionTag(insightsMap["insights_version"])
		if latestInsVer == "" && nextInsFullVer != "" {
			_, latestInsVer, _ = parseBuildVersion(nextInsFullVer)
		}
		latestInsUpstr := normalizeVersionTag(insightsMap["upstream_version"])
		if latestInsUpstr == "" && nextInsFullVer != "" {
			latestInsUpstr, _, _ = parseBuildVersion(nextInsFullVer)
		}

		info.LatestInsightsVersion = latestInsVer
		info.LatestInsightsUpstreamVer = latestInsUpstr
		info.LatestInsightsFullVersion = nextInsFullVer
		info.InsightsAnnouncementURL = insightsMap["announcement_url"]

		switch {
		case isInsights && curInsights != "" && latestInsVer != "" && compareSemver(latestInsVer, curInsights) > 0:
			info.InsightsUpdateAvailable = true
		case isInsights && latestInsUpstr != "" && curUpstr != "" && compareSemver(latestInsUpstr, curUpstr) > 0:
			info.InsightsUpdateAvailable = true
		case isInsights && curInsights == "" && latestInsVer != "":
			info.InsightsUpdateAvailable = true
		}

		assetKey := u.insightsAssetKey()
		nextInsURL = insightsMap["download_"+assetKey]
		if nextInsURL == "" {
			altKey := platformAssetKey(u.goos, u.goarch, u.goarm, u.gomips)
			nextInsURL = insightsMap["download_"+altKey]
			if nextInsURL != "" {
				assetKey = altKey
			}
		}
		nextInsSHA = strings.ToLower(strings.TrimSpace(insightsMap["sha256_"+assetKey]))
		hasValidSHA := len(nextInsSHA) == 64 && isHexString(nextInsSHA)

		info.CanAutoUpdateInsights = info.InsightsUpdateAvailable && canWrite && nextInsURL != "" && hasValidSHA
	}

	info.InsightsIncludesLatestUpstr = info.LatestUpstreamVersion == "" ||
		(info.LatestInsightsUpstreamVer != "" && compareSemver(info.LatestInsightsUpstreamVer, info.LatestUpstreamVersion) >= 0)

	vi := updater.VersionInfo{
		CanAutoUpdate: aghalg.NBFalse,
		NewVersion:    u.currentVersion,
	}
	if info.InsightsUpdateAvailable {
		vi.NewVersion = info.LatestInsightsFullVersion
		if vi.NewVersion == "" {
			vi.NewVersion = info.LatestInsightsVersion
		}
		vi.AnnouncementURL = info.InsightsAnnouncementURL
		vi.CanAutoUpdate = aghalg.BoolToNullBool(info.CanAutoUpdateInsights)
	} else if info.UpstreamUpdateAvailable {
		vi.NewVersion = info.LatestUpstreamVersion
		vi.AnnouncementURL = info.UpstreamAnnouncementURL
		vi.CanAutoUpdate = aghalg.BoolToNullBool(info.CanAutoUpdateUpstream)
	}

	u.prevCheckTime = time.Now()
	u.prevVersionInfo = vi
	u.prevInsightsInfo = cloneInsightsInfo(info)
	u.latestUpstreamURL = nextUpstrURL
	u.latestUpstreamVer = nextUpstrVer
	u.latestInsightsURL = nextInsURL
	u.latestInsightsSHA = nextInsSHA
	u.latestInsightsFullV = nextInsFullVer

	return vi, cloneInsightsInfo(info), nil
}

func isHexString(s string) bool {
	for i := range len(s) {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}

	return s != ""
}

// Apply downloads, verifies, validates, and atomically installs either the
// latest Insights release ("insights"), official stock AdGuard Home
// ("upstream"), or the preferred available update ("auto"/"").
func (u *insightsUpdater) Apply(ctx context.Context, target string) error {
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "" {
		target = "auto"
	}
	if target != "auto" && target != "insights" && target != "upstream" {
		return fmt.Errorf("%w: %q", errInvalidUpdateTarget, target)
	}

	u.mu.Lock()
	hasCached := u.prevInsightsInfo != nil
	u.mu.Unlock()
	if !hasCached {
		if _, _, err := u.Check(ctx, false); err != nil {
			return err
		}
	}

	u.mu.Lock()
	defer u.mu.Unlock()

	if u.prevInsightsInfo == nil {
		return errNoUpdateAvailable
	}

	resolved := target
	if resolved == "auto" {
		switch {
		case u.prevInsightsInfo.InsightsUpdateAvailable && u.latestInsightsURL != "":
			resolved = "insights"
		case u.prevInsightsInfo.UpstreamUpdateAvailable && u.latestUpstreamURL != "":
			resolved = "upstream"
		default:
			return errNoUpdateAvailable
		}
	}

	var (
		dlURL      string
		wantSHA256 string
		isInsights bool
		newVersion string
	)

	switch resolved {
	case "insights":
		if !u.prevInsightsInfo.InsightsUpdateAvailable || u.latestInsightsURL == "" {
			return fmt.Errorf("%w: insights", errNoUpdateAvailable)
		}
		if len(u.latestInsightsSHA) != 64 || !isHexString(u.latestInsightsSHA) {
			return fmt.Errorf("missing valid SHA-256 checksum for insights package")
		}
		dlURL = u.latestInsightsURL
		wantSHA256 = u.latestInsightsSHA
		isInsights = true
		newVersion = u.latestInsightsFullV
	case "upstream":
		if !u.prevInsightsInfo.UpstreamUpdateAvailable || u.latestUpstreamURL == "" {
			return fmt.Errorf("%w: upstream", errNoUpdateAvailable)
		}
		dlURL = u.latestUpstreamURL
		isInsights = false
		newVersion = u.latestUpstreamVer
	}

	if !canWriteExecutableDir(u.execPath) {
		return fmt.Errorf("executable directory is not writable: %s", filepath.Dir(u.execPath))
	}

	tmpDir, err := os.MkdirTemp(u.workDir, "agh-apply-update-*")
	if err != nil {
		return fmt.Errorf("creating temporary update dir: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()

	archiveName := filepath.Base(dlURL)
	if archiveName == "" || archiveName == "." || archiveName == "/" {
		archiveName = "update.tar.gz"
	}
	archivePath := filepath.Join(tmpDir, archiveName)

	actualSHA, err := u.downloadArchive(ctx, dlURL, archivePath)
	if err != nil {
		return fmt.Errorf("downloading update archive: %w", err)
	}

	if wantSHA256 != "" && !strings.EqualFold(actualSHA, wantSHA256) {
		return fmt.Errorf("SHA-256 mismatch for %s: expected %s, got %s", archiveName, wantSHA256, actualSHA)
	}

	unpackDir := filepath.Join(tmpDir, "unpacked")
	if err = os.MkdirAll(unpackDir, aghos.DefaultPermDir); err != nil {
		return fmt.Errorf("creating unpack dir: %w", err)
	}

	exeBase := "AdGuardHome"
	if u.goos == "windows" {
		exeBase = "AdGuardHome.exe"
	}

	candPath, err := extractArchiveExecutable(archivePath, unpackDir, exeBase)
	if err != nil {
		return fmt.Errorf("extracting executable: %w", err)
	}

	if err = os.Chmod(candPath, aghos.DefaultPermExe); err != nil {
		return fmt.Errorf("chmod candidate executable: %w", err)
	}

	candVer, err := u.verifyCandidateExecutable(ctx, candPath, isInsights)
	if err != nil {
		return err
	}
	if candVer != "" {
		newVersion = candVer
	}

	if err = u.installVerifiedExecutable(candPath, isInsights, newVersion, actualSHA); err != nil {
		return err
	}

	if u.logger != nil {
		u.logger.InfoContext(ctx, "prepared binary update", "target", resolved, "version", newVersion)
	}

	return nil
}

func (u *insightsUpdater) downloadArchive(ctx context.Context, rawURL, dstPath string) (shaHex string, err error) {
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}

	resp, err := u.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.WithDeferred(err, resp.Body.Close()) }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(ioutil.LimitReader(resp.Body, maxUpdateArchiveBytes))
	if err != nil {
		return "", err
	}

	if err = os.WriteFile(dstPath, body, aghos.DefaultPermFile); err != nil {
		return "", err
	}

	sum := sha256.Sum256(body)

	return hex.EncodeToString(sum[:]), nil
}

func extractArchiveExecutable(archivePath, outDir, exeBase string) (string, error) {
	lower := strings.ToLower(archivePath)
	outPath := filepath.Join(outDir, exeBase)

	switch {
	case strings.HasSuffix(lower, ".zip"):
		zr, err := zip.OpenReader(archivePath)
		if err != nil {
			return "", err
		}
		defer func() { _ = zr.Close() }()

		for _, zf := range zr.File {
			if zf.FileInfo().IsDir() || filepath.Base(zf.Name) != exeBase {
				continue
			}
			rc, openErr := zf.Open()
			if openErr != nil {
				return "", openErr
			}
			writeErr := writeLimitedFile(outPath, rc, aghos.DefaultPermExe)
			_ = rc.Close()
			if writeErr != nil {
				return "", writeErr
			}

			return outPath, nil
		}

		return "", fmt.Errorf("%s not found in zip archive", exeBase)

	default:
		f, err := os.Open(archivePath)
		if err != nil {
			return "", err
		}
		defer func() { _ = f.Close() }()

		gzr, err := gzip.NewReader(f)
		if err != nil {
			return "", err
		}
		defer func() { _ = gzr.Close() }()

		tr := tar.NewReader(gzr)
		for {
			hdr, nextErr := tr.Next()
			if errors.Is(nextErr, io.EOF) {
				break
			}
			if nextErr != nil {
				return "", nextErr
			}
			if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != exeBase {
				continue
			}
			if writeErr := writeLimitedFile(outPath, tr, aghos.DefaultPermExe); writeErr != nil {
				return "", writeErr
			}

			return outPath, nil
		}

		return "", fmt.Errorf("%s not found in tar.gz archive", exeBase)
	}
}

func writeLimitedFile(dst string, r io.Reader, perm fs.FileMode) error {
	wf, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}

	_, copyErr := io.Copy(wf, ioutil.LimitReader(r, maxUpdateArchiveBytes))
	closeErr := wf.Close()
	if copyErr != nil {
		return copyErr
	}

	return closeErr
}

func (u *insightsUpdater) verifyCandidateExecutable(
	ctx context.Context,
	candPath string,
	requireInsightsMarker bool,
) (string, error) {
	var verBuf bytes.Buffer
	err := executil.Run(ctx, u.cmdCons, &executil.CommandConfig{
		Path:   candPath,
		Args:   []string{"--version"},
		Stdout: &verBuf,
		Stderr: &verBuf,
	})
	if err != nil {
		return "", fmt.Errorf("candidate --version check failed: %w (%s)", err, strings.TrimSpace(verBuf.String()))
	}

	verOut := strings.TrimSpace(strings.Split(verBuf.String(), "\n")[0])
	if requireInsightsMarker && !strings.Contains(strings.ToLower(verOut), "insights") {
		return "", fmt.Errorf("candidate binary %q lacks insights version marker", verOut)
	}

	if u.confPath != "" {
		if _, statErr := os.Stat(u.confPath); statErr == nil {
			var cfgBuf bytes.Buffer
			err = executil.Run(ctx, u.cmdCons, &executil.CommandConfig{
				Path:   candPath,
				Args:   []string{"--check-config", "-c", u.confPath},
				Stdout: &cfgBuf,
				Stderr: &cfgBuf,
			})
			if err != nil {
				return "", fmt.Errorf("candidate --check-config failed: %w (%s)", err, strings.TrimSpace(cfgBuf.String()))
			}
		}
	}

	return verOut, nil
}

func (u *insightsUpdater) installVerifiedExecutable(
	candPath string,
	isInsights bool,
	newVersion string,
	archiveOrBinSHA string,
) error {
	execDir := filepath.Dir(u.execPath)
	execBase := filepath.Base(u.execPath)

	mode := aghos.DefaultPermExe
	if st, err := os.Stat(u.execPath); err == nil {
		mode = st.Mode().Perm()
		if mode == 0 {
			mode = aghos.DefaultPermExe
		}
	}

	candData, err := os.ReadFile(candPath)
	if err != nil {
		return fmt.Errorf("reading candidate binary: %w", err)
	}
	candSum := sha256.Sum256(candData)
	candSHA := hex.EncodeToString(candSum[:])

	backupDir := filepath.Join(u.workDir, "agh-backup")
	_ = os.MkdirAll(backupDir, aghos.DefaultPermDir)

	curData, curReadErr := os.ReadFile(u.execPath)
	if curReadErr == nil {
		_ = os.WriteFile(filepath.Join(backupDir, execBase), curData, mode)
	}

	stockBak := filepath.Join(execDir, "AdGuardHome.stock.bak")
	_, stockBakErr := os.Stat(stockBak)
	if !isInsights && stockBakErr == nil {
		if err = writeAtomicFile(stockBak, candData, mode); err != nil {
			return fmt.Errorf("updating %s: %w", stockBak, err)
		}
	} else if isInsights && stockBakErr != nil && curReadErr == nil && !strings.Contains(strings.ToLower(u.currentVersion), "insights") {
		_ = writeAtomicFile(stockBak, curData, mode)
	}

	stagedPath, err := writeStagedExecutable(execDir, candData, mode)
	if err != nil {
		return fmt.Errorf("staging new binary: %w", err)
	}
	stagedCleanup := true
	defer func() {
		if stagedCleanup {
			_ = os.Remove(stagedPath)
		}
	}()

	if u.goos == "windows" {
		if err = os.Rename(u.execPath, filepath.Join(backupDir, execBase+".prev")); err != nil {
			return err
		}
		if err = os.Rename(stagedPath, u.execPath); err != nil {
			return err
		}
	} else {
		if err = os.Rename(stagedPath, u.execPath); err != nil {
			return fmt.Errorf("replacing executable: %w", err)
		}
	}
	stagedCleanup = false

	manifestPath := filepath.Join(execDir, ".insights-overlay.env")
	if _, statErr := os.Stat(manifestPath); statErr == nil {
		_ = updateOverlayManifest(manifestPath, isInsights, newVersion, candSHA, archiveOrBinSHA)
	}

	return nil
}

func writeStagedExecutable(dir string, data []byte, mode fs.FileMode) (string, error) {
	f, err := os.CreateTemp(dir, ".AdGuardHome.update-*")
	if err != nil {
		return "", err
	}
	tmpPath := f.Name()

	_, writeErr := f.Write(data)
	chmodErr := f.Chmod(mode)
	closeErr := f.Close()
	if writeErr != nil || chmodErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)

		return "", errors.Join(writeErr, chmodErr, closeErr)
	}

	return tmpPath, nil
}

func writeAtomicFile(dst string, data []byte, mode fs.FileMode) error {
	tmp, err := writeStagedExecutable(filepath.Dir(dst), data, mode)
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)

		return err
	}

	return nil
}

func updateOverlayManifest(
	manifestPath string,
	isInsights bool,
	versionLine string,
	binSHA string,
	_ string,
) error {
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}

	nowUTC := time.Now().UTC().Format(time.RFC3339)
	updates := map[string]string{
		"INSTALLED_AT": nowUTC,
	}
	if isInsights {
		updates["INSIGHTS_STATE"] = "installed"
		if versionLine != "" {
			updates["INSIGHTS_VERSION"] = versionLine
		}
		if binSHA != "" {
			updates["INSIGHTS_SHA256"] = binSHA
		}
	} else {
		updates["INSIGHTS_STATE"] = "overridden_by_upgrade"
		if versionLine != "" {
			updates["STOCK_VERSION"] = versionLine
		}
		if binSHA != "" {
			updates["STOCK_SHA256"] = binSHA
		}
	}

	seen := map[string]bool{}
	lines := strings.Split(string(raw), "\n")
	out := make([]string, 0, len(lines)+len(updates))
	for _, line := range lines {
		if k, _, ok := strings.Cut(line, "="); ok {
			if nextVal, replace := updates[k]; replace {
				out = append(out, k+"="+nextVal)
				seen[k] = true

				continue
			}
		}
		if line != "" || len(out) < len(lines) {
			out = append(out, line)
		}
	}

	for _, k := range []string{"INSIGHTS_STATE", "INSIGHTS_VERSION", "INSIGHTS_SHA256", "STOCK_VERSION", "STOCK_SHA256", "INSTALLED_AT"} {
		if v, want := updates[k]; want && !seen[k] {
			out = append(out, k+"="+v)
		}
	}

	_ = maps.Clone(updates)
	final := strings.Join(out, "\n")
	if !strings.HasSuffix(final, "\n") {
		final += "\n"
	}

	return writeAtomicFile(manifestPath, []byte(final), aghos.DefaultPermFile)
}
