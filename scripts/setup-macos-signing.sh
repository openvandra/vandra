#!/bin/sh
# setup-macos-signing.sh puts a signing identity in a keychain of its own,
# kept off the search list so that only builds naming it can sign with it.
#
#   scripts/setup-macos-signing.sh identity.p12 [intermediate.cer ...] < p12-password
#
# The keychain gets a random password, kept in the login keychain for
# scripts/build-macos.sh to unlock it with. The intermediates, being public,
# go in the login keychain: codesign finds a chain only on the search list. The private key cannot be
# exported again and only codesign may use it. Passwords never go on a
# command line: they reach security(1) through its interactive mode.
set -eu

kc="$HOME/Library/Keychains/vandra-codesign.keychain-db"
login="$HOME/Library/Keychains/login.keychain-db"
service=vandra-codesign

[ $# -ge 1 ] || { echo "usage: $0 identity.p12 [intermediate.cer ...] < p12-password" >&2; exit 2; }
[ ! -e "$kc" ] || { echo "$kc exists; delete it first to start again" >&2; exit 1; }
IFS= read -r p12pass || [ -n "$p12pass" ] || { echo "no p12 password on stdin" >&2; exit 2; }
kcpass="$(openssl rand -hex 32)"

# security -i splits its input on whitespace and takes quotes, so neither the
# paths nor the passwords may hold a quote.
for s in "$kc" "$@" "$p12pass"; do
  case "$s" in *\"*) echo "a path or password holds a quote" >&2; exit 2 ;; esac
done

# create-keychain puts the new keychain on the search list: note the list
# so as to put it back.
searched="$(security list-keychains -d user)"

p12="$1"; shift
{
  printf 'create-keychain -p "%s" "%s"\n' "$kcpass" "$kc"
  # No -l or -t: it stays unlocked until logout, sleep included.
  printf 'set-keychain-settings "%s"\n' "$kc"
  printf 'import "%s" -k "%s" -f pkcs12 -P "%s" -x -T /usr/bin/codesign\n' "$p12" "$kc" "$p12pass"
  # Lets codesign use the key without asking, while other apps still must.
  printf 'set-key-partition-list -S apple-tool:,apple: -k "%s" "%s"\n' "$kcpass" "$kc"
  printf 'add-generic-password -a "%s" -s %s -w "%s" -T /usr/bin/security -U "%s"\n' "$USER" "$service" "$kcpass" "$login"
} | security -i >/dev/null 2>&1 # its errors could echo a password back

eval "security list-keychains -d user -s $(printf '%s\n' "$searched" | tr '\n' ' ')"
for cer in "$@"; do security import "$cer" -k "$login" || true; done # true: already there

security find-identity -p codesigning "$kc" | grep -q '[1-9][0-9]* identities found' || {
  echo "no identity in $kc: check the p12 and its password" >&2; exit 1
}
security find-identity -p codesigning "$kc" | sed -n '/Matching/,/found/p'
