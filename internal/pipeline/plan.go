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
	headerLine  = regexp.MustCompile(`(?i)^\s*CHAPTER\s+(\d+)\s+.*?(\d{1,3})\s*$`)
	tocContLine = regexp.MustCompile(`^\s*([A-Za-z].*?)\s+(\d{1,3})\s*$`)
	endMarker   = regexp.MustCompile(`(?i)^\s*(Acknowledgments|Index|About the Author)\s*$`)
	blankPage   = regexp.MustCompile(`(?i)intentionally left blank`)
)

// ParseTOC 从书前的目录页里读出章节号、标题、印刷页码。
func ParseTOC(pages []string) ([]tocEntry, bool) {
	var entries []tocEntry
	limit := len(pages)
	if limit > 12 {
		limit = 12
	}
	pendingNum := 0
	pendingTitle := ""
	for i := 0; i < limit; i++ {
		for _, line := range strings.Split(pages[i], "\n") {
			s := strings.TrimSpace(line)
			if s == "" {
				continue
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
		num  int
		page int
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
				hits = append(hits, hit{num: num, page: i + 1})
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
		out = append(out, ChapterRange{Num: h.num, StartPage: h.page, EndPage: end})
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
