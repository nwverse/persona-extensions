#!/bin/bash
# Regenerates the minimal copies of the hub's private packages the voice program uses (internal/{channel,transcript,
# compat,nodeproto,prompts,i18n,lazyre,hubapi}) from a checkout of github.com/nwverse/persona: for each, the
# declarations the code here names (the voice package and its tests, and the copies made before it), with what they
# need in turn (portcheck extract). Templates and catalogs are copied by name. Run from extensions/voice:
#   tools/portcheck/extract.sh <persona checkout>
# The result is what port.json's "decls" check holds the copies to; hubapi is then cut down (port.json changed_decls).
set -euo pipefail
src="${1:?usage: tools/portcheck/extract.sh <persona checkout>}"
cd "$(dirname "$0")/../.."
go build -o "${TMPDIR:-/tmp}/portcheck" ./tools/portcheck
pc="${TMPDIR:-/tmp}/portcheck"
roots() { # roots <package name> <files…>: the exported names <files…> select from <package name>
  local pkg=$1; shift
  grep -ohE "\\b$pkg\\.[A-Z][A-Za-z0-9_]*" "$@" 2>/dev/null | sed "s/^$pkg\\.//" | sort -u | tr '\n' ' '
}
consumers=internal/voice:internal/voice/voicetest
one() { # one <source package> <copy> <package name> [package clause]
  local from=$1 to=$2 name=$3
  find "internal/$to" -maxdepth 1 -name "*.go" ! -name "*_test.go" -delete 2>/dev/null || true # its Go files; its tests and data stay
  local files=(internal/voice/*.go internal/voice/voicetest/*.go)
  for d in ${consumers//:/ }; do files+=("$d"/*.go); done
  PORT_CONSUMERS=$consumers PORT_PACKAGE=${4:-} PORT_TRIM=${5:-} PORT_EXCLUDE=${PORT_EXCLUDE:-} PORT_DROP=${PORT_DROP:-} "$pc" extract "$src" "server/internal/$from" "internal/$to" $(roots "$name" "${files[@]}")
  consumers=$consumers:internal/$to
}
one channel channel channel
PORT_EXCLUDE=clipped one transcript transcript transcript # clipped: only a local name of the voice code selects it
one compat compat compat
one nodeproto nodeproto nodeproto
one prompts prompts prompts
one i18n i18n i18n
one lazyre lazyre lazyre
PORT_EXCLUDE="Session.MarshalJSON,Session.MarshalJSONTo,Session.UnmarshalJSON,Session.UnmarshalJSONFrom,Session.StartedAt" PORT_DROP="Interaction.Dialog,Session.Hierarchy" one proto hubapi proto hubapi trim
"$pc" rewrite internal/{channel,transcript,compat,nodeproto,prompts,i18n,lazyre,hubapi}/*.go
# Templates and catalogs, as they are (port.json "data"): the voice templates and its function tools' (with the one
# shared template they include), and the catalogs the code here reads.
rm -rf internal/prompts/{voice,mcp,shared}
mkdir -p internal/prompts/mcp internal/prompts/shared
cp -R "$src/server/internal/prompts/voice" internal/prompts/voice
cp -R "$src/server/internal/prompts/mcp/voice" internal/prompts/mcp/voice
cp "$src/server/internal/prompts/shared/mcp_language.md" internal/prompts/shared/
for lang in en ja zh-Hans; do
  mkdir -p "internal/i18n/locales/$lang"
  for c in _meta apierr-apierr channel-asks channel-turns hub-transcript_text voice-meeting voice-runs voice-suspend voice-upstream; do
    cp "$src/server/internal/i18n/locales/$lang/$c.json" "internal/i18n/locales/$lang/" # voice-channels.json is the package's own
  done
done
# The one change to a copy that the extraction cannot make (port.json changed_decls): the templates embedded are those
# copied.
sed -i.bak 's|^//go:embed agents assistant bot channel inbox kb tools shared mcp voice todo meeting subscriptions$|//go:embed mcp shared voice|' internal/prompts/prompts.go
rm -f internal/prompts/prompts.go.bak
gofmt -l internal | (! grep .)
