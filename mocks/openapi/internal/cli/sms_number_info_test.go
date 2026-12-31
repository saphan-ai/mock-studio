package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

const (
	smsSpec     = "examples/sms-number-info/openapi.yaml"
	smsManifest = "examples/sms-number-info/mocks.manifest.json"
	smsName     = "sms-number-info"
)

// The success body lookup answers while unknown_number is off, as the document's example declares it.
const smsLookupBody = `{"number":"+15550100","region":"documentation","type":"mobile"}`

// The unknown-number error the document declares for lookup and for send.
const smsUnknownBody = `{"code":"unknown_number","message":"The number is not known."}`

// TestSMSExampleManifestIsWhatManifestWrites keeps the committed manifest equal to the
// document the command writes, which is the document serve answers with.
func TestSMSExampleManifestIsWhatManifestWrites(t *testing.T) {
	t.Chdir(moduleRoot)
	var out, errw bytes.Buffer
	args := []string{"manifest", "--spec", smsSpec, "--name", smsName, "--control-url", "http://127.0.0.1:9100", "--out", "-"}
	if code := Run(context.Background(), args, &out, &errw); code != ExitOK {
		t.Fatalf("exit = %d: %s", code, errw.String())
	}
	committed, err := os.ReadFile(smsManifest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), committed) {
		t.Fatalf("the committed example manifest is not what manifest writes:\n%s", out.String())
	}
}

// TestUnknownNumberSettingReturnsTheDeclaredError loads the SMS example and checks the
// unknown_number setting against the status its manifest declares.
func TestUnknownNumberSettingReturnsTheDeclaredError(t *testing.T) {
	t.Chdir(moduleRoot)
	const wantStatus = http.StatusNotFound
	manifestScenarioHasNoEffect(t, smsManifest, "unknown_number")
	control := freeAddr(t)
	s := startServe(t, []string{"serve", "--spec", smsSpec, "--name", smsName, "--control", control})
	port := openScope(t, control, "sms-run")
	base := "http://127.0.0.1:" + strconv.Itoa(port)

	lookup := getJSON(t, base+"/numbers/%2B15550100")
	if lookup.status != http.StatusOK || !jsonEqual(lookup.body, smsLookupBody) {
		t.Fatalf("lookup with the setting off = %d %s, want 200 %s", lookup.status, lookup.body, smsLookupBody)
	}

	putJSON(t, "http://"+control+"/_mock/v1/scopes/sms-run/settings", `{"unknown_number":true}`)

	lookup = getJSON(t, base+"/numbers/%2B15550100")
	if lookup.status != wantStatus || !jsonEqual(lookup.body, smsUnknownBody) {
		t.Fatalf("lookup with unknown_number on = %d %s, want the manifest status %d and %s", lookup.status, lookup.body, wantStatus, smsUnknownBody)
	}
	sent := postJSON(t, base+"/messages", `{"to":"+15550199","text":"hello"}`)
	if sent.status != wantStatus || !jsonEqual(sent.body, smsUnknownBody) {
		t.Fatalf("send with unknown_number on = %d %s, want the manifest status %d and %s", sent.status, sent.body, wantStatus, smsUnknownBody)
	}
	if code := s.stop(); code != ExitOK {
		t.Fatalf("serve exited %d", code)
	}
}

// manifestScenarioHasNoEffect checks that the scenario does not claim to change the read-status probe.
func manifestScenarioHasNoEffect(t *testing.T, path, name string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the example manifest cannot be read: %v", err)
	}
	var doc struct {
		Settings []struct {
			Name   string          `json:"name"`
			Effect json.RawMessage `json:"effect"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, s := range doc.Settings {
		if s.Name == name {
			if len(s.Effect) != 0 {
				t.Fatalf("scenario %s claims an effect on the read-status probe", name)
			}
			return
		}
	}
	t.Fatalf("the manifest does not declare %s", name)
}

func openScope(t *testing.T, control, runID string) int {
	t.Helper()
	body := `{"run_id":"` + runID + `","listener":{"protocol":"http","host":"127.0.0.1","port":0}}`
	resp := putOrPost(t, http.MethodPost, "http://"+control+"/_mock/v1/scopes", body)
	if resp.status != http.StatusCreated {
		t.Fatalf("open scope = %d %s", resp.status, resp.body)
	}
	var opened struct {
		Listener struct {
			Port int `json:"port"`
		} `json:"listener"`
	}
	if err := json.Unmarshal(resp.body, &opened); err != nil || opened.Listener.Port == 0 {
		t.Fatalf("open scope body: %s (%v)", resp.body, err)
	}
	return opened.Listener.Port
}

type httpResult struct {
	status int
	body   []byte
}

func getJSON(t *testing.T, url string) httpResult {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	return readResult(t, resp)
}

func postJSON(t *testing.T, url, body string) httpResult {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return readResult(t, resp)
}

func putJSON(t *testing.T, url, body string) {
	t.Helper()
	resp := putOrPost(t, http.MethodPut, url, body)
	if resp.status != http.StatusOK {
		t.Fatalf("PUT %s = %d %s", url, resp.status, resp.body)
	}
}

func putOrPost(t *testing.T, method, url, body string) httpResult {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return readResult(t, resp)
}

func readResult(t *testing.T, resp *http.Response) httpResult {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return httpResult{status: resp.StatusCode, body: body}
}

func jsonEqual(body []byte, want string) bool {
	var got, exp any
	if json.Unmarshal(body, &got) != nil || json.Unmarshal([]byte(want), &exp) != nil {
		return false
	}
	return reflect.DeepEqual(got, exp)
}
