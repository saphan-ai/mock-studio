package kubemock

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// raceAgainstClose sends one request of kind (reset or settings) and one DELETE of the same scope at the same
// moment, 200 times. A closed scope must answer 404 and publish nothing after scope.closed; an acted-on scope
// must answer success and publish its event before scope.closed.
func raceAgainstClose(t *testing.T, name, method, suffix, body, eventKind string, okStatus int) {
	const trials = 200
	r := newRig(t, 0)
	for i := 0; i < trials; i++ {
		s := r.open(fmt.Sprintf("race-%s-%03d", name, i))
		base := r.m.ControlURL() + controlBase + "/scopes/" + s.runID
		start := make(chan struct{})
		codes := make([]int, 2)
		var wg sync.WaitGroup
		for j := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				m, u, b := http.MethodDelete, base, ""
				if j == 1 {
					m, u, b = method, base+suffix, body
				}
				req, err := http.NewRequest(m, u, strings.NewReader(b))
				if err != nil {
					t.Errorf("request: %v", err)
					return
				}
				<-start
				resp, err := (&http.Client{Timeout: testWait}).Do(req)
				if err != nil {
					t.Errorf("trial %d: %v", i, err)
					return
				}
				_ = resp.Body.Close() // status only
				codes[j] = resp.StatusCode
			}()
		}
		close(start)
		wg.Wait()

		var kinds []string
		for _, ev := range s.drainEvents() {
			if k, _ := ev["kind"].(string); k == eventKind || k == "scope.closed" {
				kinds = append(kinds, k)
			}
		}
		if codes[0] != http.StatusNoContent {
			t.Errorf("trial %d: the close answered %d, want 204", i, codes[0])
		}
		switch codes[1] {
		case okStatus:
			if len(kinds) != 2 || kinds[0] != eventKind || kinds[1] != "scope.closed" {
				t.Errorf("trial %d: %s answered %d but the events are %v (want [%s scope.closed])", i, name, codes[1], kinds, eventKind)
			}
		case http.StatusNotFound:
			if len(kinds) != 1 || kinds[0] != "scope.closed" {
				t.Errorf("trial %d: %s answered 404 but the events are %v (want only [scope.closed])", i, name, kinds)
			}
		default:
			t.Errorf("trial %d: %s answered %d, want %d or 404", i, name, codes[1], okStatus)
		}
	}
}

func TestResetRacingCloseNeverActsOnAClosedScope(t *testing.T) {
	raceAgainstClose(t, "reset", http.MethodPost, "/reset", "", "scope.reset", http.StatusNoContent)
}

func TestSettingsRacingCloseNeverActsOnAClosedScope(t *testing.T) {
	raceAgainstClose(t, "settings", http.MethodPut, "/settings", `{"throttle":true}`, "scenario.set", http.StatusOK)
}

// A reset or settings call that is already waiting on the scope's own lock when a close arrives must not publish
// after scope.closed. The test holds that lock so the call is parked mid-act, sends the close, then lets go.
func parkedAgainstClose(t *testing.T, method, suffix, body, eventKind string, okStatus int) {
	r := newRig(t, 0)
	s := r.open("parked-" + strings.TrimPrefix(suffix, "/"))
	r.m.mu.Lock()
	sc := r.m.scopes[s.runID]
	r.m.mu.Unlock()
	base := r.m.ControlURL() + controlBase + "/scopes/" + s.runID

	do := func(m, u, b string, code *int, wg *sync.WaitGroup) {
		defer wg.Done()
		req, err := http.NewRequest(m, u, strings.NewReader(b))
		if err != nil {
			t.Errorf("request: %v", err)
			return
		}
		resp, err := (&http.Client{Timeout: testWait}).Do(req)
		if err != nil {
			t.Errorf("%s: %v", m, err)
			return
		}
		_ = resp.Body.Close() // status only
		*code = resp.StatusCode
	}
	var wg sync.WaitGroup
	var actCode, closeCode int
	sc.mu.Lock()
	wg.Add(1)
	go do(method, base+suffix, body, &actCode, &wg)
	time.Sleep(100 * time.Millisecond) // let the call reach the scope's lock
	wg.Add(1)
	go do(http.MethodDelete, base, "", &closeCode, &wg)
	time.Sleep(100 * time.Millisecond) // let the close run if nothing holds it back
	sc.mu.Unlock()
	wg.Wait()

	var kinds []string
	for _, ev := range s.drainEvents() {
		if k, _ := ev["kind"].(string); k == eventKind || k == "scope.closed" {
			kinds = append(kinds, k)
		}
	}
	if closeCode != http.StatusNoContent {
		t.Errorf("the close answered %d, want 204", closeCode)
	}
	switch actCode {
	case okStatus:
		if len(kinds) != 2 || kinds[0] != eventKind || kinds[1] != "scope.closed" {
			t.Errorf("answered %d but the events are %v (want [%s scope.closed])", actCode, kinds, eventKind)
		}
	case http.StatusNotFound:
		if len(kinds) != 1 || kinds[0] != "scope.closed" {
			t.Errorf("answered 404 but the events are %v (want only [scope.closed])", kinds)
		}
	default:
		t.Errorf("answered %d, want %d or 404", actCode, okStatus)
	}
}

func TestResetParkedWhileCloseArrivesPublishesBeforeTheClose(t *testing.T) {
	parkedAgainstClose(t, http.MethodPost, "/reset", "", "scope.reset", http.StatusNoContent)
}

func TestSettingsParkedWhileCloseArrivesPublishesBeforeTheClose(t *testing.T) {
	parkedAgainstClose(t, http.MethodPut, "/settings", `{"throttle":true}`, "scenario.set", http.StatusOK)
}

func TestTwoConcurrentStopsDoNotPanic(t *testing.T) {
	const trials = 200
	r := newRig(t, 0)
	for i := 0; i < trials; i++ {
		s := newScope(r.m, fmt.Sprintf("race-stop-%03d", i), listenerSpec{Protocol: "http", Host: "127.0.0.1", Port: freePort(t)})
		if err := s.start(); err != nil {
			t.Fatalf("start: %v", err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for j := 0; j < 2; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() {
					if p := recover(); p != nil {
						t.Errorf("trial %d: stop panicked: %v", i, p)
					}
				}()
				<-start
				s.stop()
			}()
		}
		close(start)
		wg.Wait()
	}
}
