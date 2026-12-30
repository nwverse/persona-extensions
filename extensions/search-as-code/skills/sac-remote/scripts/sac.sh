#!/usr/bin/env bash
# sac METHOD PATH: one call to the search-as-code extension's API at the hub. The assistant's gate decides whether
# the call may go out (listing passes; reading session history asks the user the first time per computer, project
# and scope; restoring always asks) and adds the credential.
set -euo pipefail
if [ $# -lt 2 ]; then
  echo "usage: sac METHOD PATH" >&2
  exit 2
fi
method=$1
path=$2

curl_args=(-sS -X "$method")
if [ -n "${SAC_BASE:-}" ]; then
  exec curl "${curl_args[@]}" "${SAC_BASE}$path"
fi
if [ -n "${SAC_SOCKET:-}" ]; then
  if [ -n "${SAC_TOKEN:-}" ]; then
    printf 'header = "Authorization: Bearer %s"\n' "$SAC_TOKEN" |
      curl "${curl_args[@]}" --unix-socket "$SAC_SOCKET" -K - "http://sac$path"
    exit $?
  fi
  exec curl "${curl_args[@]}" --unix-socket "$SAC_SOCKET" "http://sac$path"
fi
echo "sac: SAC_BASE or SAC_SOCKET is not set" >&2
exit 1
