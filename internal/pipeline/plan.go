package pipeline

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// tocEntry 是目录里的一行。
type tocEntry struct {
	Num         int
	TitleEN     string
	PrintedPage int
}

// ChapterRange 是最终确定的章节区间，页码为 PDF 页序（1 起）。
type ChapterRange struct {
	Num       int
	TitleEN   string
	StartPage int
	EndPage   int
}

var (
	tocLine     = regexp.MustCompile(`(?i)^\s*CHAPTER\s+(\d+)\s+(.+?)\s+(\d{1,3})\s*$`)
	// 没有 "CHAPTER" 字样的目录：`1   Financial Machine Learning as a Distinct Subject   3`
	// 排除小节行（1.1 / 2.3.1）与罗马数字页码。
	tocNumLine  = regexp.MustCompile(`^(\d{1,2})[ \t]+([A-Z][^\t]*?)[ \t]{2,}(\d{1,3})[ \t]*$`)
	// 章名折行（标题占两行、页码在第二行）时，先记住章号和首行
	tocNumOnly  = regexp.MustCompile(`^(\d{1,2})[ \t]+([A-Z][^\t]{3,})$`)
	headerLine  = regexp.MustCompile(`(?i)^\s*CHAPTER\s+(\d+)\s+.*?(\d{1,3})\s*$`)
	tocContLine = regexp.MustCompile(`^\s*([A-Za-z].*?)\s+(\d{1,3})\s*$`)
	endMarker   = regexp.MustCompile(`(?i)^\s*(Acknowledgments|Index|About the Author)\s*$`)
	blankPage   = regexp.MustCompile(`(?i)intentionally left blank`)
)

// ParseTOC 从书前的目录页里读出章节号、标题、印刷页码。
func ParseTOC(pages []string) ([]tocEntry, bool) {
	var entries []tocEntry
	// 目录不一定在最前面：有的书前面有版权页、献词、序言、致谢，目录能排到 20 页开外
	// （Advances in Financial Machine Learning 的目录落在 PDF 第 14–23 页）。
	limit := len(pages)
	if limit > 30 {
		limit = 30
	}
	// 目录不一定在最前面（有的书前面有版权页、献词、序言），所以放宽到前 30 页；
	// 但正文里的表格行也会长得像 "3   Something   12"，因此只解析"像目录"的页面：
	// 页面上有 Contents 字样，或者至少命中 3 条带页码的编号行。
	isTOC := make([]bool, limit)
	for i := 0; i < limit; i++ {
		if strings.Contains(strings.ToLower(pages[i]), "contents") {
			isTOC[i] = true
			continue
		}
		hits := 0
		for _, line := range strings.Split(pages[i], "\n") {
			if tocNumLine.MatchString(strings.TrimSpace(line)) || tocLine.MatchString(strings.TrimSpace(line)) {
				hits++
			}
		}
		if hits >= 3 {
			isTOC[i] = true
		}
	}
	// 目录通常连成一片：从第一页目录页开始，一直算到最后一页命中页之后两页为止，
	// 中间那些只有小节行的页也算目录页（否则会漏章，导致章号不连续）。
	start := -1
	for i := 0; i < limit; i++ {
		if isTOC[i] {
			start = i
			break
		}
	}
	if start >= 0 {
		last := start
		for i := start; i < limit; i++ {
			if isTOC[i] {
				last = i
			}
			if i-last <= 2 {
				isTOC[i] = true
			}
		}
	}

	pendingNum := 0
	pendingTitle := ""
	for i := 0; i < limit; i++ {
		if !isTOC[i] {
			continue
		}
		for _, line := range strings.Split(pages[i], "\n") {
			s := strings.TrimSpace(line)
			if s == "" {
				continue
			}
			if m := tocNumLine.FindStringSubmatch(s); m != nil {
				num, _ := strconv.Atoi(m[1])
				page, _ := strconv.Atoi(m[3])
				title := strings.TrimSpace(m[2])
				// 标题里不该出现"逗号+页码"这种小节残留
				if !strings.Contains(title, ".") && page > 0 {
					entries = append(entries, tocEntry{Num: num, TitleEN: title, PrintedPage: page})
					pendingNum, pendingTitle = 0, ""
					continue
				}
			}
			if m := tocNumOnly.FindStringSubmatch(s); m != nil {
				if num, err := strconv.Atoi(m[1]); err == nil && num <= 99 {
					pendingNum = num
					pendingTitle = strings.TrimSpace(m[2])
					continue
				}
			}
			if m := tocLine.FindStringSubmatch(s); m != nil {
				num, _ := strconv.Atoi(m[1])
				page, _ := strconv.Atoi(m[3])
				title := strings.TrimSpace(pendingTitle + " " + strings.TrimSpace(m[2]))
				entries = append(entries, tocEntry{Num: num, TitleEN: title, PrintedPage: page})
				pendingNum, pendingTitle = 0, ""
				continue
			}
			if strings.HasPrefix(strings.ToUpper(s), "CHAPTER") {
				// "CHAPTER 10   A Picture Is Worth" —— 标题折到下一行
				rest := strings.TrimSpace(s[len("CHAPTER"):])
				fields := strings.SplitN(rest, " ", 2)
				if n, err := strconv.Atoi(fields[0]); err == nil {
					pendingNum = n
				}
				if len(fields) > 1 {
					pendingTitle = strings.TrimSpace(fields[1])
				}
				continue
			}
			if pendingNum > 0 {
				if m := tocContLine.FindStringSubmatch(s); m != nil {
					page, _ := strconv.Atoi(m[2])
					entries = append(entries, tocEntry{
						Num:         pendingNum,
						TitleEN:     strings.TrimSpace(pendingTitle + " " + strings.TrimSpace(m[1])),
						PrintedPage: page,
					})
					pendingNum, pendingTitle = 0, ""
					continue
				}
				pendingTitle = strings.TrimSpace(pendingTitle + " " + s)
			}
		}
	}
	if len(entries) < 3 {
		return nil, false
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Num < entries[j].Num })
	for i, e := range entries {
		if e.Num != i+1 {
			return nil, false
		}
	}
	return entries, true
}

// DetectChapters 把目录页码换算成 PDF 页序，并切出首尾相接的区间。
func DetectChapters(pages []string) ([]ChapterRange, bool) {
	entries, ok := ParseTOC(pages)
	if !ok {
		// 没有干净目录的书（机翻版目录经常是坏的）：退回"找章首页顶部标题"。
		return detectByHeadings(pages)
	}
	offset, ok := detectOffset(pages)
	if !ok {
		offset, ok = detectOffsetByPageNumber(pages)
	}
	if !ok {
		return nil, false
	}

	last := len(pages)
	for i, p := range pages {
		first := firstNonEmptyLine(p)
		if endMarker.MatchString(first) && i+1 > entries[len(entries)-1].PrintedPage+offset {
			last = i
			break
		}
	}
	for last > 0 {
		text := strings.TrimSpace(pages[last-1])
		if text == "" || blankPage.MatchString(text) {
			last--
			continue
		}
		break
	}

	var chapters []ChapterRange
	for i, e := range entries {
		start := e.PrintedPage + offset
		end := last
		if i+1 < len(entries) {
			end = entries[i+1].PrintedPage + offset - 1
		}
		if start < 1 || end > len(pages) || start > end {
			return nil, false
		}
		chapters = append(chapters, ChapterRange{
			Num: e.Num, TitleEN: e.TitleEN, StartPage: start, EndPage: end,
		})
	}
	return chapters, true
}

// headingLine 匹配章首页顶部的标题行：CHAPTER 4 / SECTION 4 / 第 4 节。
var headingLine = regexp.MustCompile(`(?i)^\s*(?:CHAPTER|SECTION|PART|第)\s*([0-9]{1,2}|[一二三四五六七八九十]{1,3})\s*(?:章|节|部)?\s*$`)

// detectByHeadings 找不到目录时，靠章首页顶部的章号标题切章。
// 不需要印刷页码偏移——用的是 PDF 页序本身。
func detectByHeadings(pages []string) ([]ChapterRange, bool) {
	type hit struct {
		num   int
		page  int
		title string
	}
	var hits []hit
	for i, page := range pages {
		if i < 3 { // 跳过封面/版权页
			continue
		}
		for _, line := range strings.Split(page, "\n")[:min(6, len(strings.Split(page, "\n")))] {
			m := headingLine.FindStringSubmatch(strings.TrimSpace(line))
			if m == nil {
				continue
			}
			num := parseNum(m[1])
			if num > 0 {
				hits = append(hits, hit{num: num, page: i + 1, title: titleAfterHeading(page)})
			}
			break
		}
	}
	if len(hits) < 2 {
		return nil, false
	}
	var out []ChapterRange
	for i, h := range hits {
		end := len(pages)
		if i+1 < len(hits) {
			end = hits[i+1].page - 1
		}
		if end <= h.page {
			continue
		}
		out = append(out, ChapterRange{Num: h.num, TitleEN: h.title, StartPage: h.page, EndPage: end})
	}
	// 同一章号可能出现两次（"INTRODUCTION" 之后的 "SECTION 1"），
	// 保留带标题的那条，并去掉重复章号。
	best := map[int]ChapterRange{}
	order := []int{}
	for _, r := range out {
		if prev, ok := best[r.Num]; ok {
			if prev.TitleEN == "" && r.TitleEN != "" {
				best[r.Num] = r
			}
			continue
		}
		best[r.Num] = r
		order = append(order, r.Num)
	}
	out = out[:0]
	for _, n := range order {
		out = append(out, best[n])
	}

	if len(out) < 2 {
		return nil, false
	}
	return out, true
}

func parseNum(s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	digits := map[rune]int{'一': 1, '二': 2, '三': 3, '四': 4, '五': 5,
		'六': 6, '七': 7, '八': 8, '九': 9, '十': 10}
	if s == "十" {
		return 10
	}
	if strings.HasPrefix(s, "十") {
		return 10 + digits[[]rune(s)[1]]
	}
	if strings.HasSuffix(s, "十") {
		return digits[[]rune(s)[0]] * 10
	}
	if len([]rune(s)) == 2 {
		return digits[[]rune(s)[0]]*10 + digits[[]rune(s)[1]]
	}
	return 0
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// detectOffset 用运行页眉里的印刷页码反推 PDF 页序偏移，取众数。
// pageNumOnly 只匹配"整行就是一个页码"的行（页眉/页脚的裸数字）。
var pageNumOnly = regexp.MustCompile(`^\s*-?\s*(\d{1,4})\s*-?\s*$`)

// detectOffsetByPageNumber 是 detectOffset 的兜底：有些书的页眉没有 "CHAPTER n" 字样，
// 只有页脚一个裸页码，那就靠"PDF 页序 - 印刷页码"的多数票来定偏移。
func detectOffsetByPageNumber(pages []string) (int, bool) {
	votes := map[int]int{}
	for i, p := range pages {
		lines := strings.Split(strings.TrimSpace(p), "\n")
		if len(lines) == 0 {
			continue
		}
		cands := []string{lines[0]}
		if len(lines) > 1 {
			cands = append(cands, lines[len(lines)-1])
		}
		for _, line := range cands {
			m := pageNumOnly.FindStringSubmatch(strings.TrimSpace(line))
			if m == nil {
				continue
			}
			printed, err := strconv.Atoi(m[1])
			if err != nil || printed < 1 || printed > 2000 {
				continue
			}
			votes[i+1-printed]++
			break
		}
	}
	best, bestCount := 0, 0
	for offset, n := range votes {
		if n > bestCount || (n == bestCount && offset > best) {
			best, bestCount = offset, n
		}
	}
	if bestCount < 5 {
		return 0, false
	}
	return best, true
}

func detectOffset(pages []string) (int, bool) {
	votes := map[int]int{}
	for i, p := range pages {
		for _, line := range strings.Split(p, "\n") {
			m := headerLine.FindStringSubmatch(strings.TrimSpace(line))
			if m == nil {
				continue
			}
			printed, err := strconv.Atoi(m[2])
			if err != nil {
				continue
			}
			votes[i+1-printed]++
			break
		}
	}
	best, bestCount := 0, 0
	for offset, n := range votes {
		if n > bestCount || (n == bestCount && offset < best) {
			best, bestCount = offset, n
		}
	}
	if bestCount < 2 {
		return 0, false
	}
	return best, true
}

func firstNonEmptyLine(page string) string {
	for _, line := range strings.Split(page, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			return s
		}
	}
	return ""
}

// titleAfterHeading 在 "SECTION 2" 这种只有章号的页首后面找标题行。
// 避免把正文第一句当标题：要求行较短、不以标点或数字开头。
func titleAfterHeading(page string) string {
	lines := strings.Split(page, "\n")
	seen := 0
	for _, line := range lines {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		seen++
		if seen == 1 {
			continue // 这行是 "SECTION 2" 本身
		}
		if len([]rune(s)) < 3 || len([]rune(s)) > 60 {
			continue
		}
		r := []rune(s)[0]
		if r >= '0' && r <= '9' {
			continue
		}
		if strings.HasSuffix(s, ".") || strings.HasSuffix(s, "。") {
			continue
		}
		return s
	}
	return ""
}
