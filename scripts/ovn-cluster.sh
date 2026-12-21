#!/usr/bin/env bash
set -euo pipefail
# Copyright (c) 2026 René Jochum <rene@jochum.dev>
# This script is released into the public domain or under CC0-1.0.
# Use it however you want, no restrictions.

# Brings up a 3-node OVN + Incus cluster on the local Incus host, for testing
# incus-compose against a clustered OVN backend. Each node is a privileged
# container launched from the ovn-cluster image (built by
# scripts/ovn-cluster-node.sh); the containers form both the OVN
# northbound/southbound database cluster and the Incus cluster on first boot.
#
# The dance, because peer IPs and join tokens cannot be known at image build
# time:
#
#   1. Launch all three containers on a dedicated managed network with static
#      IPs, but with no node.conf - the cluster-init service inside each sits
#      waiting for one.
#   2. Push node1's conf (ROLE=bootstrap, no token). It forms the OVN DB
#      cluster and the Incus cluster, then writes join tokens for node2 and
#      node3 to /etc/ovn-cluster/tokens.env.
#   3. Pull the tokens, push node2's and node3's confs (ROLE=join, each with
#      its Incus join token). They clone the OVN DBs from node1 and join the
#      Incus cluster.
#   4. Once all three have joined, create the OVN uplink bridge, seed a
#      network=none OVN network on node1 for capability detection, and trust
#      the local client certificate on all three so the cluster is reachable
#      over HTTPS.
#
# Static IPs are not optional: OVN's DB cluster and Incus's cluster both need
# stable peer addresses, and DHCP leases on a dev machine are not stable
# enough to build that on.
#
# OVN networks on a cluster refuse to create without an allowed uplink ("No
# allowed uplink networks in project": an unset network key makes Incus
# auto-select one, and with none allowed that fails), so up also creates one
# uplink bridge in the default project with OVN ranges - the shape
# setup-nested-incus.sh preseeds on standalone nodes, and the one
# incus-compose adopts automatically. Geneve tunnels between the three
# containers run over the cluster network itself - the container IPs are the
# encap IPs - so cross-chassis logical switches, ACLs and DNS all work
# without external connectivity. The uplink bridge carries no external
# interface: outbound access for instances remains a separate concern.

if [[ -f .env ]]; then
    # shellcheck source=/dev/null
    source .env
fi

REMOTE="${OVN_CLUSTER_REMOTE:-local}"
IMAGE="${OVN_CLUSTER_IMAGE:-ovn-cluster}"
NETWORK="${OVN_CLUSTER_NETWORK:-ovn-cluster0}"
NETWORK_ADDRESS="${OVN_CLUSTER_NETWORK_ADDRESS:-10.200.0.1/24}"
NETWORK_DHCP_RANGE="${OVN_CLUSTER_DHCP_RANGE:-10.200.0.100-10.200.0.200}"
PROJECT="${OVN_CLUSTER_PROJECT:-default}"

UPLINK="${OVN_CLUSTER_UPLINK:-ic-ovn-uplink0}"
UPLINK_ADDRESS="${OVN_CLUSTER_UPLINK_ADDRESS:-10.202.0.1/23}"
UPLINK_DHCP_RANGE="${OVN_CLUSTER_UPLINK_DHCP_RANGE:-10.202.0.65-10.202.0.254}"
UPLINK_OVN_RANGE="${OVN_CLUSTER_UPLINK_OVN_RANGE:-10.202.1.1-10.202.1.254}"

NODE_IPS=(10.200.0.11 10.200.0.12 10.200.0.13)
NODE_NAMES=(node1 node2 node3)

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

step() { echo "==> $*" >&2; }
warn() { echo "!!  $*" >&2; }
die() {
    echo "!!  $*" >&2
    exit 1
}

export INCUS_REMOTE="${REMOTE}"
export INCUS_PROJECT="${PROJECT}"

# inc runs an incus command against a cluster node.
inc() {
    local node="$1"
    shift
    incus exec "${node}" -- "$@"
}

usage() {
    cat <<EOF
Usage: $(basename "$0") <up|down|status> [-h]

up      Build the image if missing, create the network, launch three nodes,
        form the OVN DB + Incus cluster, configure storage and the OVN
        uplink, and seed OVN.
down    Delete the three nodes and the network.
status  Show cluster membership and OVN chassis status.
logs    Show cluster-init journal from all three nodes.

Environment:
  OVN_CLUSTER_REMOTE       Incus remote (default: ${REMOTE})
  OVN_CLUSTER_IMAGE        Image to launch from (default: ${IMAGE})
  OVN_CLUSTER_NETWORK      Managed network name (default: ${NETWORK})
  OVN_CLUSTER_NETWORK_ADDRESS  Network CIDR (default: ${NETWORK_ADDRESS})
  OVN_CLUSTER_PROJECT      Incus project (default: ${PROJECT})
  OVN_CLUSTER_UPLINK       Uplink bridge name (default: ${UPLINK})
  OVN_CLUSTER_UPLINK_ADDRESS    Uplink bridge CIDR (default: ${UPLINK_ADDRESS})
  OVN_CLUSTER_UPLINK_DHCP_RANGE Uplink DHCP range (default: ${UPLINK_DHCP_RANGE})
  OVN_CLUSTER_UPLINK_OVN_RANGE  Uplink OVN ranges (default: ${UPLINK_OVN_RANGE})
EOF
}

# --- host requirements ----------------------------------------------------

# OVN inside the containers needs the openvswitch kernel module on the host -
# containers share the host kernel. Without it ovn-host and ovs-vsctl fail
# inside every node and the cluster is useless.
#
# Checks /sys/module rather than parsing lsmod: on NixOS and in nix-shell
# environments lsmod can resolve to a binary that reads from a different
# module tree than the running kernel.
check_openvswitch() {
    if [[ -d /sys/module/openvswitch ]]; then
        return
    fi

    die "openvswitch kernel module is not loaded on the host.
Load it with:
  sudo modprobe openvswitch
  echo openvswitch | sudo tee /etc/modules-load.d/50-openvswitch.conf"
}

# --- image ----------------------------------------------------------------

ensure_image() {
    if incus image show "${IMAGE}" >/dev/null 2>&1; then
        step "Image ${IMAGE} exists"
        return
    fi

    step "Image ${IMAGE} not found, building it"
    "${ROOT}/scripts/ovn-cluster-node.sh"
}

# --- network --------------------------------------------------------------

ensure_network() {
    if incus network show "${NETWORK}" >/dev/null 2>&1; then
        step "Network ${NETWORK} exists"
        return
    fi

    step "Creating network ${NETWORK} (${NETWORK_ADDRESS})"
    incus network create "${NETWORK}" \
        ipv4.address="${NETWORK_ADDRESS}" \
        ipv4.nat=true \
        ipv6.address=none \
        ipv4.dhcp.ranges="${NETWORK_DHCP_RANGE}"
}

delete_network() {
    if ! incus network delete "${NETWORK}" 2>/dev/null; then
        warn "network ${NETWORK} stayed behind - delete it manually after nodes are gone:"
        warn "  incus network delete ${NETWORK}"
    fi
}

# --- nodes ------------------------------------------------------------------

launch_node() {
    local name="$1" ip="$2"

    if incus info "${name}" >/dev/null 2>&1; then
        step "${name} already exists"
        return
    fi

    step "Launching ${name} (${ip})"
    incus launch "${IMAGE}" "${name}" \
        -c security.nesting=true \
        -c security.privileged=true \
        --network "${NETWORK}" \
        --device eth0,ipv4.address="${ip}"
}

delete_node() {
    local name="$1"
    incus delete --force "${name}" 2>/dev/null || true
}

# push_conf writes /etc/ovn-cluster/node.conf into a node. The cluster-init
# service inside is polling for this file; once it appears the node proceeds
# to form or join the cluster on its own.
push_conf() {
    local name="$1" role="$2" ip="$3" token="${4:-}"
    local peer_ips="${NODE_IPS[*]}"

    step "Pushing ${role} conf to ${name}"
    local conf="ROLE=${role}
NODE_NAME=${name}
NODE_IP=${ip}
PEER_IPS=\"${peer_ips}\""

    if [[ -n "${token}" ]]; then
        conf+="
INCUS_JOIN_TOKEN=${token}"
    fi

    echo "${conf}" | inc "${name}" bash -c 'cat > /etc/ovn-cluster/node.conf'
}

# wait_for_file polls until a file exists inside a node.
wait_for_file() {
    local name="$1" path="$2" timeout="${3:-120}"
    local waited=0

    until inc "${name}" test -f "${path}" 2>/dev/null; do
        if [[ "${waited}" -ge "${timeout}" ]]; then
            die "${path} never appeared on ${name}"
        fi
        waited=$((waited + 1))
        sleep 1
    done
}

# pull_tokens reads the join tokens the bootstrap node wrote and prints them
# space-separated: "<token2> <token3>".
pull_tokens() {
    inc node1 cat /etc/ovn-cluster/tokens.env |
        sed -n 's/^INCUS_JOIN_TOKEN_node[0-9]=//p' |
        tr '\n' ' '
}

# --- cluster formation -------------------------------------------------------

# show_node_logs dumps the cluster-init journal from each node. Called when
# cluster formation fails - the orchestrator otherwise times out blind.
show_node_logs() {
    for name in "${NODE_NAMES[@]}"; do
        echo "--- ${name} ---" >&2
        inc "${name}" journalctl -u ovn-cluster-init --no-pager -n 30 2>/dev/null >&2 || \
            echo "(no logs)" >&2
        echo >&2
    done
}

wait_for_cluster() {
    step "Waiting for all three nodes to join the Incus cluster"
    local waited=0

    # Count members via JSON - `-c name` on CSV is parsed as character
    # shorthands (-c n -c a -c m -c e) and fails on 'e'.
    until [[ "$(inc node1 incus cluster list --format json 2>/dev/null | jq 'length' 2>/dev/null || echo 0)" -eq 3 ]]; do
        if [[ "${waited}" -ge 180 ]]; then
            echo "" >&2
            warn "cluster did not reach 3 members - cluster-init logs:"
            show_node_logs
            die "cluster did not reach 3 members"
        fi
        waited=$((waited + 1))
        sleep 2
    done

    step "All three nodes are cluster members"
    inc node1 incus cluster list
}

# configure_cluster sets up storage and the default profile after all nodes
# have joined. The profile carries security.nesting and security.privileged so
# every container launched inside the cluster can itself nest - 3-layer
# incus-in-incus-in-incus for CI: host -> cluster node -> nested Incus ->
# test container -> its own nested Incus.
#
# Storage is a clustered dir pool: each member needs its own --target pass
# before the pool can be finalised, because a dir pool is local to each member.
configure_cluster() {
    step "Creating the clustered storage pool"

    for name in "${NODE_NAMES[@]}"; do
        inc node1 incus storage create default dir --target="${name}" 2>/dev/null || true
    done

    inc node1 incus storage create default dir 2>/dev/null || true

    step "Configuring the default profile"
    inc node1 incus profile device add default root disk path=/ pool=default 2>/dev/null || true

    # 3-layer nesting: containers launched inside the cluster get nesting and
    # privileged so they can run their own nested Incus daemon. The cluster
    # nodes themselves are already privileged+nesting (set at launch on the
    # host); this extends the same flags one level deeper.
    inc node1 incus profile set default security.nesting=true
    inc node1 incus profile set default security.privileged=true

    # The API must answer on every address, not just the cluster member
    # address: what runs inside instances (ic-dns, the e2e fixtures) reaches
    # it through their bridge gateway, which refuses the connection while the
    # daemon binds only the member address. core.https_address is
    # member-local, so each node gets its own pass; cluster traffic keeps
    # using cluster.https_address.
    step "Listening on all addresses for the API"
    for name in "${NODE_NAMES[@]}"; do
        inc node1 incus config set core.https_address='[::]:8443' --target="${name}"
    done
}

# configure_uplink creates the OVN uplink inside the cluster: a bridge in the
# default project with OVN ranges, the shape setup-nested-incus.sh preseeds on
# standalone nodes. OVN networks refuse to create on a cluster without an
# allowed uplink, and incus-compose adopts the only default-project bridge
# with ovn.ranges automatically. Like the storage pool a bridge is
# member-local, so each member gets its own --target pass before the global
# create finalises it. No external interface is set - outbound from instances
# stays the separate concern the header comment describes.
configure_uplink() {
    if inc node1 incus network show "${UPLINK}" >/dev/null 2>&1; then
        step "Uplink network ${UPLINK} exists"
        return
    fi

    step "Creating the OVN uplink ${UPLINK} (${UPLINK_ADDRESS})"
    for name in "${NODE_NAMES[@]}"; do
        inc node1 incus network create "${UPLINK}" --type=bridge --target="${name}" 2>/dev/null || true
    done

    inc node1 incus network create "${UPLINK}" --type=bridge \
        ipv4.address="${UPLINK_ADDRESS}" \
        ipv6.address=none \
        ipv4.nat=true \
        ipv4.dhcp.ranges="${UPLINK_DHCP_RANGE}" \
        ipv4.ovn.ranges="${UPLINK_OVN_RANGE}"
}

# seed_ovn creates a permanent network=none OVN network so the capability
# check has something to find instead of creating and deleting one - the same
# seed setup-nested-incus.sh leaves on standalone nodes. network=none needs no
# uplink: the logical switch is isolated, Geneve tunnels between chassis run
# over the cluster network.
seed_ovn() {
    step "Seeding a network=none OVN network for capability detection"
    inc node1 incus network create ic-ovn-seed --type=ovn network=none 2>/dev/null || true
}

trust_client() {
    local cert="${HOME}/.config/incus/client.crt"

    if [[ ! -f "${cert}" ]]; then
        warn "no client certificate at ${cert}, skipping trust setup"
        warn "run: incus remote generate-certificate"
        return
    fi

    for name in "${NODE_NAMES[@]}"; do
        step "Trusting client certificate on ${name}"
        incus file push "${cert}" "${name}/root/client.crt"
        inc "${name}" incus config trust add-certificate /root/client.crt --restricted=false 2>/dev/null || true
        inc "${name}" rm -f /root/client.crt
    done
}

print_access() {
    cat <<EOF

==> Cluster is up. Add remotes:

EOF
    for i in "${!NODE_NAMES[@]}"; do
        local name="${NODE_NAMES[$i]}"
        local ip="${NODE_IPS[$i]}"
        echo "  incus remote add ${name} https://${ip}:8443 --accept-certificate"
    done
    cat <<EOF

  incus remote add cluster https://${NODE_IPS[0]}:8443 --accept-certificate

==> Or use any node directly: incus exec node1 -- incus cluster list
EOF
}

# --- commands ----------------------------------------------------------------

up() {
    check_openvswitch
    ensure_image
    ensure_network

    for i in "${!NODE_NAMES[@]}"; do
        launch_node "${NODE_NAMES[$i]}" "${NODE_IPS[$i]}"
    done

    step "Waiting for nodes to boot and cluster-init to start polling"
    sleep 5

    # Bootstrap first - it forms both clusters and mints the join tokens.
    push_conf node1 bootstrap "${NODE_IPS[0]}"

    step "Waiting for bootstrap to write join tokens"
    wait_for_file node1 /etc/ovn-cluster/tokens.env 180

    read -r tok2 tok3 <<<"$(pull_tokens)"

    push_conf node2 join "${NODE_IPS[1]}" "${tok2}"
    push_conf node3 join "${NODE_IPS[2]}" "${tok3}"

    wait_for_cluster
    configure_cluster
    configure_uplink
    seed_ovn
    trust_client
    print_access
}

down() {
    for name in "${NODE_NAMES[@]}"; do
        step "Deleting ${name}"
        delete_node "${name}"
    done

    delete_network

    for name in "${NODE_NAMES[@]}"; do
        incus remote remove "${name}" 2>/dev/null || true
    done
    incus remote remove cluster 2>/dev/null || true
}

status() {
    step "Incus cluster members (from node1):"
    inc node1 incus cluster list 2>/dev/null || warn "node1 not reachable"

    echo
    step "OVN chassis (from node1):"
    inc node1 ovs-vsctl show 2>/dev/null || warn "OVS not reachable on node1"

    echo
    step "OVN NB DB cluster status (from node1):"
    inc node1 ovn-appctl -t /run/ovn/ovnnb_db.ctl cluster/status 2>/dev/null || \
        warn "OVN NB DB not reachable on node1"
}

logs() {
    show_node_logs
}

# --- main --------------------------------------------------------------------

cmd="${1:-}"
shift 2>/dev/null || true

case "${cmd}" in
    up) up ;;
    down) down ;;
    status) status ;;
    logs) logs ;;
    -h|--help|help) usage ;;
    *)
        usage >&2
        exit 1
        ;;
esac
