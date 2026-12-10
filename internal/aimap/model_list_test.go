package aimap

import "testing"

func TestModelListPath(t *testing.T) {
	cases := []struct{ base, format, want string }{
		{"/", "openai", `~/models/?$`},
		{"/", "anthropic", `~/v1/models/?$`},
		{"/claude-code/", "anthropic", `~/claude-code/v1/models/?$`},
		{"/a.b", "openai", `~/a\.b/models/?$`},
		{"~/team/(?<id>[^/]+)$", "openai", `~/team/(?<id>[^/]+)/models/?$`},
	}
	for _, tc := range cases {
		if got := ModelListPath(tc.base, tc.format); got != tc.want {
			t.Errorf("ModelListPath(%q, %q) = %q, want %q", tc.base, tc.format, got, tc.want)
		}
	}
}

func TestReadsRequestContext(t *testing.T) {
	for expr, want := range map[string]bool{
		`http.path == "/x"`:                      true,
		`net.src.ip == "10.0.0.1"`:               true,
		`route.name == "a" && consumer.id != ""`: true,
		`kong.ctx.shared.tenant == "gold"`:       true,
		`consumer.username == "alice"`:           false,
		`consumer.route.x == "a"`:                false,
	} {
		if got := ReadsRequestContext(expr); got != want {
			t.Errorf("ReadsRequestContext(%q) = %v, want %v", expr, got, want)
		}
	}
}
