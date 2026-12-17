#!/usr/bin/env bash
# Copyright (c) 2026 René Jochum <rene@jochum.dev>
# This script is released into the public domain or under CC0-1.0.
# Use it however you want, no restrictions.

# shellcheck source=/dev/null
source .env

POOL="${RUNNER_POOL:-tmpfs}"
POOL_SOURCE="${RUNNER_POOL_SOURCE:-/mnt/tmpfs}"
TMPFS_SIZE="${RUNNER_TMPFS_SIZE:-40g}"
TMPFS_INCUS_REMOTE="${ICT_INCUS_REMOTE:-local-https}"
TMPFS_INCUS_PROJECT="${ICT_INCUS_PROJECT:-default}"

# The flavors garm-image.sh builds its runner images with, except that
# "custom" bridges onto this host's unmanaged br0 instead of vmbr0.
FLAVORS=(stable lts custom daily)
DEFAULT_FLAVOR="${ICT_FLAVOR:-daily}"
BRANCHES=(main develop)

# variant sets REPO, NESTED_POOL, BRIDGE and OVN for a flavor, the way
# garm-image.sh's variant() does for the images.
variant() {
    REPO=stable
    NESTED_POOL=default
    BRIDGE=""
    OVN=true

    case "$1" in
        stable) ;;
        lts) REPO=lts-7.0 ;;
        daily) REPO=daily ;;
        custom)
            NESTED_POOL=local
            BRIDGE=br0
            OVN=false
            ;;
        *) die "unknown flavor '$1', known: ${FLAVORS[*]}" ;;
    esac
}

ICTS=()
for flavor in "${FLAVORS[@]}"; do
    for branch in "${BRANCHES[@]}"; do
        ICTS+=("ict-${flavor}-dev01-${branch}")
    done
done

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

step() { echo "==> $*" >&2; }
warn() { echo "!!  $*" >&2; }
die() { echo "!!  $*" >&2; exit 1; }

# Narrows ICTS down to the one matching $1: a full name, "<flavor>-<branch>"
# like "custom-develop", or a bare branch like "develop", which selects the
# default flavor.
select_ict() {
    want=$1

    case "$want" in
        ict-*) name="$want" ;;
        *-*)   name="ict-${want%%-*}-dev01-${want#*-}" ;;
        *)     name="ict-${DEFAULT_FLAVOR}-dev01-${want}" ;;
    esac

    for known in "${ICTS[@]}"; do
        if [[ "$known" == "$name" ]]; then
            ICTS=("$name")
            return
        fi
    done

    die "unknown ICT '$1', known: ${ICTS[*]}"
}

cd "${ROOT}" || exit 1

export INCUS_REMOTE="${TMPFS_INCUS_REMOTE}"
export INCUS_PROJECT="${TMPFS_INCUS_PROJECT}"

create_ict() {
  name=$1
  flavor="${name#ict-}"
  flavor="${flavor%%-*}"
  variant "$flavor"

  apt_opts=(-f)
  if [[ -n "${APT_CACHER_NG:-}" ]]; then
      apt_opts+=(-a "${APT_CACHER_NG}")
  fi

  args=(-c "$HOME/.config/incus/client.crt" -n "$name" -r "${REPO}" -p "${NESTED_POOL}" -s "${POOL}" "${apt_opts[@]}")
  [[ "${OVN}" == "true" ]] && args+=(-o)
  [[ -n "${BRIDGE}" ]] && args+=(-b "${BRIDGE}")

  step "Creating $name (${flavor})"
  "${ROOT}/scripts/setup-nested-incus.sh" "${args[@]}"

  # ip, on the bridge the flavor uses
  iface="${BRIDGE:-eth0}"
  ip="$(incus list --format=json | jq -r --arg n "$name" --arg i "$iface" '.[] | select(.name == $n) | .state .network .[$i] .addresses .[] | select(.family == "inet") | .address')"

  # Local
  incus remote remove "$name" || true
  incus remote add "$name" "$ip" --accept-certificate

  # Token
  token="$(incus config trust add -q "${name}:dev01")"
  echo "$token"

  # On dev01
  incus --project=default exec dev01 -- sudo -i -u r3j0 incus remote remove "$name" 2>/dev/null || true
  incus --project=default exec dev01 -- sudo -i -u r3j0 incus remote add "$name" "$ip" --accept-certificate --token="${token}"
}

delete_ict() {
  name=$1

  step "Deleting $name"
  incus delete --force "$name" || warn "could not delete instance $name"

  # Local
  incus remote remove "$name" 2>/dev/null || true

  # On dev01
  incus --project=default exec dev01 -- sudo -i -u r3j0 incus remote remove "$name" 2>/dev/null || true
}

up() {
    # --- The ramdisk --------------------------------------------------------

    if mountpoint -q "${POOL_SOURCE}"; then
        step "${POOL_SOURCE} is already mounted"
    else
        step "Mounting ${TMPFS_SIZE} of tmpfs on ${POOL_SOURCE}"
        [[ -d "${POOL_SOURCE}" ]] || sudo -n mkdir -p "${POOL_SOURCE}"
        sudo -n mount -t tmpfs -o "size=${TMPFS_SIZE}" none "${POOL_SOURCE}"
    fi

    # --- The storage pool ---------------------------------------------------

    step "Creating storage pool ${POOL}"
    incus storage create "${INCUS_REMOTE}:${POOL}" dir source="${POOL_SOURCE}" 2>/dev/null || true

    # --- The nested Incus daemons -------------------------------------------

    for name in "${ICTS[@]}"; do
        create_ict "$name"
    done
}

down() {
    # --- The nested Incus daemons -------------------------------------------

    for name in "${ICTS[@]}"; do
        delete_ict "$name"
    done


    # --- The storage pool ---------------------------------------------------

    if [[ ${POOL} != "tmpfs" ]]; then
      return 0
    fi

    if [[ -n "${ONLY:-}" ]]; then
        step "Keeping storage pool ${POOL}, the other ICTs still use it"
        return
    fi

    step "Deleting storage pool ${POOL}"
    incus storage delete "${INCUS_REMOTE}:${POOL}" ||
        warn "pool ${POOL} stayed behind, whatever is left on it still uses it"
}

usage() {
    cat <<EOF
Usage: $(basename "$0") <up|down> [-n <ict>]

up      Mount the ramdisk, create the pool and the nested Incus daemons,
        registering each one as a remote here and on dev01.
down    Delete the nested Incus daemons, their remotes and the pool.
        Best effort, the ramdisk itself stays mounted.

-n      Only act on that one ICT: in full (ict-custom-dev01-develop), as
        "<flavor>-<branch>" (custom-develop), or as a bare branch (develop),
        which selects the default flavor (${DEFAULT_FLAVOR}). "down -n" keeps
        the pool.
EOF
}

cmd="${1:-}"
shift 2>/dev/null || true

while getopts ":n:h" opt; do
    case "$opt" in
        n) ONLY="$OPTARG" ;;
        h) usage; exit 0 ;;
        :) die "-$OPTARG needs an ICT name" ;;
        *) usage >&2; exit 1 ;;
    esac
done

# Without -n, act on every branch of the default flavor only.
if [[ -z "${ONLY:-}" ]]; then
    filtered=()
    for name in "${ICTS[@]}"; do
        [[ "$name" == "ict-${DEFAULT_FLAVOR}-"* ]] && filtered+=("$name")
    done
    ICTS=("${filtered[@]}")
else
    select_ict "$ONLY"
fi

case "$cmd" in
    up) up ;;
    down) down ;;
    -h | --help | help) usage ;;
    *)
        usage >&2
        exit 1
        ;;
esac
