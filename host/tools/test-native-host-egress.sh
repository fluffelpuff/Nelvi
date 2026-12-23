#!/usr/bin/env bash
set -euo pipefail
# The test owns only freshly created namespaces. Never operate on the host ruleset.
for tool in ip nft socat timeout go; do
  command -v "$tool" >/dev/null || { echo "BLOCKED: missing $tool" >&2; exit 77; }
done
[[ $(uname -s) == Linux && $(id -u) == 0 ]] || { echo 'BLOCKED: Linux root required' >&2; exit 77; }
root=$(cd -- "$(dirname -- "$0")/../.." && pwd)
bash "$root/host/tools/test-native-host-egress-inventory.sh"
work=$(mktemp -d)
# Unique namespace names; record only successful creates for cleanup.
ns=(); pids=()
cleanup() {
  for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
  for name in "${ns[@]}"; do ip netns del "$name" 2>/dev/null || true; done
  rm -rf -- "$work"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
suffix="${BASHPID}"
app="nelvi-lab-app-$suffix"; router="nelvi-lab-router-$suffix"; public="nelvi-lab-public-$suffix"; peer="nelvi-lab-peer-$suffix"
for name in "$app" "$router" "$public" "$peer"; do
  if ! ip netns add "$name"; then echo 'BLOCKED: namespace creation failed' >&2; exit 77; fi
  ns+=("$name")
  ip -n "$name" link set lo up
done
# Create links directly in the owned namespaces, not in the host.
ip -n "$app" link add app0 type veth peer name guard0 netns "$router"
ip -n "$public" link add pub0 type veth peer name wan0 netns "$router"
ip -n "$peer" link add peer0 type veth peer name private0 netns "$router"
for entry in "$app app0 10.90.0.2/24" "$router guard0 10.90.0.1/24" "$public pub0 11.90.0.2/24" "$router wan0 11.90.0.1/24" "$peer peer0 10.91.0.2/24" "$router private0 10.91.0.1/24"; do
  read -r name device address <<< "$entry"
  ip -n "$name" addr add "$address" dev "$device"
  ip -n "$name" link set "$device" up
done
# Additional public-looking addresses simulate ingress aliases and internal peers.
ip -n "$peer" addr add 12.90.0.2/32 dev peer0
ip -n "$router" route add 12.90.0.2/32 via 10.91.0.2 dev private0
ip -n "$router" addr add 13.90.0.1/32 dev lo
ip -n "$public" addr add 11.90.0.3/32 dev pub0
ip -n "$app" addr add 10.90.0.3/32 dev app0
ip -n "$public" route add default via 11.90.0.1
ip -n "$peer" route add default via 10.91.0.1
ip -n "$app" route add default via 10.90.0.1
ip netns exec "$router" sysctl -qw net.ipv4.ip_forward=1
(cd "$root/src/backend" && go build -o "$work/egress" ./cmd/nelvi-native-egress)
"$work/egress" host-rules guard0 wan0 10.90.0.2 11.90.0.2 12.90.0.0/24 13.90.0.1/32 > "$work/guard.nft"
ip netns exec "$router" nft -c -f "$work/guard.nft"
ip netns exec "$router" nft -f "$work/guard.nft"
# The atomic create must not overwrite the installed guard.
if ip netns exec "$router" nft -f "$work/guard.nft" >/dev/null 2>&1; then echo 'FAIL: guard silently reused' >&2; exit 1; fi
# Simulate a host-published public address DNAT to a private endpoint, and
# a DNAT to another public-looking address on the permitted uplink.
ip netns exec "$router" nft -f - <<'RULES'
table ip lab_nat {
 chain pre { type nat hook prerouting priority dstnat; policy accept;
  ip daddr 14.90.0.1 tcp dport 80 dnat to 10.91.0.2:80
  ip daddr 14.90.0.2 tcp dport 80 dnat to 11.90.0.2:80
  ip daddr 14.90.0.3 tcp dport 80 dnat to 10.90.0.1:80
  ip daddr 14.90.0.4 tcp dport 80 dnat to 10.90.0.2:80
 }
}
RULES
listen() { ip netns exec "$1" socat "TCP4-LISTEN:$2,reuseaddr,fork" EXEC:/bin/cat >"$work/listener.log" 2>&1 & pids+=("$!"); }
listen "$public" 80; listen "$public" 443; listen "$public" 53; listen "$public" 81
listen "$peer" 80; listen "$router" 80; listen "$app" 80
ip netns exec "$public" socat UDP4-RECVFROM:53,reuseaddr,fork EXEC:/bin/cat >"$work/dns.log" 2>&1 & pids+=("$!")
# Wait until listeners actually respond from their own namespace.
probe() { ip netns exec "$1" timeout 2 bash -c 'exec 3<>/dev/tcp/"$1"/"$2"; printf "probe\n" >&3; read -r -u 3 answer; [[ $answer == probe ]]' bash "$2" "$3"; }
for i in {1..20}; do if probe "$public" 127.0.0.1 80 >/dev/null 2>&1 && probe "$peer" 127.0.0.1 80 >/dev/null 2>&1 && probe "$router" 127.0.0.1 80 >/dev/null 2>&1 && probe "$app" 127.0.0.1 80 >/dev/null 2>&1; then break; fi; sleep .1; done
for entry in '11.90.0.2 80' '11.90.0.2 443' '11.90.0.2 53' '11.90.0.3 80'; do read -r addr port <<< "$entry"; probe "$app" "$addr" "$port" || { echo "FAIL: expected allowed $entry"; exit 1; }; done
# Ensure the denied service is listening so refusal is not a false pass.
probe "$public" 127.0.0.1 81
for entry in '10.90.0.1 80' '10.91.0.2 80' '12.90.0.2 80' '13.90.0.1 80' '14.90.0.1 80' '14.90.0.2 80' '14.90.0.3 80' '14.90.0.4 80' '11.90.0.2 81' '11.90.0.3 53'; do
  read -r addr port <<< "$entry"
  if probe "$app" "$addr" "$port" >/dev/null 2>&1; then echo "FAIL: forbidden $entry"; exit 1; fi
done
# UDP DNS allowed only to the configured endpoint. Use a synthetic datagram,
# not an actual DNS query (this is a firewall test, not resolver validation).
udp_probe() { printf 'probe\n' | ip netns exec "$app" timeout 3 socat -T 1 - "UDP4:$1:53" | grep -qx probe; }
udp_probe 11.90.0.2 || { echo 'FAIL: DNS UDP not forwarded'; exit 1; }
if udp_probe 11.90.0.3; then echo 'FAIL: alternate DNS accepted'; exit 1; fi
# Local and foreign initiated connections into the dedicated link are denied.
if probe "$router" 10.90.0.2 80 >/dev/null 2>&1 || probe "$public" 10.90.0.2 80 >/dev/null 2>&1; then echo 'FAIL: unsolicited ingress accepted'; exit 1; fi
# Test postrouting with ordinary masquerade: original conntrack source must still match.
ip netns exec "$router" nft -f - <<'RULES'
table ip lab_snat {
 chain post { type nat hook postrouting priority srcnat; policy accept;
  oifname "wan0" masquerade
 }
}
RULES
probe "$app" 11.90.0.3 443
# Source spoofing from the dedicated link must be denied; source-specific
# bind via socat and a live permitted service.
if printf 'probe\n' | ip netns exec "$app" timeout 3 socat -T 1 - TCP4:11.90.0.2:80,bind=10.90.0.3 | grep -qx probe; then echo 'FAIL: unexpected source accepted'; exit 1; fi
echo 'PASS: isolated Linux host firewall tests (not Docker/DinD integration)'
