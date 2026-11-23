#!/usr/bin/env bash
# 测试用假引擎：实现 exec 协议的两条命令。
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"

case "${1:-}" in
  --list-voices)
    cat <<JSON
{"engine":"fake","boundaries":true,"rates":true,
 "voices":[{"id":"v1","label":"甲乙","lang":"zh-CN"},{"id":"v2","label":"丙丁","lang":"zh-CN"}]}
JSON
    ;;
  --synth)
    req="$2"; out="$3"
    if grep -q '"voice":"boom"' "$req"; then
      echo "engine exploded" >&2
      exit 1
    fi
    if grep -q '"voice":"silent"' "$req"; then
      : > "$out"          # 0 字节，模拟 edge-tts 的限流空响应
      echo '[]' > "${out%.mp3}.events.json"
      exit 0
    fi
    cp "$here/mini.mp3" "$out"
    cat > "${out%.mp3}.events.json" <<'JSON'
[{"offset_ms":0,"duration_ms":500,"text":"第一句。"},{"offset_ms":500,"duration_ms":500,"text":"第二句。"}]
JSON
    ;;
  *)
    echo "unknown flag" >&2
    exit 2
    ;;
esac
