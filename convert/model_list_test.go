package convert

import (
	"testing"

	"github.com/Kong/ai-deck-converter/internal/kong"
)

const (
	defaultListPath = "/claude-code/v1/models"
	// regexBaseListPath is the list path of the base path ~/v[0-9]+/model,
	// as plainListPath passes it to agentCoversPath.
	regexBaseListPath = `~/v[0-9]+/model/models/?$`
)

func TestAgentCoversPath(t *testing.T) {
	for name, tc := range map[string]struct {
		listPath string
		paths    []string
		want     bool
	}{
		"no paths":        {paths: nil, want: true},
		"equal":           {paths: []string{"/claude-code/v1/models"}, want: true},
		"prefix":          {paths: []string{"/claude-code"}, want: true},
		"other path":      {paths: []string{"/agents"}, want: false},
		"matching regex":  {paths: []string{`~/claude-code/v1/models$`}, want: true},
		"other regex":     {paths: []string{`~/agents/[^/]+$`}, want: false},
		"invalid for RE2": {paths: []string{`~/claude-code(?=x)`}, want: true},
		"trailing slash":  {paths: []string{"/claude-code/v1/models/"}, want: true},
		"longer path":     {paths: []string{"/claude-code/v1/models/x"}, want: false},
		// A regex base path makes the list path a regex. An agent on another
		// path does not cover it.
		"regex list, no paths":       {listPath: regexBaseListPath, paths: nil, want: true},
		"regex list, same regex":     {listPath: regexBaseListPath, paths: []string{regexBaseListPath}, want: true},
		"regex list, literal prefix": {listPath: regexBaseListPath, paths: []string{"/v"}, want: true},
		"regex list, matching path":  {listPath: regexBaseListPath, paths: []string{"/v1/model/models"}, want: true},
		"regex list, other path":     {listPath: regexBaseListPath, paths: []string{"/agents"}, want: false},
	} {
		t.Run(name, func(t *testing.T) {
			listPath := tc.listPath
			if listPath == "" {
				listPath = defaultListPath
			}
			if got := agentCoversPath(tc.paths, listPath); got != tc.want {
				t.Errorf("agentCoversPath(%v, %q) = %v, want %v", tc.paths, listPath, got, tc.want)
			}
		})
	}
}

func TestRegexLiteralPrefix(t *testing.T) {
	for pattern, want := range map[string]string{
		"/v[0-9]+/model/models/?$":          "/v",
		"^/deployments/(?<id>[^/]+)/models": "/deployments/",
		`/a\.b/models`:                      "/a.b/models",
		`\d+/models`:                        "",
		".*":                                "",
		"plain":                             "plain",
		"":                                  "",
	} {
		if got := regexLiteralPrefix(pattern); got != want {
			t.Errorf("regexLiteralPrefix(%q) = %q, want %q", pattern, got, want)
		}
	}
}

func TestListPathOwner(t *testing.T) {
	shared := map[string]ConversionIssueSource{
		"agent-route": issueSource(kindAgent, "catalog"),
		"mcp-route":   issueSource(kindMCPServer, "catalog-mcp"),
	}
	for name, tc := range map[string]struct {
		route kong.Route
		want  string
	}{
		"agent route":           {kong.Route{Source: source(kindAgent, "inline", "config.route")}, "agent/inline"},
		"mcp server route":      {kong.Route{Source: source(kindMCPServer, "served", "config.route")}, "mcp_server/served"},
		"agent on a route":      {kong.Route{Source: source(kindRoute, "agent-route", "config")}, "agent/catalog"},
		"mcp server on a route": {kong.Route{Source: source(kindRoute, "mcp-route", "config")}, "mcp_server/catalog-mcp"},
		"route of another kind": {kong.Route{Source: source(kindRoute, "other-route", "config")}, ""},
		"model route":           {kong.Route{Source: source(kindModel, "m", "config.route")}, ""},
		"no source":             {kong.Route{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			owner, ok := listPathOwner(shared, tc.route)
			got := ""
			if ok {
				got = owner.Kind + "/" + owner.Name
			}
			if got != tc.want {
				t.Errorf("listPathOwner(%v) = %q, want %q", tc.route.Source, got, tc.want)
			}
		})
	}
}
