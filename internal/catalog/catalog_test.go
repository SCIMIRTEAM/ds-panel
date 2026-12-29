package catalog

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestMoneyAndOptions(t *testing.T) {
	const max = "9223372036854775807"
	if n, ok := minor(max); !ok || n != math.MaxInt64 {
		t.Fatal("invalid signed limit")
	}
	for _, s := range []string{"-1", "0.1", "01", "+1", "1e2", "9223372036854775808", ""} {
		if _, ok := minor(s); ok {
			t.Error("invalid amount accepted")
		}
	}
	raw, err := json.Marshal(Price{Amount: math.MaxInt64})
	if err != nil || !strings.Contains(string(raw), `"amountMinor":"`+max+`"`) {
		t.Fatal("amount must be a string")
	}
	s := Schema{"区域": {"一区", "二区"}, "规格": {"标准"}}
	if !s.valid() || !s.allows(map[string]string{"区域": "一区", "规格": "标准"}) || s.allows(map[string]string{"区域": "三区", "规格": "标准"}) || s.allows(map[string]string{"区域": "一区"}) || s.compatible(map[string]string{"区域": "规格"}) || s.compatible(map[string]string{"额外": "x"}) {
		t.Fatal("option validation")
	}
}
