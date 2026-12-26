package domain

import "testing"

func baseline() []Rule {
	return []Rule{
		{"AUTH_IP", "IP", "LIMIT", "ENABLED", 60, 30, []byte(`{"realms":["USER","ADMIN"],"scenes":["REGISTER","LOGIN","REFRESH"]}`)},
		{"REGISTER_IP", "IP", "LIMIT", "ENABLED", 3600, 10, []byte(`{"realms":["USER","ADMIN"],"scenes":["REGISTER"]}`)},
		{"PASSWORD_FAILURE", "ACCOUNT", "COOLDOWN", "ENABLED", 900, 5, []byte(`{"realms":["USER","ADMIN"],"scenes":["LOGIN"],"cooldown_seconds":900}`)},
	}
}
func TestPolicyCannotSilentlyDisable(t *testing.T) {
	if e := Validate(baseline()); e != nil {
		t.Fatal(e)
	}
	for _, mutate := range []func([]Rule) []Rule{
		func(r []Rule) []Rule { return r[:2] }, func(r []Rule) []Rule { r[0].Status = "DISABLED"; return r }, func(r []Rule) []Rule { r[0].Maximum = 31; return r }, func(r []Rule) []Rule { r[0] = r[1]; return r }, func(r []Rule) []Rule { r[2].Config = []byte(`{}`); return r },
	} {
		if Validate(mutate(baseline())) == nil {
			t.Fatal("unconfirmed policy accepted")
		}
	}
}
