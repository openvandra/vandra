#!/bin/sh
# test-network.sh runs a Vandra Network of its own on other machines, from
# the signed packages of published releases, to try an update there before
# the Nodes in use take it:
#
#   scripts/test-network.sh up VERSION         install, start and join them
#   scripts/test-network.sh status             what each runs and still has
#   scripts/test-network.sh watch [MINUTES]    see that each stays as it is, 10
#   scripts/test-network.sh upgrade VERSION    update each, as its owner would
#   scripts/test-network.sh rollback VERSION   put an older release back; with
#                         --unanswered also where the Node does not answer
#   scripts/test-network.sh down               stop it and delete its directories
#   scripts/test-network.sh mark               name the kind in markers without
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
# marker this script wrote, naming the kind the machine was set up as; without
# it, or named as another kind, nothing there is touched. "mark" adds the kind
# to a marker of before it was kept, once what runs there shows it. Each
# command can be run again. Needs gh, jq, ssh and OpenSSL here, and jq on the
# machines. VANDRA_TEST_PORT changes the port, 17978.
#
# The app keeps things of its pages under its bundle id in ~/Library, which
# cannot be moved and are any Vandra's on that Mac. They are checked to be
# absent before the first start. down deletes the directory and nothing
# else: what it finds outside, it names.
set -eu

port=${VANDRA_TEST_PORT:-17978}
releases=${VANDRA_RELEASES:-Bowl42/vandra-releases}
folder=vandra-test-network
title="Kept across updates"

fail() { echo "test network: $*" >&2; exit 1; }
checked_version() {
  printf '%s\n' "${1:-}" | grep -Eqx '[0-9]+[.][0-9]+[.][0-9]+' || fail "expected a version such as 0.2.0"
}

# --- On each machine: this file is run there as "sh -s -- host KIND ...".

sha() {
  if [ "$kind" = mac ]; then shasum -a 256 "$1"; else sha256sum "$1"; fi | cut -d' ' -f1
}
marker() { printf '%s\n%s\n' "$root" "$named"; }
# owned says whether this script made the directory, for this kind of machine.
owned() {
  [ -d "$root" ] && [ ! -L "$root" ] && [ "$(cat "$root/.vandra-test-network" 2>/dev/null)" = "$(marker)" ]
}
# app_places are where the app keeps things under its bundle id, and those of
# any Vandra, which the app here is told not to use. None is this Network's
# to delete.
app_places() {
  for bundle in dev.vandra.app org.openvandra.vandra; do
    bundle_places "$bundle"
  done
  printf '%s\n' "$HOME/Library/Application Support/org.openvandra.vandra"
  printf '%s\n' "$HOME/Vandra" "$HOME/Library/Logs/Vandra" "$HOME/Library/Application Support/vandra"
}
bundle_places() {
  local bundle=$1
  for path in "WebKit/$bundle" "Caches/$bundle" "HTTPStorages/$bundle" "HTTPStorages/$bundle.binarycookies" \
    "Preferences/$bundle.plist" "Saved Application State/$bundle.savedState"; do
    printf '%s\n' "$HOME/Library/$path"
  done
  for name in DARWIN_USER_TEMP_DIR DARWIN_USER_CACHE_DIR; do
    directory=$(getconf "$name") || continue
    case "$directory" in /*/) printf '%s\n' "$directory$bundle" ;; esac
  done
}
present() {
  while IFS= read -r path; do
    if [ -e "$path" ] || [ -L "$path" ]; then printf '%s\n' "$path"; fi
  done
}
# shellcheck disable=SC2009 # Told by the program alone, not by arguments.
installed_vandra() {
  [ -e /Applications/Vandra.app ] || [ -e "$HOME/Applications/Vandra.app" ] ||
    [ -e "$HOME/Library/Application Support/vandra" ] || [ -e "$HOME/Library/LaunchAgents/vandra.node.plist" ] ||
    ps -ww -Ao comm= | grep '/Vandra[.]app/Contents/MacOS/Vandra$' | grep -qvF "$root/"
}
# only_vandra is asked before anything that opens the app.
only_vandra() {
  [ "$app" = yes ] || return 0
  if installed_vandra; then fail "this Mac has a Vandra of its own; it can only be mac-node="; fi
}
# at_screen is asked before what runs is stopped: the app could not be opened.
at_screen() {
  [ "$app" = no ] || [ "$(stat -f %Su /dev/console)" = "$(id -un)" ] || fail "nobody is signed in at this Mac's screen as $(id -un)"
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
# loops are what keeps a command running: between two starts of its Node there
# is nothing else to see of it. All of its text is matched, from the start:
# a command that only mentions it, as one looking for it does, is not one.
loop='while :; do "$@" && exit; sleep 10; done'
loops() { pgrep -f "^sh -c while :; do \"[$]@\" && exit; sleep 10; done vandra-test-network $program node " || true; }
# ours are all processes of this Network's programs, holders and plugins too.
ours() { pgrep -f "^$root/(app|bin)/" || true; loops; }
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
no_loops() { [ -z "$(loops)" ]; }

# host_fits passes where this machine can be, or is, set up as its kind:
# on_host has checked it.
host_fits() { command -v jq >/dev/null || fail "jq is missing on this machine"; }

# host_mark adds the kind to a marker that has none. It writes only that, and
# only where what runs is what this kind runs.
host_mark() {
  if owned; then echo "already marked as $named"; return; fi
  [ -d "$root" ] && [ ! -L "$root" ] && [ "$(cat "$root/.vandra-test-network" 2>/dev/null)" = "$root" ] ||
    fail "$root has no marker without a kind"
  [ -n "$(node_pid)" ] || fail "no $named Node runs in $root, so its kind cannot be told"
  if [ "$app" = yes ]; then
    if [ -z "$(app_pid)" ] || ! no_loops; then fail "what runs in $root is not the app: it is a mac-node"; fi
  else
    if [ -n "$(app_pid)" ] || no_loops; then fail "what runs in $root is not a command kept running: it is not a $named"; fi
  fi
  marker >"$root/.marker.next"
  mv "$root/.marker.next" "$root/.vandra-test-network"
  echo "marked as $named"
}

host_prepare() {
  only_vandra
  if [ ! -e "$root" ]; then
    if [ "$app" = yes ]; then
      found=$(app_places | present)
      [ -z "$found" ] || fail "there already, from another Vandra or an earlier test; if no Vandra here needs them, remove them yourself: $found"
    fi
    [ "$(df -Pk "$HOME" | awk 'END {print $4}')" -gt 5242880 ] || fail "less than 5 GB free"
    mkdir -m 700 "$root"
    marker >"$root/.vandra-test-network"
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
# host_free passes where nothing is installed yet, or that version is: up
# asks it of every machine before it touches any.
host_free() {
  [ ! -x "$program" ] || [ "$(sha "$program")" = "$(cat "$root/packages/$1.sha256" 2>/dev/null)" ] ||
    fail "what is installed is not the official $1: use upgrade or rollback"
}
host_install() { owned || fail "no test network here"; [ -x "$program" ] || place "$1"; }

# manifest is the one release the Nodes here are offered, rather than the
# latest, so that a later release does not change what is tried.
manifest() { printf 'https://github.com/%s/releases/download/v%s/stable.json\n' "$releases" "$1"; }

host_start() {
  owned || fail "no test network here"
  only_vandra
  want=$(manifest "$1")
  kept_by=1
  [ "$app" = no ] || kept_by=0
  if [ -n "$(node_pid)" ] && [ "$(loops | grep -c .)" = "$kept_by" ] && [ "$(cat "$root/manifest" 2>/dev/null)" = "$want" ]; then
    wait_for 30 "the Node does not answer" answers
    return
  fi
  at_screen
  # Even with no Node: a loop may be about to start one.
  host_stop
  if listening; then fail "port $port is in use"; fi
  printf '%s\n' "$want" >"$root/manifest"
  if [ "$app" = yes ]; then
    open -n -g --env VANDRA_DIR="$root/state" --env VANDRA_LISTEN="127.0.0.1:$port" --env VANDRA_LOGS="$root/logs" \
      --env VANDRA_SCRATCH="$root/scratch" --env VANDRA_AGENTS=fake --env VANDRA_UPDATE_MANIFEST="$want" \
      "$root/app/Vandra.app"
  else
    # As the systemd unit does: started again when it fails, which is also
    # how a Node that installed an update asks for the new build.
    env -i HOME="$home" PATH=/usr/bin:/bin:/usr/sbin:/sbin LANG=en_US.UTF-8 TMPDIR="$root/tmp" \
      VANDRA_SERVICE=systemd VANDRA_UPDATE_MANIFEST="$want" \
      nohup sh -c "$loop" vandra-test-network \
      "$program" node --dir "$root/state" --listen "127.0.0.1:$port" --agents fake --exit=false --invite=false \
      --scratch "$root/scratch" --network-name "Vandra test network" --log "$root/logs/node.log" \
      >>"$root/logs/node.out" 2>&1 </dev/null &
  fi
  wait_for 60 "the Node did not start" answers
  # The app takes no such option.
  if [ "$app" = yes ]; then call exit.setParticipation '{"off":true}' >/dev/null; fi
}

# host_stop asks what runs to end; "force" ends it where it does not.
host_stop() {
  owned || return 0
  # The loops first, for them to start no other Node meanwhile.
  pids=$(loops)
  # shellcheck disable=SC2086
  [ -z "$pids" ] || kill $pids 2>/dev/null || true
  wait_for 10 "what keeps the Node running did not stop" no_loops
  if [ "$app" = yes ]; then pids=$(app_pid); else pids=$(node_pid); fi
  # shellcheck disable=SC2086
  [ -z "$pids" ] || kill $pids 2>/dev/null || true
  seconds=30
  while [ -n "$(node_pid)$(app_pid)" ]; do
    seconds=$((seconds - 1))
    if [ "$seconds" -eq 0 ] && [ "${1:-}" = force ]; then
      # shellcheck disable=SC2046
      kill -KILL $(app_pid) $(node_pid) 2>/dev/null || true
    fi
    [ "$seconds" -gt 0 ] || { [ "${1:-}" = force ] && [ "$seconds" -gt -10 ]; } || fail "the Node did not stop"
    sleep 1
  done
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
  listed=$(call sessions) || return 1
  printf '%s\n' "$listed" | jq -r --arg title "$title" '[.. | objects | select(.title? == $title) | .id][0] // empty'
}
has_session() { [ -n "$(session_id)" ]; }
has_agent() { call agents | jq -e '.rows[] | select(.id == "fake")'; }
replies() {
  call session.read "{\"session\":\"$1\",\"limit\":100}" | grep -cF "You said: $2" || true
}
replied() { [ "$(replies "$1" "$2")" -gt 0 ]; }
# host_session makes this Node's one session if it has none. Only up asks for
# it: anywhere else a missing session is a lost one.
host_session() {
  id=$(session_id) || fail "could not list the sessions"
  [ -z "$id" ] || return 0
  # A Node answers a little before its agents are there.
  wait_for 30 "the fake agent is missing" has_agent
  call session.create "{\"agent\":\"fake\",\"title\":\"$title\"}" >/dev/null
  wait_for 10 "the session is missing" has_session
}
# host_talk sends a message to that session and waits for the fake agent's
# answer.
host_talk() {
  # Just after a restart it may not be listed yet.
  wait_for 20 "the session is missing" has_session
  id=$(session_id) || fail "could not list the sessions"
  call session.send "{\"session\":\"$id\",\"text\":\"$1\"}" >/dev/null
  wait_for 30 "the agent did not answer $1" replied "$id" "$1"
}

# host_kept lists what an update must leave as it was, a line for each. It
# fails unless it could read all of it and there is some of each kind.
host_kept() {
  [ -n "$(node_pid)" ] || fail "the Node is not running"
  network=$(jq -er .network "$root/state/identity.json") || fail "could not read the Network"
  nodes=$(vandra nodes --dir "$root/state") || fail "could not list the Nodes"
  devices=$(vandra devices --dir "$root/state") || fail "could not list the devices"
  id=$(session_id) || fail "could not list the sessions"
  [ -n "$id" ] || fail "the session is missing"
  said=$(call session.read "{\"session\":\"$id\",\"limit\":100}") || fail "could not read the session"
  nodes=$(printf '%s\n' "$nodes" | awk 'NR > 1 && NF {print "node", $1, $2}')
  devices=$(printf '%s\n' "$devices" | awk 'NR > 1 && NF {print "device", $1, $2}')
  said=$(printf '%s\n' "$said" | grep -oE 'You said: [a-z0-9.-]+' | sort -u | sed 's/^/reply /')
  [ -n "$nodes" ] || fail "no Node is listed"
  [ -n "$devices" ] || fail "no device is listed"
  [ -n "$said" ] || fail "the session has no reply"
  printf 'network %s\n%s\n%s\nsession %s\n%s\n' "$network" "$nodes" "$devices" "$id" "$said"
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
  # What cannot be read is said, and the rest shown.
  (host_kept) || true
  vandra nodes --dir "$root/state"
}
# host_steady is what may not change while a machine is watched. It fails
# where there is no Node at work to watch.
host_steady() {
  owned || fail "no test network here"
  pid=$(node_pid)
  [ -n "$pid" ] || fail "the Node is not running"
  version=$(running_version)
  [ -n "$version" ] || fail "the Node does not answer"
  checked "$version" || fail "the Node does not run the official $version"
  echo "version $version, official build: yes"
  echo "program $(running_sha)"
  echo "pid $pid, started $(LC_ALL=C ps -o lstart= -p "$pid")"
  host_kept
}

# offered says whether that version is the one the Node looks for updates to.
offered() {
  offer=$(vandra update --dir "$root/state" --dry-run --json) || return 1
  [ "$(printf '%s\n' "$offer" | jq -r '.[] | select(.local) | .target')" = "$1" ]
}
# checked says whether the Node runs the official build of a version.
checked() { runs "$1" && [ -s "$root/packages/$1.sha256" ] && [ "$(running_sha)" = "$(cat "$root/packages/$1.sha256")" ]; }
host_checked() { checked "$1" || fail "it runs $(running_version), not the official $1: use upgrade or rollback"; }

host_upgrade() {
  # Offered this release, it may have to be started again first.
  host_start "$1"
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
host_runs() { if runs "$1"; then echo yes; else echo no; fi; }
# host_asked says whether the Node is stopped, answers or is unanswered. One
# that hangs is given up by the command itself, after two minutes.
host_asked() {
  [ -n "$(node_pid)" ] || { echo stopped; return; }
  began=$(date +%s)
  until call sessions >/dev/null 2>&1; do
    [ $(($(date +%s) - began)) -lt 20 ] || { echo unanswered; return; }
    sleep 2
  done
  echo answers
}
# host_rollback works on a stopped Node too, and on one unanswered: the newer
# build may not start, or hang.
host_rollback() {
  only_vandra
  force=""
  if [ "$2" = unanswered ]; then
    force=force
  elif [ -n "$(node_pid)" ]; then
    listed=$(call sessions) || fail "could not list the sessions"
    busy=$(printf '%s\n' "$listed" | grep -oE 'SESSION_STATE_[A-Z_]+' | grep -vc '_IDLE$' || true)
    [ "$busy" = 0 ] || fail "a session is not idle"
  fi
  # Started anew also when that version is there already: the older release
  # is then what it is offered, not the one it came from.
  if [ -n "$force" ] || ! checked "$1" || ! offered "$1"; then
    at_screen
    host_stop "$force"
    place "$1"
    host_start "$1"
  fi
  wait_for 60 "the Node does not run the official $1" checked "$1"
  wait_for 20 "the Node still looks for another release than $1" offered "$1"
}

host_down() {
  if [ -e "$root" ]; then
    host_stop
    # Holders and plugins outlive their Node for a while.
    pids=$(ours)
    # shellcheck disable=SC2086
    [ -z "$pids" ] || kill $pids 2>/dev/null || true
    wait_for 20 "some of its processes did not stop" gone
    if [ "$app" = yes ]; then
      /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister \
        -u "$root/app/Vandra.app" >/dev/null 2>&1 || true
    fi
    # The marker last: without it what is left of an interrupted down would
    # be refused.
    find "$root" -mindepth 1 -maxdepth 1 ! -name .vandra-test-network -exec rm -rf {} +
    rm -rf "$root"
    said="removed"
  else
    said="nothing to remove"
  fi
  left=$([ ! -e "$root" ] || echo "$root"; ours; ! listening || echo "port $port")
  [ -z "$left" ] || fail "still there: $left"
  others=""
  [ "$app" = no ] || others=$(app_places | present)
  [ -z "$others" ] || said="$said; left alone, for they may be another Vandra's: $others"
  echo "$said"
}

on_host() {
  kind=$1 named=$1 releases=$2 port=$3 command=$4
  shift 4
  root=$HOME/$folder
  app=no
  home=$root/home
  program=$root/app/Vandra.app/Contents/Helpers/vandra
  case "$kind" in
    mac) app=yes home=$HOME system=Darwin ;;
    mac-node) kind=mac system=Darwin ;;
    linux) program=$root/bin/vandra system=Linux ;;
    *) fail "no such kind: $kind" ;;
  esac
  [ "$(uname -s)" = "$system" ] || fail "this machine is $(uname -s), not $named"
  if [ "$command" != mark ] && { [ -e "$root" ] || [ -L "$root" ]; }; then
    owned || fail "$root is not this script's, or not of a $named: its marker says \"$(sed -n 2p "$root/.vandra-test-network" 2>/dev/null)\""
  fi
  "host_$command" "$@"
}

if [ "${1:-}" = host ]; then
  shift
  on_host "$@"
  exit
fi

# --- Here.

usage() { fail "usage: scripts/test-network.sh up|upgrade VERSION, rollback VERSION [--unanswered], watch [MINUTES], or status|down|mark"; }
command=${1:-}
[ "$#" -eq 0 ] || shift
unanswered=""
case "$command" in
  up | upgrade) [ "$#" -eq 1 ] || usage ;;
  rollback)
    case "$#:${2:-}" in 1:) ;; 2:--unanswered) unanswered=yes ;; *) usage ;; esac
    ;;
  watch)
    [ "$#" -le 1 ] || usage
    printf '%s\n' "${1:-10}" | grep -Eqx '[1-9][0-9]{0,3}' || fail "expected a number of minutes, such as 10"
    ;;
  status | down | mark) [ "$#" -eq 0 ] || usage ;;
  *) usage ;;
esac
case "$command" in up | upgrade | rollback) checked_version "$1" ;; esac

self=$0
cd "$(dirname "$0")/.."
self=scripts/$(basename "$self")
cache=bin/test-network

quoted() {
  for word in "$@"; do
    printf " '%s'" "$(printf '%s' "$word" | sed "s/'/'\\\\''/g")"
  done
}
# A connection that died is noticed within a minute.
reach="-o BatchMode=yes -o ConnectTimeout=10 -o ServerAliveInterval=15 -o ServerAliveCountMax=3"
# at runs a command of the part above on machine $1, "KIND=HOST".
at() {
  target=$1
  shift
  # shellcheck disable=SC2086,SC2029
  ssh $reach "${target#*=}" \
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
    [ ! -f "$release/$name" ] || continue
    # Under another name until it is whole.
    gh release download "v$1" --repo "$releases" --pattern "$name" --output "$release/$name.part" --clobber
    mv "$release/$name.part" "$release/$name"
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
    at "$machine" steady || fail "$machine is not at work"
  done
}

# provide has a version's checked package on a machine.
provide() {
  arch=""
  case "$1" in linux=*)
    # shellcheck disable=SC2086
    case "$(ssh $reach "${1#*=}" uname -m </dev/null)" in
      x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; *) fail "no package for this machine" ;;
    esac ;;
  esac
  name=$(asset "${1%%=*}" "$arch")
  fetch "$2" "$name"
  at "$1" has "$2" "$digest" && return
  # shellcheck disable=SC2086
  scp -q $reach "$release/$name" "${1#*=}:$folder/packages/$2.new"
  at "$1" package "$2" "$digest"
}

# baseline reads what a machine has into $before, twice alike: just after a
# restart it can read incomplete, and what is missing here is not missed.
baseline() {
  before=$(mktemp) after=$(mktemp)
  reads=0
  while :; do
    at "$1" kept >"$after" || { echo "${1%%=*}: could not read all it has" >&2; return 1; }
    sort -o "$after" "$after"
    if [ "$reads" -gt 0 ] && cmp -s "$before" "$after"; then return; fi
    reads=$((reads + 1))
    [ "$reads" -lt 6 ] || { echo "${1%%=*}: what it has does not stay the same" >&2; return 1; }
    cp "$after" "$before"
    sleep 5
  done
}
# kept runs a step to a version on a machine and requires all of its baseline
# to be there after.
kept() {
  machine_kept=$1
  shift
  ran=$(at "$machine_kept" runs "$2")
  began=$(date +%s)
  at "$machine_kept" "$@"
  [ "$ran" = yes ] || echo "${machine_kept%%=*}: $1 took $(($(date +%s) - began)) s"
  # Only what stays missing is lost. A read that fails says why, and has
  # nothing of what there was.
  reads=1
  while :; do
    at "$machine_kept" kept >"$after" || : >"$after"
    sort -o "$after" "$after"
    lost=$(comm -23 "$before" "$after")
    [ -n "$lost" ] && [ "$reads" -lt 6 ] || break
    reads=$((reads + 1))
    sleep 5
  done
  rm -f "$before" "$after"
  [ -z "$lost" ] || fail "lost by $1, after $reads reads: $lost"
  [ "$reads" -eq 1 ] || echo "${machine_kept%%=*}: all there at read $reads"
  at "$machine_kept" talk "$1-$(date +%s)"
  if [ "$ran" = yes ]; then
    # What an earlier, interrupted run lost is not in the baseline.
    echo "${machine_kept%%=*}: ran $2 already, so this was no $1 and there is nothing to compare with; it answers"
  else
    echo "${machine_kept%%=*}: kept its Network, Nodes, devices, session and replies, and answers"
  fi
}

for tool in gh jq ssh scp openssl; do command -v "$tool" >/dev/null || fail "$tool is missing here"; done
case "$command" in up | upgrade | rollback)
  # LibreSSL, macOS's own openssl, cannot check the releases' signatures.
  openssl pkeyutl -help 2>&1 | grep -q -e -rawin || fail "$(openssl version) cannot check signatures; put OpenSSL 3 first in PATH"
  ;;
esac
if [ "$command" = mark ]; then
  for machine in $machines; do
    said=$(at "$machine" mark) || fail "$machine is not marked"
    echo "$machine: $said"
  done
  exit
fi
# A machine named wrongly stops all of it, before any other is touched.
for machine in $machines; do at "$machine" fits || fail "nothing was done, for $machine"; done
case "$command" in
  up)
    for machine in $machines; do at "$machine" free "$1" || fail "nothing was done, for $machine"; done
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
      at "$machine" checked "$1"
      at "$machine" session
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
    at_start=$(steady) || exit 1
    printf '%s\n' "$at_start" | grep -E "^(==|version|pid)"
    passed=0
    while [ "$passed" -lt "$minutes" ]; do
      sleep 60
      passed=$((passed + 1))
      now=$(steady) || fail "it did not last $passed minutes"
      [ "$now" = "$at_start" ] || { printf '%s\n' "$now" >&2; fail "something changed within $passed minutes"; }
    done
    for machine in $machines; do at "$machine" talk "watch-$(date +%s)"; done
    echo "unchanged for $minutes minutes, and each answers: builds, processes, Networks, Nodes, devices, sessions"
    ;;
  upgrade)
    for machine in $machines; do
      provide "$machine" "$1"
      baseline "$machine" || fail "$machine is not upgraded, nor any after it"
      kept "$machine" upgrade "$1"
    done
    ;;
  rollback)
    broken=""
    for machine in $machines; do
      provide "$machine" "$1"
      state=$(at "$machine" asked) || fail "could not reach $machine"
      if [ "$state" = unanswered ] && [ -z "$unanswered" ]; then
        fail "the Node of $machine runs but does not answer, so whether a turn is running there cannot be told; to end it all the same: rollback $1 --unanswered"
      fi
      if [ "$state" = answers ] && baseline "$machine"; then
        kept "$machine" rollback "$1" "$state"
        continue
      fi
      # What is broken is what a rollback is for: it goes on, and says that
      # it cannot tell what was lost.
      at "$machine" rollback "$1" "$state"
      why="it was not all there before"
      case "$state" in stopped) why="it was stopped" ;; unanswered) why="it did not answer" ;; esac
      if at "$machine" talk "rollback-$(date +%s)"; then
        echo "${machine%%=*}: rolled back to $1; $why, so there is nothing to compare with; it answers"
      else
        echo "${machine%%=*}: rolled back to $1; $why, so there is nothing to compare with; its session is missing or does not answer"
        broken="$broken $machine"
      fi
    done
    [ -z "$broken" ] || fail "rolled back to $1, but without a session that answers:$broken"
    ;;
  down)
    for machine in $machines; do
      said=$(at "$machine" down) || fail "$machine is not removed, nor any after it"
      echo "${machine%%=*}: $said"
    done
    ;;
esac
