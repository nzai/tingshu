#!/usr/bin/env python3
"""Edge TTS 引擎：实现 tingshu 的 exec 引擎协议。

  edge_bridge.py --list-voices
  edge_bridge.py --synth req.json out.mp3

协议见 internal/tts/tts.go。句子边界取自 Edge 的 SentenceBoundary 事件
（中文只有句级，没有字级）。
"""
import asyncio
import json
import os
import sys

VOICES = [
    {"id": "zh-CN-YunxiNeural", "label": "云希·男声叙事", "lang": "zh-CN"},
    {"id": "zh-CN-YunjianNeural", "label": "云健·浑厚", "lang": "zh-CN"},
    {"id": "zh-CN-YunyangNeural", "label": "云扬·播音", "lang": "zh-CN"},
    {"id": "zh-CN-XiaoxiaoNeural", "label": "晓晓·女声", "lang": "zh-CN"},
    {"id": "en-US-AndrewMultilingualNeural", "label": "Andrew·美式男声（中英）", "lang": "zh-CN"},
]


def list_voices():
    json.dump(
        {"engine": "edge", "boundaries": True, "rates": True, "voices": VOICES},
        sys.stdout,
        ensure_ascii=False,
    )
    print()


def synth(req_path, out_path):
    import edge_tts  # 只有合成时才需要

    with open(req_path, encoding="utf-8") as f:
        req = json.load(f)

    text = req.get("text", "").strip()
    if not text:
        print("空文本", file=sys.stderr)
        return 2

    voice = req.get("voice") or "zh-CN-YunxiNeural"
    rate = req.get("rate") or "+0%"

    async def run():
        communicate = edge_tts.Communicate(text, voice, rate=rate)
        events = []
        with open(out_path, "wb") as audio:
            async for chunk in communicate.stream():
                if chunk["type"] == "audio":
                    audio.write(chunk["data"])
                elif chunk["type"] == "SentenceBoundary":
                    events.append(
                        {
                            "offset_ms": chunk["offset"] // 10000,
                            "duration_ms": chunk["duration"] // 10000,
                            "text": chunk["text"],
                        }
                    )
        return events

    events = asyncio.run(run())
    if not events:
        print("没有拿到句子边界，可能是限流", file=sys.stderr)
        return 3

    events_path = os.path.splitext(out_path)[0] + ".events.json"
    with open(events_path, "w", encoding="utf-8") as f:
        json.dump(events, f, ensure_ascii=False)
    return 0


def main(argv):
    if len(argv) == 2 and argv[1] == "--list-voices":
        list_voices()
        return 0
    if len(argv) == 4 and argv[1] == "--synth":
        return synth(argv[2], argv[3])
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))
