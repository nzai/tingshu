#!/usr/bin/env python3
"""扫讲稿，找出"读音和常见读法不同"的多音词——这正是 TTS 最容易念错的地方。

做法：jieba 分词 → 对每个含多音字的词，用 pypinyin 取词组读音，
再和该字单独出现时的首选读音比较，不一致的排前面。
"""
import sys, glob, json, collections
from pypinyin import pinyin, Style
import jieba

MULTI = set("长重行还得觉为数差调率难空倒分种中转涨降落便干发少好教结解看量磨宁片强散似缩提挑系相兴应犹载占着正只赚钻乘称处传当担待弹斗恶佛盖更共划会混几夹间将校禁尽卷乐累蒙没弄女漂屏迫铺曲圈任塞扫色煞晒扇省盛识宿汤帖吐屯瓦文吓鲜削血熏押咽佣于与吁晕咱攒脏扎炸挣症之")
STOP = set("的了是在和我你他她它不有个这那就也都对说很要到会能可下上里外后天年月日时分秒一只")

def first_reading(ch):
    r = pinyin(ch, style=Style.TONE3, heteronym=False)
    return r[0][0] if r else ""

def word_reading(w):
    return [p[0] for p in pinyin(w, style=Style.TONE3, heteronym=False)]

def main():
    files = sys.argv[1:] or glob.glob('data/library/*/*/chapters/*/script.txt')
    text = "\n".join(open(f, encoding='utf-8').read() for f in files)
    cnt = collections.Counter()
    for seg in jieba.cut(text):
        seg = seg.strip()
        if 2 <= len(seg) <= 4 and all('\u4e00' <= c <= '\u9fff' for c in seg):
            if any(c in MULTI for c in seg) and not all(c in STOP for c in seg):
                cnt[seg] += 1

    risky, normal = [], []
    for w, c in cnt.items():
        if c < 4:
            continue
        wr = word_reading(w)
        if len(wr) != len(w):
            continue
        diff = [(w[i], first_reading(w[i]), wr[i]) for i in range(len(w))
                if w[i] in MULTI and first_reading(w[i]) != wr[i]]
        (risky if diff else normal).append((c, w, " ".join(wr), diff))

    risky.sort(reverse=True)
    print(f"讲稿 {len(files)} 篇；高风险词 {len(risky)} 个（读音≠该字常见读音）\n")
    print(f"{'次数':>5}  {'词':<8} {'拼音':<18} 说明")
    for c, w, py, diff in risky[:35]:
        note = "、".join(f"{ch}:常读{a}→此处{b}" for ch, a, b in diff)
        print(f"{c:>5}  {w:<8} {py:<18} {note}")
    json.dump([{"count": c, "word": w, "pinyin": py,
                "diff": [{"ch": ch, "common": a, "here": b} for ch, a, b in diff]}
               for c, w, py, diff in risky],
              open('/tmp/polyphone.json', 'w'), ensure_ascii=False, indent=2)

if __name__ == '__main__':
    main()
