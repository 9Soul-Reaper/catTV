package subtitle

import (
	"math"
	"strings"
	"unicode"

	"mujian/internal/model"
)

// Query describes what the player is currently watching.
type Query struct {
	Title     string   `json:"title"`
	Year      string   `json:"year"`
	Season    int      `json:"season"`
	Episode   int      `json:"episode"`
	Release   string   `json:"release"`
	FileName  string   `json:"fileName"`
	Languages []string `json:"languages"`
	Threshold int      `json:"threshold"`
}

// CandidateInput is the provider-neutral candidate fed into the scorer.
type CandidateInput struct {
	ID           string
	Provider     string
	Title        string
	Release      string
	FileName     string
	Language     string
	Format       string
	Downloads    int
	Rating       float64
	HearingImp   bool
	MachineTrans bool
	ForeignParts bool
	Trusted      bool
	Season       int
	Episode      int
	Year         int
	HasEpisode   bool
	FileID       string
}

func langInfo(code string) (key, label string, priority int) {
	c := strings.ToLower(strings.TrimSpace(code))
	c = strings.ReplaceAll(c, "_", "-")
	switch c {
	case "zh-cn", "zh-hans", "zh", "zhe", "chs", "zh-sg", "chi", "zho", "chn":
		return "zh-cn", "简体中文", 12
	case "zh-tw", "zh-hant", "zht", "cht", "zh-hk", "zh-mo":
		return "zh-tw", "繁体中文", 9
	case "zh-hant-tw", "zh-hans-cn":
		return "zh-cn", "简体中文", 12
	case "en", "eng":
		return "en", "English", 5
	case "ja", "jpn":
		return "ja", "日本語", 4
	case "ko", "kor":
		return "ko", "한국어", 4
	case "fr", "fre", "fra":
		return "fr", "Français", 2
	case "de", "ger", "deu":
		return "de", "Deutsch", 2
	case "es", "spa":
		return "es", "Español", 2
	case "pt-br", "pob":
		return "pt-br", "Português (BR)", 2
	case "pt-pt", "por":
		return "pt", "Português", 2
	case "ru", "rus":
		return "ru", "Русский", 2
	default:
		if c == "" {
			return "unknown", "未知语言", 0
		}
		return c, strings.ToUpper(c), 1
	}
}

func isBilingualHint(s string) bool {
	l := strings.ToLower(s)
	l = strings.NewReplacer(" ", "", "_", "", "-", "", ".", "").Replace(l)
	for _, k := range []string{"双语", "中英", "简英", "繁英", "chs&eng", "chseng", "ch&eng", "bilingual", "eng&chs", "zh&en", "中英双字", "简繁英"} {
		if strings.Contains(l, k) {
			return true
		}
	}
	return false
}

func normLoose(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func bigrams(s string) map[string]bool {
	r := []rune(normLoose(s))
	out := map[string]bool{}
	if len(r) == 0 {
		return out
	}
	if len(r) == 1 {
		out[string(r)] = true
		return out
	}
	for i := 0; i+1 < len(r); i++ {
		out[string(r[i:i+2])] = true
	}
	return out
}

func dice(a, b string) float64 {
	na, nb := normLoose(a), normLoose(b)
	if na == "" || nb == "" {
		return 0
	}
	if na == nb {
		return 1
	}
	if strings.Contains(na, nb) || strings.Contains(nb, na) {
		long, short := len([]rune(na)), len([]rune(nb))
		if long > 0 {
			return 0.72 + 0.2*float64(short)/float64(long)
		}
	}
	ba, bb := bigrams(a), bigrams(b)
	if len(ba) == 0 || len(bb) == 0 {
		return 0
	}
	inter := 0
	for k := range ba {
		if bb[k] {
			inter++
		}
	}
	return 2 * float64(inter) / float64(len(ba)+len(bb))
}

var releaseNoise = map[string]bool{
	"1080p": true, "720p": true, "2160p": true, "480p": true, "4k": true, "hdr": true, "hdr10": true,
	"bluray": true, "bdrip": true, "brrip": true, "webrip": true, "webdl": true, "web": true, "dl": true,
	"hdtv": true, "dvdrip": true, "x264": true, "x265": true, "h264": true, "h265": true, "hevc": true,
	"avc": true, "aac": true, "ac3": true, "dts": true, "ddp51": true, "10bit": true, "8bit": true,
	"proper": true, "repack": true, "extended": true, "remastered": true, "complete": true, "internal": true,
	"sub": true, "subs": true, "eng": true, "chs": true, "cht": true, "zh": true, "en": true, "gb": true, "big5": true,
}

func releaseTokens(s string) map[string]bool {
	out := map[string]bool{}
	var cur strings.Builder
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		t := cur.String()
		cur.Reset()
		if len(t) < 2 || releaseNoise[t] {
			return
		}
		out[t] = true
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func tokenOverlap(a, b map[string]bool) (matched int, ratio float64) {
	if len(a) == 0 || len(b) == 0 {
		return 0, 0
	}
	for k := range a {
		if b[k] {
			matched++
		}
	}
	den := len(a)
	if len(b) < den {
		den = len(b)
	}
	return matched, float64(matched) / float64(den)
}

// ScoreCandidate computes a deterministic 0..100 match score and human-readable reasons.
func ScoreCandidate(q Query, c CandidateInput) model.SubtitleCandidate {
	key, langLabel, langPriority := langInfo(c.Language)
	releaseHint := strings.Join([]string{q.Release, q.FileName, c.Release, c.FileName}, " ")
	bilingual := isBilingualHint(releaseHint) && (key == "zh-cn" || key == "zh-tw" || key == "zh")
	if bilingual {
		langLabel = "中英双语"
		langPriority = 12
	}

	score := 0.0
	var reasons []string
	var cautions []string

	// 1) Title similarity (max 38).
	qTitle := q.Title
	if qTitle == "" {
		qTitle = strings.TrimSuffix(q.FileName, fileExt(q.FileName))
	}
	candTitle := c.Title
	if candTitle == "" {
		candTitle = strings.TrimSuffix(c.FileName, fileExt(c.FileName))
	}
	sim := dice(qTitle, candTitle)
	// If candidate title is absent, fall back to checking the release/file name.
	if strings.TrimSpace(c.Title) == "" {
		if dice(qTitle, c.Release+" "+c.FileName) > sim {
			sim = math.Max(sim, dice(qTitle, c.Release+" "+c.FileName)*0.9)
		}
	}
	score += 38 * sim
	if sim >= 0.85 {
		reasons = append(reasons, "片名吻合")
	} else if sim >= 0.55 {
		reasons = append(reasons, "片名相近")
		score -= 4
	} else if sim < 0.25 && strings.TrimSpace(c.Title) != "" {
		score -= 14
		cautions = append(cautions, "片名可能有出入")
	}

	// 2) Language (max 14 incl. preference).
	pref := 0
	if idx := langPrefIndex(q.Languages, key); idx >= 0 {
		pref = 3 - idx
		if pref < 1 {
			pref = 1
		}
		score += float64(langPriority) + float64(pref)
	} else {
		if len(q.Languages) > 0 && key != "unknown" {
			score += float64(langPriority) * 0.45
			cautions = append(cautions, "非首选语言")
		}
	}
	if bilingual {
		reasons = append(reasons, "中英双语")
		score += 2
	} else if key == "zh-cn" || key == "zh-tw" {
		reasons = append(reasons, langLabel)
	}

	// 3) Episode / season fit (max 20).
	if q.Episode > 0 {
		if c.HasEpisode && c.Episode > 0 {
			if c.Episode == q.Episode {
				score += 14
				reasons = append(reasons, "集数一致")
				if q.Season > 0 {
					if c.Season == q.Season {
						score += 6
						reasons = append(reasons, "季数一致")
					} else if c.Season > 0 {
						score -= 8
						cautions = append(cautions, "季数不一致")
					}
				}
			} else {
				score -= 14
				cautions = append(cautions, "集数不一致")
			}
		} else {
			// Episode metadata missing: only mildly penalize if query clearly is a series.
			score -= 3
		}
	}

	// 4) Year (max 8).
	if q.Year != "" && c.Year > 0 {
		if itoa(c.Year) == strings.TrimSpace(q.Year) {
			score += 8
			reasons = append(reasons, "年份一致")
		} else if diff := absInt(c.Year - atoiSimple(q.Year)); diff >= 1 {
			score -= 10
			cautions = append(cautions, "年份不一致")
		}
	}

	// 5) Release / filename tokens (max 8).
	qTokens := releaseTokens(q.Release + " " + q.FileName)
	cTokens := releaseTokens(c.Release + " " + c.FileName)
	if len(qTokens) > 0 && len(cTokens) > 0 {
		matched, ratio := tokenOverlap(qTokens, cTokens)
		score += 8 * math.Min(1, ratio*1.15)
		if matched >= 2 && ratio >= 0.5 {
			reasons = append(reasons, "版本信息吻合")
		}
	}

	// 6) Popularity & rating (max 11).
	if c.Downloads > 0 {
		score += math.Min(8, 8*math.Log10(float64(c.Downloads)+1)/6)
		if c.Downloads >= 5000 {
			reasons = append(reasons, "下载量高")
		}
	}
	if c.Rating > 0 {
		score += math.Min(3, c.Rating/10*3)
	}
	if c.Trusted {
		score += 2
	}

	// 7) Format (max 3).
	switch strings.ToLower(c.Format) {
	case "srt":
		score += 3
	case "ass", "ssa":
		score += 2.5
	case "vtt":
		score += 2
	default:
		score += 0.5
	}

	// 8) Penalties for known quality issues.
	if c.MachineTrans {
		score -= 15
		cautions = append(cautions, "机翻")
	}
	if c.HearingImp {
		score -= 5
		cautions = append(cautions, "听障版")
	}
	if c.ForeignParts {
		score -= 4
		cautions = append(cautions, "仅外语对白")
	}

	score = math.Max(0, math.Min(100, math.Round(score*10)/10))
	label := "低匹配"
	switch {
	case score >= 80:
		label = "高度匹配"
	case score >= 62:
		label = "较匹配"
	case score >= 45:
		label = "可用"
	}
	format := strings.ToLower(strings.TrimPrefix(c.Format, "."))
	title := c.Title
	if title == "" {
		title = strings.TrimSuffix(c.FileName, fileExt(c.FileName))
	}
	return model.SubtitleCandidate{
		ID: c.ID, Title: title, Language: key, LanguageLabel: langLabel, Format: format,
		Release: c.Release, FileName: c.FileName, Downloads: c.Downloads, Rating: c.Rating,
		Score: score, Label: label, Reasons: append(reasons, cautions...), Provider: c.Provider,
		FileID: c.FileID, HearingImp: c.HearingImp, MachineTrans: c.MachineTrans,
	}
}

func langPrefIndex(prefs []string, key string) int {
	if len(prefs) == 0 {
		prefs = []string{"zh-cn", "zh-tw", "en"}
	}
	for i, p := range prefs {
		pk, _, _ := langInfo(p)
		if pk == key {
			return i
		}
	}
	return -1
}

func fileExt(name string) string {
	if i := strings.LastIndex(name, "."); i >= 0 && i < len(name)-1 {
		return name[i:]
	}
	return ""
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func atoiSimple(s string) int {
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// RankAndPick sorts candidates by score and marks the single best auto-load
// pick when it clears the threshold with a reasonable margin.
func RankAndPick(cands []model.SubtitleCandidate, threshold int) []model.SubtitleCandidate {
	if len(cands) == 0 {
		return cands
	}
	// Insertion sort is plenty for the <= 80 candidates we fetch.
	for i := 1; i < len(cands); i++ {
		for j := i; j > 0; j-- {
			if cands[j].Score > cands[j-1].Score {
				cands[j], cands[j-1] = cands[j-1], cands[j]
			} else {
				break
			}
		}
	}
	for i := range cands {
		cands[i].Auto = false
	}
	if threshold <= 0 {
		threshold = 55
	}
	top := cands[0]
	if top.Score >= float64(threshold) {
		marginOK := len(cands) == 1 || top.Score-float64(threshold) >= 8 || top.Score-cands[1].Score >= 3 || top.Score >= 78
		if marginOK {
			cands[0].Auto = true
		}
	}
	return cands
}
