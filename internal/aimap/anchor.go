package aimap

import "regexp"

// AnchorPath returns a Kong regex path that matches path and nothing below it.
// A plain path matches as a prefix, so a Route whose plugin ends the request
// would also answer every path below it. The optional trailing slash keeps
// "<path>/" a match.
func AnchorPath(path string) string {
	return "~" + regexp.QuoteMeta(path) + "/?$"
}
