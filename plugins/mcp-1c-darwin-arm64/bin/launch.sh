#!/bin/sh
set -eu
umask 077

asset='mcp-1c-darwin-arm64'
tag='v1.25.1'
system='darwin'
expected='8ced9fc60e13daa6472789875ad0582be5e680bcc51d3373cffb0cbaab5c2f6e'
url="https://github.com/feenlace/mcp-1c/releases/download/$tag/$asset"

fail() {
    printf 'mcp-1c: %s\n' "$1" >&2
    exit 1
}

system_tool() {
    PATH=/usr/bin:/bin command "$@"
}

case "$system" in
    darwin) cache_root="${HOME:?HOME is required}/Library/Caches" ;;
    linux)
        case "${XDG_CACHE_HOME:-}" in
            /*) cache_root="$XDG_CACHE_HOME" ;;
            *) cache_root="${HOME:?HOME is required}/.cache" ;;
        esac
        ;;
esac
case "$cache_root" in
    /*) ;;
    *) fail 'the cache directory must be absolute' ;;
esac

owner=$(system_tool id -u)

permissions() {
    case "$system" in
        darwin)
            acl=$(LC_ALL=C system_tool ls -bdle "$1") || return 1
            if printf '%s\n' "$acl" | LC_ALL=C system_tool grep -Eq '^[[:blank:]]+[0-9]+: .* allow .*([[:<:]](write|append|add_file|add_subdirectory|delete|delete_child|writesecurity|writeattr|writeextattr|chown)[[:>:]])'; then
                return 1
            fi
            recorded=$(system_tool stat -f '%u %Op' "$1") || return 1
            if printf '%s\n' "$acl" | LC_ALL=C system_tool grep -Eq '^[[:blank:]]+[0-9]+: .* allow .*[[:<:]](search|execute)[[:>:]]'; then
                printf '%s %o\n' "${recorded%% *}" "$((0${recorded#* } | 0011))"
            else
                printf '%s\n' "$recorded"
            fi
            ;;
        linux) system_tool stat -c '%u %a' "$1" ;;
    esac
}

insecure_cache() {
    fail "cache directory is not private: $1. Use a private cache directory and restart the client."
}

system_tool mkdir -p "$cache_root"
cache_root=$(cd -P "$cache_root" && pwd -P)
ancestor="$cache_root"
writable_ancestor=
while :; do
    entry=$(permissions "$ancestor") || insecure_cache "$ancestor"
    entry_owner=${entry%% *}
    mode=$((0${entry#* }))
    [ "$entry_owner" = "$owner" ] || [ "$entry_owner" = 0 ] || insecure_cache "$ancestor"
    if [ "$entry_owner" = "$owner" ] && [ "$((mode & 0033))" -eq 0 ]; then
        # Other users cannot traverse this directory, but its own ancestors still matter.
        writable_ancestor=
    elif [ "$((mode & 0022))" -ne 0 ] && [ "$((mode & 01000))" -eq 0 ]; then
        writable_ancestor="$ancestor"
    fi
    [ "$ancestor" != / ] || break
    ancestor=${ancestor%/*}
    ancestor=${ancestor:-/}
done
[ -z "$writable_ancestor" ] || insecure_cache "$writable_ancestor"

cache_dir=${cache_root%/}
for component in Feenlace mcp-1c "$tag"; do
    cache_dir="$cache_dir/$component"
    if [ ! -d "$cache_dir" ]; then
        system_tool mkdir "$cache_dir" 2>/dev/null || [ -d "$cache_dir" ] || insecure_cache "$cache_dir"
    fi
    [ ! -L "$cache_dir" ] || insecure_cache "$cache_dir"
    entry=$(permissions "$cache_dir") || insecure_cache "$cache_dir"
    mask=0022
    if [ "$component" = "$tag" ]; then mask=0077; fi
    [ "${entry%% *}" = "$owner" ] && [ "$((0${entry#* } & mask))" -eq 0 ] || insecure_cache "$cache_dir"
done
binary="$cache_dir/$asset"

check_hash() {
    case "$system" in
        darwin) computed=$(system_tool shasum -a 256 < "$1") || return 1 ;;
        linux) computed=$(system_tool sha256sum < "$1") || return 1 ;;
    esac
    [ "${computed%% *}" = "$expected" ]
}

invalid_binary() {
    fail "cached executable is invalid: $binary. Remove that file and restart the client."
}

if [ -e "$binary" ] || [ -L "$binary" ]; then
    [ ! -L "$binary" ] && [ -f "$binary" ] && [ -x "$binary" ] || invalid_binary
    entry=$(permissions "$binary") || invalid_binary
    [ "${entry%% *}" = "$owner" ] && [ "$((0${entry#* } & 0022))" -eq 0 ] || invalid_binary
    check_hash "$binary" || invalid_binary
else
    temp=$(system_tool mktemp "$cache_dir/.$asset.XXXXXXXX")
    trap 'system_tool rm -f -- "$temp"' 0
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'exit 129' HUP
    system_tool curl --disable --fail --silent --location \
        --proto '=https' --proto-redir '=https' --connect-timeout 15 --max-time 100 \
        --output "$temp" "$url" 2>/dev/null || fail "download failed for $asset ($tag), curl exit $?"
    check_hash "$temp" || fail "download SHA-256 mismatch for $asset ($tag)"
    system_tool chmod 700 "$temp"
    system_tool mv -f -- "$temp" "$binary"
    trap - 0 INT TERM HUP
fi

exec "$binary" "$@"
