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
		return nil, false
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
