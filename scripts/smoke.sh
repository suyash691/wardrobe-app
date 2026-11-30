#!/usr/bin/env bash
# End-to-end smoke against a running server: setup, login, invite, join.
# Usage: scripts/smoke.sh http://127.0.0.1:8080
set -euo pipefail
base=${1:-http://127.0.0.1:8080}
jar=$(mktemp)
jar2=$(mktemp)
trap 'rm -f "$jar" "$jar2"' EXIT

csrf() { awk -v n=csrf '$6==n {print $7}' "$1"; }
status() { curl -sS -o /dev/null -w '%{http_code}' -b "$1" -c "$1" "${@:2}"; }

echo "healthz: $(curl -sS "$base/healthz")"

echo -n "anonymous / redirects to setup: "
curl -sS -o /dev/null -w '%{http_code} %{redirect_url}\n' -b "$jar" -c "$jar" "$base/"

curl -sS -o /dev/null -b "$jar" -c "$jar" "$base/setup"
echo -n "setup: "
status "$jar" -X POST "$base/setup" \
  --data-urlencode "csrf=$(csrf "$jar")" \
  --data-urlencode "household_name=Home" --data-urlencode "currency=EUR" --data-urlencode "size_system=EU" \
  --data-urlencode "timezone=Europe/Dublin" --data-urlencode "locale=en" \
  --data-urlencode "admin_name=Ana" --data-urlencode "email=ana@example.com" \
  --data-urlencode "password=correct horse battery" --data-urlencode "password_confirm=correct horse battery"
echo

echo -n "home after setup (pseudo): "
curl -sS -b "$jar" -c "$jar" -H 'Accept-Language: en-x-pseudo' "$base/" | grep -o '<h1>[^<]*</h1>'

echo -n "create invite: "
page=$(curl -sS -b "$jar" -c "$jar" -X POST "$base/admin/invites" \
  --data-urlencode "csrf=$(csrf "$jar")" --data-urlencode "name=Bo" --data-urlencode "role=member")
link=$(grep -o 'href="[^"]*/join/[^"]*"' <<<"$page" | head -1 | cut -d'"' -f2)
echo "$link"
grep -q 'data:image/png;base64,' <<<"$page" && echo "qr: present"

curl -sS -o /dev/null -b "$jar2" -c "$jar2" "$link"
echo -n "join: "
status "$jar2" -X POST "$link" \
  --data-urlencode "csrf=$(csrf "$jar2")" --data-urlencode "email=bo@example.com" \
  --data-urlencode "password=correct horse battery" --data-urlencode "password_confirm=correct horse battery"
echo
echo -n "bo sees home: "; status "$jar2" "$base/"; echo
echo -n "bo blocked from admin: "; status "$jar2" "$base/admin/users"; echo
echo -n "join link reused: "; status "$jar2" "$link"; echo

echo -n "csrf-less post: "
curl -sS -o /dev/null -w '%{http_code}\n' -b "$jar" -X POST "$base/logout"
echo -n "logout: "; status "$jar" -X POST "$base/logout" --data-urlencode "csrf=$(csrf "$jar")"; echo
echo -n "after logout /: "; curl -sS -o /dev/null -w '%{http_code} %{redirect_url}\n' -b "$jar" "$base/"
