#!/usr/bin/env bash
# 把请求里的 text 原样回显到 events，用来验证并发时每个块读到的是自己的请求。
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
case "${1:-}" in
  --list-voices) echo '{"engine":"echo","boundaries":true,"voices":[]}' ;;
  --synth)
    python3 - "$2" "$3" "$here" <<'PY'
import json, os, shutil, sys
req, out, here = sys.argv[1], sys.argv[2], sys.argv[3]
text = json.load(open(req, encoding="utf-8"))["text"]
shutil.copy(os.path.join(here, "mini.mp3"), out)
events = [{"offset_ms": 0, "duration_ms": 1000, "text": text}]
json.dump(events, open(out.rsplit(".", 1)[0] + ".events.json", "w", encoding="utf-8"), ensure_ascii=False)
PY
    ;;
esac
