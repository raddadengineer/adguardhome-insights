#!/bin/sh

# Materializes the upstream AdGuard Home source tree pinned in UPSTREAM_REF,
# copies new Insights files from overlay/, and applies patches/upstream.patch.

set -e -f -u

usage() {
	cat <<'EOF'
Usage: prepare-src.sh [options]

Options:
  --out <dir>                 Output directory for prepared source tree.
                              Default: .work/AdGuardHome
  --upstream-dir <dir>        Optional local AdGuardHome git clone to fetch from
                              instead of cloning over the network.
  --upstream-ref <ref|latest> Override UPSTREAM_COMMIT with a git tag, commit SHA,
                              or "latest" (resolved via upstream version.json).
  --upstream-version-url <u>  Override upstream version.json URL for --upstream-ref latest.
  --write-resolved <file>     Write resolved UPSTREAM_* metadata key=value pairs.
  --clean                     Remove --out first if it already exists.
  -h, --help                  Print this help message and exit.
EOF
}

out_dir='.work/AdGuardHome'
upstream_dir=''
opt_upstream_ref=''
opt_upstream_ver_url='https://static.adtidy.org/adguardhome/release/version.json'
write_resolved=''
clean='0'

while [ "$#" -gt 0 ]; do
	case "$1" in
	--out)
		[ "$#" -ge 2 ] || { echo 'error: --out requires an argument' 1>&2; exit 2; }
		out_dir="$2"
		shift 2
		;;
	--upstream-dir)
		[ "$#" -ge 2 ] || { echo 'error: --upstream-dir requires an argument' 1>&2; exit 2; }
		upstream_dir="$2"
		shift 2
		;;
	--upstream-ref)
		[ "$#" -ge 2 ] || { echo 'error: --upstream-ref requires an argument' 1>&2; exit 2; }
		opt_upstream_ref="$2"
		shift 2
		;;
	--upstream-version-url)
		[ "$#" -ge 2 ] || { echo 'error: --upstream-version-url requires an argument' 1>&2; exit 2; }
		opt_upstream_ver_url="$2"
		shift 2
		;;
	--write-resolved)
		[ "$#" -ge 2 ] || { echo 'error: --write-resolved requires an argument' 1>&2; exit 2; }
		write_resolved="$2"
		shift 2
		;;
	--clean)
		clean='1'
		shift
		;;
	-h|--help)
		usage
		exit 0
		;;
	*)
		echo "error: unknown option: $1" 1>&2
		usage 1>&2
		exit 2
		;;
	esac
done

script_dir="$(cd "$(dirname "$0")" && pwd -P)"
repo_root="$(cd "${script_dir}/.." && pwd -P)"

[ -f "${repo_root}/UPSTREAM_REF" ] || { echo 'error: missing UPSTREAM_REF' 1>&2; exit 1; }
[ -d "${repo_root}/overlay" ] || { echo 'error: missing overlay/ directory' 1>&2; exit 1; }
[ -f "${repo_root}/patches/upstream.patch" ] || { echo 'error: missing patches/upstream.patch' 1>&2; exit 1; }

upstream_repo=''
upstream_commit=''
upstream_version=''
while IFS='=' read -r k v; do
	case "$k" in
	UPSTREAM_REPO)    upstream_repo="$v" ;;
	UPSTREAM_COMMIT)  upstream_commit="$v" ;;
	UPSTREAM_VERSION) upstream_version="$v" ;;
	*)                ;;
	esac
done < "${repo_root}/UPSTREAM_REF"

[ -n "$upstream_repo" ] || { echo 'error: UPSTREAM_REPO missing in UPSTREAM_REF' 1>&2; exit 1; }
[ -n "$upstream_commit" ] || { echo 'error: UPSTREAM_COMMIT missing in UPSTREAM_REF' 1>&2; exit 1; }

fetch_url_to_file() {
	u="$1"
	dest="$2"
	case "$u" in
	file://*)
		src="${u#file://}"
		[ -f "$src" ] || { echo "error: local file not found: $src" 1>&2; exit 1; }
		cp "$src" "$dest"
		return 0
		;;
	esac
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL "$u" -o "$dest"
	elif command -v wget >/dev/null 2>&1; then
		wget -qO "$dest" "$u"
	else
		echo 'error: neither curl nor wget is available' 1>&2
		exit 1
	fi
}

json_get_string() {
	jfile="$1"
	jkey="$2"
	tr '\r\n' '  ' < "$jfile" \
		| sed -n "s/.*\"${jkey}\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p" \
		| head -n 1
}

resolve_tag_commit() {
	repo_url="$1"
	tag_name="$2"
	refs_out="$(git ls-remote --tags "$repo_url" "refs/tags/${tag_name}^{}" "refs/tags/${tag_name}" 2>/dev/null || true)"
	peeled="$(printf '%s\n' "$refs_out" | awk '$2 ~ /\^\{\}$/ { print $1; exit }')"
	if [ -n "$peeled" ]; then
		printf '%s\n' "$peeled"
		return 0
	fi
	plain="$(printf '%s\n' "$refs_out" | awk 'NF >= 1 { print $1; exit }')"
	printf '%s\n' "$plain"
}

target_commit="$upstream_commit"
target_version="$upstream_version"
if [ -n "$opt_upstream_ref" ]; then
	if [ "$opt_upstream_ref" = 'latest' ]; then
		ver_tmp="$(mktemp "${TMPDIR:-/tmp}/agh-upver.XXXXXX")"
		fetch_url_to_file "$opt_upstream_ver_url" "$ver_tmp"
		latest_tag="$(json_get_string "$ver_tmp" 'version')"
		rm -f "$ver_tmp"
		[ -n "$latest_tag" ] || { echo "error: failed to parse upstream version from ${opt_upstream_ver_url}" 1>&2; exit 1; }
		opt_upstream_ref="$latest_tag"
	fi

	case "$opt_upstream_ref" in
	[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]*)
		if printf '%s' "$opt_upstream_ref" | grep -Eq '^[0-9a-f]{7,40}$'; then
			target_commit="$opt_upstream_ref"
			if [ "$target_commit" != "$upstream_commit" ]; then
				target_version=''
			fi
		else
			target_version="$opt_upstream_ref"
			target_commit="$(resolve_tag_commit "$upstream_repo" "$opt_upstream_ref")"
		fi
		;;
	*)
		target_version="$opt_upstream_ref"
		target_commit="$(resolve_tag_commit "$upstream_repo" "$opt_upstream_ref")"
		;;
	esac
	[ -n "$target_commit" ] || { echo "error: could not resolve upstream ref '${opt_upstream_ref}' in ${upstream_repo}" 1>&2; exit 1; }
fi

if [ -e "$out_dir" ]; then
	if [ "$clean" -eq '1' ]; then
		rm -rf "${out_dir:?}"
	elif [ -n "$(ls -A "$out_dir" 2>/dev/null || true)" ]; then
		echo "error: destination ${out_dir} already exists and is non-empty (pass --clean)" 1>&2
		exit 1
	fi
fi

mkdir -p "$out_dir"
out_abs="$(cd "$out_dir" && pwd -P)"

echo "preparing AdGuardHome upstream commit ${target_commit}${target_version:+ (${target_version})} -> ${out_dir}"
git -C "$out_abs" init -q
git -C "$out_abs" remote add origin "$upstream_repo"

fetch_commit() {
	c="$1"
	if [ -n "$upstream_dir" ]; then
		[ -d "$upstream_dir" ] || { echo "error: upstream dir not found: $upstream_dir" 1>&2; exit 1; }
		upstream_abs="$(cd "$upstream_dir" && pwd -P)"
		git -C "$out_abs" fetch -q --depth 1 "file://${upstream_abs}" "$c" 2>/dev/null \
			|| git -C "$out_abs" fetch -q "$upstream_abs" "$c" 2>/dev/null \
			|| git -C "$out_abs" fetch -q --depth 1 origin "$c"
	else
		git -C "$out_abs" fetch -q --depth 1 origin "$c"
	fi
}

if [ "$target_commit" != "$upstream_commit" ]; then
	# Fetch base blobs first so git apply --3way can resolve hunks cleanly against upstream_commit.
	fetch_commit "$upstream_commit" || true
fi
fetch_commit "$target_commit"
git -C "$out_abs" checkout -q --detach "$target_commit"

echo 'copying overlay files...'
(cd "${repo_root}/overlay" && tar -cf - .) | (cd "$out_abs" && tar -xf -)

patch_threeway='0'
api_needs_regen='0'
rm -f "${out_abs}/.insights-api-needs-regen" "${out_abs}/.insights-upstream-version"

echo 'applying patches/upstream.patch...'
if git -C "$out_abs" apply --check "${repo_root}/patches/upstream.patch" 2>/dev/null; then
	git -C "$out_abs" apply "${repo_root}/patches/upstream.patch"
else
	patch_threeway='1'
	if ! git -C "$out_abs" apply --3way "${repo_root}/patches/upstream.patch" 2>/dev/null; then
		git -C "$out_abs" reset --hard -q "$target_commit"
		(cd "${repo_root}/overlay" && tar -cf - .) | (cd "$out_abs" && tar -xf -)
		echo 'retrying patch application with 3-way merge excluding client_v2/src/api/* (will regenerate API client)...'
		git -C "$out_abs" apply --3way --exclude='client_v2/src/api/*' "${repo_root}/patches/upstream.patch"
		api_needs_regen='1'
		printf '1\n' > "${out_abs}/.insights-api-needs-regen"
	fi
fi

if [ -n "$target_version" ]; then
	printf '%s\n' "$target_version" > "${out_abs}/.insights-upstream-version"
fi

if [ -n "$write_resolved" ]; then
	cat > "$write_resolved" <<EOF
UPSTREAM_REPO=${upstream_repo}
UPSTREAM_COMMIT=${target_commit}
UPSTREAM_VERSION=${target_version}
PATCH_THREEWAY=${patch_threeway}
API_NEEDS_REGEN=${api_needs_regen}
EOF
fi

echo "prepared source tree at ${out_abs}"
