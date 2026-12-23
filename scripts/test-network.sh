#!/bin/sh
# test-network.sh runs a Vandra Network of its own on other machines, from
# the signed packages of published releases, to try an update there before
# the Nodes in use take it:
#
#   scripts/test-network.sh up VERSION         install, start and join them
#   scripts/test-network.sh status             what each runs and still has
#   scripts/test-network.sh watch [MINUTES]    see that each stays as it is, 10
#   scripts/test-network.sh upgrade VERSION    update each, as its owner would
#   scripts/test-network.sh rollback VERSION   put an older release back
#   scripts/test-network.sh down               stop and delete all of it
#
# The machines come from VANDRA_TEST_NETWORK, names ssh knows, such as
# "linux=one mac=two": the first is a Linux one, whose Node starts the
# Network, and the others join it. A Mac runs the whole app and must have no
# Vandra of its own, for two apps would share their pages' data; it needs
# someone signed in at its screen. One that has a Vandra is named
# "mac-node=three" and runs only the command, from a copy of the app. The
# command has a home directory of its own, so it finds no agent and no
# account, and is kept running as a service would. Only the fake agent is
# offered.
#
# Everything is under ~/vandra-test-network on each machine, which holds a
# marker this script wrote; without it nothing there is touched. Each
# command can be run again. Needs gh, OpenSSL 3, ssh and jq, and jq on the
# machines. VANDRA_TEST_PORT changes the port, 17978.
#
# The app keeps what is not its Node's in the places app_leftovers lists,
# which cannot be moved: they are checked to be empty before the first
# start, and so are this Network's to delete.
set -eu

port=${VANDRA_TEST_PORT:-17978}
releases=${VANDRA_RELEASES:-Bowl42/vandra-releases}
folder=vandra-test-network
bundle=dev.vandra.app
title="Kept across updates"

fail() { echo "test network: $*" >&2; exit 1; }
checked_version() {
  printf '%s\n' "${1:-}" | grep -Eqx '[0-9]+[.][0-9]+[.][0-9]+' || fail "expected a version such as 0.2.0"
}

# --- On each machine: this file is run there as "sh -s -- host KIND ...".

sha() {
  if [ "$kind" = mac ]; then shasum -a 256 "$1"; else sha256sum "$1"; fi | cut -d' ' -f1
}
# owned refuses to go on in a folder this script did not make.
owned() {
  [ -d "$root" ] && [ ! -L "$root" ] && [ "$(cat "$root/.vandra-test-network" 2>/dev/null)" = "$root" ]
}
# app_leftovers are what the app keeps outside its own directories.
app_leftovers() {
  for path in "WebKit/$bundle" "Caches/$bundle" "HTTPStorages/$bundle" "HTTPStorages/$bundle.binarycookies" \
    "Preferences/$bundle.plist" "Saved Application State/$bundle.savedState" "Logs/Vandra" "Application Support/vandra"; do
    printf '%s\n' "$HOME/Library/$path"
  done
  printf '%s\n' "$HOME/Vandra" "$(getconf DARWIN_USER_TEMP_DIR)$bundle" "$(getconf DARWIN_USER_CACHE_DIR)$bundle"
}
installed_vandra() {
  [ -e /Applications/Vandra.app ] || [ -e "$HOME/Applications/Vandra.app" ] ||
    [ -e "$HOME/Library/Application Support/vandra" ]
}
# listening says whether anything has the port.
listening() {
  if [ "$kind" = mac ]; then
    lsof -nP -iTCP:"$port" -sTCP:LISTEN 2>/dev/null | grep -q .
  else
    ss -Hltn "sport = :$port" | grep -q .
  fi
}
node_pid() { pgrep -f "^$program node --dir $root/state " || true; }
app_pid() { pgrep -f "^$root/app/Vandra.app/Contents/MacOS/Vandra" || true; }
# ours are all processes of this Network's programs, holders and plugins too.
ours() { pgrep -f "^$root/(app|bin)/" || true; }
vandra() {
  # shellcheck disable=SC2086
  env -i HOME="$home" PATH=/usr/bin:/bin:/usr/sbin:/sbin LANG=en_US.UTF-8 TMPDIR="$root/tmp" "$program" "$@" </dev/null
}
call() { vandra call --dir "$root/state" "$@"; }
wait_for() {
  seconds=$1 what=$2
  shift 2
  until "$@" >/dev/null 2>&1; do
    seconds=$((seconds - 1))
    [ "$seconds" -gt 0 ] || fail "$what"
    sleep 1
  done
}
answers() { call update; }
running_version() { call update | jq -r '.. | .version? // empty' | head -1; }
runs() { [ "$(running_version)" = "$1" ]; }
gone() { [ -z "$(ours)" ]; }

host_prepare() {
  if [ -e "$root" ] || [ -L "$root" ]; then
    owned || fail "$root is not this script's"
  else
    if [ "$app" = yes ]; then
      if installed_vandra; then fail "this Mac has a Vandra of its own; name it mac-node="; fi
      app_leftovers | while IFS= read -r path; do
        [ ! -e "$path" ] || fail "$path is there already, from another Vandra"
      done
    fi
    [ "$(df -Pk "$HOME" | awk 'END {print $4}')" -gt 5242880 ] || fail "less than 5 GB free"
    mkdir -m 700 "$root"
    printf '%s\n' "$root" >"$root/.vandra-test-network"
  fi
  mkdir -p "$root/home" "$root/tmp" "$root/logs" "$root/scratch" "$root/packages"
}

# host_package takes a checked package on stdin's behalf: it was copied to
# packages/VERSION.new, and takes its name once its digest matches.
host_package() {
  package=$root/packages/$1
  owned || fail "no test network here"
  [ "$(sha "$package.new")" = "$2" ] || fail "the package of $1 was not copied whole"
  rm -rf "$package.dir"
  mkdir "$package.dir"
  if [ "$kind" = mac ]; then
    ditto -x -k "$package.new" "$package.dir"
    codesign --verify --deep --strict "$package.dir/Vandra.app"
    spctl -a -t exec "$package.dir/Vandra.app"
    sha "$package.dir/Vandra.app/Contents/Helpers/vandra" >"$package.sha256"
  else
    tar -xzf "$package.new" -C "$package.dir"
    sha "$package.dir/vandra" >"$package.sha256"
  fi
  mv "$package.new" "$package"
}
host_has() { owned && [ -d "$root/packages/$1.dir" ] && [ "$(sha "$root/packages/$1")" = "$2" ] && [ -s "$root/packages/$1.sha256" ]; }

place() {
  if [ "$kind" = mac ]; then
    mkdir -p "$root/app"
    rm -rf "$root/app/.next" "$root/app/.replaced"
    mkdir "$root/app/.next"
    ditto "$root/packages/$1.dir/Vandra.app" "$root/app/.next/Vandra.app"
    codesign --verify --deep --strict "$root/app/.next/Vandra.app"
    if [ -e "$root/app/Vandra.app" ]; then mv "$root/app/Vandra.app" "$root/app/.replaced"; fi
    mv "$root/app/.next/Vandra.app" "$root/app/Vandra.app"
    rm -rf "$root/app/.next" "$root/app/.replaced"
  else
    mkdir -p "$root/bin"
    cp "$root/packages/$1.dir/vandra" "$root/bin/vandra.next"
    chmod 755 "$root/bin/vandra.next"
    mv "$root/bin/vandra.next" "$root/bin/vandra"
  fi
}
host_install() { owned || fail "no test network here"; [ -x "$program" ] || place "$1"; }

# manifest is the one release the Nodes here are offered, rather than the
# latest, so that a later release does not change what is tried.
manifest() { printf 'https://github.com/%s/releases/download/v%s/stable.json\n' "$releases" "$1"; }

host_start() {
  owned || fail "no test network here"
  want=$(manifest "$1")
  if [ -n "$(node_pid)" ]; then
    [ "$(cat "$root/manifest" 2>/dev/null)" = "$want" ] && { wait_for 30 "the Node does not answer" answers; return; }
    host_stop
  fi
  if listening; then fail "port $port is in use"; fi
  printf '%s\n' "$want" >"$root/manifest"
  if [ "$app" = yes ]; then
    open -n -g --env VANDRA_DIR="$root/state" --env VANDRA_LISTEN="127.0.0.1:$port" --env VANDRA_LOGS="$root/logs" \
      --env VANDRA_SCRATCH="$root/scratch" --env VANDRA_AGENTS=fake --env VANDRA_UPDATE_MANIFEST="$want" \
      "$root/app/Vandra.app"
  else
    # As the systemd unit does: started again when it fails, which is also
    # how a Node that installed an update asks for the new build.
    # shellcheck disable=SC2016
    env -i HOME="$home" PATH=/usr/bin:/bin:/usr/sbin:/sbin LANG=en_US.UTF-8 TMPDIR="$root/tmp" \
      VANDRA_SERVICE=systemd VANDRA_UPDATE_MANIFEST="$want" \
      nohup sh -c 'while :; do "$@" && exit; sleep 10; done' vandra-test-network \
      "$program" node --dir "$root/state" --listen "127.0.0.1:$port" --agents fake --exit=false --invite=false \
      --scratch "$root/scratch" --network-name "Vandra test network" --log "$root/logs/node.log" \
      >>"$root/logs/node.out" 2>&1 </dev/null &
    printf '%s\n' "$!" >"$root/supervisor.pid"
  fi
  wait_for 60 "the Node did not start" answers
  # The app takes no such option.
  if [ "$app" = yes ]; then call exit.setParticipation '{"off":true}' >/dev/null; fi
}

host_stop() {
  owned || return 0
  if [ "$app" = yes ]; then
    pid=$(app_pid)
  else
    pid=$(cat "$root/supervisor.pid" 2>/dev/null || true)
    # The number may be another process's by now.
    if [ -n "$pid" ]; then
      ps -o args= -p "$pid" 2>/dev/null | grep -qF "vandra-test-network $program" || pid=""
    fi
    pid="$pid $(node_pid)"
  fi
  # shellcheck disable=SC2086
  [ -z "${pid# }" ] || kill $pid 2>/dev/null || true
  seconds=30
  while [ -n "$(node_pid)$(app_pid)" ]; do
    seconds=$((seconds - 1))
    [ "$seconds" -gt 0 ] || fail "the Node did not stop"
    sleep 1
  done
  rm -f "$root/supervisor.pid"
}

host_invite() {
  # The address this machine was reached at is one the others reach too.
  at=$(printf '%s' "$SSH_CONNECTION" | cut -d' ' -f3)
  vandra pair --dir "$root/state" | awk -v at="http://$at:$port/" 'index($1, at) == 1 {print $1; exit}'
}
host_joined() { [ -s "$root/state/identity.json" ]; }
host_join() {
  owned || fail "no test network here"
  : >"$root/join.log"
  env -i HOME="$home" PATH=/usr/bin:/bin:/usr/sbin:/sbin nohup "$program" join --dir "$root/state" --name "$1" "$2" \
    >"$root/join.log" 2>&1 </dev/null &
  joining=$!
  seconds=20
  until code=$(sed -n 's/^Code: \([0-9]\{6\}\).*/\1/p' "$root/join.log") && [ -n "$code" ]; do
    seconds=$((seconds - 1))
    if [ "$seconds" -eq 0 ] || ! kill -0 "$joining" 2>/dev/null; then
      cat "$root/join.log" >&2
      fail "joining showed no code"
    fi
    sleep 1
  done
  printf '%s\n' "$code"
}
joined_log() { grep -q '^Joined[.]' "$root/join.log"; }
host_wait_joined() { wait_for 30 "joining did not finish" joined_log; }
host_allow() { vandra pair allow --dir "$root/state" "$1"; }
host_rename() { call node.rename "{\"name\":\"$1\"}" >/dev/null; }

session_id() {
  call sessions | jq -r --arg title "$title" '[.. | objects | select(.title? == $title) | .id][0] // empty'
}
replies() {
  call session.read "{\"session\":\"$1\",\"limit\":100}" | grep -cF "You said: $2" || true
}
replied() { [ "$(replies "$1" "$2")" -gt 0 ]; }
# host_talk sends a message to this Node's one session, made if missing,
# and waits for the fake agent's answer.
host_talk() {
  id=$(session_id)
  if [ -z "$id" ]; then
    call session.create "{\"agent\":\"fake\",\"title\":\"$title\"}" >/dev/null
    wait_for 10 "the session is missing" session_id
    id=$(session_id)
  fi
  call session.send "{\"session\":\"$id\",\"text\":\"$1\"}" >/dev/null
  wait_for 30 "the agent did not answer $1" replied "$id" "$1"
}

# host_kept lists what an update must leave as it was, a line for each.
host_kept() {
  printf 'network %s\n' "$(jq -r .network "$root/state/identity.json")"
  vandra nodes --dir "$root/state" | awk 'NR > 1 {print "node", $1, $2}'
  vandra devices --dir "$root/state" | awk 'NR > 1 {print "device", $1, $2}'
  id=$(session_id)
  [ -z "$id" ] || printf 'session %s\n' "$id"
  [ -z "$id" ] || call session.read "{\"session\":\"$id\",\"limit\":100}" | grep -oE 'You said: [a-z0-9.-]+' | sort -u | sed 's/^/reply /'
}

# running_sha is the digest of the program the Node runs, not only of the
# file in its place.
running_sha() {
  pid=$(node_pid)
  [ -n "$pid" ] || { echo none; return; }
  if [ "$kind" = mac ]; then
    inode=$(lsof -a -p "$pid" -d txt -Fi 2>/dev/null | sed -n 's/^i//p' | grep -cx "$(stat -f %i "$program")" || true)
    [ "$inode" = 1 ] && sha "$program" || echo replaced
  else
    sha "/proc/$pid/exe"
  fi
}
host_status() {
  owned || { echo "not set up"; return; }
  [ -n "$(node_pid)" ] || { echo "stopped"; return; }
  version=$(running_version)
  digest=$(running_sha)
  official=unknown
  if [ -s "$root/packages/$version.sha256" ]; then
    official=no
    [ "$digest" != "$(cat "$root/packages/$version.sha256")" ] || official=yes
  fi
  echo "version $version, official build: $official"
  echo "program $digest"
  echo "pid $(node_pid), started $(LC_ALL=C ps -o lstart= -p "$(node_pid)")"
  host_kept
  vandra nodes --dir "$root/state"
}

# checked says whether the Node runs the official build of a version.
checked() { runs "$1" && [ "$(running_sha)" = "$(cat "$root/packages/$1.sha256")" ]; }

host_update() {
  if runs "$1"; then
    echo "already $1"
  elif [ "$kind" = mac ] && [ "$app" = no ]; then
    # A command on its own on a Mac installs, then asks to be started again.
    said=$(vandra update --dir "$root/state" --wait 5m 2>&1) || true
    printf '%s\n' "$said"
    printf '%s\n' "$said" | grep -q 'restart the Node manually' || fail "the Node did not install $1"
    host_stop
    host_start "$1"
  else
    vandra update --dir "$root/state" --wait 5m
  fi
  wait_for 60 "the Node does not run the official $1" checked "$1"
}
host_rollback() {
  if checked "$1"; then echo "already $1"; return; fi
  busy=$(call sessions | grep -oE 'SESSION_STATE_[A-Z_]+' | grep -vc '_IDLE$' || true)
  [ "$busy" = 0 ] || fail "a session is not idle"
  if [ "$app" = yes ]; then
    # The app sees the older one in its place and opens it by itself.
    place "$1"
  else
    host_stop
    place "$1"
    host_start "$2"
  fi
  wait_for 60 "the Node does not run the official $1" checked "$1"
}

host_down() {
  if [ ! -e "$root" ]; then echo "nothing to remove"; return; fi
  owned || fail "$root is not this script's"
  host_stop
  # Holders and plugins outlive their Node for a while.
  pids=$(ours)
  # shellcheck disable=SC2086
  [ -z "$pids" ] || kill $pids 2>/dev/null || true
  wait_for 20 "some of its processes did not stop" gone
  if [ "$app" = yes ]; then
    if installed_vandra; then
      echo "kept what the app left in ~/Library: this Mac has a Vandra of its own now"
      app=no
    else
      defaults delete "$bundle" >/dev/null 2>&1 || true
      app_leftovers | while IFS= read -r path; do rm -rf "$path"; done
    fi
    /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister \
      -u "$root/app/Vandra.app" >/dev/null 2>&1 || true
  fi
  rm -rf "$root"
  # A process of the app's pages could still write something back.
  sleep 2
  left=$(leftovers)
  [ -z "$left" ] || fail "still there: $left"
  echo "removed, nothing left"
}
# leftovers are what down should have removed and did not.
leftovers() {
  [ ! -e "$root" ] || echo "$root"
  ours
  ! listening || echo "port $port"
  [ "$app" = yes ] || return 0
  app_leftovers | while IFS= read -r path; do
    [ ! -e "$path" ] || echo "$path"
  done
  find "$HOME/Library" -maxdepth 2 -name "$bundle*" 2>/dev/null || true
}

on_host() {
  kind=$1 releases=$2 port=$3 command=$4
  shift 4
  root=$HOME/$folder
  app=no
  home=$root/home
  program=$root/app/Vandra.app/Contents/Helpers/vandra
  case "$kind" in
    mac) app=yes home=$HOME ;;
    mac-node) kind=mac ;;
    linux) program=$root/bin/vandra ;;
  esac
  "host_$command" "$@"
}

if [ "${1:-}" = host ]; then
  shift
  on_host "$@"
  exit
fi

# --- Here.

self=$0
cd "$(dirname "$0")/.."
self=scripts/$(basename "$self")
cache=bin/test-network

quoted() {
  for word in "$@"; do
    printf " '%s'" "$(printf '%s' "$word" | sed "s/'/'\\\\''/g")"
  done
}
# at runs a command of the part above on machine $1, "KIND=HOST".
at() {
  target=$1
  shift
  ssh -o BatchMode=yes -o ConnectTimeout=10 "${target#*=}" \
    "sh -s -- host$(quoted "${target%%=*}" "$releases" "$port" "$@")" <"$self"
}

machines=${VANDRA_TEST_NETWORK:-}
first=${machines%% *}
[ -n "$machines" ] || fail 'set VANDRA_TEST_NETWORK, such as "linux=HOST mac=HOST"'
for machine in $machines; do
  case "$machine" in linux=[!-]* | mac=[!-]* | mac-node=[!-]*) ;; *) fail "expected linux=HOST, mac=HOST or mac-node=HOST, not $machine" ;; esac
done
case "$first" in linux=*) ;; *) fail "the first machine must be a Linux one" ;; esac

asset() {
  case "$1" in
    mac | mac-node) echo Vandra.app.zip ;;
    linux) echo "vandra-linux-$2.tar.gz" ;;
  esac
}

# fetch downloads a release's packages and checks them: SHA256SUMS and
# SOURCE by the release key's signature, and each package by SHA256SUMS.
fetch() {
  release=$cache/v$1
  mkdir -p "$release"
  for name in SOURCE SHA256SUMS RELEASE.sig "$2"; do
    [ -f "$release/$name" ] || gh release download "v$1" --repo "$releases" --pattern "$name" --dir "$release"
  done
  work=$(mktemp -d)
  key=$(sed -n 's/^const ReleaseKey = "\(.*\)"$/\1/p' internal/node/selfupdate/release.go)
  # An Ed25519 public key in DER is this prefix and its 32 bytes.
  { printf '\060\052\060\005\006\003\053\145\160\003\041\000'; printf '%s' "$key" | openssl base64 -d -A; } >"$work/key"
  { printf 'vandra-release-attest-v1\n'; cat "$release/SOURCE"; printf '\n'; cat "$release/SHA256SUMS"; } >"$work/signed"
  openssl base64 -d -A -in "$release/RELEASE.sig" -out "$work/signature"
  valid=yes
  openssl pkeyutl -verify -rawin -pubin -keyform DER -inkey "$work/key" -in "$work/signed" -sigfile "$work/signature" >/dev/null 2>&1 || valid=no
  rm -rf "$work"
  [ "$valid" = yes ] || fail "the signature of release $1 does not verify"
  jq -e --arg version "$1" '.version == $version' "$release/SOURCE" >/dev/null || fail "SOURCE is not of $1"
  digest=$(awk -v name="$2" '$2 == name {print $1}' "$release/SHA256SUMS")
  [ -n "$digest" ] && [ "$(openssl dgst -sha256 -r "$release/$2" | cut -d' ' -f1)" = "$digest" ] ||
    fail "$2 of $1 does not match SHA256SUMS"
}

# steady is what no machine may change while it is only watched.
steady() {
  for machine in $machines; do
    echo "== $machine"
    at "$machine" status | sed "/^KEY /,\$d"
  done
}

# provide has a version's checked package on a machine.
provide() {
  arch=""
  case "$1" in linux=*)
    case "$(ssh -o BatchMode=yes -o ConnectTimeout=10 "${1#*=}" uname -m </dev/null)" in
      x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; *) fail "no package for this machine" ;;
    esac ;;
  esac
  name=$(asset "${1%%=*}" "$arch")
  fetch "$2" "$name"
  at "$1" has "$2" "$digest" && return
  scp -q -o BatchMode=yes "$release/$name" "${1#*=}:$folder/packages/$2.new"
  at "$1" package "$2" "$digest"
}

# kept runs a step on a machine and requires all it had to be there after.
kept() {
  machine_kept=$1
  shift
  before=$(mktemp) after=$(mktemp)
  at "$machine_kept" kept | sort >"$before"
  [ -s "$before" ] || fail "could not read what ${machine_kept%%=*} has"
  began=$(date +%s)
  at "$machine_kept" "$@"
  echo "${machine_kept%%=*}: $1 took $(($(date +%s) - began)) s"
  # Just after a restart the history can read incomplete, and the Nodes
  # have yet to find each other: only what stays missing is lost.
  reads=1
  while :; do
    at "$machine_kept" kept | sort >"$after"
    lost=$(comm -23 "$before" "$after")
    [ -n "$lost" ] && [ "$reads" -lt 6 ] || break
    reads=$((reads + 1))
    sleep 5
  done
  rm -f "$before" "$after"
  [ -z "$lost" ] || fail "lost by $1, after $reads reads: $lost"
  [ "$reads" -eq 1 ] || echo "${machine_kept%%=*}: all there at read $reads"
  at "$machine_kept" talk "$1-$(date +%s)"
  echo "${machine_kept%%=*}: kept its Network, Nodes, devices, session and replies, and answers"
}

command=${1:-}
[ "$#" -gt 0 ] && shift
case "$command" in
  up)
    checked_version "${1:-}"
    number=0
    for machine in $machines; do
      number=$((number + 1))
      kind=${machine%%=*}
      at "$machine" prepare
      provide "$machine" "$1"
      at "$machine" install "$1"
      if [ "$machine" != "$first" ] && ! at "$machine" joined; then
        link=$(at "$first" invite)
        [ -n "$link" ] || fail "no invite at an address the others reach"
        code=$(at "$machine" join "test-$kind-$number" "$link")
        at "$first" allow "$code"
        at "$machine" wait_joined
      fi
      at "$machine" start "$1"
      [ "$machine" != "$first" ] || at "$machine" rename "test-$kind-$number"
      at "$machine" talk "up-$(date +%s)"
      echo "$kind: ready"
    done
    ;;
  status)
    for machine in $machines; do
      echo "== ${machine%%=*}"
      at "$machine" status
    done
    ;;
  watch)
    minutes=${1:-10}
    at_start=$(steady)
    printf '%s\n' "$at_start" | grep -E "^(==|version|pid)"
    passed=0
    while [ "$passed" -lt "$minutes" ]; do
      sleep 60
      passed=$((passed + 1))
      now=$(steady)
      [ "$now" = "$at_start" ] || { printf '%s\n' "$now" >&2; fail "something changed within $passed minutes"; }
    done
    echo "unchanged for $minutes minutes: builds, processes, Networks, Nodes, devices, sessions"
    ;;
  upgrade)
    checked_version "${1:-}"
    for machine in $machines; do
      provide "$machine" "$1"
      at "$machine" start "$1"
      kept "$machine" update "$1"
    done
    ;;
  rollback)
    checked_version "${1:-}"
    for machine in $machines; do
      provide "$machine" "$1"
      kept "$machine" rollback "$1" "$1"
    done
    ;;
  down)
    for machine in $machines; do
      echo "${machine%%=*}: $(at "$machine" down)"
    done
    ;;
  *) fail "usage: scripts/test-network.sh up|upgrade|rollback VERSION, or status|watch|down" ;;
esac
