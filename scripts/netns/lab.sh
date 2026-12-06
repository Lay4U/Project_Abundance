#!/usr/bin/env bash
# scripts/netns/lab.sh - R2-E SIMULATED multi-network lab on Linux network namespaces.
#
# SIMULATED: home networks are emulated with iptables NAT inside network namespaces
# on one Linux host. Nothing leaves the host: the simulated internet is a bridge in
# its own namespace with no uplink. Homes use private ranges (10.20.0.0/16,
# 100.64.0.0/10). The internet segment uses 11.42.0.0/24 on purpose: libp2p treats
# documentation ranges (TEST-NET-1/2/3) as unroutable, so hole punching and AutoNAT
# would never start on them. In N3 node namespaces may only reach the lab ranges.
# See docs/verification/R2-E.md.
#
# Usage:
#   sudo -E bash scripts/netns/lab.sh          run the lab (root; ip, iptables, jq, go)
#   LAB_DRY_RUN=1 bash scripts/netns/lab.sh    print every command, change nothing
# Environment:
#   LAB_ONLY="N1 N2 N3 N4 N6 N7"  scenarios to run (N5 is reported from the N1 run)
#   LAB_SYNC_WAIT=240              seconds to wait for convergence
#   LAB_OUT=DIR                    results directory (default: ./netlab-out)
#   LAB_BIN, LAB_SEED              prebuilt abundance and seed binaries (else built here)
#   LAB_KEEP=1                     keep the work directory (node data) after the run
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
LAB_DRY_RUN=${LAB_DRY_RUN:-0}
LAB_OUT=${LAB_OUT:-$ROOT/netlab-out}
LAB_SYNC_WAIT=${LAB_SYNC_WAIT:-240}
LAB_ONLY=${LAB_ONLY:-"N1 N2 N3 N4 N6 N7"}
LAB_KEEP=${LAB_KEEP:-0}
WORK=${LAB_WORK:-$(mktemp -d "${RUNNER_TEMP:-/tmp}/netlab.XXXXXX")}
LAB_BIN=${LAB_BIN:-}
LAB_SEED=${LAB_SEED:-}

RELAY_IP=11.42.0.10
PUB_IP=11.42.0.40
# Observer nodes: libp2p only trusts an observed (NAT-mapped) address once 4 distinct
# peers report it (observedaddrs.ActivationThresh), and hole punching starts only after
# the host has such a public address. Relay and pub alone are 2 observers.
OBS1_IP=11.42.0.50
OBS2_IP=11.42.0.51
INET_GW=11.42.0.1
CARRIER_WAN_IP=11.42.0.30
declare -A WAN_IP=([eim]=11.42.0.21 [prc]=11.42.0.22 [sym]=11.42.0.23 [prb]=11.42.0.24 [late]=11.42.0.25)
declare -A LAN_OCT=([eim]=1 [prc]=2 [sym]=3 [cgn]=4 [prb]=5 [late]=6)
declare -A NAT_KIND=([eim]=eim [prc]=prc [sym]=sym [prb]=prc [late]=prc)
declare -A NODE_NS PIDS START_ARGS
NS_ALL=()
SCN=""
# Partition groups (N7). The relay sits with G1, so G2 cannot reach it at all.
G1_NS=(lab-relay lab-pub lab-obs1 lab-r-eim lab-n-eim lab-r-prc lab-n-prc)
G2_NS=(lab-obs2 lab-r-sym lab-n-sym lab-carrier lab-r-cgn lab-n-cgn lab-r-prb lab-n-prb)
G1_PUB=("$RELAY_IP" "$PUB_IP" "$OBS1_IP" 11.42.0.21 11.42.0.22)
G2_PUB=("$OBS2_IP" 11.42.0.23 "$CARRIER_WAN_IP" 11.42.0.24)

log() { printf '[lab %s] %s\n' "$(date -u +%H:%M:%S)" "$*" >&2; }
dry() { [[ $LAB_DRY_RUN == 1 ]]; }
now_ms() { date +%s%3N; }
selected() { [[ " $LAB_ONLY " == *" $1 "* ]]; }
data_dir() { echo "$WORK/$SCN/data/$1"; }

# run CMD...: execute, or print in dry-run mode (to stderr so captures stay clean).
run() {
  if dry; then printf '+ %s\n' "$*" >&2; return 0; fi
  "$@"
}
ipt() { local ns=$1; shift; run ip netns exec "$ns" iptables -w "$@"; }
ipn() { local ns=$1; shift; run ip -n "$ns" "$@"; }

# ---- topology -------------------------------------------------------------

add_ns() { run ip netns add "$1"; ipn "$1" link set lo up; NS_ALL+=("$1"); }

# mk_veth NS_A IF_A NS_B IF_B: veth pair with each end in its namespace.
mk_veth() { run ip link add "$2" netns "$1" type veth peer name "$4" netns "$3"; }

addr_up() { ipn "$1" addr add "$3" dev "$2"; ipn "$1" link set "$2" up; }

# link_inet NS IF CIDR: attach NS/IF to the internet bridge brinet in lab-inet.
link_inet() {
  local ns=$1 ifc=$2 cidr=$3 peer="vi-${1#lab-}"
  mk_veth lab-inet "$peer" "$ns" "$ifc"
  ipn lab-inet link set "$peer" master brinet
  ipn lab-inet link set "$peer" up
  addr_up "$ns" "$ifc" "$cidr"
}

public_node() { # NAME IP: a node with a public address on the internet segment (no NAT)
  add_ns "lab-$1"
  NODE_NS[$1]="lab-$1"
  link_inet "lab-$1" eth0 "$2/24"
  ipn "lab-$1" route add default via "$INET_GW"
}

# nat_router NS UPLINK_IF KIND: forwarding plus the NAT behaviour for KIND.
# eim: MASQUERADE (port-preserving). FULLCONENAT is used when the kernel target exists.
# prc: MASQUERADE (port-preserving; filtering by conntrack, approximates port-restricted).
# sym: MASQUERADE --random-fully (endpoint-dependent mapping).
nat_router() {
  local ns=$1 ifc=$2 kind=$3 impl
  run ip netns exec "$ns" sysctl -qw net.ipv4.ip_forward=1
  # Like a consumer router: unsolicited inbound packets on the WAN side are dropped
  # silently. Without this the Linux router answers a stray SYN with a RST, which
  # aborts TCP simultaneous open during a hole punch ("connection refused").
  ipt "$ns" -A INPUT -i "$ifc" -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
  ipt "$ns" -A INPUT -i "$ifc" -j DROP
  ipt "$ns" -A FORWARD -i "$ifc" -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
  ipt "$ns" -A FORWARD -i "$ifc" -j DROP
  case $kind in
    eim)
      if ipt "$ns" -t nat -A POSTROUTING -o "$ifc" -j FULLCONENAT 2>/dev/null; then
        impl=fullcone
      else
        ipt "$ns" -t nat -A POSTROUTING -o "$ifc" -j MASQUERADE
        impl=masquerade-approx
      fi ;;
    prc)
      ipt "$ns" -t nat -A POSTROUTING -o "$ifc" -j MASQUERADE
      impl=masquerade-approx ;;
    sym)
      ipt "$ns" -t nat -A POSTROUTING -o "$ifc" -j MASQUERADE --random-fully
      impl=masquerade-random-fully ;;
  esac
  if ! dry; then printf '%s %s %s\n' "$ns" "$kind" "$impl" >>"$LAB_OUT/$SCN-topology.txt"; fi
}

# attach_lan ROUTER_NS NODE OCTET: LAN 10.20.OCTET.0/24, router .1, node .2.
attach_lan() {
  local rns=$1 node=$2 oct=$3 nns="lab-n-$2"
  add_ns "$nns"
  NODE_NS[$node]=$nns
  mk_veth "$rns" lan "$nns" eth0
  addr_up "$rns" lan "10.20.$oct.1/24"
  addr_up "$nns" eth0 "10.20.$oct.2/24"
  ipn "$nns" route add default via "10.20.$oct.1"
}

build_topology() {
  add_ns lab-inet
  ipn lab-inet link add brinet type bridge
  ipn lab-inet link set brinet up
  ipn lab-inet addr add "$INET_GW/24" dev brinet
  public_node relay "$RELAY_IP"
  public_node pub "$PUB_IP"
  public_node obs1 "$OBS1_IP"
  public_node obs2 "$OBS2_IP"

  local h
  for h in eim prc sym prb late; do
    add_ns "lab-r-$h"
    link_inet "lab-r-$h" wan "${WAN_IP[$h]}/24"
    ipn "lab-r-$h" route add default via "$INET_GW"
    nat_router "lab-r-$h" wan "${NAT_KIND[$h]}"
    attach_lan "lab-r-$h" "$h" "${LAN_OCT[$h]}"
  done

  # cgn: a home router behind a carrier NAT on 100.64.0.0/10 (double NAT).
  add_ns lab-carrier
  link_inet lab-carrier wan "$CARRIER_WAN_IP/24"
  ipn lab-carrier route add default via "$INET_GW"
  add_ns lab-r-cgn
  mk_veth lab-carrier cgnup lab-r-cgn wan
  addr_up lab-carrier cgnup 100.64.0.1/10
  addr_up lab-r-cgn wan 100.64.0.2/10
  ipn lab-r-cgn route add default via 100.64.0.1
  nat_router lab-carrier wan sym
  nat_router lab-r-cgn wan eim
  attach_lan lab-r-cgn cgn "${LAN_OCT[cgn]}"
}

teardown_topology() {
  local n
  for n in "${!PIDS[@]}"; do stop_node "$n"; done
  for n in "${NS_ALL[@]}"; do run ip netns del "$n" 2>/dev/null || true; done
  NS_ALL=()
  NODE_NS=()
  PIDS=()
  START_ARGS=()
}

partition() { # ACTION: -I to cut, -D to heal
  local a=$1 ns ip
  for ns in "${G1_NS[@]}"; do
    for ip in "${G2_PUB[@]}"; do
      ipt "$ns" "$a" OUTPUT -d "$ip" -j DROP
      ipt "$ns" "$a" FORWARD -d "$ip" -j DROP
    done
  done
  for ns in "${G2_NS[@]}"; do
    for ip in "${G1_PUB[@]}"; do
      ipt "$ns" "$a" OUTPUT -d "$ip" -j DROP
      ipt "$ns" "$a" FORWARD -d "$ip" -j DROP
    done
  done
}

# egress_lockdown NS: node may reach only lab ranges (N3).
egress_lockdown() {
  local ns=$1
  ipt "$ns" -A OUTPUT -o lo -j ACCEPT
  ipt "$ns" -A OUTPUT -d 10.0.0.0/8 -j ACCEPT
  ipt "$ns" -A OUTPUT -d 100.64.0.0/10 -j ACCEPT
  ipt "$ns" -A OUTPUT -d 11.42.0.0/24 -j ACCEPT
  ipt "$ns" -A OUTPUT -j DROP
}

# ---- processes and polling --------------------------------------------------

init_node() { # NAME: key, index and operator id (an independent operator)
  run "$LAB_BIN" init --data-dir "$(data_dir "$1")"
  run "$LAB_BIN" consent set --data-dir "$(data_dir "$1")" --operator-id "op-$1"
}

seed_node() { # NAME TITLE: publish one campaign into a stopped node's data dir
  run "$LAB_SEED" -data-dir "$(data_dir "$1")" -title "$2" >/dev/null
}

seed_campaign() { # NAME TITLE: like seed_node, but print the new campaign id
  if dry; then echo DRYCAMPAIGN; return 0; fi
  "$LAB_SEED" -data-dir "$(data_dir "$1")" -title "$2"
}

campaign_events() { # NAME CAMPAIGN_ID: events the node holds for that campaign (read-only)
  if dry; then echo 0; return 0; fi
  "$LAB_SEED" -data-dir "$(data_dir "$1")" -has "$2" 2>/dev/null || echo error
}

start_node() { # NAME [ARGS...]: start abundance in the node namespace, in background
  local name=$1; shift
  local ns=${NODE_NS[$name]} dir logdir teldir
  dir=$(data_dir "$name")
  logdir=$OUT_DIR/logs
  teldir=$OUT_DIR/telemetry
  START_ARGS[$name]="$*"
  if dry; then
    printf '+ (background) ip netns exec %s abundance start --data-dir %s --telemetry %s/%s.jsonl %s\n' \
      "$ns" "$dir" "$teldir" "$name" "$*" >&2
    return 0
  fi
  mkdir -p "$logdir" "$teldir"
  ip netns exec "$ns" "$LAB_BIN" start --data-dir "$dir" --listen /ip4/0.0.0.0/tcp/4001 --listen /ip4/0.0.0.0/udp/4001/quic-v1 --quiet \
    --telemetry "$teldir/$name.jsonl" "$@" >>"$logdir/$name.out" 2>>"$logdir/$name.err" &
  PIDS[$name]=$!
}

stop_node() { # NAME: SIGTERM, then SIGKILL after about 10 s
  local name=$1 pid _i
  pid=${PIDS[$name]:-}
  if dry; then return 0; fi
  if [[ -n $pid ]]; then
    kill -TERM "$pid" 2>/dev/null || true
    for _i in $(seq 50); do kill -0 "$pid" 2>/dev/null || break; sleep 0.2; done
    kill -KILL "$pid" 2>/dev/null || true
  fi
  pkill -KILL -f -- "--data-dir $(data_dir "$name") " 2>/dev/null || true
  unset "PIDS[$name]"
}

# restart_node NAME [EXTRA...]: stop, then start with the same arguments plus EXTRA.
restart_node() {
  local name=$1; shift
  local -a prev=()
  stop_node "$name"
  read -ra prev <<<"${START_ARGS[$name]:-}" || true
  start_node "$name" ${prev[@]+"${prev[@]}"} "$@"
}

pause() { if ! dry; then sleep "$1"; fi; }

poll_until() { # SECONDS CMD...: retry CMD until success or the time runs out
  local deadline=$((SECONDS + $1)); shift
  if dry; then return 0; fi
  while (( SECONDS < deadline )); do
    if "$@"; then return 0; fi
    sleep 2
  done
  return 1
}

# events NAME: event count from status --no-probe ("(N events)" in the output).
events() {
  if dry; then echo 1; return 0; fi
  local out n
  out=$("$LAB_BIN" status --data-dir "$(data_dir "$1")" --no-probe 2>/dev/null || true)
  n=$(sed -nE 's/.*\(([0-9]+) events\).*/\1/p' <<<"$out" | head -n1)
  echo "${n:-0}"
}

has_events() { (( $(events "$1") >= $2 )); }

# listen_addr NAME GREP_E: first "listen" address of NAME matching GREP_E.
listen_addr() {
  local name=$1 pat=$2 file="$OUT_DIR/logs/$1.out"
  if dry; then echo "/ip4/DRY/tcp/4001/p2p/DRY"; return 0; fi
  poll_until 90 grep -qE "^listen +$pat" "$file" || return 1
  grep -E "^listen +$pat" "$file" | head -n1 | awk '{print $2}'
}

circuit_addr() { # NAME RELAY_ADDR: relayed address of NAME once it holds a reservation
  local name=$1 relay=$2
  if dry; then echo "$relay/p2p-circuit/p2p/DRY"; return 0; fi
  poll_until 90 grep -q '"stage":"relay_reservation","result":"reserved"' "$OUT_DIR/telemetry/$name.jsonl" || return 1
  echo "$relay/p2p-circuit/p2p/$(peer_id "$name")"
}

peer_id() {
  if dry; then echo DRYPEERID; return 0; fi
  grep -m1 '^peer id' "$OUT_DIR/logs/$1.out" | awk '{print $3}'
}

# stage_summary NAME [PEER_ID]: per-stage outcomes from the node's telemetry file.
stage_summary() {
  local f="$OUT_DIR/telemetry/$1.jsonl"
  if dry; then echo '{"telemetry":"dry"}'; return 0; fi
  if [[ ! -s $f ]]; then echo '{"telemetry":"missing"}'; return 0; fi
  jq -c --arg peer "${2:-}" -s '{
    autonat: ([.[] | select(.stage == "autonat" or .stage == "autonat_v2")] | length),
    relay_last: ([.[] | select(.stage == "relay_reservation")] | last | .result // "none"),
    dcutr_attempts: ([.[] | select(.stage == "dcutr" and .result == "attempt")] | length),
    dcutr_success: ([.[] | select(.stage == "dcutr" and (.result == "success" or .result == "direct_dial_success"))] | length),
    dcutr_last: ([.[] | select(.stage == "dcutr")] | last | .result // "none"),
    connection_last: ([.[] | select(.stage == "connection" and ($peer == "" or .peer == $peer))] | last | .result // "none")
  }' "$f"
}

# record ID NAT STATUS DETAIL MS [STAGES_JSON]: append one result line.
record() {
  local stages='{}' status=$3
  if [[ $# -ge 6 ]]; then stages=$6; fi
  if dry; then status=DRY; fi
  jq -nc --arg scenario "$1" --arg nat "$2" --arg status "$status" --arg detail "$4" \
    --argjson ms "${5:-0}" --argjson stages "$stages" \
    '{scenario: $scenario, nat: $nat, status: $status, detail: $detail, elapsed_ms: $ms, stages: $stages}' \
    >>"$LAB_OUT/results.jsonl"
}

nat_label() {
  case $1 in
    pub) echo "none (public)" ;;
    eim) echo "endpoint-independent (MASQUERADE, approx.)" ;;
    prc|prb) echo "port-restricted (MASQUERADE, approx.)" ;;
    sym) echo "symmetric (MASQUERADE --random-fully)" ;;
    cgn) echo "double NAT (home MASQUERADE + CGN 100.64/10 random-fully)" ;;
    *) echo "$1" ;;
  esac
}

# ---- scenario building blocks ------------------------------------------------

init_all() {
  local n
  for n in relay pub eim prc sym cgn prb; do init_node "$n"; done
}

# bring_up_base: relay, then pub and prb, then the other homes. Sets R, PUBA, PRBC, PRBID.
bring_up_base() {
  run "$LAB_BIN" relay enable --data-dir "$(data_dir relay)" --max-kbps 2000
  start_node relay --allow-private-relay-addrs
  R=$(listen_addr relay "/ip4/$RELAY_IP/") || return 1
  start_node pub
  PUBA=$(listen_addr pub "/ip4/$PUB_IP/") || return 1
  start_node obs1
  OBS1A=$(listen_addr obs1 "/ip4/$OBS1_IP/") || return 1
  start_node obs2
  OBS2A=$(listen_addr obs2 "/ip4/$OBS2_IP/") || return 1
  start_node prb --relay "$R" --peer "$R" --peer "$PUBA" --peer "$OBS1A" --peer "$OBS2A"
  # `start` prints listen addresses once, before any relay reservation exists, so the
  # circuit address is built from the relay address once telemetry shows the reservation.
  PRBC=$(circuit_addr prb "$R") || return 1
  PRBID=$(peer_id prb)
  local h
  for h in eim prc sym cgn; do
    start_node "$h" --relay "$R" --peer "$R" --peer "$PUBA" --peer "$OBS1A" --peer "$OBS2A" --peer "$PRBC"
  done
}

# converge NAME... -- target: every named node reaches the count in TARGET (set by caller)
all_reach() {
  local n
  for n in "$@"; do has_events "$n" "$TARGET" || return 1; done
}

# ---- scenarios ------------------------------------------------------------------

scenario_base() { # N1 (connect) and N5 (per-NAT stage telemetry)
  local t0 ms ok=1 n stages='{}' s
  init_all
  seed_node pub campaign-n1
  bring_up_base || { record N1 - FAIL "bring-up failed (listen address not seen)" 0; return 0; }
  TARGET=$(events pub)
  t0=$(now_ms)
  poll_until "$LAB_SYNC_WAIT" all_reach eim prc sym cgn prb || ok=0
  ms=$(( $(now_ms) - t0 ))
  for n in pub eim prc sym cgn prb; do
    s=$(stage_summary "$n" "$PRBID")
    stages=$(jq -c --arg k "$n" --argjson s "$s" '. + {($k): $s}' <<<"$stages")
  done
  record N1 "mixed (5 operators behind 5 network types + public)" "$([[ $ok == 1 ]] && echo PASS || echo FAIL)" \
    "6 independent operators (own key, data dir, operator id); target $TARGET events" "$ms" "$stages"

  # N5: telemetry per NAT type, measured against the probe node prb (port-restricted).
  # libp2p registers the DCUtR handler only once a host has a confirmed public
  # (observed) address, and attempts a hole punch once, when a relayed connection
  # opens. Wait until the NAT'd nodes report an AutoNAT v2 result for an address
  # (proof that an observed address exists), then restart the probe so every node
  # opens a fresh relayed connection to it.
  for n in eim prc sym cgn; do
    poll_until 90 grep -q '"stage":"autonat_v2"' "$OUT_DIR/telemetry/$n.jsonl" || log "N5: $n never reported an observed address"
  done
  restart_node prb
  pause 45
  for n in eim prc sym cgn pub; do
    s=$(stage_summary "$n" "$PRBID")
    local st=PASS
    if [[ $(jq -r '.connection_last' <<<"$s") == none ]]; then st=FAIL; fi
    record N5 "$(nat_label "$n")" "$st" \
      "node $n to probe $PRBID: stage outcomes in stages; data only, no DCUtR rate asserted" 0 \
      "$(jq -nc --arg k "$n" --argjson s "$s" '{($k): $s}')"
  done
}

scenario_n2() { # founder process and namespace deleted; the others keep going
  local t0 ms ok=1 n h
  init_all
  seed_node pub campaign-founder
  bring_up_base || { record N2 - FAIL "bring-up failed" 0; return 0; }
  TARGET=$(events pub)
  poll_until "$LAB_SYNC_WAIT" all_reach eim prc sym cgn prb || ok=0

  stop_node pub
  run ip netns del lab-pub 2>/dev/null || true
  run rm -rf "$(data_dir pub)"
  unset "NODE_NS[pub]"

  # eim creates a new campaign (stopped to write, then restarted), the rest pull it.
  stop_node eim
  seed_node eim campaign-after-founder-off
  restart_node eim
  EIMC=$(circuit_addr eim "$R") || ok=0
  TARGET=$(events eim)
  t0=$(now_ms)
  for h in prb prc sym cgn; do restart_node "$h" --peer "${EIMC:-$R}"; done
  poll_until "$LAB_SYNC_WAIT" all_reach prb prc sym cgn || ok=0
  ms=$(( $(now_ms) - t0 ))
  record N2 "mixed" "$([[ $ok == 1 ]] && echo PASS || echo FAIL)" \
    "founder pub killed and namespace deleted; eim seeded a new campaign; prb prc sym cgn reached $TARGET events (create, sync; verify = event count only, signed verdicts not exercised)" \
    "$ms" '{}'
}

scenario_n3() { # no internet: node egress limited to lab ranges, manual peer addresses
  local ok=1 n blocked=() s stages='{}'
  init_all
  seed_node pub campaign-n3
  for n in relay pub eim prc sym cgn prb; do egress_lockdown "${NODE_NS[$n]}"; done
  for n in eim prc sym cgn prb pub; do
    if dry || { ! ip netns exec "${NODE_NS[$n]}" timeout 4 bash -c 'exec 3<>/dev/tcp/198.51.100.1/443' 2>/dev/null \
         && ! ip netns exec "${NODE_NS[$n]}" timeout 5 getent hosts github.com >/dev/null 2>&1; }; then
      blocked+=("$n:yes")
    else
      blocked+=("$n:NO"); ok=0
    fi
  done
  bring_up_base || { record N3 none FAIL "bring-up failed" 0; return 0; }
  TARGET=$(events pub)
  poll_until "$LAB_SYNC_WAIT" all_reach eim prc sym cgn prb || ok=0
  record N3 "mixed" "$([[ $ok == 1 ]] && echo PASS || echo FAIL)" \
    "egress blocked (TCP 198.51.100.1:443 and DNS github.com fail) on ${blocked[*]}; sync via manual --peer addresses" \
    0 '{}'
}

scenario_n4() { # relay killed; sync continues directly
  local ok=1 n
  init_all
  seed_node pub campaign-n4a
  bring_up_base || { record N4 - FAIL "bring-up failed" 0; return 0; }
  TARGET=$(events pub)
  poll_until "$LAB_SYNC_WAIT" all_reach eim prc sym cgn prb || ok=0

  stop_node relay
  stop_node pub
  seed_node pub campaign-n4b
  restart_node pub
  TARGET=$(events pub)
  local t0 ms
  t0=$(now_ms)
  poll_until "$LAB_SYNC_WAIT" all_reach eim prc sym cgn prb || ok=0
  ms=$(( $(now_ms) - t0 ))
  record N4 "mixed" "$([[ $ok == 1 ]] && echo PASS || echo FAIL)" \
    "relay killed; no second relay in the lab, so fallback is direct to pub; $TARGET events reached" "$ms" '{}'
}

scenario_n6() { # archive restore after origin deletion
  local ok=1 cas=0 t0 ms
  init_all
  init_node late
  run "$LAB_BIN" archive enable --data-dir "$(data_dir eim)" --max-gb 1
  seed_node pub campaign-n6
  bring_up_base || { record N6 - FAIL "bring-up failed" 0; return 0; }
  TARGET=$(events pub)
  poll_until "$LAB_SYNC_WAIT" all_reach eim prc sym cgn prb || ok=0

  stop_node pub
  run ip netns del lab-pub 2>/dev/null || true
  run rm -rf "$(data_dir pub)"
  unset "NODE_NS[pub]"

  EIMC=$(circuit_addr eim "$R") || ok=0
  t0=$(now_ms)
  start_node late --relay "$R" --peer "$R" --peer "${EIMC:-$R}"
  poll_until "$LAB_SYNC_WAIT" has_events late "$TARGET" || ok=0
  ms=$(( $(now_ms) - t0 ))
  if dry; then cas=1; else cas=$(find "$(data_dir late)/cas" -type f 2>/dev/null | wc -l); fi
  [[ $cas -gt 0 ]] || ok=0
  record N6 "mixed" "$([[ $ok == 1 ]] && echo PASS || echo FAIL)" \
    "origin pub deleted; late node restored $TARGET events from archive node eim; $cas artifact files in late cas" "$ms" '{}'
}

scenario_n7() { # partition G1={relay,pub,eim,prc} / G2={sym,cgn,prb}, then heal
  local ok=1 e_eim e_prb base no_leak
  init_all
  seed_node pub campaign-n7a
  bring_up_base || { record N7 - FAIL "bring-up failed" 0; return 0; }
  TARGET=$(events pub)
  poll_until "$LAB_SYNC_WAIT" all_reach eim prc sym cgn prb || ok=0
  base=$(events pub)

  partition -I
  local c1 c2
  stop_node eim; c1=$(seed_campaign eim campaign-n7-g1); restart_node eim
  stop_node prb; c2=$(seed_campaign prb campaign-n7-g2); restart_node prb
  poll_until 60 has_events eim $((base + 1)) || ok=0
  poll_until 60 has_events prb $((base + 1)) || ok=0
  pause 20
  e_eim=$(events eim); e_prb=$(events prb)
  # No leak means no node holds the other group's campaign. Within a group, nodes
  # may or may not have synced (G2 nodes are NAT'd and lost the G1 relay; they sync
  # only over direct, hole-punched connections), so counts are not compared.
  no_leak=1
  if ! dry; then
    for n in pub prc eim; do [[ $(campaign_events "$n" "$c2") == 0 ]] || no_leak=0; done
    for n in sym cgn prb; do [[ $(campaign_events "$n" "$c1") == 0 ]] || no_leak=0; done
  fi
  [[ $no_leak == 1 ]] || ok=0

  partition -D
  # union: base campaign + G1 campaign + G2 campaign, each counted by its own growth
  TARGET=$(( base + (e_eim - base) + (e_prb - base) ))
  local t0 ms
  t0=$(now_ms)
  poll_until "$LAB_SYNC_WAIT" all_reach pub eim prc sym cgn prb || ok=0
  ms=$(( $(now_ms) - t0 ))
  record N7 "mixed" "$([[ $ok == 1 ]] && echo PASS || echo FAIL)" \
    "partition: G1 eim=$e_eim, G2 prb=$e_prb, no cross-group leak=$no_leak; healed; union target $TARGET on all six" \
    "$ms" '{}'
}

# ---- run loop and reporting --------------------------------------------------------

run_case() { # SCN_NAME FUNCTION
  SCN=$1
  OUT_DIR="$LAB_OUT/$SCN"
  # Start clean: listen_addr and peer_id read the first match, so logs left by an
  # earlier run would hand out stale peer ids.
  if ! dry; then rm -rf "$OUT_DIR"; fi
  mkdir -p "$OUT_DIR"
  log "scenario $SCN: build topology"
  build_topology
  "$2"
  teardown_topology
  if [[ $LAB_KEEP != 1 ]]; then run rm -rf "$WORK/$SCN"; fi
}

preflight() {
  if dry; then return 0; fi
  [[ $EUID -eq 0 ]] || { echo "lab.sh: must run as root (use sudo -E)" >&2; exit 2; }
  local c
  for c in ip iptables jq timeout pkill go; do
    command -v "$c" >/dev/null || { echo "lab.sh: missing $c" >&2; exit 2; }
  done
}

build_binaries() {
  if [[ -z $LAB_BIN ]]; then
    LAB_BIN=$WORK/bin/abundance
    (cd "$ROOT" && run go build -o "$LAB_BIN" ./cmd/abundance)
  fi
  if [[ -z $LAB_SEED ]]; then
    LAB_SEED=$WORK/bin/seed
    (cd "$ROOT" && run go build -o "$LAB_SEED" ./tests/netlab/seed)
  fi
}

write_report() {
  if dry; then return 0; fi
  jq -s '.' "$LAB_OUT/results.jsonl" >"$LAB_OUT/results.json"
  {
    echo "# R2-E netns lab results (SIMULATED)"
    echo
    echo "Status: SIMULATED, one Linux host, private and documentation ranges only. Dry run: $LAB_DRY_RUN. Sync wait: ${LAB_SYNC_WAIT}s."
    echo "Operators: pub (public), eim, prc, sym, cgn (double NAT), prb (probe). Relay: relay."
    echo
    echo "| Scenario | NAT | Status | Elapsed ms | Detail |"
    echo "|---|---|---|---|---|"
    jq -r '.[] | "| \(.scenario) | \(.nat) | \(.status) | \(.elapsed_ms) | \(.detail) |"' "$LAB_OUT/results.json"
    echo
    echo "| Scenario | Node | AutoNAT events | Relay reservation | DCUtR attempts/success | DCUtR last | Connection to probe |"
    echo "|---|---|---|---|---|---|---|"
    jq -r '.[] | .scenario as $s | (.stages // {}) | to_entries[] | "| \($s) | \(.key) | \(.value.autonat) | \(.value.relay_last) | \(.value.dcutr_attempts)/\(.value.dcutr_success) | \(.value.dcutr_last) | \(.value.connection_last) |"' "$LAB_OUT/results.json"
    echo
    echo "Context only: literature DCUtR success is about 70% +/- 7.1% (arXiv 2510.27500). This lab has a handful of nodes and is simulated; it is not a comparison."
  } >"$LAB_OUT/report.md"
  cat "$LAB_OUT/report.md"
}

cleanup() {
  local n
  for n in "${!PIDS[@]}"; do stop_node "$n"; done
  pkill -KILL -f -- "$WORK/" 2>/dev/null || true
  for n in "${NS_ALL[@]}"; do run ip netns del "$n" 2>/dev/null || true; done
  if [[ $LAB_KEEP != 1 && $WORK == *netlab.* ]]; then run rm -rf "$WORK"; fi
}
trap cleanup EXIT INT TERM

main() {
  preflight
  mkdir -p "$LAB_OUT"
  if ! dry; then : >"$LAB_OUT/results.jsonl"; fi
  build_binaries
  if selected N1 || selected N5; then run_case base scenario_base; fi
  if selected N2; then run_case N2 scenario_n2; fi
  if selected N3; then run_case N3 scenario_n3; fi
  if selected N4; then run_case N4 scenario_n4; fi
  if selected N6; then run_case N6 scenario_n6; fi
  if selected N7; then run_case N7 scenario_n7; fi
  write_report
}

main "$@"
