package subtitle

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	timeLineRe    = regexp.MustCompile(`^\s*(\d{1,2}):(\d{2}):(\d{2})[,.](\d{1,3})\s*-->\s*(\d{1,2}):(\d{2}):(\d{2})[,.](\d{1,3})`)
	vttTimeRe     = regexp.MustCompile(`^\s*(?:(\d{1,2}):)?(\d{2}):(\d{2})\.(\d{1,3})\s*-->\s*(?:(\d{1,2}):)?(\d{2}):(\d{2})\.(\d{1,3})`)
	assOverrideRe = regexp.MustCompile(`\{[^}]*\}`)
	fontTagRe     = regexp.MustCompile(`(?i)</?font[^>]*>`)
)

// MaybeGunzip transparently expands gzip-wrapped subtitle payloads.
func MaybeGunzip(data []byte) []byte {
	if len(data) < 2 || data[0] != 0x1f || data[1] != 0x8b {
		return data
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return data
	}
	defer zr.Close()
	out, err := io.ReadAll(io.LimitReader(zr, 16<<20))
	if err != nil || len(out) == 0 {
		return data
	}
	return out
}

// DecodeText converts common subtitle encodings (UTF-8/UTF-16/GB18030) to UTF-8.
func DecodeText(raw []byte) string {
	raw = MaybeGunzip(raw)
	switch {
	case len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF:
		return strings.TrimPrefix(string(raw[3:]), "\ufeff")
	case len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE:
		return decodeUTF16(raw[2:], binary.LittleEndian)
	case len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF:
		return decodeUTF16(raw[2:], binary.BigEndian)
	}
	if utf8.Valid(raw) {
		return strings.TrimPrefix(string(raw), "\ufeff")
	}
	// The vast majority of legacy Chinese subtitles are GBK/GB18030.
	return decodeGB18030(raw)
}

func decodeUTF16(b []byte, order binary.ByteOrder) string {
	if len(b)%2 != 0 {
		b = b[:len(b)-1]
	}
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u = append(u, order.Uint16(b[i:i+2]))
	}
	return string(utf16.Decode(u))
}

func isASS(text string) bool {
	return strings.Contains(text, "[Script Info]") || strings.Contains(text, "[Events]") || strings.Contains(text, "Dialogue:")
}

func isVTT(text string) bool {
	return strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(text, "\ufeff")), "WEBVTT")
}

func fmtTime(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	h := ms / 3600000
	ms %= 3600000
	m := ms / 60000
	ms %= 60000
	s := ms / 1000
	ms %= 1000
	return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, s, ms)
}

func parseClock(h, m, s, frac string) int64 {
	hh, mm, ss := atoi(h), atoi(m), atoi(s)
	ms := 0
	switch len(frac) {
	case 1:
		ms = atoi(frac) * 100
	case 2:
		ms = atoi(frac) * 10
	default:
		ms = atoi(frac[:3])
	}
	return int64(hh)*3600000 + int64(mm)*60000 + int64(ss)*1000 + int64(ms)
}

func atoi(s string) int {
	s = strings.TrimSpace(s)
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func cleanCueText(lines []string) string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		l = strings.TrimRight(l, " \t\r")
		if l == "" {
			continue
		}
		l = fontTagRe.ReplaceAllString(l, "")
		// Strip ASS override blocks that occasionally leak into SRT files.
		l = assOverrideRe.ReplaceAllString(l, "")
		l = strings.ReplaceAll(l, "\\N", "\n")
		l = strings.ReplaceAll(l, "\\n", "\n")
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

func parseSRT(text string) []string {
	var cues []string
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); {
		m := timeLineRe.FindStringSubmatch(lines[i])
		if m == nil {
			i++
			continue
		}
		start := parseClock(m[1], m[2], m[3], m[4])
		end := parseClock(m[5], m[6], m[7], m[8])
		i++
		var body []string
		for i < len(lines) {
			l := strings.TrimSpace(lines[i])
			if l == "" {
				i++
				break
			}
			// A numeric index immediately followed by a timing line marks the next cue.
			if i+1 < len(lines) && isAllDigits(l) && timeLineRe.MatchString(lines[i+1]) {
				break
			}
			if timeLineRe.MatchString(lines[i]) {
				break
			}
			body = append(body, lines[i])
			i++
		}
		content := cleanCueText(body)
		if content == "" || end <= start {
			continue
		}
		cues = append(cues, fmt.Sprintf("%s --> %s\n%s", fmtTime(start), fmtTime(end), content))
		if len(cues) >= 6000 {
			break
		}
	}
	return cues
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func parseASSClock(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return 0, false
	}
	h := atoi(parts[0])
	m := atoi(parts[1])
	sec := strings.Replace(parts[2], ",", ".", 1)
	sp := strings.SplitN(sec, ".", 2)
	ss := atoi(sp[0])
	ms := 0
	if len(sp) == 2 {
		frac := sp[1]
		if len(frac) >= 3 {
			frac = frac[:3]
		}
		for len(frac) < 3 {
			frac += "0"
		}
		ms = atoi(frac)
	}
	return int64(h)*3600000 + int64(m)*60000 + int64(ss)*1000 + int64(ms), true
}

func parseASS(text string) []string {
	var cues []string
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "Dialogue:") {
			continue
		}
		body := strings.TrimSpace(strings.TrimPrefix(trim, "Dialogue:"))
		fields := strings.SplitN(body, ",", 10)
		if len(fields) < 10 {
			continue
		}
		start, ok1 := parseASSClock(fields[1])
		end, ok2 := parseASSClock(fields[2])
		if !ok1 || !ok2 || end <= start {
			continue
		}
		txt := fields[9]
		txt = assOverrideRe.ReplaceAllString(txt, "")
		txt = strings.ReplaceAll(txt, "\\N", "\n")
		txt = strings.ReplaceAll(txt, "\\n", "\n")
		txt = strings.ReplaceAll(txt, "\\h", " ")
		txt = strings.ReplaceAll(txt, "{", "")
		txt = strings.ReplaceAll(txt, "}", "")
		// Skip vector-drawing pseudo-dialogues (common in typeset ASS).
		if strings.TrimSpace(txt) == "" || strings.Contains(fields[3], "Drawing") {
			continue
		}
		linesOut := make([]string, 0, 2)
		for _, l := range strings.Split(txt, "\n") {
			if s := strings.TrimSpace(l); s != "" {
				linesOut = append(linesOut, s)
			}
		}
		if len(linesOut) == 0 {
			continue
		}
		cues = append(cues, fmt.Sprintf("%s --> %s\n%s", fmtTime(start), fmtTime(end), strings.Join(linesOut, "\n")))
		if len(cues) >= 6000 {
			break
		}
	}
	return cues
}

func normalizeVTT(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimPrefix(text, "\ufeff")
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "WEBVTT") {
		text = "WEBVTT\n\n" + text
	}
	return text + "\n"
}

// ToVTT converts SRT/ASS/SSA/VTT payloads into a browser-ready WebVTT string.
func ToVTT(raw []byte, fileName string) (string, error) {
	text := DecodeText(raw)
	if strings.TrimSpace(text) == "" {
		return "", errors.New("字幕内容为空")
	}
	ext := ""
	if i := strings.LastIndex(strings.ToLower(fileName), "."); i >= 0 {
		ext = strings.ToLower(fileName[i+1:])
	}
	switch {
	case ext == "vtt" || isVTT(text):
		return normalizeVTT(text), nil
	case ext == "ass" || ext == "ssa" || isASS(text):
		cues := parseASS(text)
		if len(cues) == 0 {
			return "", errors.New("ASS/SSA 中没有可用的对白")
		}
		return "WEBVTT\n\n" + strings.Join(cues, "\n\n") + "\n", nil
	default:
		cues := parseSRT(text)
		if len(cues) == 0 {
			// Last attempt: treat as VTT even without magic header.
			if vttTimeRe.MatchString(text) {
				return normalizeVTT(text), nil
			}
			return "", errors.New("未能解析字幕时间轴")
		}
		return "WEBVTT\n\n" + strings.Join(cues, "\n\n") + "\n", nil
	}
}
