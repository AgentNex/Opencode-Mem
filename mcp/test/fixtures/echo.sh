#!/bin/sh
# Echoes the argv it received inside a successful JSON envelope.
json=""
for a in "$@"; do
  esc=$(printf '%s' "$a" | sed 's/\\/\\\\/g; s/"/\\"/g')
  if [ -z "$json" ]; then
    json="\"$esc\""
  else
    json="$json,\"$esc\""
  fi
done
printf '{"ok":true,"data":{"args":[%s]}}\n' "$json"
