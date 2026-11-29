#!/bin/sh
# Exercises peer-to-peer paths across NATs: a Node, a browser and then a
# second Node, each behind its own NAT on a private network the others
# cannot reach, meet at a Relay on the network between. Reached first
# through the Relay, each learns its address beyond its NAT from the
# Relay's STUN, and they reach each other peer to peer. Behind NATs that
# give each destination a port of its own, the two Nodes stay relayed
# until one router forwards them a port, or until IPv6, routed without
# NAT through firewalls that drop what comes unasked, reaches each. Requires
# pnpm, Go and Docker; no agent account is used.
set -eu
cd "$(dirname "$0")/.."

image=vandra-lan-test
nat_image=vandra-nat-test
relay_image=vandra-stun-relay-$$
work=$(mktemp -d /tmp/vandra-stun.XXXXXX)
relay=vandra-stun-relay-$$
a=vandra-stun-a-$$
b=vandra-stun-b-$$
browser=vandra-stun-browser-$$
router_a=vandra-stun-router-a-$$
router_browser=vandra-stun-router-browser-$$
router_b=vandra-stun-router-b-$$
wan=vandra-stun-wan-$$
lan_a=vandra-stun-lan-a-$$
lan_browser=vandra-stun-lan-browser-$$
lan_b=vandra-stun-lan-b-$$
wan6=vandra-stun-wan6-$$
lan6_a=vandra-stun-lan6-a-$$
lan6_b=vandra-stun-lan6-b-$$
# Keep these /24s apart from the LAN (172.28), Nodes (172.29) and Relay
# (172.30) tests. The WAN is in the range set aside for testing networks
# (198.18/15): a router reporting a private address beyond it would be
# behind another NAT, and its mappings of no use.
n=$(( $$ % 63 ))
wan_net=198.18.$n
a_net=172.31.$(( n * 4 + 1 ))
browser_net=172.31.$(( n * 4 + 2 ))
b_net=172.31.$(( n * 4 + 3 ))
# Unique local IPv6 prefixes for the WAN and the two Nodes' networks.
v6=fdd5:7a4e:$(printf %x "$n")
relay_url=ws://$wan_net.10:8443/

fail() { echo "STUN test: $*" >&2; exit 1; }
cleanup() {
  status=$?
  trap - EXIT
  if [ "$status" -ne 0 ]; then
    docker logs "$relay" >&2 2>/dev/null || true
    echo "STUN test failed; A's log follows" >&2
    docker exec "$a" tail -60 /tmp/vandra.log >&2 2>/dev/null || true
    echo "B's log follows" >&2
    docker exec "$b" tail -60 /tmp/vandra.log >&2 2>/dev/null || true
    for container in "$a" "$b"; do
      docker exec "$container" vandra nodes --dir /tmp/vandra >&2 2>/dev/null || true
    done
    [ -f "$work/browser.log" ] && cat "$work/browser.log" >&2
  fi
  docker rm -f "$browser" "$b" "$a" "$router_b" "$router_browser" "$router_a" "$relay" >/dev/null 2>&1 || true
  docker network rm "$lan6_b" "$lan6_a" "$wan6" "$lan_b" "$lan_browser" "$lan_a" "$wan" >/dev/null 2>&1 || true
  docker rmi "$relay_image" >/dev/null 2>&1 || true
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

poll() {
  seconds=$1
  description=$2
  shift 2
  deadline=$(( $(date +%s) + seconds ))
  until "$@"; do
    [ "$(date +%s)" -lt "$deadline" ] || fail "$description within $seconds seconds"
    sleep 0.2
  done
}

# router starts $1 between private network $2 ($3.0/24) and the WAN at
# $4, translating what leaves the private network to its WAN address.
router() {
  docker run -d --rm --init --name "$1" --network "$2" --ip "$3.2" --cap-add NET_ADMIN \
    --sysctl net.ipv4.ip_forward=1 --sysctl net.ipv6.conf.all.forwarding=1 \
    --sysctl net.ipv6.conf.all.disable_ipv6=0 "$nat_image" sleep infinity >/dev/null
  docker network connect --ip "$4" "$wan" "$1"
  docker exec "$1" iptables -t nat -A POSTROUTING -s "$3.0/24" ! -d "$3.0/24" -j MASQUERADE
  # As a home router does, it drops what comes to it unasked: a packet it
  # took would hold the port its next mapping needs.
  docker exec "$1" sh -c '
    iptables -A INPUT -i lo -j ACCEPT &&
    iptables -A INPUT -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT &&
    iptables -P INPUT DROP
  '
}
# hard has router $1 for private network $2 give each destination a port
# of its own, and forget the ports it gave.
hard() {
  docker exec "$1" sh -c "
    iptables -t nat -F POSTROUTING &&
    iptables -t nat -A POSTROUTING -s $2.0/24 ! -d $2.0/24 -j MASQUERADE --random-fully &&
    conntrack -F
  " >/dev/null 2>&1
}
# forwards has router $1 map ports for its private network on request, by
# PCP, NAT-PMP or UPnP.
forwards() {
  printf '%s\n' ext_ifname=eth1 listening_ip=eth0 enable_natpmp=yes enable_upnp=yes \
    secure_mode=yes system_uptime=yes ext_allow_private_ipv4=yes \
    'allow 1024-65535 172.16.0.0/12 1024-65535' 'deny 0-65535 0.0.0.0/0 0-65535' |
    docker exec -i "$1" sh -c 'cat >/etc/miniupnpd/test.conf'
  docker exec "$1" sh -c '
    /etc/miniupnpd/nft_init.sh >/dev/null &&
    nft add rule inet filter forward ct state established,related accept &&
    nft add rule inet filter forward iifname eth0 accept &&
    iptables -I INPUT -i eth0 -j ACCEPT &&
    miniupnpd -f /etc/miniupnpd/test.conf
  '
}
# routes6 has router $1, whose private network is $2::/64, route it to
# and from the IPv6 WAN without NAT, dropping what comes to it unasked, and
# reach the other private network $3::/64 through the router at $4.
routes6() {
  docker exec "$1" sh -c "
    ip6tables -P FORWARD DROP &&
    ip6tables -A FORWARD -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT &&
    ip6tables -A FORWARD -s $2::/64 -j ACCEPT &&
    ip -6 route replace $3::/64 via $4
  "
}
# changed tells the Node in container $1 its network changed.
changed() {
  docker run --rm --network "container:$1" --cap-add NET_ADMIN "$nat_image" ip addr add 192.0.2.99/32 dev lo
}
# behind routes container $1 through the router at $2.
behind() {
  docker run --rm --network "container:$1" --cap-add NET_ADMIN "$nat_image" ip route replace default via "$2"
}
browser_says() {
  [ -s "$work/io/stun.$1" ] && return 0
  [ ! -f "$work/browser.status" ] || fail "browser exited before reporting $1"
  return 1
}
node_ready() { docker exec "$1" vandra nodes --dir /tmp/vandra >/dev/null 2>&1; }
# start_node runs a Node in container $1 that registers at the Relay.
start_node() {
  docker exec -d "$1" sh -c "
    vandra node --dir /tmp/vandra --listen 127.0.0.1:7985 --lan --agents fake --relay $relay_url --log /tmp/vandra.log >>/tmp/node.out 2>&1
  "
  poll 12 "Node $1 did not start" node_ready "$1"
}
# path_of prints how $1 reaches the Node named $2: online, relayed or forwarded.
path_of() {
  docker exec "$1" vandra nodes --dir /tmp/vandra | awk -v name="$2" '
    $2 == name {for (i = 3; i <= NF; i++) if ($i ~ /^(online|relayed|forwarded)$/) path = $i}
    END {print path}
  '
}
reaches() { [ "$(path_of "$1" "$2")" = "$3" ]; }
join_code() {
  code=$(awk '/^Code: [0-9]+[.]/ {gsub(/[.]/, "", $2); print $2; exit} /^code [0-9]+$/ {print $2; exit}' "$work/join.log")
  [ -n "$code" ]
}
relay_counts() {
  docker run --rm --network "$wan" "$image" curl -fsS "http://$wan_net.10:8443/healthz" |
    grep -Eq '"sessions":[1-9]'
}

echo "builds the embedded web client and static Linux test binaries"
make web >/dev/null 2>&1 || fail "web build failed"
arch=$(docker version --format '{{.Server.Arch}}')
case "$arch" in amd64|arm64) ;; *) fail "unsupported Docker server architecture: $arch" ;; esac
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -tags webui -o "$work/vandra" ./cmd/vandra
docker build -q -t "$image" test/lan >/dev/null
printf 'FROM gcr.io/distroless/static-debian12:nonroot\nCOPY vandra /usr/local/bin/vandra\nENTRYPOINT ["vandra", "relay"]\n' >"$work/Dockerfile"
docker build -q -t "$relay_image" "$work" >/dev/null
printf 'FROM alpine:3\nRUN apk add --no-cache iptables iproute2 conntrack-tools nftables miniupnpd-nftables\n' |
  docker build -q -t "$nat_image" - >/dev/null

echo "1. puts a Relay on the WAN, and A and a browser each behind its own NAT"
# Internal bridges do not route to each other: only the routers reach the WAN.
docker network create --internal --subnet "$wan_net.0/24" "$wan" >/dev/null
docker network create --internal --subnet "$a_net.0/24" "$lan_a" >/dev/null
docker network create --internal --subnet "$browser_net.0/24" "$lan_browser" >/dev/null
docker run -d --rm --init --name "$relay" --network "$wan" --ip "$wan_net.10" \
  "$relay_image" --listen :8443 --page http://page.test:8080/ >/dev/null
router "$router_a" "$lan_a" "$a_net" "$wan_net.11"
router "$router_browser" "$lan_browser" "$browser_net" "$wan_net.12"
docker run -d --rm --init --name "$a" --hostname node-a --network "$lan_a" --ip "$a_net.20" \
  --sysctl net.ipv6.conf.all.disable_ipv6=0 -v "$work/vandra:/usr/local/bin/vandra:ro" "$image" sleep infinity >/dev/null
behind "$a" "$a_net.2"
mkdir "$work/io"
docker run -d --rm --init --name "$browser" --network "$lan_browser" --ip "$browser_net.20" \
  -v "$work/io:/io" -v "$PWD/internal/webui/dist:/web:ro" --add-host page.test:127.0.0.1 --ipc=host \
  "$image" sleep infinity >/dev/null
behind "$browser" "$browser_net.2"
start_node "$a"
poll 30 "A did not register at the Relay through its NAT" relay_counts
docker exec "$browser" curl -fsS -m 3 -o /dev/null "http://$a_net.20:7985/" 2>/dev/null &&
  fail "the browser reached A's network directly"
docker exec "$browser" curl -fsS -m 3 -o /dev/null "http://$wan_net.10:8443/healthz" ||
  fail "the browser did not reach the Relay through its NAT"

echo "2. pairs the browser through the Relay and reaches A peer to peer"
link=$(docker exec "$a" vandra pair --dir /tmp/vandra | awk '
  index($1, "http://page.test:8080/#/networks/") == 1 && $1 ~ /&relay=/ {print $1; exit}
')
[ -n "$link" ] || fail "A's invite had no link to the Relay's page"
(
  if docker exec -w /test "$browser" node stun.mjs "$link" >"$work/browser.log" 2>&1; then
    echo 0 >"$work/browser.status"
  else
    echo 1 >"$work/browser.status"
  fi
) &
runner=$!
poll 60 "the browser did not report a pairing code" browser_says code
docker exec "$a" vandra pair allow --dir /tmp/vandra "$(cat "$work/io/stun.code")" >/dev/null
echo allow >"$work/io/shell.stun.answer.tmp"
mv "$work/io/shell.stun.answer.tmp" "$work/io/shell.stun.answer"
poll 150 "the browser did not reach A peer to peer" browser_says done
wait "$runner"
[ "$(cat "$work/browser.status")" -eq 0 ] || fail "the browser failed"
cat "$work/browser.log"

echo "3. joins B beside A, moves it behind its own NAT: the two reach each other peer to peer"
docker network create --internal --subnet "$b_net.0/24" "$lan_b" >/dev/null
router "$router_b" "$lan_b" "$b_net" "$wan_net.13"
docker run -d --rm --init --name "$b" --hostname node-b --network "$lan_a" --ip "$a_net.21" \
  --sysctl net.ipv6.conf.all.disable_ipv6=0 -v "$work/vandra:/usr/local/bin/vandra:ro" "$image" sleep infinity >/dev/null
behind "$b" "$a_net.2"
link=$(docker exec "$a" vandra pair --dir /tmp/vandra | awk -v net="$a_net" '
  index($1, "http://" net ".20:7985/#/networks/") == 1 {print $1; exit}
')
[ -n "$link" ] || fail "A's invite had no link on its network"
docker exec "$b" vandra join --dir /tmp/vandra --name node-b "$link" >"$work/join.log" 2>&1 &
joiner=$!
poll 15 "B did not report a pairing code" join_code
docker exec "$a" vandra pair allow --dir /tmp/vandra "$code" >/dev/null
wait "$joiner" || fail "B did not join"
start_node "$b"
poll 30 "B did not reach A directly beside it" reaches "$b" node-a online
docker network connect --ip "$b_net.20" "$lan_b" "$b"
docker network disconnect "$lan_a" "$b"
behind "$b" "$b_net.2"
docker exec "$b" curl -fsS -m 3 -o /dev/null "http://$a_net.20:7985/" 2>/dev/null &&
  fail "B reached A's network directly"
poll 120 "B did not reach A through the Relay" reaches "$b" node-a relayed
poll 120 "B did not reach A peer to peer" reaches "$b" node-a online
poll 60 "A did not reach B peer to peer" reaches "$a" node-b online
docker exec "$b" vandra nodes --dir /tmp/vandra

echo "4. behind NATs that give each destination its own port, B reaches A peer to peer once its router forwards a port"
docker exec "$b" pkill -x vandra
left() { ! reaches "$a" node-b online; }
poll 30 "A still reached B" left
hard "$router_a" "$a_net"
hard "$router_b" "$b_net"
start_node "$b"
poll 120 "B did not reach A through the Relay behind the new NATs" reaches "$b" node-a relayed
# Rounds two seconds after and then each thirty seconds fail to punch.
sleep 40
reaches "$b" node-a relayed || fail "B reached A as $(path_of "$b" node-a) without a forwarded port"
docker exec "$b" vandra netcheck --dir /tmp/vandra | grep -q '^Port forwarding: none' ||
  fail "B's netcheck saw a forwarded port before its router forwarded any"
forwards "$router_b"
docker exec "$b" vandra netcheck --dir /tmp/vandra >"$work/netcheck.log" || fail "B's netcheck failed"
cat "$work/netcheck.log"
grep -q "^Port forwarding: pcp $wan_net.13:" "$work/netcheck.log" || fail "B's netcheck saw no forwarded port"
grep -q "^$wan_net.10:3478  *$wan_net.13:" "$work/netcheck.log" || fail "B's netcheck saw no address beyond its NAT"
changed "$b"
poll 90 "B did not reach A peer to peer through its forwarded port" reaches "$b" node-a online
poll 60 "A did not reach B peer to peer through its forwarded port" reaches "$a" node-b online
docker exec "$router_b" nft list chain inet filter prerouting_miniupnpd | grep -q dnat ||
  fail "B's router held no mapping"
docker exec "$b" vandra nodes --dir /tmp/vandra

echo "5. with no port forwarded, B reaches A peer to peer over IPv6 through both firewalls"
docker exec "$b" pkill -x vandra
# miniupnpd's own table forwards only from its first network, IPv6 too.
docker exec "$router_b" sh -c 'pkill -x miniupnpd; nft delete table inet filter'
poll 30 "A still reached B" left
docker network create --internal --ipv6 --ipv4=false --subnet "$v6:0::/64" "$wan6" >/dev/null
docker network create --internal --ipv6 --ipv4=false --subnet "$v6:1::/64" "$lan6_a" >/dev/null
docker network create --internal --ipv6 --ipv4=false --subnet "$v6:3::/64" "$lan6_b" >/dev/null
docker network connect --ip6 "$v6:1::2" "$lan6_a" "$router_a"
docker network connect --ip6 "$v6:0::11" "$wan6" "$router_a"
docker network connect --ip6 "$v6:3::2" "$lan6_b" "$router_b"
docker network connect --ip6 "$v6:0::13" "$wan6" "$router_b"
routes6 "$router_a" "$v6:1" "$v6:3" "$v6:0::13"
routes6 "$router_b" "$v6:3" "$v6:1" "$v6:0::11"
docker network connect --ip6 "$v6:1::20" "$lan6_a" "$a"
docker network connect --ip6 "$v6:3::20" "$lan6_b" "$b"
docker run --rm --network "container:$a" --cap-add NET_ADMIN "$nat_image" ip -6 route replace default via "$v6:1::2"
docker run --rm --network "container:$b" --cap-add NET_ADMIN "$nat_image" ip -6 route replace default via "$v6:3::2"
docker exec "$b" curl -fsS -m 3 -o /dev/null "http://[$v6:1::20]:7985/" 2>/dev/null &&
  fail "B reached A over IPv6 through A's firewall unasked"
for router in "$router_a" "$router_b"; do docker exec "$router" conntrack -F >/dev/null 2>&1; done
start_node "$b"
poll 120 "B did not reach A through the Relay" reaches "$b" node-a relayed
poll 90 "B did not reach A peer to peer over IPv6" reaches "$b" node-a online
poll 60 "A did not reach B peer to peer over IPv6" reaches "$a" node-b online
docker exec "$router_b" conntrack -L -f ipv6 -p udp 2>/dev/null | grep -q "src=$v6:3::20 dst=$v6:1::20" ||
  fail "B's path to A did not go over IPv6"
docker exec "$b" vandra nodes --dir /tmp/vandra

echo "STUN tests passed"
