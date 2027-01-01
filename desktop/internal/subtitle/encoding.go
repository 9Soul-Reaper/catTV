package subtitle

import (
	"golang.org/x/text/encoding/simplifiedchinese"
)

func decodeGB18030(b []byte) string {
	dec := simplifiedchinese.GB18030.NewDecoder()
	if out, err := dec.Bytes(b); err == nil {
		return string(out)
	}
	gbk := simplifiedchinese.GBK.NewDecoder()
	if out, err := gbk.Bytes(b); err == nil {
		return string(out)
	}
	return string(b)
}
