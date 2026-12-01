#!/usr/bin/env python3
"""自动生成 pronounce.json 的"地"字条目。

中文 TTS 最常错的一个点是：作副词后缀的"地"（de）被念成 dì。
"的"永远念 de，所以把这类"地"改写成"的"再送进 TTS，读音必然正确；
展示层再按整句还原，读者看到的还是原文。

判定用 jieba 词性：单字"地"且词性为 uv/u 才算助词；"地方/目的/落地"这类
名词性"地"（词性 n/s）不动。另外补一条："多地""更地"这类被合并的写法。
"""
import sys, os, json, glob, re
import jieba.posseg as ps

ADVERB_TAIL = set("多少更快慢好早晚轻重静默稳紧远近大小高低深浅长短冷热急缓细粗清楚平安顺渐逐陆连迅猛悄毅果断从容认特单相自动主")
NOUN_NEXT = set("方基产地位置球区盘上里址图铁面毯板震形域带雷道块价质段标缘")

def is_particle(word, flag, prev_ch, next_ch):
    if word != "地":
        return flag in ("uv", "u")
    if flag in ("uv", "u"):
        return True
    # 被吞进"多地""更地"这类词里的助词
    if prev_ch in ADVERB_TAIL and next_ch not in NOUN_NEXT and next_ch:
        return True
    return False

def fix_clause(clause):
    out, changed = [], False
    tokens = list(ps.cut(clause))
    # 逐字重建，记录每个 token 的起始位置
    pos = 0
    for tok in tokens:
        w = tok.word
        if "地" in w:
            for i, ch in enumerate(w):
                if ch == "地":
                    prev = w[i-1] if i > 0 else (clause[pos-1] if pos > 0 else "")
                    nxt = w[i+1] if i+1 < len(w) else (clause[pos+len(w)] if pos+len(w) < len(clause) else "")
                    if is_particle("地", tok.flag, prev, nxt):
                        out.append("的"); changed = True; continue
                out.append(ch)
        else:
            out.append(w)
        pos += len(w)
    return "".join(out), changed

def main():
    book = sys.argv[1]
    existing_path = os.path.join(book, "pronounce.json")
    existing = {}
    if os.path.exists(existing_path):
        existing = json.load(open(existing_path, encoding="utf-8"))
    entries, n_geo = {}, 0
    for f in sorted(glob.glob(os.path.join(book, "chapters", "*", "script.txt"))):
        text = open(f, encoding="utf-8").read()
        body = re.sub(r"^TITLE:.*$", "", text, flags=re.M)
        for clause in re.split(r"(?<=[。！？；])", body):
            if "地" not in clause or len(clause) < 4:
                continue
            fixed, changed = fix_clause(clause)
            if changed and fixed != clause:
                entries[clause] = fixed
                n_geo += clause.count("地") - fixed.count("地")
    merged = dict(existing)
    merged.update(entries)
    json.dump(merged, open(existing_path, "w"), ensure_ascii=False, indent=2)
    print(f"新增 {len(entries)} 条整句改写，覆盖 {n_geo} 个助词'地'；pronounce.json 共 {len(merged)} 条")
    for k in list(entries)[:5]:
        print("  ", k[:40], "→", entries[k][:40])

if __name__ == "__main__":
    main()
