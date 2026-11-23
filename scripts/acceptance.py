#!/usr/bin/env python3
"""验收统计：读 data/library 下的一本书，核对音频/时间轴/对齐/图注。

用法: scripts/acceptance.py "<作者>/<书名>"
"""
import json
import os
import subprocess
import sys

ROOT = os.path.join(os.path.dirname(__file__), "..", "data", "library")


def duration(path):
    out = subprocess.run(
        ["ffprobe", "-v", "error", "-show_entries", "format=duration",
         "-of", "csv=p=0", path], capture_output=True, text=True).stdout.strip()
    return float(out) if out else 0.0


def main(book_id):
    book_dir = os.path.join(ROOT, book_id)
    book = json.load(open(os.path.join(book_dir, "book.json"), encoding="utf-8"))
    figcache = {}
    fp = os.path.join(book_dir, "figcache.json")
    if os.path.exists(fp):
        figcache = json.load(open(fp, encoding="utf-8"))

    print(f"《{book['title']}》 {book['author']}  TTS={book['tts']['engine']}/{book['tts']['voice']}")
    print(f"{'章':>3} {'时长':>7} {'cues':>5} {'末句-时长':>9} {'sync':>12} {'段落':>4} {'图':>3} 标题")
    total = 0.0
    rows = []
    ch_root = os.path.join(book_dir, "chapters")
    for name in sorted(os.listdir(ch_root)):
        ch = os.path.join(ch_root, name)
        meta = json.load(open(os.path.join(ch, "meta.json"), encoding="utf-8"))
        audio = os.path.join(ch, "audio.mp3")
        cues = json.load(open(os.path.join(ch, "cues.json"), encoding="utf-8"))
        src = json.load(open(os.path.join(ch, "source.json"), encoding="utf-8"))
        d = duration(audio) if os.path.exists(audio) else 0.0
        total += d
        drift = d - cues[-1]["e"] if cues else 0
        figs = sum(len(p.get("figs", [])) for p in src)
        print(f"{meta['num']:>3} {d:7.1f} {len(cues):>5} {drift:9.2f} {meta['sync']:>12} "
              f"{len(src):>4} {figs:>3} {meta['title']}")
        rows.append((meta, d, len(cues), drift, len(src), figs))

    ok = [r for r in rows if r[0]["sync"] == "ok"]
    print(f"\n合计 {len(rows)} 章 {total/60:.1f} 分钟；sync ok {len(ok)}/{len(rows)}；"
          f"图注 {len(figcache)} 条")
    worst = max((abs(r[3]) for r in rows), default=0)
    print(f"时间轴最大偏差 {worst:.2f} 秒（末句结束 vs 音频时长）")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1] if len(sys.argv) > 1 else
                  "Mark Minervini/Trade Like a Stock Market Wizard"))
