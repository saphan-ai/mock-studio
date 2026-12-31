package mcpmock

import (
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
)

var curlBody = regexp.MustCompile(`^curl .* (http://\S+) -d '(.*)'$`)

// TestSkillExamplesAreAcceptedByTheMock replays every `curl ... -d '<json>'` of SKILL.md
// against a running mock, rewriting only the ports to the ones the test opened.
func TestSkillExamplesAreAcceptedByTheMock(t *testing.T) {
	doc, err := os.ReadFile("SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	var s *scopeHandle
	replayed := 0
	for _, line := range strings.Split(string(doc), "\n") {
		m := curlBody.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		url, body := m[1], m[2]
		if !json.Valid([]byte(body)) {
			t.Errorf("the example body is not JSON: %s", body)
			continue
		}
		replayed++
		switch {
		case strings.HasSuffix(url, "/_mock/v1/scopes"):
			var req struct {
				RunID string `json:"run_id"`
			}
			_ = json.Unmarshal([]byte(body), &req)
			s = h.open(req.RunID) // the example's port is replaced by a free one
		case strings.Contains(url, "/settings"):
			s.set(mustDecode(t, body))
		case strings.HasSuffix(url, "/mcp"):
			if status, _, raw := s.post(body, nil); status != http.StatusOK || strings.Contains(string(raw), `"error"`) {
				t.Errorf("example call answered HTTP %d %s", status, raw)
			}
		default:
			t.Errorf("an example posts to a URL the test does not know: %s", url)
		}
	}
	if replayed < 4 {
		t.Fatalf("replayed %d examples, want at least 4: the pattern no longer matches SKILL.md", replayed)
	}
}

func mustDecode(t *testing.T, body string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	return out
}
