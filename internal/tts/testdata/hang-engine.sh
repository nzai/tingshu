#!/usr/bin/env bash
# 永远不返回：模拟 websocket 卡死。
case "${1:-}" in
  --list-voices) echo '{"engine":"hang","boundaries":false,"voices":[]}' ;;
  --synth) sleep 30 ;;
esac
