package danmaku

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"mujian/internal/model"
)

// ImportFile parses a local danmaku file (Bilibili XML, dandanplay JSON or a
// generic JSON array) and appends the comments to the local pool for key.
// It is the offline safety net: when every online provider misses, users can
// still drop in an XML/JSON file from any danmaku archive.
func (s *Service) ImportFile(key, fileName string, data []byte) (int, error) {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 200 {
		return 0, errors.New("缺少弹幕所属影片标识")
	}
	if len(data) == 0 {
		return 0, errors.New("文件为空")
	}
	if len(data) > 16<<20 {
		return 0, errors.New("弹幕文件超过 16 MB")
	}
	items, err := parseDanmakuFile(fileName, data)
	if err != nil {
		return 0, err
	}
	if len(items) == 0 {
		return 0, errors.New("没有在文件中解析到弹幕")
	}
	if len(items) > maxItems {
		items = items[:maxItems]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.local) >= 120 {
		if _, ok := s.local[key]; !ok {
			for k := range s.local {
				delete(s.local, k)
				break
			}
		}
	}
	list := append(s.local[key], items...)
	if len(list) > 6000 {
		list = list[len(list)-6000:]
	}
	s.local[key] = list
	if err := s.saveLocalLocked(); err != nil {
		return 0, err
	}
	return len(items), nil
}

func parseDanmakuFile(name string, data []byte) ([]model.DanmakuItem, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
	low := strings.ToLower(name)
	if strings.HasPrefix(trimmed, "<") || strings.Contains(low, ".xml") {
		if items, ok := parseBiliXMLDanmaku(data); ok {
			return items, nil
		}
	}
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") || strings.HasSuffix(low, ".json") {
		if items, err := parseJSONDanmaku([]byte(trimmed)); err == nil && len(items) > 0 {
			return items, nil
		}
	}
	// Last resort: treat as XML even if the extension says otherwise.
	if items, ok := parseBiliXMLDanmaku(data); ok {
		return items, nil
	}
	return nil, errors.New("无法识别的弹幕文件：支持 B 站 XML 与 JSON（弹弹play / 通用数组）")
}

type biliDMDoc struct {
	Comments []struct {
		P    string `xml:"p,attr"`
		Text string `xml:",chardata"`
	} `xml:"d"`
}

func parseBiliXMLDanmaku(data []byte) ([]model.DanmakuItem, bool) {
	raw := strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
	if i := strings.Index(raw, "<i>"); i > 0 {
		raw = raw[i:]
	}
	var doc biliDMDoc
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil || len(doc.Comments) == 0 {
		return nil, false
	}
	out := make([]model.DanmakuItem, 0, len(doc.Comments))
	for i, c := range doc.Comments {
		text := strings.TrimSpace(c.Text)
		if text == "" {
			continue
		}
		parts := strings.Split(c.P, ",")
		if len(parts) < 4 {
			continue
		}
		at, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		if err != nil || math.IsNaN(at) {
			continue
		}
		mode, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
		if mode == 6 {
			mode = 1
		} else if mode == 7 {
			mode = 5
		}
		size, _ := strconv.Atoi(strings.TrimSpace(parts[2]))
		if size < 14 || size > 44 {
			size = 24
		}
		colorNum, _ := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64)
		color := fmt.Sprintf("#%06X", colorNum&0xFFFFFF)
		out = append(out, model.DanmakuItem{
			ID:     fmt.Sprintf("import-%d-%d", len(out), i),
			Time:   math.Round(at*100) / 100,
			Mode:   mode,
			Color:  color,
			Size:   size,
			Text:   text,
			Source: "import",
			Author: "导入",
		})
	}
	return out, len(out) > 0
}

// parseJSONDanmaku accepts:
//   - dandanplay v2 comment payloads ({"comments":[{"cid":…,"p":…,"m":…}]})
//   - {"items":[{"time":1.2,"text":"…","mode":1,"color":"#FFF"}]}
//   - top-level arrays of the same objects
func parseJSONDanmaku(data []byte) ([]model.DanmakuItem, error) {
	var root any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	var arr []any
	switch v := root.(type) {
	case []any:
		arr = v
	case map[string]any:
		if c, ok := v["comments"].([]any); ok {
			arr = c
		} else if c, ok := v["items"].([]any); ok {
			arr = c
		} else if d, ok := v["data"].(map[string]any); ok {
			if c, ok := d["comments"].([]any); ok {
				arr = c
			} else if c, ok := d["items"].([]any); ok {
				arr = c
			}
		}
	}
	if len(arr) == 0 {
		return nil, errors.New("JSON 中没有 comments / items 数组")
	}
	out := make([]model.DanmakuItem, 0, len(arr))
	for i, x := range arr {
		m, ok := x.(map[string]any)
		if !ok {
			continue
		}
		// dandanplay format: {"cid":123,"p":"1.20,1,16777215,123","m":"text"}
		if p, ok := m["p"].(string); ok {
			text := jsonStr(m, "m")
			if text == "" {
				text = jsonStr(m, "text")
			}
			parts := strings.Split(p, ",")
			if text == "" || len(parts) < 3 {
				continue
			}
			at, _ := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
			mode, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
			if mode == 6 {
				mode = 1
			} else if mode == 7 {
				mode = 5
			}
			colorNum, _ := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
			out = append(out, model.DanmakuItem{
				ID:     fmt.Sprintf("import-%d-%d", len(out), i),
				Time:   math.Round(at*100) / 100,
				Mode:   mode,
				Color:  fmt.Sprintf("#%06X", colorNum&0xFFFFFF),
				Size:   24,
				Text:   strings.TrimSpace(text),
				Source: "import",
				Author: "导入",
			})
			continue
		}
		// generic layout: {"time":…, "text":…, "mode":…, "color":…}
		text := jsonStr(m, "text")
		if text == "" {
			text = jsonStr(m, "m")
		}
		if text == "" {
			continue
		}
		at := 0.0
		switch tv := m["time"].(type) {
		case float64:
			at = tv
		case string:
			at, _ = strconv.ParseFloat(strings.TrimSpace(tv), 64)
		}
		mode := int(jsonInt64(m, "mode"))
		if mode != 1 && mode != 4 && mode != 5 {
			mode = 1
		}
		color := jsonStr(m, "color")
		if !colorHexRe.MatchString(color) {
			color = "#FFFFFF"
		}
		out = append(out, model.DanmakuItem{
			ID:     fmt.Sprintf("import-%d-%d", len(out), i),
			Time:   math.Round(at*100) / 100,
			Mode:   mode,
			Color:  color,
			Size:   24,
			Text:   strings.TrimSpace(text),
			Source: "import",
			Author: "导入",
		})
	}
	return out, nil
}
