package pipeline

import (
	"context"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// 字幕时间吸附：引擎不提供句边界时，句子起点是按字数比例估算的。
// 真实语音里句尾几乎都有停顿，所以把估算出来的句首往最近的停顿上挪，
// 误差能从一两秒压到零点几秒，而不必把文本切碎（切碎会丢语气上下文）。

var (
	silenceStartRe = regexp.MustCompile(`silence_start:\s*([0-9.]+)`)
	silenceEndRe   = regexp.MustCompile(`silence_end:\s*([0-9.]+)`)
)

// parseSilenceCenters 从 ffmpeg silencedetect 的输出里取出每段停顿的中点。
func parseSilenceCenters(stderr string) []float64 {
	var centers []float64
	var start float64 = -1
	for _, line := range strings.Split(stderr, "\n") {
		if m := silenceStartRe.FindStringSubmatch(line); m != nil {
			v, err := strconv.ParseFloat(m[1], 64)
			if err == nil {
				start = v
			}
			continue
		}
		if m := silenceEndRe.FindStringSubmatch(line); m != nil && start >= 0 {
			v, err := strconv.ParseFloat(m[1], 64)
			if err == nil && v > start {
				centers = append(centers, (start+v)/2)
			}
			start = -1
		}
	}
	return centers
}

// SnapCues 把每句的起点吸附到附近 1.2 秒内最近的停顿中点。
// 只动估算出来的时间轴；有真实句边界时调用方不该走这里。
func SnapCues(ctx context.Context, ffmpeg, audioPath string, cues []Cue) []Cue {
	if len(cues) < 2 || ffmpeg == "" {
		return cues
	}
	out, err := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-i", audioPath,
		"-af", "silencedetect=noise=-35dB:d=0.35", "-f", "null", "-").CombinedOutput()
	if err != nil {
		return cues // 吸附失败不影响主流程，保留比例估算
	}
	centers := parseSilenceCenters(string(out))
	if len(centers) == 0 {
		return cues
	}
	return snapCuesToCenters(cues, centers)
}

// snapCuesToCenters 是吸附的纯逻辑部分（不碰 ffmpeg，方便单测）。
func snapCuesToCenters(cues []Cue, centers []float64) []Cue {
	const window = 1.2
	const minGap = 0.30
	for i := 1; i < len(cues); i++ {
		target := cues[i].Start
		best, bestDist := -1.0, window
		for _, c := range centers {
			d := c - target
			if d < 0 {
				d = -d
			}
			if d < bestDist {
				best, bestDist = c, d
			}
		}
		if best < 0 {
			continue
		}
		// 别把句子挤没了
		if best <= cues[i-1].Start+minGap || best >= cues[i].End-minGap {
			continue
		}
		cues[i-1].End = best
		cues[i].Start = best
	}
	return cues
}
