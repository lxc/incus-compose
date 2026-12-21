#!/usr/bin/env bash
set -euo pipefail
# Copyright (c) 2026 René Jochum <rene@jochum.dev>
# This script is released into the public domain or under CC0-1.0.
# Use it however you want, no restrictions.

# Builds the image for a 3-node OVN + Incus cluster node. Unlike
# garm-image.sh, which bakes a fully configured standalone nested daemon into
# the image, this image carries OVN and Incus installed but unconfigured: a
# boot script (ovn-cluster-init) reads /etc/ovn-cluster/node.conf - pushed by
# scripts/ovn-cluster.sh or cloud-init after launch - and forms or joins the
# cluster from it. Peer IPs and join tokens cannot be known at build time,
# which is why the image cannot be pre-seeded the way the runner images are.
#
# The image deliberately omits what garm-image.sh adds for CI runners (runner
# user, Go toolchain, module cache, registry mirrors): a cluster node is
# infrastructure, not a job executor. scripts/ovn-cluster.sh drives it for
# local dev; a CI workflow that needs the runner toolchain on cluster nodes
# would extend this script.
#
# Three things are not obvious:
#
#   The OVN services are disabled after install. The package defaults start
#   a standalone ovn-central on boot, which would fight the clustered one
#   for the database once node.conf arrives and ovn-cluster-init reconfigures
#   it. Disabled here, enabled and started by ovn-cluster-init.
#
#   There is no incus-preseed.service. The standalone images pre-seed the
#   nested daemon with a fixed network and pool; a cluster node's Incus
#   configuration depends on its role (bootstrap vs join) and its peers'
#   addresses, none of which exist at build time. ovn-cluster-init.service
#   replaces it.
#
#   The ramdisk is kept from garm-image.sh. Cluster state on tmpfs means a
#   node restart loses its cluster membership - acceptable for ephemeral
#   dev/test clusters brought up and torn down together, but a persistent
#   cluster would need this removed.

if [[ -f .env ]]; then
    # shellcheck source=/dev/null
    source .env
fi

REMOTE="${CLUSTER_INCUS_REMOTE:-local}"
BASE_IMAGE="${CLUSTER_BASE_IMAGE:-images:debian/trixie/cloud}"
RAMDISK_SIZE="${CLUSTER_RAMDISK_SIZE:-12g}"
BUILDER="${CLUSTER_BUILDER:-ovn-cluster-image-builder}"
ALIAS="${CLUSTER_IMAGE_ALIAS:-ovn-cluster}"
APT_CACHER="${APT_CACHER_NG:-}"
APT_CACHER_PORT="${APT_CACHER_PORT:-3142}"
APT_PROXY=""

export INCUS_PROJECT="${CLUSTER_INCUS_PROJECT:-default}"

step() { echo "==> $*" >&2; }
warn() { echo "!!  $*" >&2; }
die() {
    echo "!!  $*" >&2
    exit 1
}

usage() {
    cat <<EOF
Usage: $(basename "$0") [-h]

Builds the OVN cluster node image as ${ALIAS} and deletes the builder
container. Launch three of them with scripts/ovn-cluster.sh up.

Environment:
  CLUSTER_INCUS_REMOTE    Incus remote to build on (default: ${REMOTE})
  CLUSTER_BASE_IMAGE      Container image to start from (default: ${BASE_IMAGE})
  CLUSTER_RAMDISK_SIZE    size= of the /var/lib/incus tmpfs (default: ${RAMDISK_SIZE})
  CLUSTER_BUILDER         Builder container name (default: ${BUILDER})
  CLUSTER_IMAGE_ALIAS     Published image alias (default: ${ALIAS})
  INCUS_PROJECT           Project to build and publish in (default: ${INCUS_PROJECT})
  APT_CACHER_NG           apt-cacher-ng host or URL (default: ${APT_CACHER:-<none>})
  APT_CACHER_PORT         Port to assume for it (default: ${APT_CACHER_PORT})
EOF
}

if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
    usage
    exit 0
fi

# Normalise the cacher into a URL, the same rules garm-image.sh uses.
if [[ -n "${APT_CACHER}" ]]; then
    APT_PROXY="${APT_CACHER%/}"
    if [[ "${APT_PROXY}" != http://* && "${APT_PROXY}" != https://* ]]; then
        APT_PROXY="http://${APT_PROXY}"
    fi
    if [[ ! "${APT_PROXY}" =~ :[0-9]+$ ]]; then
        APT_PROXY="${APT_PROXY}:${APT_CACHER_PORT}"
    fi
fi

REPO_URL="https://pkgs.zabbly.com/incus/stable"
if [[ -n "${APT_PROXY}" ]]; then
    # apt-cacher-ng's remap: it fetches, and caches, the https repo for us.
    REPO_URL="${APT_PROXY}/HTTPS///${REPO_URL#https://}"
fi

INSTALL_SCRIPT=$(
    cat <<'EOF'
#!/bin/bash
set -euo pipefail

export DEBIAN_FRONTEND=noninteractive

APT_PROXY="APT_PROXY_PLACEHOLDER"
REPO_URL="REPO_URL_PLACEHOLDER"
RAMDISK_SIZE="RAMDISK_SIZE_PLACEHOLDER"
IMAGE_NAME="IMAGE_NAME_PLACEHOLDER"

if [[ -n "${APT_PROXY}" ]]; then
    proxy_host="${APT_PROXY#*://}"
    proxy_host="${proxy_host%%:*}"

    # The Zabbly URI points at the cacher itself, and without the exception apt
    # asks it to proxy to itself, which answers "503 Host not found".
    cat >/etc/apt/apt.conf.d/00proxy <<PROXY_EOF
Acquire::http::Proxy "${APT_PROXY}";
Acquire::http::Proxy::${proxy_host} "DIRECT";
PROXY_EOF
fi

echo "==> Installing the base packages"
apt-get update -q
apt-get install -y -q curl gpg ca-certificates git jq sudo pigz

echo "==> Installing OVN"
apt-get install -y -q ovn-host ovn-central

# Cluster nodes start OVN from ovn-cluster-init once node.conf arrives, not
# from the package defaults - a standalone ovn-central on every node would
# fight the clustered one for the database.
systemctl disable --now ovn-central ovn-host 2>/dev/null || true

echo "==> Adding the Incus repository"
mkdir -p /etc/apt/keyrings/
curl -fsSL https://pkgs.zabbly.com/key.asc -o /etc/apt/keyrings/zabbly.asc

cat > /etc/apt/sources.list.d/zabbly-incus.sources <<SOURCES_EOF
Enabled: yes
Types: deb
URIs: ${REPO_URL}
Suites: $(. /etc/os-release && echo "${VERSION_CODENAME}")
Components: main
Architectures: $(dpkg --print-architecture)
Signed-By: /etc/apt/keyrings/zabbly.asc
SOURCES_EOF

apt-get update -q

# apt-get update only warns when a repository fails, and Debian ships an Incus
# of its own - without this an unreachable Zabbly silently installs the wrong
# one. Captured rather than piped: grep -q would SIGPIPE apt-cache and pipefail
# reports that as the pipeline's status.
policy="$(apt-cache policy incus-base)"
if ! grep -q zabbly <<<"${policy}"; then
    echo "Error: the Zabbly repository is not usable, incus-base would come from Debian instead" >&2
    echo "${policy}" >&2
    exit 1
fi

apt-get install -y -q incus-base

# The daemon must not touch /var/lib/incus before incus-ramdisk.service has put
# the tmpfs there. The socket is therefore not masked - a masked unit refuses
# even dependency starts, which left the daemon down entirely - but ordered
# after the ramdisk by the drop-in written next to incus-ramdisk.service.
mkdir -p /etc/systemd/system/incus.socket.d
cat >/etc/systemd/system/incus.socket.d/10-ramdisk.conf <<'DROPIN_EOF'
[Unit]
Requires=incus-ramdisk.service
After=incus-ramdisk.service
DROPIN_EOF

# AppArmor conflicts with the nested daemon's own profiles, and this image only
# ever runs inside a container where the host's AppArmor already applies.
systemctl disable --now apparmor >/dev/null 2>&1 || true
systemctl mask apparmor >/dev/null 2>&1 || true

echo "==> Installing the OVN cluster init"

# Cluster nodes carry no preseed and no standalone OVN config. Instead this
# script reads /etc/ovn-cluster/node.conf - pushed by scripts/ovn-cluster.sh
# or cloud-init after launch - and forms or joins a 3-node OVN DB + Incus
# cluster. The node conf is deliberately not baked into the image: peer IPs
# and join tokens only exist once the orchestrator has launched all three
# containers and picked their addresses.
#
# node.conf format:
#   ROLE=bootstrap|join
#   NODE_NAME=node1|node2|node3
#   NODE_IP=<this node's address on the cluster network>
#   PEER_IPS="<ip1> <ip2> <ip3>"   (all three, space separated)
#   INCUS_JOIN_TOKEN=<token>        (join nodes only)
#
# Bootstrap writes /etc/ovn-cluster/tokens.env with INCUS_JOIN_TOKEN_node2
# and INCUS_JOIN_TOKEN_node3 for the orchestrator to pick up and push to the
# join nodes. Storage pools and profiles are created by the orchestrator
# after all nodes have joined: a clustered dir pool needs a --target per
# member before it can be finalised, and that coordination cannot happen
# from inside a node.

mkdir -p /etc/ovn-cluster

cat >/usr/local/sbin/ovn-cluster-init <<'CLUSTER_INIT_EOF'
#!/bin/bash
set -euo pipefail

CONF=/etc/ovn-cluster/node.conf
TOKENS=/etc/ovn-cluster/tokens.env

log() { echo "ovn-cluster-init: $*" >&2; }
die() { log "$*"; exit 1; }

# Wait for the orchestrator to push the node conf. A cluster node booted
# without one (wrong image, missed push) should sit here rather than start a
# standalone daemon that can never join the cluster.
waited=0
until [[ -f "${CONF}" ]]; do
    if [[ "${waited}" -ge 300 ]]; then
        die "${CONF} never appeared"
    fi
    waited=$((waited + 1))
    sleep 1
done

# shellcheck source=/dev/null
source "${CONF}"

: "${ROLE:?ROLE missing from ${CONF}}"
: "${NODE_NAME:?NODE_NAME missing from ${CONF}}"
: "${NODE_IP:?NODE_IP missing from ${CONF}}"
: "${PEER_IPS:?PEER_IPS missing from ${CONF}}"

read -r PEER1 PEER2 PEER3 <<<"${PEER_IPS}"
: "${PEER1:?PEER_IPS must list three addresses}"
: "${PEER2:?PEER_IPS must list three addresses}"
: "${PEER3:?PEER_IPS must list three addresses}"

NB_DB="tcp:${PEER1}:6641,tcp:${PEER2}:6641,tcp:${PEER3}:6641"
SB_DB="tcp:${PEER1}:6642,tcp:${PEER2}:6642,tcp:${PEER3}:6642"

log "role=${ROLE} node=${NODE_NAME} ip=${NODE_IP} peers=${PEER_IPS}"

# --- OVN central --------------------------------------------------------
#
# The bootstrap node starts the NB/SB clustered databases from scratch; join
# nodes point at the bootstrap to clone them. Both use the same northd
# connection string - every node lists all three DB addresses.
#
# OVN startup is deliberately non-fatal: without the openvswitch kernel module
# loaded on the host, ovn-host and ovs-vsctl fail inside the container, but
# the Incus cluster can still form and be tested. scripts/ovn-cluster.sh
# checks for the module on the host before launching; this is the safety net
# for when it was missed.

ovn_ctl_opts="--db-nb-addr=${NODE_IP} --db-nb-create-insecure-remote=yes --db-sb-addr=${NODE_IP} --db-sb-create-insecure-remote=yes --db-nb-cluster-local-addr=${NODE_IP} --db-sb-cluster-local-addr=${NODE_IP} --ovn-northd-nb-db=${NB_DB} --ovn-northd-sb-db=${SB_DB}"

if [[ "${ROLE}" == "join" ]]; then
    # Join nodes clone the databases from the bootstrap. Wait for its NB DB
    # to accept connections before starting ovn-central, which would
    # otherwise fail and leave the node dead on arrival.
    log "waiting for bootstrap OVN NB DB at ${PEER1}:6641"
    waited=0
    until timeout 2 bash -c "</dev/tcp/${PEER1}/6641" 2>/dev/null; do
        if [[ "${waited}" -ge 120 ]]; then
            log "WARNING: bootstrap OVN NB DB at ${PEER1}:6641 never came up, starting ovn-central anyway"
            break
        fi
        waited=$((waited + 1))
        sleep 1
    done

    ovn_ctl_opts+=" --db-nb-cluster-remote-addr=${PEER1} --db-sb-cluster-remote-addr=${PEER1}"
fi

cat >/etc/default/ovn-central <<OVN_CENTRAL_EOF
OVN_CTL_OPTS="${ovn_ctl_opts}"
OVN_CENTRAL_EOF

systemctl enable ovn-central ovn-host 2>/dev/null || true
systemctl start ovn-central 2>&1 || log "WARNING: ovn-central failed to start"
systemctl start ovn-host 2>&1 || log "WARNING: ovn-host failed to start (openvswitch module loaded on host?)"

# --- Open vSwitch -------------------------------------------------------

ovs-vsctl set open_vswitch . \
    external_ids:ovn-remote="${SB_DB}" \
    external_ids:ovn-encap-type=geneve \
    external_ids:ovn-encap-ip="${NODE_IP}" 2>&1 || \
    log "WARNING: ovs-vsctl failed (OVS not running - openvswitch module loaded on host?)"

# --- Incus cluster ------------------------------------------------------

incus admin waitready --timeout=120

if [[ "${ROLE}" == "bootstrap" ]]; then
    cat >/tmp/incus-cluster-preseed.yaml <<PRESEED_EOF
config:
  core.https_address: "${NODE_IP}:8443"
cluster:
  server_name: "${NODE_NAME}"
  enabled: true
PRESEED_EOF

    incus admin init --preseed </tmp/incus-cluster-preseed.yaml
    rm -f /tmp/incus-cluster-preseed.yaml

    # Hand the join tokens to the orchestrator. It reads this file, pushes
    # each token to the matching join node's node.conf, and deletes it.
    tok2="$(incus cluster add node2 --quiet)"
    tok3="$(incus cluster add node3 --quiet)"
    cat >"${TOKENS}" <<TOKENS_EOF
INCUS_JOIN_TOKEN_node2=${tok2}
INCUS_JOIN_TOKEN_node3=${tok3}
TOKENS_EOF
    chmod 600 "${TOKENS}"
    log "bootstrap done, join tokens in ${TOKENS}"
else
    : "${INCUS_JOIN_TOKEN:?INCUS_JOIN_TOKEN missing from ${CONF}}"

    cat >/tmp/incus-cluster-preseed.yaml <<PRESEED_EOF
config:
  core.https_address: "${NODE_IP}:8443"
cluster:
  enabled: true
  server_address: "${NODE_IP}:8443"
  cluster_token: "${INCUS_JOIN_TOKEN}"
PRESEED_EOF

    incus admin init --preseed </tmp/incus-cluster-preseed.yaml
    rm -f /tmp/incus-cluster-preseed.yaml
    log "joined the Incus cluster"
fi

# Point Incus at the clustered OVN northbound database. Every node uses the
# same three-address list so any of them can serve as the OVN chassis.
incus config set network.ovn.northbound_connection "${NB_DB}"

log "done"
CLUSTER_INIT_EOF

chmod 755 /usr/local/sbin/ovn-cluster-init

cat >/etc/systemd/system/ovn-cluster-init.service <<UNIT_EOF
[Unit]
Description=Form or join the 3-node OVN + Incus cluster
After=incus.socket incus-ramdisk.service network-online.target
Wants=network-online.target
Requires=incus.socket

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/sbin/ovn-cluster-init

[Install]
WantedBy=multi-user.target
UNIT_EOF

echo "==> Installing the ramdisk unit"

cat >/etc/systemd/system/incus-ramdisk.service <<UNIT_EOF
[Unit]
Description=Mount the Incus state in a ramdisk
DefaultDependencies=no
Before=incus.socket
After=local-fs.target

[Service]
Type=oneshot
RemainAfterExit=yes
# size= is not optional: an unsized tmpfs takes half of the host's RAM.
ExecStart=/bin/mount -t tmpfs -o size=${RAMDISK_SIZE},nr_inodes=1m tmpfs /var/lib/incus

[Install]
WantedBy=incus.socket
UNIT_EOF

systemctl enable incus.socket incus-ramdisk.service ovn-cluster-init.service

echo "==> Stamping the image"

cat >/etc/ovn-cluster-image <<STAMP_EOF
image: ${IMAGE_NAME}
built: $(date -u +%Y-%m-%dT%H:%M:%SZ)
script: scripts/ovn-cluster-node.sh
STAMP_EOF

echo "==> Clearing the cloud-init state"
cloud-init clean --logs --seed >/dev/null 2>&1 ||
    rm -rf /var/lib/cloud/instance /var/lib/cloud/instances

echo "==> The image is ready"
EOF
)

# The project is taken from INCUS_PROJECT, which incus applies to every
# command. An unknown project only surfaces at the very end, when the image
# alias is looked up, so check it before spending minutes on the build.
check_project() {
    if [[ -z "${INCUS_PROJECT:-}" || "${INCUS_PROJECT}" == "default" ]]; then
        return
    fi

    incus project show "${REMOTE}:${INCUS_PROJECT}" >/dev/null 2>&1 ||
        die "project '${INCUS_PROJECT}' does not exist on remote '${REMOTE}'"
}

check_project

step "Image: ovn-cluster, ${RAMDISK_SIZE} ramdisk"
incus delete --force "${REMOTE}:${BUILDER}" >/dev/null 2>&1 || true

step "Launching ${BUILDER}"
incus launch "${BASE_IMAGE}" "${REMOTE}:${BUILDER}"

step "Waiting for its network"
for _ in {1..60}; do
    if incus exec "${REMOTE}:${BUILDER}" -- getent hosts deb.debian.org >/dev/null 2>&1; then
        break
    fi
    sleep 1
done

step "Installing into ${BUILDER}, this takes a few minutes"
# Written to a file and then run, rather than piped into bash -s: bash
# reads a -s script from stdin, so any command in it that reads stdin
# would swallow the rest of the script and the tail would silently not
# run.
echo "${INSTALL_SCRIPT}" |
    sed -e "s|REPO_URL_PLACEHOLDER|${REPO_URL}|g" \
        -e "s|APT_PROXY_PLACEHOLDER|${APT_PROXY}|g" \
        -e "s|RAMDISK_SIZE_PLACEHOLDER|${RAMDISK_SIZE}|g" \
        -e "s|IMAGE_NAME_PLACEHOLDER|${ALIAS}|g" |
    incus exec "${REMOTE}:${BUILDER}" -- bash -c 'cat >/tmp/install.sh'
incus exec "${REMOTE}:${BUILDER}" -- bash /tmp/install.sh

step "Stopping ${BUILDER}"
incus stop "${REMOTE}:${BUILDER}"

step "Publishing as ${ALIAS}"
incus image delete "${REMOTE}:${ALIAS}" >/dev/null 2>&1 || true
# The destination is spelled out: without it incus publishes to the
# *default* remote, not the one the builder lives on, and the alias lookup
# then fails against whatever project that other server happens to have.
incus publish "${REMOTE}:${BUILDER}" "${REMOTE}:" --alias "${ALIAS}"

step "Deleting ${BUILDER}"
incus delete --force "${REMOTE}:${BUILDER}"

step "Done: ${ALIAS}"
