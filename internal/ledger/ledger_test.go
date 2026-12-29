package ledger

import "testing"

func TestPositive(t *testing.T) {
	for _, s := range []string{"", "0", "-1", "+1", "01", "1.0", "1e3", "9223372036854775808"} {
		if _, ok := Positive(s); ok {
			t.Fatal("invalid amount accepted")
		}
	}
	if n, ok := Positive("9223372036854775807"); !ok || n != 9223372036854775807 {
		t.Fatal("precision loss")
	}
}
