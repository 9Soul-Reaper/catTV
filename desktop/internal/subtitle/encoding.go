package subtitle

import "bytes"

// decodeGB18030 decodes GBK/GB18030 subtitle text without the x/text module
// (the embedded lookup table is smaller than the transform framework once
// UPX-compressed). Four-byte GB18030 sequences (rare in subtitles) become
// U+FFFD; unmapped bytes are skipped as replacement characters.
func decodeGB18030(b []byte) string {
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	out := make([]rune, 0, len(b))
	for i := 0; i < len(b); {
		c := b[i]
		if c < 0x80 {
			out = append(out, rune(c))
			i++
			continue
		}
		if c >= 0x81 && c <= 0xFE && i+1 < len(b) {
			t := b[i+1]
			if t >= 0x40 && t <= 0xFE && t != 0x7F {
				col := int(t - 0x40)
				if t > 0x7E {
					col--
				}
				if r := gbkTable[c-0x81][col]; r != 0 {
					out = append(out, rune(r))
					i += 2
					continue
				}
			}
			if i+3 < len(b) && b[i+1] >= 0x30 && b[i+1] <= 0x39 &&
				b[i+2] >= 0x81 && b[i+2] <= 0xFE && b[i+3] >= 0x30 && b[i+3] <= 0x39 {
				out = append(out, 0xFFFD)
				i += 4
				continue
			}
		}
		out = append(out, 0xFFFD)
		i++
	}
	return string(out)
}
