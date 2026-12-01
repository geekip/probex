package protocol

import "testing"

func TestCanonicalNodeIDs(t *testing.T) {
	for _, id := range []string{"1", "42", "9223372036854775807"} {
		if !ValidNodeID(id) {
			t.Fatal("valid ID rejected", id)
		}
	}
	for _, id := range []string{"", "0", "-1", "01", "+1", "1.0", "9223372036854775808"} {
		if ValidNodeID(id) {
			t.Fatal("invalid or aliased ID accepted", id)
		}
	}
}
