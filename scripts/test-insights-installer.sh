#!/bin/sh

# End-to-end verification test for prepare-src.sh, build-insights-bundle.sh,
# and adguardhome-insights.sh using a real host Insights build and a mock
# existing AdGuard Home installation directory.

set -e -f -u

script_dir="$(cd "$(dirname "$0")" && pwd -P)"
repo_root="$(cd "${script_dir}/.." && pwd -P)"

[ -f "${repo_root}/UPSTREAM_REF" ] || { echo 'error: missing UPSTREAM_REF' 1>&2; exit 1; }

work_dir=''
upstream_dir=''

while [ "$#" -gt 0 ]; do
	case "$1" in
	--work-dir)
		[ "$#" -ge 2 ] || { echo 'error: --work-dir requires an argument' 1>&2; exit 2; }
		work_dir="$2"
		shift 2
		;;
	--upstream-dir)
		[ "$#" -ge 2 ] || { echo 'error: --upstream-dir requires an argument' 1>&2; exit 2; }
		upstream_dir="$2"
		shift 2
		;;
	-h|--help)
		echo 'Usage: test-insights-installer.sh [--work-dir <dir>] [--upstream-dir <dir>]'
		exit 0
		;;
	*)
		echo "error: unknown option: $1" 1>&2
		exit 2
		;;
	esac
done

tmp_root=''
cleanup() {
	if [ -n "$tmp_root" ] && [ -d "$tmp_root" ]; then
		rm -rf "${tmp_root:?}"
	fi
}
trap cleanup EXIT INT TERM

tmp_root="$(mktemp -d "${TMPDIR:-/tmp}/agh-insights-test.XXXXXX")"
dist_dir="${tmp_root}/dist"
install_dir="${tmp_root}/existing-agh"
cli_bin="${tmp_root}/bin/adguardhome-insights"
mkdir -p "$dist_dir" "$install_dir" "$(dirname "$cli_bin")"

echo '1) building host Insights bundle...'
if [ -n "$work_dir" ]; then
	if [ -d "${work_dir}/build/static" ] && [ -n "$(ls -A "${work_dir}/build/static" 2>/dev/null)" ]; then
		sh "${repo_root}/scripts/build-insights-bundle.sh" \
			--work-dir "$work_dir" \
			--skip-prepare \
			--skip-frontend \
			--targets host \
			--out-dir "$dist_dir"
	else
		sh "${repo_root}/scripts/build-insights-bundle.sh" \
			--work-dir "$work_dir" \
			--skip-prepare \
			--targets host \
			--out-dir "$dist_dir"
	fi
elif [ -n "$upstream_dir" ]; then
	sh "${repo_root}/scripts/build-insights-bundle.sh" \
		--work-dir "${tmp_root}/src" \
		--upstream-dir "$upstream_dir" \
		--targets host \
		--out-dir "$dist_dir"
else
	sh "${repo_root}/scripts/build-insights-bundle.sh" \
		--work-dir "${tmp_root}/src" \
		--targets host \
		--out-dir "$dist_dir"
fi

go_bin="${GO:-go}"
host_os="$("$go_bin" env GOOS)"
host_arch="$("$go_bin" env GOARCH)"
if [ "$host_arch" = 'arm' ]; then
	case "$("$go_bin" env GOARM)" in
	6) host_arch='armv6' ;;
	*) host_arch='armv7' ;;
	esac
fi

bundle_path="${dist_dir}/AdGuardHome-insights_${host_os}_${host_arch}.tar.gz"
[ -f "$bundle_path" ] || { echo "missing bundle: $bundle_path" 1>&2; exit 1; }
[ -f "${dist_dir}/checksums.txt" ] || { echo 'missing checksums.txt' 1>&2; exit 1; }
[ -f "${dist_dir}/version.json" ] || { echo 'missing version.json' 1>&2; exit 1; }
grep -q "\"download_${host_os}_${host_arch}\"" "${dist_dir}/version.json"
grep -q "\"sha256_${host_os}_${host_arch}\"" "${dist_dir}/version.json"

# Minimal valid configuration accepted by AdGuardHome --check-config.
cat > "${install_dir}/AdGuardHome.yaml" <<EOF
http:
  address: 127.0.0.1:0
dns:
  bind_hosts:
    - 127.0.0.1
  port: 0
  upstream_dns:
    - 1.1.1.1
schema_version: 29
EOF

write_mock_stock() {
	ver="$1"
	cat > "${install_dir}/AdGuardHome" <<EOF
#!/bin/sh
if [ "\${1:-}" = "--version" ]; then
	printf 'AdGuard Home, version %s\n' '${ver}'
	exit 0
fi
exit 0
EOF
	chmod 0755 "${install_dir}/AdGuardHome"
}

write_mock_stock 'v0.107.57'
installer="${repo_root}/scripts/adguardhome-insights.sh"

echo '2) verifying NOT_INSTALLED status...'
out="$(sh "$installer" status --dir "$install_dir" --no-service)"
printf '%s\n' "$out" | grep -q 'State:         NOT_INSTALLED'
if sh "$installer" status --dir "$install_dir" --no-service --strict >/dev/null 2>&1; then
	echo 'expected status --strict to fail before install' 1>&2
	exit 1
fi

echo '3) verifying --dry-run leaves binary untouched...'
sh "$installer" install \
	--dir "$install_dir" \
	--bundle "$bundle_path" \
	--no-service \
	--no-cli \
	--dry-run
"${install_dir}/AdGuardHome" --version | grep -q 'v0.107.57'
[ ! -f "${install_dir}/AdGuardHome.stock.bak" ]

echo '4) verifying bad SHA-256 aborts before modifying stock binary...'
if sh "$installer" install \
	--dir "$install_dir" \
	--bundle "$bundle_path" \
	--sha256 '0000000000000000000000000000000000000000000000000000000000000000' \
	--no-service \
	--no-cli >/dev/null 2>&1; then
	echo 'expected bad SHA-256 install to fail' 1>&2
	exit 1
fi
"${install_dir}/AdGuardHome" --version | grep -q 'v0.107.57'
[ ! -f "${install_dir}/AdGuardHome.stock.bak" ]

echo '5) running real install with sibling checksums.txt verification & --check-config...'
sh "$installer" install \
	--dir "$install_dir" \
	--bundle "$bundle_path" \
	--cli-path "$cli_bin" \
	--no-service
[ -L "$cli_bin" ]
"${install_dir}/AdGuardHome" --version | grep -qi 'insights'
"${install_dir}/AdGuardHome" -v --version | grep -Eq 'v[0-9]+\.[0-9]+\.[0-9]+\+insights\.'
"${install_dir}/AdGuardHome" -v --version | grep -q 'Channel: development'
"${install_dir}/AdGuardHome.stock.bak" --version | grep -q 'v0.107.57'
sh "$installer" status --dir "$install_dir" --no-service --strict >/dev/null

echo '6) simulating upstream AdGuard Home upgrade to v0.107.58...'
write_mock_stock 'v0.107.58'
out_upg="$(sh "$installer" status --dir "$install_dir" --no-service)"
printf '%s\n' "$out_upg" | grep -q 'State:         OVERRIDDEN_BY_UPGRADE'
if sh "$installer" status --dir "$install_dir" --no-service --strict >/dev/null 2>&1; then
	echo 'expected status --strict to fail after upgrade override' 1>&2
	exit 1
fi

echo '7) testing reinstall from remembered manifest (updates stock backup to v0.107.58)...'
"$cli_bin" reinstall --dir "$install_dir" --no-service
"${install_dir}/AdGuardHome" --version | grep -qi 'insights'
"${install_dir}/AdGuardHome.stock.bak" --version | grep -q 'v0.107.58'
"$cli_bin" status --dir "$install_dir" --no-service --strict >/dev/null

echo '8) testing check-update and update --update-stock with local file:// manifests...'
mock_remote="${tmp_root}/mock-remote"
mkdir -p "${mock_remote}/up-src/AdGuardHome"
cat > "${mock_remote}/up-src/AdGuardHome/AdGuardHome" <<'EOF'
#!/bin/sh
if [ "${1:-}" = "--version" ]; then
	echo 'AdGuard Home, version v9.0.0'
	exit 0
fi
exit 0
EOF
chmod 0755 "${mock_remote}/up-src/AdGuardHome/AdGuardHome"
tar -C "${mock_remote}/up-src" -czf "${mock_remote}/AdGuardHome_${host_os}_${host_arch}.tar.gz" AdGuardHome

cat > "${mock_remote}/upstream-version.json" <<EOF
{
  "version": "v9.0.0",
  "announcement_url": "https://example.test/up/v9.0.0",
  "download_${host_os}_${host_arch}": "file://${mock_remote}/AdGuardHome_${host_os}_${host_arch}.tar.gz"
}
EOF

host_bundle_sha="$(grep "AdGuardHome-insights_${host_os}_${host_arch}.tar.gz" "${dist_dir}/checksums.txt" | awk '{print $1}')"
cat > "${mock_remote}/insights-version.json" <<EOF
{
  "version": "v9.0.0+insights.99.0.0.abc1234",
  "insights_version": "v99.0.0",
  "upstream_version": "v9.0.0",
  "announcement_url": "https://example.test/ins/v99.0.0",
  "download_${host_os}_${host_arch}": "file://${bundle_path}",
  "sha256_${host_os}_${host_arch}": "${host_bundle_sha}"
}
EOF

chk_out="$("$cli_bin" check-update \
	--dir "$install_dir" \
	--upstream-version-url "file://${mock_remote}/upstream-version.json" \
	--insights-version-url "file://${mock_remote}/insights-version.json")"
printf '%s\n' "$chk_out" | grep -q 'Status:               UPDATE_AVAILABLE'
rc=0
"$cli_bin" check-update \
	--dir "$install_dir" \
	--upstream-version-url "file://${mock_remote}/upstream-version.json" \
	--insights-version-url "file://${mock_remote}/insights-version.json" \
	--strict >/dev/null 2>&1 || rc=$?
[ "$rc" -eq '10' ]

"$cli_bin" update \
	--dir "$install_dir" \
	--update-stock \
	--upstream-version-url "file://${mock_remote}/upstream-version.json" \
	--insights-version-url "file://${mock_remote}/insights-version.json" \
	--no-service
"${install_dir}/AdGuardHome" --version | grep -qi 'insights'
"${install_dir}/AdGuardHome.stock.bak" --version | grep -q 'v9.0.0'

echo '8b) testing update skips redundant reinstall when only upstream is ahead of prebuilt Insights...'
cur_full_ver="$("${install_dir}/AdGuardHome" --version | head -n 1)"
cur_up_only="$(printf '%s' "$cur_full_ver" | sed -n 's/.*\(v[0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\)+insights.*/\1/p')"
cur_ins_only="v$(printf '%s' "$cur_full_ver" | sed -n 's/.*+insights\.\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\).*/\1/p')"
cat > "${mock_remote}/insights-same.json" <<EOF
{
  "version": "${cur_up_only}+insights.${cur_ins_only#v}.abc1234",
  "insights_version": "${cur_ins_only}",
  "upstream_version": "${cur_up_only}",
  "announcement_url": "https://example.test/ins/${cur_ins_only}",
  "download_${host_os}_${host_arch}": "file://${bundle_path}",
  "sha256_${host_os}_${host_arch}": "${host_bundle_sha}"
}
EOF
ahead_out="$("$cli_bin" update \
	--dir "$install_dir" \
	--upstream-version-url "file://${mock_remote}/upstream-version.json" \
	--insights-version-url "file://${mock_remote}/insights-same.json" \
	--no-service)"
printf '%s\n' "$ahead_out" | grep -q 'already on latest'

echo '9) testing stock downgrade protection on reinstall...'
write_mock_stock 'v99.0.0'
if "$cli_bin" reinstall --dir "$install_dir" --bundle "$bundle_path" --no-service >/dev/null 2>&1; then
	echo 'expected reinstall to refuse downgrading newer stock v99.0.0 without --force' 1>&2
	exit 1
fi
"$cli_bin" reinstall --dir "$install_dir" --bundle "$bundle_path" --no-service --force
"${install_dir}/AdGuardHome" --version | grep -qi 'insights'
"${install_dir}/AdGuardHome.stock.bak" --version | grep -q 'v99.0.0'

echo '10) testing rollback restores stock v99.0.0 & cleans up...'
"$cli_bin" rollback --dir "$install_dir" --no-service --remove-cli
"${install_dir}/AdGuardHome" --version | grep -q 'v99.0.0'
[ ! -f "${install_dir}/.insights-overlay.env" ]
[ ! -e "$cli_bin" ]
out_rb="$(sh "$installer" status --dir "$install_dir" --no-service)"
printf '%s\n' "$out_rb" | grep -q 'State:         NOT_INSTALLED'

echo 'ALL INSIGHTS INSTALLER E2E CHECKS PASSED'
