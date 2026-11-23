#!/usr/bin/env bash
# 前两次 --synth 故意失败，第三次成功。用于验证引擎层重试。
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
counter="${FLAKY_COUNTER:?需要 FLAKY_COUNTER 环境变量}"
case "${1:-}" in
  --list-voices)
    echo '{"engine":"flaky","boundaries":true,"voices":[{"id":"v1","label":"x","lang":"zh-CN"}]}'
    ;;
  --synth)
    out="$3"
    n=0
    [ -f "$counter" ] && n=$(cat "$counter")
    n=$((n+1))
    echo "$n" > "$counter"
    if [ "$n" -lt 3 ]; then
      echo "simulated rate limit #$n" >&2
      exit 1
    fi
    cp "$here/mini.mp3" "$out"
    echo '[{"offset_ms":0,"duration_ms":1000,"text":"。"}]' > "${out%.mp3}.events.json"
    ;;
esac
