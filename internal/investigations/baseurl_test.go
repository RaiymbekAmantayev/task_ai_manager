package investigations

import "testing"

func TestNormalizeBaseURL(t *testing.T) {
	cases := []struct{ sys, in, want string }{
		{"AMOCRM", "https://ltckz.amocrm.ru/leads/pipeline/803737/?skip_filter=Y", "https://ltckz.amocrm.ru"},
		{"AMOCRM", "https://ltckz.amocrm.ru/", "https://ltckz.amocrm.ru"},
		{"AMOCRM", "https://acme.kommo.com/contacts", "https://acme.kommo.com"},
		{"HH", "https://api.hh.ru/", "https://api.hh.ru"},
		{"HH", "", ""},
	}
	for _, c := range cases {
		got, err := normalizeBaseURL(c.sys, c.in)
		if err != nil || got != c.want {
			t.Errorf("%s %q: got %q, %v; want %q", c.sys, c.in, got, err, c.want)
		}
	}
	for _, bad := range []string{"http://ltckz.amocrm.ru", "https://evil.example.com/x", "https://u:p@ltckz.amocrm.ru", "github_pat_11ABCDEFG0123456789_abcdefghijklmnopqrstuvwxyz"} {
		if _, err := normalizeBaseURL("AMOCRM", bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestNormalizeBaseURLHollihop(t *testing.T) {
	got, err := normalizeBaseURL("HOLLIHOP", "https://myschool.t8s.ru/Api/V2/GetStudents?x=1")
	if err != nil || got != "https://myschool.t8s.ru" {
		t.Fatalf("got %q, %v", got, err)
	}
}
