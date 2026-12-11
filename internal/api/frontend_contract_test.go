package api

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestFrontendCallsMatchBackendRoutes guards against the class of bug where
// the Vue frontend calls a URL/method the Go mux never registered (several
// such dead buttons existed: rollback-plan, logs/clear, loom-tasks state).
// It scans web/src for api()/fetch() literal calls and checks each against
// the HandleFunc routes registered in server.go.
func TestFrontendCallsMatchBackendRoutes(t *testing.T) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	routeRe := regexp.MustCompile(`HandleFunc\("([A-Z]+)\s+([^"]+)"`)
	type route struct {
		method string
		segs   []string
	}
	var routes []route
	for _, m := range routeRe.FindAllStringSubmatch(string(src), -1) {
		routes = append(routes, route{method: m[0+1], segs: strings.Split(m[2], "/")})
	}
	if len(routes) == 0 {
		t.Fatal("no routes parsed from server.go")
	}

	webSrc := filepath.Join("..", "..", "web", "src")
	callRe := regexp.MustCompile("(?:api|fetch)\\(\\s*([`'\"])([^`'\"]+)")
	methodRe := regexp.MustCompile(`method\s*:\s*['"](GET|POST|PUT|DELETE|PATCH)['"]`)
	tmplRe := regexp.MustCompile(`\$\{[^}]+\}`)

	var failures []string
	var checked int
	err = filepath.WalkDir(webSrc, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !strings.HasSuffix(path, ".vue") && !strings.HasSuffix(path, ".js") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(raw)
		for _, m := range callRe.FindAllStringSubmatchIndex(text, -1) {
			// Require the closing quote to match the opening one (RE2 has no backrefs).
			if m[5] >= len(text) || text[m[5]] != text[m[2]] {
				continue
			}
			url := text[m[4]:m[5]]
			if !strings.HasPrefix(url, "/api") {
				continue
			}
			if idx := strings.Index(url, "?"); idx >= 0 {
				url = url[:idx]
			}
			url = tmplRe.ReplaceAllString(url, "seg")
			// A placeholder glued to a literal segment (e.g. `folders${q}`
			// where q is a query string) denotes that literal segment.
			segs := strings.Split(url, "/")
			for i, s := range segs {
				if s != "seg" {
					segs[i] = strings.TrimPrefix(strings.TrimSuffix(s, "seg"), "seg")
					if segs[i] == "" {
						segs[i] = "seg"
					}
				}
			}
			url = strings.Join(segs, "/")
			method := "GET"
			windowEnd := m[1] + 250
			if windowEnd > len(text) {
				windowEnd = len(text)
			}
			window := text[m[1]:windowEnd]
			if next := strings.Index(window[1:], "api("); next >= 0 {
				window = window[:next+1]
			}
			if mm := methodRe.FindStringSubmatch(window); mm != nil {
				method = mm[1]
			}
			checked++
			matched := false
			for _, r := range routes {
				if r.method == method && routeMatches(r.segs, url) {
					matched = true
					break
				}
			}
			if !matched {
				rel, _ := filepath.Rel(webSrc, path)
				failures = append(failures, rel+": "+method+" "+url)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no frontend api calls found under web/src")
	}
	if len(failures) > 0 {
		t.Fatalf("frontend calls with no matching backend route (%d of %d):\n  %s", len(failures), checked, strings.Join(failures, "\n  "))
	}
}

// routeMatches reports whether a normalized frontend URL ("seg" marks a
// template placeholder) matches a registered route pattern segment-wise.
// A placeholder matches any single segment, which covers dynamic action
// segments like `/runs/${id}/${action}`.
func routeMatches(patternSegs []string, url string) bool {
	urlSegs := strings.Split(url, "/")
	if len(urlSegs) != len(patternSegs) {
		return false
	}
	for i, ps := range patternSegs {
		us := urlSegs[i]
		if us == "seg" {
			continue
		}
		if strings.HasPrefix(ps, "{") && strings.HasSuffix(ps, "}") {
			continue
		}
		if ps != us {
			return false
		}
	}
	return true
}
