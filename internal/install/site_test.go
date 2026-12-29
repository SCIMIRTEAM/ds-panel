package install

import (
	"crypto/rand"
	"testing"
)

func TestSettings(t *testing.T) {
	origin := "http://127.0.0.1:8080"
	valid := Settings{"站点", origin, "Asia/Shanghai", "CNY", "demo"}
	if err := valid.validate(origin); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Settings){
		func(s *Settings) { s.Mode = "other" }, func(s *Settings) { s.Timezone = "../" }, func(s *Settings) { s.Currency = "123" },
		func(s *Settings) { s.Name = "" }, func(s *Settings) { s.Origin += "?a" },
	} {
		s := valid
		change(&s)
		if s.validate(origin) == nil {
			t.Fatal("accepted invalid settings")
		}
	}
	in := SiteInput{Settings: valid, Password: rand.Text(), Email: "test@example.invalid"}
	if _, _, err := in.prepare(t.Context(), origin); err != ErrInput("bad_password") {
		t.Fatal("confirmation not checked")
	}
}
