#!/usr/bin/env python3
"""自动生成 pronounce.json 的"地"字条目。

中文 TTS 最常错的一个点是：作副词后缀的"地"（de）被念成 dì。
"的"永远念 de，所以把这类"地"改写成"的"再送进 TTS，读音必然正确；
展示层再按整句还原，读者看到的还是原文。

判定用 jieba 词性：单字"地"且词性为 uv/u 才算助词；"地方/目的/落地"这类
名词性"地"（词性 n/s）不动。另外补一条："多地""更地"这类被合并的写法。
"""
import sys, os, json, glob, re
import jieba
import jieba.posseg as ps

ADVERB_TAIL = set("多少更快慢好早晚轻重静默稳紧远近大小高低深浅长短冷热急缓细粗清楚平安顺渐逐陆连迅猛悄毅果断从容认特单相自动主")
NOUN_NEXT = set("方基产地位置球区盘上里址图铁面毯板震形域带雷道块价质段标缘")

# 这些"X+地"是名词，和副词后缀的"地"（de）同形不同音，绝不能改写。
# 用固定词表而不是查 jieba 词性：副词尾巴（实/心/台/阶/性…）也会拼出名词词条
# （实地、心地、台地、阶地），查词典会把真正的副词误判成名词。
NOUN_LEFT = {
    "高地", "平地", "场地", "基地", "当地", "各地", "本地", "外地", "内地",
    "土地", "地产", "地方", "地面", "地位", "地下", "地上", "地带", "地址",
    "地图", "地铁", "地盘", "地价", "地质", "地震", "地雷", "地域", "地段",
    "地标", "草地", "林地", "工地", "营地", "空地", "菜地", "麦地", "坟地",
    "田地", "耕地", "驻地", "领地", "属地", "湿地", "盆地", "山地", "谷地",
    "洼地", "滩地", "坡地", "荒地", "绿地", "沙地", "雪地", "故地", "旧地",
    "异地", "原地", "产地", "地头", "地带",
}


def is_noun_compound(prev_ch, next_ch):
    return (prev_ch + "地") in NOUN_LEFT


def is_particle(word, flag, prev_ch, next_ch, prev_flag=""):
    if word != "地":
        # 整个词被标成助词（uv/u），或者像"猛地"这种副词词条
        if flag in ("uv", "u"):
            return True
        return word.endswith("地") and flag in ("d", "a", "v")
    # 前一个词是介词时，"地"多半是名词（把地卖了）
    if prev_flag == "p":
        return False
    # 与相邻字组成名词性词（高地/平地/地产/地方…）就不动
    if is_noun_compound(prev_ch, next_ch):
        return False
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
    prev_flag = ""
    for tok in tokens:
        w = tok.word
        if "地" in w:
            for i, ch in enumerate(w):
                if ch == "地":
                    prev = w[i-1] if i > 0 else (clause[pos-1] if pos > 0 else "")
                    nxt = w[i+1] if i+1 < len(w) else (clause[pos+len(w)] if pos+len(w) < len(clause) else "")
                    # 传 token 本身而不是"地"：否则"平地/场地"这种多字词会被当成单字助词
                    if is_particle(w, tok.flag, prev, nxt, prev_flag):
                        out.append("的"); changed = True; continue
                out.append(ch)
        else:
            out.append(w)
        prev_flag = tok.flag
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
