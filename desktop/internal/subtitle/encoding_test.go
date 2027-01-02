package subtitle

import "testing"

func TestDecodeGBK(t *testing.T) {
	// "你好" in GBK, with an ASCII space between.
	got := decodeGB18030([]byte{0xC4, 0xE3, 0x20, 0xBA, 0xC3})
	if got != "你 好" {
		t.Fatalf("decode = %q, want 你 好", got)
	}
	// ASCII passes through unchanged.
	if s := decodeGB18030([]byte("abc 123")); s != "abc 123" {
		t.Fatalf("ascii decode = %q", s)
	}
	// GB18030 BOM + GBK body.
	got = decodeGB18030(append([]byte{0xEF, 0xBB, 0xBF}, []byte{0xC4, 0xE3, 0xBA, 0xC3}...))
	if got != "你好" {
		t.Fatalf("bom decode = %q", got)
	}
	// Full-width punctuation "，" is A3 AC in GBK.
	if s := decodeGB18030([]byte{0xC4, 0xE3, 0xBA, 0xC3, 0xA3, 0xAC, 0xCA, 0xC0, 0xBD, 0xE7}); s != "你好，世界" {
		t.Fatalf("sentence = %q", s)
	}
}
